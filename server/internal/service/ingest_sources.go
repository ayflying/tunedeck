package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
)

const (
	maxIngestFiles       = 10000
	maxIngestTotalBytes  = 200 * 1024 * 1024 // 单次导入提取文本总上限 200MB
	maxSingleDocBytes    = 1024 * 1024       // 单源码文件最多读取 1MB
	maxSingleTextBytes   = 50 * 1024 * 1024  // 单个独立纯文本/JSONL/Markdown 文件最多读取 50MB
	maxRepoDataFileBytes = 128 * 1024        // 代码仓库/ZIP 内纯数据/配置表（JSON/CSV/XML/YAML 等）超过 128KB 自动跳过，防碎片爆炸
	maxZipUploadBytes    = 2 * 1024 * 1024 * 1024
	maxWebURLsPerBatch   = 30
	maxWebPageBytes      = 5 * 1024 * 1024
)

// UploadedSourceFile 表示用户上传的单个文件（支持内存直传或大文件分片落盘后的本地路径读取）。
type UploadedSourceFile struct {
	Filename  string
	Content   []byte
	LocalPath string // 非空时直接从磁盘流式读取或解压 ZIP，避免大文件占满内存
}

// SourceDoc 表示采集清洗后的单份可读文本/源码文档。
type SourceDoc struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"` // code / markdown / json / csv / web / text
	Content string `json:"content"`
	Chars   int    `json:"chars"`
}

// CollectSummary 汇总采集阶段的扫描与过滤统计。
type CollectSummary struct {
	Docs             []SourceDoc `json:"-"`
	TotalFiles       int         `json:"totalFiles"`
	SkippedFiles     int         `json:"skippedFiles"`
	TruncatedFiles   int         `json:"truncatedFiles"`
	TruncationNotice string      `json:"truncationNotice,omitempty"`
	TotalChars       int         `json:"totalChars"`
	SamplePaths      []string    `json:"samplePaths"`
	DominantKind     string      `json:"dominantKind"`
}

var (
	ignoredDirNames = map[string]bool{
		".git": true, ".svn": true, ".hg": true, ".idea": true, ".vscode": true,
		"node_modules": true, "vendor": true, "dist": true, "build": true, "out": true,
		"target": true, "__pycache__": true, ".venv": true, "venv": true, ".next": true,
		".nuxt": true, ".cache": true, "coverage": true, "runtime": true,
		"library": true, "obj": true, "logs": true, "temp": true, "pods": true,
		".gradle": true, ".dart_tool": true, "streamingassets": true,
	}
	repoDataExtensions = map[string]bool{
		".json": true, ".jsonl": true, ".csv": true, ".tsv": true,
		".xml": true, ".yaml": true, ".yml": true, ".log": true, ".sql": true,
	}
	ignoredFileNames = map[string]bool{
		"go.sum": true, "package-lock.json": true, "pnpm-lock.yaml": true,
		"yarn.lock": true, "cargo.lock": true, "poetry.lock": true, "composer.lock": true,
		"pipfile.lock": true, ".ds_store": true, "thumbs.db": true,
	}
	codeExtensions = map[string]bool{
		".go": true, ".py": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
		".vue": true, ".svelte": true, ".java": true, ".kt": true, ".rs": true, ".c": true,
		".h": true, ".cpp": true, ".hpp": true, ".cc": true, ".cs": true, ".php": true,
		".rb": true, ".swift": true, ".scala": true, ".sh": true, ".bash": true, ".zsh": true,
		".ps1": true, ".sql": true, ".proto": true, ".graphql": true, ".css": true, ".scss": true,
		".less": true, ".html": true, ".xml": true, ".yaml": true, ".yml": true, ".toml": true,
		".ini": true, ".conf": true, ".dockerfile": true, ".gd": true, ".lua": true, ".r": true,
	}
	textExtensions = map[string]bool{
		".md": true, ".markdown": true, ".txt": true, ".rst": true, ".log": true,
		".csv": true, ".tsv": true, ".json": true, ".jsonl": true,
	}
	specialCodeFilenames = map[string]bool{
		"dockerfile": true, "makefile": true, "cmakelists.txt": true, "jenkinsfile": true,
	}

	reHTMLStripBlocks = regexp.MustCompile(`(?is)<(script|style|noscript|svg|canvas|iframe|nav|footer|aside)\b[^>]*>.*?</(script|style|noscript|svg|canvas|iframe|nav|footer|aside)>`)
	reHTMLTitle       = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reHTMLBlockBreaks = regexp.MustCompile(`(?i)</?(p|div|br|li|tr|h[1-6]|section|article|pre|blockquote|hr)[^>]*>`)
	reHTMLAllTags     = regexp.MustCompile(`(?s)<[^>]+>`)
	reMultiNewlines   = regexp.MustCompile(`\n{3,}`)
)

