package service

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractGitCommitDocsAndDirectSFT(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("本机未安装 git，跳过真实 Git 提交历史挖掘测试")
	}

	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, string(out))
		}
	}

	runGit("init")
	runGit("config", "user.email", "dev@example.com")
	runGit("config", "user.name", "Dev")

	// 提交 1：新增业务代码
	if err := os.WriteFile(filepath.Join(repoDir, "auth.go"), []byte("package auth\nfunc Verify(tok string) bool { return tok != \"\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "auth.go")
	runGit("commit", "-m", "feat: 新增基础令牌校验函数")

	// 提交 2：仅修改锁文件（应当被自动过滤）
	if err := os.WriteFile(filepath.Join(repoDir, "go.sum"), []byte("github.com/example/pkg v1.0.0 h1:xyz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "go.sum")
	runGit("commit", "-m", "chore: 更新 go.sum 依赖校验")

	// 提交 3：修复逻辑缺陷
	if err := os.WriteFile(filepath.Join(repoDir, "auth.go"), []byte("package auth\nimport \"strings\"\nfunc Verify(tok string) bool { return strings.TrimSpace(tok) != \"\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "auth.go")
	runGit("commit", "-m", "fix: 修复纯空白令牌通过校验的问题")

	docs, skipped, err := extractGitCommitDocs(context.Background(), repoDir, 50)
	if err != nil {
		t.Fatalf("extractGitCommitDocs 失败: %v", err)
	}
	if len(docs) != 2 || skipped != 1 {
		t.Fatalf("期望提取 2 条有效代码提交并跳过 1 条 go.sum 提交，实际 docs=%d skipped=%d", len(docs), skipped)
	}
	if docs[0].Kind != "commit" || !strings.Contains(docs[0].Content, "strings.TrimSpace") {
		t.Fatalf("最新提交内容异常: %+v", docs[0])
	}

	chunks := buildSourceChunks(docs, defaultChunkTargetChars)
	if len(chunks) != 2 || chunks[0].Kind != "commit" {
		t.Fatalf("commit 切片应保持每条提交完整单块，实际: %+v", chunks)
	}

	rawSample, ok := buildDirectCommitSFTSample(chunks[0], "遵循 Go 编码规范", "")
	if !ok {
		t.Fatalf("免 AI 从 commit 切片直出 SFT 样本失败")
	}
	var parsed struct {
		Messages []ChatMessage `json:"messages"`
	}
	if err = json.Unmarshal(rawSample, &parsed); err != nil {
		t.Fatalf("解析直出 SFT 样本失败: %v", err)
	}
	if len(parsed.Messages) != 3 ||
		parsed.Messages[1].Role != "user" ||
		!strings.Contains(parsed.Messages[1].Content, "修复纯空白令牌通过校验的问题") ||
		!strings.Contains(parsed.Messages[2].Content, "```diff") {
		t.Fatalf("直出 SFT 样本内容不符合预期: %+v", parsed.Messages)
	}
}

func TestExtractGitCommitDocsRangeAndOverflowClamp(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("本机未安装 git，跳过 Git 提交范围提取测试")
	}

	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, string(out))
		}
	}

	runGit("init")
	runGit("config", "user.email", "dev@example.com")
	runGit("config", "user.name", "Dev")

	// 依次写入 4 次有效代码提交（倒序序号：c4=#1, c3=#2, c2=#3, c1=#4）
	for i := 1; i <= 4; i++ {
		code := "package demo\nfunc Step" + string(rune('0'+i)) + "() int { return " + string(rune('0'+i)) + " }\n"
		if err := os.WriteFile(filepath.Join(repoDir, "step.go"), []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", "step.go")
		runGit("commit", "-m", "feat: commit-"+string(rune('0'+i)))
	}

	// 1) 精确区间 #2~#3 应跳过最新 commit-4 和最早 commit-1，只取 commit-3 和 commit-2
	midDocs, _, err := extractGitCommitDocsRange(context.Background(), repoDir, 2, 3)
	if err != nil {
		t.Fatalf("extractGitCommitDocsRange(2, 3) 失败: %v", err)
	}
	if len(midDocs) != 2 || !strings.Contains(midDocs[0].Path, "commit-3") || !strings.Contains(midDocs[1].Path, "commit-2") {
		t.Fatalf("期望提取 #2~#3（commit-3, commit-2），实际: %+v", midDocs)
	}

	// 2) 结束序号远超仓库总数（#2~#99999）应自动按仓库最高为准（commit-3, commit-2, commit-1），不报错
	clampedDocs, _, err := extractGitCommitDocsRange(context.Background(), repoDir, 2, 99999)
	if err != nil {
		t.Fatalf("结束序号超出仓库总数时不应报错，实际: %v", err)
	}
	if len(clampedDocs) != 3 || !strings.Contains(clampedDocs[2].Path, "commit-1") {
		t.Fatalf("超界自动按仓库最高截取应返回 3 条（到 commit-1 为止），实际: %d", len(clampedDocs))
	}

	// 3) 起始大于结束应返回参数错误
	if _, _, err := normalizeGitCommitRange(1500, 600, 0); err == nil {
		t.Fatalf("起始大于结束时应返回校验错误")
	}
}
