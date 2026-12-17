package service

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"tunedeck/server/internal/config"
)

func TestOversizedRepoDataFileFilteredInZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) {
		t.Helper()
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry: %v", err)
		}
		if _, err = w.Write([]byte(content)); err != nil {
			t.Fatalf("write zip entry: %v", err)
		}
	}
	add("game/Scripts/Player.cs", "public class Player { public void Jump() {} }\n")
	// 超过 128KB 的大型配置表 JSON 应在 ZIP 代码库采集中被自动跳过
	add("game/Configs/big_level_table.json", `{"items":[`+strings.Repeat(`{"id":1,"name":"x"},`, 9000)+`{"id":2}]}`)
	add("game/Configs/small.json", `{"version":"1.0"}`)
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	summary, err := collectFromUploads([]UploadedSourceFile{
		{Filename: "OOTD_Style_Pop.zip", Content: buf.Bytes()},
	})
	if err != nil {
		t.Fatalf("collectFromUploads 失败: %v", err)
	}
	if summary.TotalFiles != 2 {
		t.Fatalf("期望保留 Player.cs 与 small.json 共 2 个文件，并跳过 >128KB 的 big_level_table.json，实际: total=%d paths=%v", summary.TotalFiles, summary.SamplePaths)
	}
	if summary.SkippedFiles < 1 {
		t.Fatalf("期望 skippedFiles >= 1，实际: %d", summary.SkippedFiles)
	}
}

func TestDualModePlanAndStartConvertBatch(t *testing.T) {
	dataDir := t.TempDir()
	repo := newMemIngestRepo()
	saver := &fakeIngestDatasetSaver{}
	svc := NewIngestService(&config.AppConfig{DataDir: dataDir}, nil, nil, repo)
	svc.datasets = saver

	// 模拟一个同时包含源码快照与 Git 提交历史的会话（无需配置 AI 也能零 Token 拆分为 PT + SFT 双数据集）
	sess := &ingestSession{
		ID:          "dual-sess",
		UserID:      9,
		Name:        "tunedeck-repo",
		SourceType:  "git",
		SourceLabel: "https://example.com/tunedeck.git（源码+提交历史）",
		Summary: &CollectSummary{
			TotalFiles:   3,
			TotalChars:   1000,
			DominantKind: "code",
		},
		Chunks: []SourceChunk{
			{Index: 0, SourcePath: "server/main.go", Kind: "code", Content: "// file: server/main.go\npackage main\nfunc main() {}"},
			{Index: 1, SourcePath: "README.md", Kind: "markdown", Content: "# file: README.md\nTuneDeck docs"},
			{
				Index:      2,
				SourcePath: "git-commit/abc1234",
				Kind:       "commit",
				Content:    "Commit: abc1234\nSubject: 修复队列超时\nFiles: server/queue.go\n--- COMMIT_DIFF ---\n-old()\n+new()\n",
			},
		},
		CommitCount: 1,
		Stage:       "both",
		UseAI:       false,
	}
	svc.sessions[sess.ID] = sess

	tasks, err := svc.StartConvertBatch(context.Background(), 9, sess.ID, StartConvertInput{
		Name:  "tunedeck-repo",
		Stage: "both",
	})
	if err != nil {
		t.Fatalf("StartConvertBatch(both) 失败: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("both 模式应拆分为 2 个任务（PT + SFT），实际: %d", len(tasks))
	}
	if tasks[0].Stage != "pt" || tasks[0].Name != "tunedeck-repo-PT" || tasks[0].TotalChunks != 2 {
		t.Fatalf("任务 1 应为 2 块非 Commit 源码 PT 任务，实际: %+v", tasks[0])
	}
	if tasks[1].Stage != "sft" || tasks[1].Name != "tunedeck-repo-SFT" || tasks[1].TotalChunks != 1 {
		t.Fatalf("任务 2 应为 1 块 Commit 直出 SFT 任务，实际: %+v", tasks[1])
	}

	// 执行队列：两个任务完成后均自动入库并自动移出队列
	svc.processPendingOnce(context.Background())
	if len(saver.saved) != 2 {
		t.Fatalf("期望自动入库 2 份数据集（PT + SFT），实际: %d", len(saver.saved))
	}
	if saver.saved[0].Format != "text" || saver.saved[1].Format != "messages" {
		t.Fatalf("双数据集格式不符预期: %s / %s", saver.saved[0].Format, saver.saved[1].Format)
	}
}

func TestSelectRepresentativeSFTChunksEvenCoverage(t *testing.T) {
	pool := make([]SourceChunk, 0, 500)
	for i := 0; i < 500; i++ {
		pool = append(pool, SourceChunk{
			Index:      i,
			SourcePath: fmt.Sprintf("mod_%03d/file.go", i),
			Kind:       "code",
			Content:    fmt.Sprintf("// file: mod_%03d/file.go\npackage m", i),
		})
	}
	picked := selectRepresentativeSFTChunks(pool, 200)
	if len(picked) != 200 {
		t.Fatalf("期望精选 200 块，实际: %d", len(picked))
	}
	// 验证均匀覆盖到后半段模块而不是只截前 200 块
	if !strings.HasPrefix(picked[len(picked)-1].SourcePath, "mod_49") {
		t.Fatalf("均匀抽样应覆盖仓库末尾模块，实际最后一块为: %s", picked[len(picked)-1].SourcePath)
	}
}

func TestGitMaxCommitsAndUnlimitedDefaultSFT(t *testing.T) {
	if got := normalizeGitMaxCommits(1500); got != 1500 {
		t.Fatalf("期望支持自定义 1500 条提交挖掘，实际被截断为: %d", got)
	}
	if got := normalizeGitMaxCommits(6000); got != maxGitCommitsLimit {
		t.Fatalf("超出最大上限应平滑钳位到 %d，实际: %d", maxGitCommitsLimit, got)
	}
	pool := make([]SourceChunk, 1200)
	if got := computeDefaultSftMaxChunks("both", pool, 0, true, false); got != 0 {
		t.Fatalf("默认不应自动截断 SFT 切片池，期望 0，实际: %d", got)
	}
}