// collectFromUploads 解析用户上传的一个或多个文件（自动展开 .zip 压缩包并过滤噪音）。
func collectFromUploads(files []UploadedSourceFile) (*CollectSummary, error) {
	if len(files) == 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "请至少上传一个文件或源码压缩包")
	}

	var (
		docs                []SourceDoc
		totalBytes          int
		skipped             int
		truncated           int
		legacyOfficeSkipped int
	)

	addDoc := func(relPath string, raw []byte) {
		cleanPath := normalizeSourceRelPath(relPath)
		if cleanPath == "" {
			skipped++
			return
		}
		if isLegacyOfficeFile(cleanPath) {
			legacyOfficeSkipped++
			skipped++
			return
		}
		if shouldIgnorePath(cleanPath) {
			skipped++
			return
		}
		if len(docs) >= maxIngestFiles || totalBytes >= maxIngestTotalBytes {
			truncated++
			return
		}
		doc, ok := buildSourceDoc(cleanPath, raw)
		if !ok {
			skipped++
			return
		}
		docs = append(docs, doc)
		totalBytes += len(doc.Content)
	}

	readZipEntries := func(zipFiles []*zip.File) {
		for _, zf := range zipFiles {
			if zf.FileInfo().IsDir() {
				continue
			}
			cleanPath := normalizeSourceRelPath(zf.Name)
			if cleanPath == "" {
				skipped++
				continue
			}
			if isLegacyOfficeFile(cleanPath) {
				legacyOfficeSkipped++
				skipped++
				continue
			}
			if shouldIgnorePath(cleanPath) {
				skipped++
				continue
			}
			// 压缩包内超过 128KB 的 JSON/CSV/XML/YAML 等数据/配置表自动跳过，避免炸出数万无效切片。
			if isOversizedRepoDataFile(cleanPath, int64(zf.UncompressedSize64)) {
				skipped++
				continue
			}
			if len(docs) >= maxIngestFiles || totalBytes >= maxIngestTotalBytes {
				truncated++
				continue
			}
			rc, openErr := zf.Open()
			if openErr != nil {
				skipped++
				continue
			}
			docLimit := maxDocBytesForPath(cleanPath)
			raw, readErr := io.ReadAll(io.LimitReader(rc, int64(docLimit)+1))
			_ = rc.Close()
			if readErr != nil {
				skipped++
				continue
			}
			if isOversizedRepoDataFile(cleanPath, int64(len(raw))) {
				skipped++
				continue
			}
			addDoc(cleanPath, raw)
		}
	}

	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.Filename))
		if ext == ".zip" {
			if f.LocalPath != "" {
				fi, statErr := os.Stat(f.LocalPath)
				if statErr != nil {
					return nil, gerror.Wrapf(statErr, "读取已上传的 ZIP 文件 %s 失败", f.Filename)
				}
				if fi.Size() > maxZipUploadBytes {
					return nil, gerror.NewCode(gcode.CodeInvalidParameter, "单个 ZIP 压缩包不能超过 2GB")
				}
				zrc, openErr := zip.OpenReader(f.LocalPath)
				if openErr != nil {
					return nil, gerror.NewCodef(gcode.CodeInvalidParameter, "解压 %s 失败: %v", f.Filename, openErr)
				}
				readZipEntries(zrc.File)
				_ = zrc.Close()
				continue
			}

			if int64(len(f.Content)) > maxZipUploadBytes {
				return nil, gerror.NewCode(gcode.CodeInvalidParameter, "单个 ZIP 压缩包不能超过 2GB")
			}
			zr, err := zip.NewReader(bytes.NewReader(f.Content), int64(len(f.Content)))
			if err != nil {
				return nil, gerror.NewCodef(gcode.CodeInvalidParameter, "解压 %s 失败: %v", f.Filename, err)
			}
			readZipEntries(zr.File)
			continue
		}

		if f.LocalPath != "" {
			fp, openErr := os.Open(f.LocalPath)
			if openErr != nil {
				return nil, gerror.Wrapf(openErr, "读取已上传的文件 %s 失败", f.Filename)
			}
			docLimit := maxDocBytesForPath(f.Filename)
			raw, readErr := io.ReadAll(io.LimitReader(fp, int64(docLimit)+1))
			_ = fp.Close()
			if readErr != nil {
				return nil, gerror.Wrapf(readErr, "读取已上传的文件 %s 失败", f.Filename)
			}
			addDoc(f.Filename, raw)
			continue
		}
		addDoc(f.Filename, f.Content)
	}

	if len(docs) == 0 && legacyOfficeSkipped > 0 {
		return nil, gerror.NewCode(
			gcode.CodeInvalidParameter,
			"暂不支持旧版二进制办公格式（.doc/.xls/.ppt），请在 Word / Excel / PowerPoint / WPS 中另存为 .docx / .xlsx / .pptx 后重新上传",
		)
	}
	return finalizeCollectSummary(docs, skipped, truncated)
}

