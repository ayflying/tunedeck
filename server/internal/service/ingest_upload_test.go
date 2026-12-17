package service

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tunedeck/server/internal/config"
)

func TestChunkedZipUploadAnalyzeAndAutoCleanup(t *testing.T) {
	dataDir := t.TempDir()
	svc := NewIngestService(&config.AppConfig{DataDir: dataDir}, nil, nil, newMemIngestRepo())

	// 构造一个体积 > 2.2MB 的真实 ZIP（按 1MB 分片会被拆成 3 片），含有效源码与应过滤的 node_modules。
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	bigGoBody := "package demo\n// " + strings.Repeat("abcdefghij0123456789\n", 120000)
	addZip := func(name, content string) {
		t.Helper()
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:   name,
			Method: zip.Store, // 不压缩以保证 ZIP 体积超过 2MB，便于测试多分片切分
		})
		if err != nil {
			t.Fatalf("写入 zip 条目失败: %v", err)
		}
		if _, err = w.Write([]byte(content)); err != nil {
			t.Fatalf("写入 zip 内容失败: %v", err)
		}
	}
	addZip("repo/main.go", "package main\nfunc main() { println(\"ok\") }\n")
	addZip("repo/large.go", bigGoBody)
	addZip("repo/node_modules/pkg/index.js", "console.log('ignore me')")
	if err := zw.Close(); err != nil {
		t.Fatalf("关闭 zip 失败: %v", err)
	}
	zipBytes := zipBuf.Bytes()
	if len(zipBytes) <= int(minUploadChunkBytes*2) {
		t.Fatalf("测试 ZIP 体积不足 2MB，实际: %d", len(zipBytes))
	}

	initRes, err := svc.InitUpload(context.Background(), 101, InitUploadInput{
		Filename:  "big-repo.zip",
		FileSize:  int64(len(zipBytes)),
		ChunkSize: minUploadChunkBytes, // 1MB 每片
	})
	if err != nil {
		t.Fatalf("InitUpload 失败: %v", err)
	}
	if initRes.TotalChunks < 3 {
		t.Fatalf("期望至少 3 个分片，实际: %d", initRes.TotalChunks)
	}

	// 验证跨用户隔离：用户 202 不能向用户 101 的 uploadId 传分片
	if _, err = svc.UploadChunk(context.Background(), 202, initRes.UploadID, 0, bytes.NewReader(zipBytes[:initRes.ChunkSize])); err == nil {
		t.Fatalf("跨用户上传分片应当被拦截")
	}

	// 验证未传完分片时 Analyze 会明确报错
	if _, err = svc.Analyze(context.Background(), 101, AnalyzeIngestInput{
		SourceType: "files",
		UploadIDs:  []string{initRes.UploadID},
	}); err == nil {
		t.Fatalf("缺少分片时 Analyze 应当返回错误")
	}

	// 乱序上传分片 + 重复上传第 1 片（验证 WriteAt 偏移正确与幂等重试）
	order := []int{initRes.TotalChunks - 1, 0}
	for i := 1; i < initRes.TotalChunks-1; i++ {
		order = append(order, i)
	}
	order = append(order, 0) // 模拟网络重试重传第 0 片

	var lastChunkView *UploadChunkView
	for _, idx := range order {
		start := int64(idx) * initRes.ChunkSize
		end := start + initRes.ChunkSize
		if end > int64(len(zipBytes)) {
			end = int64(len(zipBytes))
		}
		lastChunkView, err = svc.UploadChunk(context.Background(), 101, initRes.UploadID, idx, bytes.NewReader(zipBytes[start:end]))
		if err != nil {
			t.Fatalf("上传第 %d 片失败: %v", idx, err)
		}
	}
	if lastChunkView == nil || !lastChunkView.Completed || lastChunkView.UploadedChunks != initRes.TotalChunks {
		t.Fatalf("分片全部上传后应标记 completed=true，实际: %+v", lastChunkView)
	}

	uploadDir := filepath.Join(dataDir, "users", "101", ".uploads", initRes.UploadID)
	if _, statErr := os.Stat(filepath.Join(uploadDir, "payload.bin")); statErr != nil {
		t.Fatalf("期望分片合并文件已落盘: %v", statErr)
	}

	// 调用 Analyze 消费分片上传的 ZIP（直接磁盘解压，分析后自动清理暂存目录）
	analysis, err := svc.Analyze(context.Background(), 101, AnalyzeIngestInput{
		SourceType: "files",
		UploadIDs:  []string{initRes.UploadID},
	})
	if err != nil {
		t.Fatalf("分片 ZIP Analyze 失败: %v", err)
	}
	if analysis.TotalFiles != 2 || analysis.SkippedFiles < 1 {
		t.Fatalf("期望提取 2 个有效 Go 文件并跳过 node_modules，实际: total=%d skipped=%d", analysis.TotalFiles, analysis.SkippedFiles)
	}
	if _, statErr := os.Stat(uploadDir); !os.IsNotExist(statErr) {
		t.Fatalf("Analyze 完成后应立即清理分片上传暂存目录: %s", uploadDir)
	}

	// 验证取消上传立即清理目录
	aborted, err := svc.InitUpload(context.Background(), 101, InitUploadInput{
		Filename: "cancel.zip",
		FileSize: 1024,
	})
	if err != nil {
		t.Fatalf("初始化取消测试上传失败: %v", err)
	}
	abortDir := filepath.Join(dataDir, "users", "101", ".uploads", aborted.UploadID)
	if err = svc.AbortUpload(context.Background(), 101, aborted.UploadID); err != nil {
		t.Fatalf("AbortUpload 失败: %v", err)
	}
	if _, statErr := os.Stat(abortDir); !os.IsNotExist(statErr) {
		t.Fatalf("取消上传后应清理暂存目录: %s", abortDir)
	}
}
