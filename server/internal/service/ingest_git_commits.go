package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"unicode/utf8"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
)

const (
	GitModeCommits  = "commits"  // 仅挖掘 Git 提交历史（Commit 说明 + Diff -> 天然 SFT）
	GitModeSnapshot = "snapshot" // 仅抓取当前工作区源码快照
	GitModeBoth     = "both"     // 当前源码快照 + 最近提交历史一起抓取

	defaultGitMaxCommits    = 200
	maxGitCommitsLimit      = 5000 // 放宽大仓库提交挖掘上限，支持自定义填写如 600~1500 乃至 5000 条提交
	maxFilesPerCommit       = 15 // 单次改动超过 15 个有效文件多为初始化或批量格式化，自动跳过
	maxDiffBytesPerCommit   = 12 * 1024
	minDiffBytesPerCommit   = 24
	commitBlockBodySep      = "\n--- COMMIT_DIFF ---\n"
	commitDefaultSysPrompt  = "你是一位熟悉本项目架构与编码规范的资深工程师，请根据开发需求或缺陷描述给出精准、可直接落地的代码改动与实现。"
)

// normalizeGitMode 校验并规范化 Git 采集模式，默认同时抓取源码快照与提交历史（both），便于自动拆分 PT + SFT 双数据集。
func normalizeGitMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case GitModeSnapshot:
		return GitModeSnapshot
	case GitModeCommits:
		return GitModeCommits
	default:
		return GitModeBoth
	}
}

func normalizeGitMaxCommits(n int) int {
	if n <= 0 {
		return defaultGitMaxCommits
	}
	if n < 10 {
		return 10
	}
	if n > maxGitCommitsLimit {
		return maxGitCommitsLimit
	}
	return n
}

// normalizeGitCommitRange 校验并规范化 1-based 闭区间提交范围 [start, end]（从最新提交倒序计数）。
// 例如 1~200 表示最近 200 条；600~1500 表示跳过最新 599 条后提取第 600~1500 条。
// 不对 end 做硬上限拦截：若 end 超过仓库实际提交总数，git log 会自动截取到仓库最早提交为止。
func normalizeGitCommitRange(start, end, legacyMax int) (int, int, error) {
	if start <= 0 {
		start = 1
	}
	if end <= 0 {
		if legacyMax > 0 {
			end = legacyMax
		} else {
			end = defaultGitMaxCommits
		}
	}
	if start > end {
		return 0, 0, gerror.NewCodef(
			gcode.CodeInvalidParameter,
			"提交范围无效：起始序号（%d）不能大于结束序号（%d）",
			start, end,
		)
	}
	return start, end, nil
}

// extractGitCommitDocs 兼容旧签名：从最新第 1 条起提取最近 maxCommits 条有效历史提交。
func extractGitCommitDocs(ctx context.Context, repoDir string, maxCommits int) ([]SourceDoc, int, error) {
	return extractGitCommitDocsRange(ctx, repoDir, 1, normalizeGitMaxCommits(maxCommits))
}

// extractGitCommitDocsRange 按 1-based 闭区间 [startCommit, endCommit] 挖掘有效历史提交（自动跳过 merge、锁文件、二进制与超大初始化提交）。
// 若 endCommit 超过仓库实际提交总数，自动以仓库实际最高条数为准，不报错。
func extractGitCommitDocsRange(ctx context.Context, repoDir string, startCommit, endCommit int) ([]SourceDoc, int, error) {
	startCommit, endCommit, err := normalizeGitCommitRange(startCommit, endCommit, 0)
	if err != nil {
		return nil, 0, err
	}
	skipCount := startCommit - 1
	takeCount := endCommit - startCommit + 1

	logArgs := []string{"-C", repoDir, "log", "--no-merges"}
	if skipCount > 0 {
		logArgs = append(logArgs, fmt.Sprintf("--skip=%d", skipCount))
	}
	logArgs = append(logArgs, "-n", fmt.Sprintf("%d", takeCount), "--format=%H%x1f%s%x1f%b%x1e")

	logCmd := exec.CommandContext(ctx, "git", logArgs...)
	var logOut bytes.Buffer
	logCmd.Stdout = &logOut
	logCmd.Stderr = &logOut
	if err := logCmd.Run(); err != nil {
		return nil, 0, gerror.NewCodef(gcode.CodeOperationFailed, "读取 Git 提交历史失败: %s", truncateText(logOut.String(), 200))
	}

	rawRecords := strings.Split(logOut.String(), "\x1e")
	docs := make([]SourceDoc, 0, minInt(len(rawRecords), maxIngestFiles))
	skipped := 0
	totalBytes := 0

	for _, rawRec := range rawRecords {
		rec := strings.TrimSpace(rawRec)
		if rec == "" {
			continue
		}
		if len(docs) >= maxIngestFiles || totalBytes >= maxIngestTotalBytes {
			skipped++
			continue
		}

		parts := strings.Split(rec, "\x1f")
		if len(parts) < 2 {
			skipped++
			continue
		}
		hash := strings.TrimSpace(parts[0])
		subject := strings.TrimSpace(parts[1])
		body := ""
		if len(parts) >= 3 {
			body = strings.TrimSpace(parts[2])
		}
		if len(hash) < 7 || (utf8.RuneCountInString(subject) < 3 && body == "") {
			skipped++
			continue
		}

		changedFiles, err := listCommitChangedFiles(ctx, repoDir, hash)
		if err != nil {
			skipped++
			continue
		}
		keptFiles := make([]string, 0, len(changedFiles))
		for _, f := range changedFiles {
			clean := normalizeSourceRelPath(f)
			if clean == "" || shouldIgnorePath(clean) {
				continue
			}
			keptFiles = append(keptFiles, clean)
		}
		if len(keptFiles) == 0 || len(keptFiles) > maxFilesPerCommit {
			skipped++
			continue
		}

		diffText, err := readCommitDiff(ctx, repoDir, hash, keptFiles)
		if err != nil || len(diffText) < minDiffBytesPerCommit {
			skipped++
			continue
		}
		if len(diffText) > maxDiffBytesPerCommit {
			diffText = truncateText(diffText, maxDiffBytesPerCommit/2) + "\n... (diff 已按长度截断)"
		}

		shortHash := hash
		if len(shortHash) > 8 {
			shortHash = shortHash[:8]
		}
		content := formatCommitDocContent(shortHash, subject, body, keptFiles, diffText)
		docs = append(docs, SourceDoc{
			Path:    fmt.Sprintf("commit/%s %s", shortHash, truncateText(subject, 60)),
			Kind:    "commit",
			Content: content,
			Chars:   utf8.RuneCountInString(content),
		})
		totalBytes += len(content)
	}

	return docs, skipped, nil
}