// buildGitBasicAuthHeader 构造 Git HTTPS Basic Auth 头并返回需要脱敏的敏感片段列表。
// 支持三种私有仓库认证方式：1) 账号+密码；2) 账号+令牌；3) 仅令牌（oauth2:token）。
func buildGitBasicAuthHeader(username, password, token string) (string, []string, error) {
	u := strings.TrimSpace(username)
	p := strings.TrimSpace(password)
	t := strings.TrimSpace(token)

	if u == "" && p == "" && t == "" {
		return "", nil, nil
	}
	if u != "" && p == "" && t == "" {
		return "", nil, gerror.NewCode(gcode.CodeInvalidParameter, "填写了 Git 账号时，请同时填写密码或访问令牌")
	}
	if u == "" && p != "" && t == "" {
		return "", nil, gerror.NewCode(gcode.CodeInvalidParameter, "使用账号密码认证时，请同时填写 Git 账号")
	}

	var (
		rawCred string
		secrets []string
	)
	if u != "" && p != "" {
		rawCred = u + ":" + p
		secrets = append(secrets, p)
	} else if u != "" && t != "" {
		rawCred = u + ":" + t
		secrets = append(secrets, t)
	} else {
		rawCred = "oauth2:" + t
		secrets = append(secrets, t)
	}
	basic := base64.StdEncoding.EncodeToString([]byte(rawCred))
	secrets = append(secrets, basic)
	return "Authorization: Basic " + basic, secrets, nil
}

