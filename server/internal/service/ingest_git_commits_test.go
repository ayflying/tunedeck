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