func listCommitChangedFiles(ctx context.Context, repoDir, hash string) ([]string, error) {
	cmd := exec.CommandContext(
		ctx,
		"git", "-C", repoDir,
		"diff-tree", "--no-commit-id", "--name-only", "-r", "--root", hash,
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	res := make([]string, 0, len(lines))
	for _, line := range lines {
		if s := strings.TrimSpace(line); s != "" {
			res = append(res, s)
		}
	}
	return res, nil
}

func readCommitDiff(ctx context.Context, repoDir, hash string, files []string) (string, error) {
	args := []string{
		"-C", repoDir,
		"show", "--format=", "--unified=3", "--no-color", hash, "--",
	}
	args = append(args, files...)
	cmd := exec.CommandContext(ctx, "git", args...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	if isBinaryPayload(out) {
		return "", nil
	}
	return strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")), nil
}

func formatCommitDocContent(shortHash, subject, body string, files []string, diffText string) string {
	var b strings.Builder
	b.WriteString("Commit: ")
	b.WriteString(shortHash)
	b.WriteString("\nSubject: ")
	b.WriteString(subject)
	if body != "" {
		b.WriteString("\nDescription:\n")
		b.WriteString(truncateText(body, 600))
	}
	b.WriteString("\nFiles:\n- ")
	b.WriteString(strings.Join(files, "\n- "))
	b.WriteString(commitBlockBodySep)
	b.WriteString(diffText)
	return b.String()
}

// buildDirectCommitSFTSample 将单条 Git Commit 切片零 Token 直接转换为标准 OpenAI messages 训练样本。
func buildDirectCommitSFTSample(chunk SourceChunk, instruction, sysPrompt string) (json.RawMessage, bool) {
	if chunk.Kind != "commit" {
		return nil, false
	}
	metaPart, diffPart, ok := strings.Cut(chunk.Content, commitBlockBodySep)
	if !ok {
		return nil, false
	}
	diffPart = strings.TrimSpace(diffPart)
	if diffPart == "" {
		return nil, false
	}

	var (
		subject string
		desc    strings.Builder
		files   []string
		section string
	)
	for _, rawLine := range strings.Split(metaPart, "\n") {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "Subject:"):
			subject = strings.TrimSpace(strings.TrimPrefix(line, "Subject:"))
			section = ""
		case line == "Description:":
			section = "desc"
		case line == "Files:":
			section = "files"
		case section == "files" && strings.HasPrefix(line, "- "):
			files = append(files, strings.TrimSpace(strings.TrimPrefix(line, "- ")))
		case section == "desc" && line != "":
			if desc.Len() > 0 {
				desc.WriteByte('\n')
			}
			desc.WriteString(line)
		}
	}
	if subject == "" {
		subject = chunk.SourcePath
	}

	var userPrompt strings.Builder
	userPrompt.WriteString("请在本项目中完成以下开发/修复任务：\n")
	userPrompt.WriteString(subject)
	if desc.Len() > 0 {
		userPrompt.WriteString("\n\n补充说明：\n")
		userPrompt.WriteString(desc.String())
	}
	if len(files) > 0 {
		userPrompt.WriteString("\n\n涉及文件：\n- ")
		userPrompt.WriteString(strings.Join(files, "\n- "))
	}
	if extra := strings.TrimSpace(instruction); extra != "" {
		userPrompt.WriteString("\n\n实现要求：")
		userPrompt.WriteString(extra)
	}

	assistantReply := fmt.Sprintf("以下是本次改动的代码实现（Unified Diff）：\n```diff\n%s\n```", diffPart)

	sys := strings.TrimSpace(sysPrompt)
	if sys == "" {
		sys = commitDefaultSysPrompt
	}
	msgs := []ChatMessage{
		{Role: "system", Content: sys},
		{Role: "user", Content: userPrompt.String()},
		{Role: "assistant", Content: assistantReply},
	}
	raw, err := json.Marshal(map[string]any{"messages": msgs})
	if err != nil {
		return nil, false
	}
	return json.RawMessage(raw), true
}