// collectFromGitRepo 克隆远程 Git 仓库并按模式提取提交历史（commits）、当前源码（snapshot）或两者合并（both）。
// 支持令牌/密钥与账号密码认证，凭据仅内存透传不落盘。
func collectFromGitRepo(
	ctx context.Context,
	rawURL, branch, username, password, token, gitMode string,
	gitCommitStart, gitCommitEnd, gitMaxCommits int,
) (*CollectSummary, error) {
	repoURL, err := validateRemoteHTTPURL(rawURL, "Git 仓库地址")
	if err != nil {
		return nil, err
	}
	cleanBranch := strings.TrimSpace(branch)
	if cleanBranch != "" && (!revisionPattern.MatchString(cleanBranch) || strings.HasPrefix(cleanBranch, "-") || strings.Contains(cleanBranch, "..")) {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "Git 分支名格式无效")
	}

	mode := normalizeGitMode(gitMode)
	startCommit, endCommit := 1, defaultGitMaxCommits
	if mode == GitModeCommits || mode == GitModeBoth {
		startCommit, endCommit, err = normalizeGitCommitRange(gitCommitStart, gitCommitEnd, gitMaxCommits)
		if err != nil {
			return nil, err
		}
	}

	authHeader, secrets, err := buildGitBasicAuthHeader(username, password, token)
	if err != nil {
		return nil, err
	}

	if _, lookErr := exec.LookPath("git"); lookErr != nil {
		return nil, gerror.NewCode(gcode.CodeOperationFailed, "当前服务环境未安装 git，请升级 server 镜像后重试")
	}

	tmpDir, err := os.MkdirTemp("", "tunedeck-git-*")
	if err != nil {
		return nil, gerror.Wrap(err, "创建临时克隆目录失败")
	}
	defer os.RemoveAll(tmpDir)

	cloneCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	// 仅抓取快照时 --depth 1 提速；需要提交历史时按结束序号浅克隆并附加约 33% 过滤余量，
	// 若结束序号很大（>=10000）则直接拉取该分支完整历史；超过仓库实际提交总数时 Git 自动以仓库最高为准。
	args := []string{"clone", "--single-branch"}
	if mode == GitModeSnapshot {
		args = append(args, "--depth", "1")
	} else if endCommit < 10000 {
		margin := endCommit / 3
		if margin < 50 {
			margin = 50
		}
		if margin > 2000 {
			margin = 2000
		}
		args = append(args, "--depth", fmt.Sprintf("%d", endCommit+margin))
	}
	if cleanBranch != "" {
		args = append(args, "--branch", cleanBranch)
	}
	if authHeader != "" {
		// 使用 Basic Auth extraHeader 透传凭据，避免把账号密码或令牌写入命令行 URL 或磁盘配置。
		args = append([]string{"-c", "http.extraHeader=" + authHeader}, args...)
	}
	args = append(args, "--", repoURL, tmpDir)

	cmd := exec.CommandContext(cloneCtx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	if runErr := cmd.Run(); runErr != nil {
		errText := strings.TrimSpace(outBuf.String())
		// 彻底脱敏密码、令牌及 Base64 凭据，禁止回显给前端
		for _, sec := range secrets {
			if sec != "" {
				errText = strings.ReplaceAll(errText, sec, "***")
			}
		}
		return nil, gerror.NewCodef(gcode.CodeOperationFailed, "克隆 Git 仓库失败: %s", truncateText(errText, 240))
	}

	switch mode {
	case GitModeSnapshot:
		return collectFromDirectory(tmpDir)
	case GitModeCommits:
		commitDocs, skipped, extErr := extractGitCommitDocsRange(cloneCtx, tmpDir, startCommit, endCommit)
		if extErr != nil {
			return nil, extErr
		}
		if len(commitDocs) == 0 {
			return nil, gerror.NewCodef(
				gcode.CodeInvalidParameter,
				"在提交范围 #%d~%d 内未提取到有效代码提交（可能起始序号已超过仓库总提交数，或均为合并/锁文件提交），请调小起始序号或切换为「当前源码快照」模式",
				startCommit, endCommit,
			)
		}
		return finalizeCollectSummary(commitDocs, skipped, 0)
	default: // GitModeBoth：同时采集有效提交历史与当前源码快照
		commitDocs, commitSkipped, extErr := extractGitCommitDocsRange(cloneCtx, tmpDir, startCommit, endCommit)
		if extErr != nil {
			return nil, extErr
		}
		snapSummary, snapErr := collectFromDirectory(tmpDir)
		var combined []SourceDoc
		totalSkipped := commitSkipped
		totalTruncated := 0
		combined = append(combined, commitDocs...)
		if snapErr == nil && snapSummary != nil {
			totalSkipped += snapSummary.SkippedFiles
			totalTruncated += snapSummary.TruncatedFiles
			remain := maxIngestFiles - len(combined)
			if remain > 0 {
				if len(snapSummary.Docs) > remain {
					combined = append(combined, snapSummary.Docs[:remain]...)
					totalTruncated += len(snapSummary.Docs) - remain
				} else {
					combined = append(combined, snapSummary.Docs...)
				}
			} else {
				totalTruncated += len(snapSummary.Docs)
			}
		}
		return finalizeCollectSummary(combined, totalSkipped, totalTruncated)
	}
}

// collectFromDirectory 递归扫描目录并提取有效源码与文本文档。
func collectFromDirectory(rootDir string) (*CollectSummary, error) {
	var (
		docs       []SourceDoc
		totalBytes int
		skipped    int
		truncated  int
	)

	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			name := strings.ToLower(d.Name())
			if p != rootDir && ignoredDirNames[name] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(rootDir, p)
		if relErr != nil {
			skipped++
			return nil
		}
		relSlash := normalizeSourceRelPath(filepath.ToSlash(rel))
		if relSlash == "" || shouldIgnorePath(relSlash) {
			skipped++
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil && isOversizedRepoDataFile(relSlash, info.Size()) {
			skipped++
			return nil
		}
		if len(docs) >= maxIngestFiles || totalBytes >= maxIngestTotalBytes {
			truncated++
			return nil
		}
		f, openErr := os.Open(p)
		if openErr != nil {
			skipped++
			return nil
		}
		docLimit := maxDocBytesForPath(relSlash)
		raw, readErr := io.ReadAll(io.LimitReader(f, int64(docLimit)+1))
		_ = f.Close()
		if readErr != nil {
			skipped++
			return nil
		}
		doc, ok := buildSourceDoc(relSlash, raw)
		if !ok {
			skipped++
			return nil
		}
		docs = append(docs, doc)
		totalBytes += len(doc.Content)
		return nil
	})
	if err != nil {
		return nil, gerror.Wrap(err, "扫描目录内容失败")
	}

	return finalizeCollectSummary(docs, skipped, truncated)
}

// collectFromWebURLs 抓取一个或多个网页并提取干净的正文内容。
func collectFromWebURLs(ctx context.Context, rawURLs []string, client *http.Client) (*CollectSummary, error) {
	urls := make([]string, 0, len(rawURLs))
	seen := make(map[string]bool)
	for _, raw := range rawURLs {
		for _, line := range strings.Split(raw, "\n") {
			u := strings.TrimSpace(line)
			if u == "" || seen[u] {
				continue
			}
			seen[u] = true
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "请至少填写一个网页链接")
	}
	if len(urls) > maxWebURLsPerBatch {
		return nil, gerror.NewCodef(gcode.CodeInvalidParameter, "单次最多抓取 %d 个网页链接", maxWebURLsPerBatch)
	}

	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	var (
		docs       []SourceDoc
		skipped    int
		truncated  int
		totalBytes int
		lastErr    error
	)

	for _, rawU := range urls {
		validURL, err := validateRemoteHTTPURL(rawU, "网页链接")
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, validURL, nil)
		if err != nil {
			skipped++
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "TuneDeck-Ingest/1.0 (+https://github.com/ayflying/tunedeck)")
		req.Header.Set("Accept", "text/html,text/plain,text/markdown,application/json;q=0.9,*/*;q=0.5")

		resp, err := client.Do(req)
		if err != nil {
			skipped++
			lastErr = err
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxWebPageBytes))
		contentType := strings.ToLower(resp.Header.Get("Content-Type"))
		statusCode := resp.StatusCode
		_ = resp.Body.Close()

		if readErr != nil || statusCode >= 400 {
			skipped++
			lastErr = fmt.Errorf("抓取 %s 返回状态 %d", validURL, statusCode)
			continue
		}

		text := extractWebText(raw, contentType, validURL)
		if len(strings.TrimSpace(text)) < 20 {
			skipped++
			lastErr = fmt.Errorf("页面 %s 未提取到有效正文（可能是纯前端动态渲染页面）", validURL)
			continue
		}
		if len(text) > maxSingleDocBytes {
			text = truncateText(text, maxSingleDocBytes/2)
		}
		if totalBytes+len(text) > maxIngestTotalBytes {
			truncated++
			continue
		}
		docs = append(docs, SourceDoc{
			Path:    validURL,
			Kind:    "web",
			Content: text,
			Chars:   utf8.RuneCountInString(text),
		})
		totalBytes += len(text)
	}

	if len(docs) == 0 && lastErr != nil {
		return nil, gerror.NewCodef(gcode.CodeOperationFailed, "网页抓取失败: %v", lastErr)
	}
	return finalizeCollectSummary(docs, skipped, truncated)
}

func validateRemoteHTTPURL(raw, label string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", gerror.NewCodef(gcode.CodeInvalidParameter, "请填写%s", label)
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", gerror.NewCodef(gcode.CodeInvalidParameter, "%s格式非法", label)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", gerror.NewCodef(gcode.CodeInvalidParameter, "%s仅支持合法的 http:// 或 https:// 链接", label)
	}
	host := strings.ToLower(parsed.Hostname())
	// 拦截云主机元数据地址，避免基础 SSRF 泄露云凭据；保留普通内网文档与自建 Git 服务可达性。
	if host == "169.254.169.254" || host == "metadata.google.internal" {
		return "", gerror.NewCode(gcode.CodeInvalidParameter, "禁止访问云元数据保留地址")
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLinkLocalUnicast() {
		return "", gerror.NewCode(gcode.CodeInvalidParameter, "禁止访问链路本地保留地址")
	}
	return trimmed, nil
}

// extractWebText 将抓取到的 HTML 或纯文本清理为结构清晰的纯文本。
func extractWebText(raw []byte, contentType, sourceURL string) string {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	body := string(raw)
	if strings.Contains(contentType, "text/plain") ||
		strings.Contains(contentType, "text/markdown") ||
		strings.Contains(contentType, "application/json") ||
		!strings.Contains(strings.ToLower(body), "<html") && !strings.Contains(strings.ToLower(body), "<body") {
		return strings.TrimSpace(body)
	}

	title := ""
	if m := reHTMLTitle.FindStringSubmatch(body); len(m) > 1 {
		title = strings.TrimSpace(html.UnescapeString(reHTMLAllTags.ReplaceAllString(m[1], "")))
	}

	cleaned := reHTMLStripBlocks.ReplaceAllString(body, "\n")
	cleaned = reHTMLBlockBreaks.ReplaceAllString(cleaned, "\n")
	cleaned = reHTMLAllTags.ReplaceAllString(cleaned, "")
	cleaned = html.UnescapeString(cleaned)

	lines := strings.Split(cleaned, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" {
			if len(kept) > 0 && kept[len(kept)-1] != "" {
				kept = append(kept, "")
			}
			continue
		}
		kept = append(kept, s)
	}
	text := strings.TrimSpace(reMultiNewlines.ReplaceAllString(strings.Join(kept, "\n"), "\n\n"))
	if title != "" {
		return fmt.Sprintf("# %s\n# URL: %s\n\n%s", title, sourceURL, text)
	}
	return fmt.Sprintf("# URL: %s\n\n%s", sourceURL, text)
}

func normalizeSourceRelPath(raw string) string {
	replaced := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	cleaned := path.Clean("/" + replaced)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return ""
	}
	return cleaned
}

func shouldIgnorePath(relPath string) bool {
	parts := strings.Split(relPath, "/")
	for i, seg := range parts {
		lower := strings.ToLower(seg)
		if i < len(parts)-1 && ignoredDirNames[lower] {
			return true
		}
		if strings.HasPrefix(lower, ".") && lower != ".env.example" && i < len(parts)-1 {
			return true
		}
	}
	base := strings.ToLower(path.Base(relPath))
	if ignoredFileNames[base] || strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".min.css") || strings.HasSuffix(base, ".map") {
		return true
	}
	if specialCodeFilenames[base] {
		return false
	}
	ext := strings.ToLower(path.Ext(base))
	return !codeExtensions[ext] && !textExtensions[ext] && !officeExtensions[ext]
}

func isOversizedRepoDataFile(relPath string, size int64) bool {
	if size <= maxRepoDataFileBytes {
		return false
	}
	ext := strings.ToLower(path.Ext(relPath))
	return repoDataExtensions[ext]
}

func maxDocBytesForPath(relPath string) int {
	ext := strings.ToLower(path.Ext(relPath))
	if officeExtensions[ext] {
		return maxSingleOfficeBytes
	}
	if textExtensions[ext] {
		return maxSingleTextBytes
	}
	return maxSingleDocBytes
}

func buildSourceDoc(relPath string, raw []byte) (SourceDoc, bool) {
	if len(raw) == 0 {
		return SourceDoc{}, false
	}
	// OOXML 办公文档（.docx / .xlsx / .xlsm / .pptx）本质为二进制 ZIP 包，必须在二进制过滤前解析提取正文与表格。
	if isOfficeFile(relPath) {
		if len(raw) > maxSingleOfficeBytes {
			return SourceDoc{}, false
		}
		text, err := extractOfficeDocument(relPath, raw)
		if err != nil {
			return SourceDoc{}, false
		}
		if len(text) > maxSingleTextBytes {
			text = truncateText(text, maxSingleTextBytes/2)
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return SourceDoc{}, false
		}
		return SourceDoc{
			Path:    relPath,
			Kind:    classifyFileKind(relPath),
			Content: text,
			Chars:   utf8.RuneCountInString(text),
		}, true
	}

	limit := maxDocBytesForPath(relPath)
	if len(raw) > limit {
		raw = raw[:limit]
	}
	if isBinaryPayload(raw) {
		return SourceDoc{}, false
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	text := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	if text == "" {
		return SourceDoc{}, false
	}
	return SourceDoc{
		Path:    relPath,
		Kind:    classifyFileKind(relPath),
		Content: text,
		Chars:   utf8.RuneCountInString(text),
	}, true
}

func isBinaryPayload(raw []byte) bool {
	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(sample)
}

func classifyFileKind(relPath string) string {
	ext := strings.ToLower(path.Ext(relPath))
	switch ext {
	case ".md", ".markdown", ".rst", ".docx", ".xlsx", ".xlsm", ".pptx":
		return "markdown"
	case ".json", ".jsonl":
		return "json"
	case ".csv", ".tsv":
		return "csv"
	case ".txt", ".log":
		return "text"
	default:
		return "code"
	}
}

func finalizeCollectSummary(docs []SourceDoc, skipped, truncated int) (*CollectSummary, error) {
	if len(docs) == 0 {
		return nil, gerror.NewCode(
			gcode.CodeInvalidParameter,
			"未提取到可用的文本或源码内容（已自动跳过二进制、依赖目录和锁文件）",
		)
	}
	sort.Slice(docs, func(i, j int) bool {
		return docs[i].Path < docs[j].Path
	})

	kindCount := make(map[string]int)
	totalChars := 0
	samplePaths := make([]string, 0, 20)
	for _, d := range docs {
		kindCount[d.Kind]++
		totalChars += d.Chars
		if len(samplePaths) < 20 {
			samplePaths = append(samplePaths, d.Path)
		}
	}

	dominant := "text"
	maxCnt := -1
	for k, c := range kindCount {
		if c > maxCnt {
			maxCnt = c
			dominant = k
		}
	}

	truncationNotice := ""
	if truncated > 0 {
		truncationNotice = fmt.Sprintf(
			"已触及单次采集安全上限（最多 %d 个文件或 %dMB 文本），已跳过超出上限的 %d 个文件；如需分批训练可按子目录分批导入。",
			maxIngestFiles,
			maxIngestTotalBytes/(1024*1024),
			truncated,
		)
	}

	return &CollectSummary{
		Docs:             docs,
		TotalFiles:       len(docs),
		SkippedFiles:     skipped,
		TruncatedFiles:   truncated,
		TruncationNotice: truncationNotice,
		TotalChars:       totalChars,
		SamplePaths:      samplePaths,
		DominantKind:     dominant,
	}, nil
}
