package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/model"
)

type memDatasetSourceRepo struct {
	mu   sync.Mutex
	rows []model.DatasetSampleSource
}

func newMemDatasetSourceRepo() *memDatasetSourceRepo {
	return &memDatasetSourceRepo{}
}

func (m *memDatasetSourceRepo) BatchInsert(_ context.Context, records []model.DatasetSampleSource) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = append(m.rows, records...)
	return nil
}

func (m *memDatasetSourceRepo) FindExistingSourceHashes(
	_ context.Context,
	userID int64,
	stage string,
	hashes []string,
) (map[string]struct{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := make(map[string]struct{}, len(hashes))
	for _, h := range hashes {
		if h != "" {
			want[h] = struct{}{}
		}
	}
	found := make(map[string]struct{})
	for _, r := range m.rows {
		if r.UserID != userID || r.Stage != stage || r.SourceHash == "" {
			continue
		}
		if _, ok := want[r.SourceHash]; ok {
			found[r.SourceHash] = struct{}{}
		}
	}
	return found, nil
}

func (m *memDatasetSourceRepo) ListByDatasetIDs(
	_ context.Context,
	userID int64,
	datasetIDs []string,
) (map[string]map[int]model.DatasetSampleSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	allow := make(map[string]struct{}, len(datasetIDs))
	for _, id := range datasetIDs {
		allow[id] = struct{}{}
	}
	out := make(map[string]map[int]model.DatasetSampleSource)
	for _, r := range m.rows {
		if r.UserID != userID {
			continue
		}
		if _, ok := allow[r.DatasetID]; !ok {
			continue
		}
		byLine, exists := out[r.DatasetID]
		if !exists {
			byLine = make(map[int]model.DatasetSampleSource)
			out[r.DatasetID] = byLine
		}
		byLine[r.LineNo] = r
	}
	return out, nil
}

func TestComputeChunkSourceHashNormalization(t *testing.T) {
	// 相同文本即使文件改名、换行符不同、行尾多空白或连续空行不同，也应算出完全一致的原文指纹。
	h1 := computeChunkSourceHash("code", "// file: a.go\npackage main\n\nfunc Hello() {}\n")
	h2 := computeChunkSourceHash("code", "// file: renamed/a_copy.go\r\npackage main   \r\n\r\n\r\nfunc Hello() {}\t\r\n")
	if h1 != h2 {
		t.Fatalf("改名与换行归一化后的指纹应一致: h1=%s h2=%s", h1, h2)
	}

	// 正文不同必须算出不同指纹。
	h3 := computeChunkSourceHash("code", "// file: a.go\npackage main\n\nfunc World() {}\n")
	if h1 == h3 {
		t.Fatalf("不同正文不应算出相同指纹: %s", h1)
	}

	// Git Commit 片段换行统一后稳定一致。
	c1 := computeChunkSourceHash("commit", "Commit: abc12345\nSubject: fix bug\n--- COMMIT_DIFF ---\n+line\n")
	c2 := computeChunkSourceHash("commit", "Commit: abc12345\r\nSubject: fix bug  \r\n--- COMMIT_DIFF ---\r\n+line\r\n")
	if c1 != c2 {
		t.Fatalf("相同 Commit 的原文指纹应稳定一致: c1=%s c2=%s", c1, c2)
	}
}

func TestIngestSkipDuplicateChunksAndStageIsolation(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	taskRepo := newMemIngestRepo()
	sourceRepo := newMemDatasetSourceRepo()
	saver := &fakeIngestDatasetSaver{sourceRepo: sourceRepo}

	svc := NewIngestService(&config.AppConfig{DataDir: dataDir}, nil, nil, taskRepo)
	svc.datasets = saver
	svc.SetSourceRepo(sourceRepo)

	// 第 1 次采集：导入 a.go 与 b.go 到 PT 数据集，写入原文指纹。
	a1, err := svc.Analyze(ctx, 9, AnalyzeIngestInput{
		Name:       "首次采集",
		SourceType: "files",
		Files: []UploadedSourceFile{
			{Filename: "a.go", Content: []byte("package demo\nfunc Alpha() int { return 1 }\n")},
			{Filename: "b.go", Content: []byte("package demo\nfunc Beta() int { return 2 }\n")},
		},
	})
	if err != nil {
		t.Fatalf("首次 Analyze 失败: %v", err)
	}
	if a1.DuplicatePtChunks != 0 {
		t.Fatalf("首次采集不应有重复切片，实际: %d", a1.DuplicatePtChunks)
	}
	if _, err = svc.StartConvert(ctx, 9, a1.SessionID, StartConvertInput{Name: "首次采集", Stage: "pt"}); err != nil {
		t.Fatalf("首次 StartConvert 失败: %v", err)
	}
	svc.processPendingOnce(ctx)
	if len(saver.saved) != 1 || len(saver.savedSources[0]) != 2 {
		t.Fatalf("首次采集应写入 2 条样本指纹，实际: saved=%d sources=%+v", len(saver.saved), saver.savedSources)
	}

	// 第 2 次采集：上传改名后的 a_copy.go（正文与 a.go 完全相同）+ 新增 c.go。
	a2, err := svc.Analyze(ctx, 9, AnalyzeIngestInput{
		Name:       "增量采集",
		SourceType: "files",
		Files: []UploadedSourceFile{
			{Filename: "a_copy.go", Content: []byte("package demo\r\nfunc Alpha() int { return 1 }  \r\n")},
			{Filename: "c.go", Content: []byte("package demo\nfunc Gamma() int { return 3 }\n")},
		},
	})
	if err != nil {
		t.Fatalf("第二次 Analyze 失败: %v", err)
	}
	if a2.DuplicatePtChunks != 1 {
		t.Fatalf("第二次采集应命中 1 块历史 PT 重复，实际: %d", a2.DuplicatePtChunks)
	}
	// PT 与 SFT 阶段指纹互不冲突：只做过 PT 时，SFT 重复数应为 0。
	if a2.DuplicateSftChunks != 0 {
		t.Fatalf("PT 指纹不应拦截 SFT 阶段，期望 DuplicateSftChunks=0，实际: %d", a2.DuplicateSftChunks)
	}

	t2, err := svc.StartConvert(ctx, 9, a2.SessionID, StartConvertInput{Name: "增量采集", Stage: "pt"})
	if err != nil {
		t.Fatalf("增量 StartConvert 失败: %v", err)
	}
	if t2.TotalChunks != 1 {
		t.Fatalf("开启默认跳重后应只处理 1 个新增切片，实际 TotalChunks=%d", t2.TotalChunks)
	}
	svc.processPendingOnce(ctx)
	if len(saver.saved) != 2 || saver.saved[1].SampleCount != 1 {
		t.Fatalf("增量入库样本数应为 1，实际: %+v", saver.saved)
	}

	// 第 3 次采集：全部都是历史重复内容 -> 默认跳重拦截不建空集；手动关闭跳重可强制重采。
	a3, err := svc.Analyze(ctx, 9, AnalyzeIngestInput{
		Name:       "全重复测试",
		SourceType: "files",
		Files: []UploadedSourceFile{
			{Filename: "dup.go", Content: []byte("package demo\nfunc Alpha() int { return 1 }\n")},
		},
	})
	if err != nil {
		t.Fatalf("第三次 Analyze 失败: %v", err)
	}
	if a3.DuplicatePtChunks != 1 {
		t.Fatalf("全重复测试应命中 1 块重复，实际: %d", a3.DuplicatePtChunks)
	}
	if _, err = svc.StartConvert(ctx, 9, a3.SessionID, StartConvertInput{Name: "全重复测试", Stage: "pt"}); err == nil {
		t.Fatalf("全部切片重复且开启跳重时应拒绝入队，避免生成空数据集")
	}
	forceFalse := false
	t3, err := svc.StartConvert(ctx, 9, a3.SessionID, StartConvertInput{
		Name:           "强制重采",
		Stage:          "pt",
		SkipDuplicates: &forceFalse,
	})
	if err != nil || t3.TotalChunks != 1 {
		t.Fatalf("手动取消跳重后应允许强制重采，实际: err=%v task=%+v", err, t3)
	}
}

func TestMergeDatasetFilesSourceFingerprintGroupDedupAndInheritance(t *testing.T) {
	dataDir := t.TempDir()
	writeDS := func(rel string, lines []string) {
		abs := filepath.Join(dataDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatalf("创建测试目录失败: %v", err)
		}
		if err := os.WriteFile(abs, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatalf("写测试数据集失败: %v", err)
		}
	}

	// 模拟两次 AI 润色同一原文切片（H_SHARED）：每次产出 2 条互补问答，但两次措辞完全不同。
	oldLines := []string{
		`{"messages":[{"role":"user","content":"旧版问法1：如何初始化配置？"},{"role":"assistant","content":"旧版答法1"}]}`,
		`{"messages":[{"role":"user","content":"旧版问法2：配置加载失败怎么排查？"},{"role":"assistant","content":"旧版答法2"}]}`,
		`{"messages":[{"role":"user","content":"仅旧数据集有的问题"},{"role":"assistant","content":"旧独有回答"}]}`,
		`{"messages":[{"role":"user","content":"手动上传的无指纹公共问答"},{"role":"assistant","content":"一致回答"}]}`,
	}
	newLines := []string{
		`{"messages":[{"role":"user","content":"新版润色问法A：初始化系统配置步骤"},{"role":"assistant","content":"新版更优答法A"}]}`,
		`{"messages":[{"role":"user","content":"新版润色问法B：定位配置读取报错"},{"role":"assistant","content":"新版更优答法B"}]}`,
		`{"messages":[{"role":"user","content":"仅新数据集有的问题"},{"role":"assistant","content":"新独有回答"}]}`,
		`{"messages":[{"role":"user","content":"手动上传的无指纹公共问答"},{"role":"assistant","content":"一致回答"}]}`,
	}
	writeDS("users/1/old.jsonl", oldLines)
	writeDS("users/1/new.jsonl", newLines)

	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	dsOld := &model.Dataset{ID: "ds-old", Name: "旧集", Format: "messages", RelPath: "users/1/old.jsonl", CreatedAt: t1}
	dsNew := &model.Dataset{ID: "ds-new", Name: "新集", Format: "messages", RelPath: "users/1/new.jsonl", CreatedAt: t2}

	sourceMap := map[string]map[int]model.DatasetSampleSource{
		"ds-old": {
			0: {DatasetID: "ds-old", LineNo: 0, Stage: "sft", SourceHash: "H_SHARED", SourcePath: "cfg.go"},
			1: {DatasetID: "ds-old", LineNo: 1, Stage: "sft", SourceHash: "H_SHARED", SourcePath: "cfg.go"},
			2: {DatasetID: "ds-old", LineNo: 2, Stage: "sft", SourceHash: "H_OLD_ONLY", SourcePath: "old.go"},
			// line 3 模拟无原文指纹的老数据 / 手动上传样本
		},
		"ds-new": {
			0: {DatasetID: "ds-new", LineNo: 0, Stage: "sft", SourceHash: "H_SHARED", SourcePath: "cfg.go"},
			1: {DatasetID: "ds-new", LineNo: 1, Stage: "sft", SourceHash: "H_SHARED", SourcePath: "cfg.go"},
			2: {DatasetID: "ds-new", LineNo: 2, Stage: "sft", SourceHash: "H_NEW_ONLY", SourcePath: "new.go"},
		},
	}

	mergedBytes, count, removed, _, inherited, err := mergeDatasetFiles(
		dataDir,
		[]*model.Dataset{dsOld, dsNew},
		"messages",
		false,
		true,
		sourceMap,
	)
	if err != nil {
		t.Fatalf("mergeDatasetFiles 失败: %v", err)
	}
	// 应保留：新版 H_SHARED 的 2 条互补问答 + H_NEW_ONLY(1) + 无指纹公共问答(1) + H_OLD_ONLY(1) = 5 条；
	// 应剔除：旧版 H_SHARED 的 2 条 AI 语义重复 + 旧版无指纹公共问答精确重复 1 条 = 3 条。
	if count != 5 || removed != 3 {
		t.Fatalf("合并去重计数异常: count=%d removed=%d\ncontent:\n%s", count, removed, string(mergedBytes))
	}
	outText := string(mergedBytes)
	if !strings.Contains(outText, "新版润色问法A") || !strings.Contains(outText, "新版润色问法B") {
		t.Fatalf("应完整保留最新数据集针对同一原文切片生成的 2 条互补问答:\n%s", outText)
	}
	if strings.Contains(outText, "旧版问法1") || strings.Contains(outText, "旧版问法2") {
		t.Fatalf("旧数据集针对同一原文切片的 AI 润色重复问答应被剔除:\n%s", outText)
	}
	if !strings.Contains(outText, "仅旧数据集有的问题") || !strings.Contains(outText, "仅新数据集有的问题") {
		t.Fatalf("两份数据集各自的独有样本均应保留:\n%s", outText)
	}

	// 验证指纹继承：将合并后的新数据集再次与第 3 份含 H_SHARED 的更旧数据集二次合并，仍应精准消重。
	writeDS("users/1/merged.jsonl", strings.Split(strings.TrimSpace(outText), "\n"))
	writeDS("users/1/third.jsonl", []string{
		`{"messages":[{"role":"user","content":"第三份更老数据集的问法"},{"role":"assistant","content":"第三份答法"}]}`,
	})
	dsMerged := &model.Dataset{ID: "ds-merged", Name: "合并集", Format: "messages", RelPath: "users/1/merged.jsonl", CreatedAt: t2.Add(time.Hour)}
	dsThird := &model.Dataset{ID: "ds-third", Name: "更老集", Format: "messages", RelPath: "users/1/third.jsonl", CreatedAt: t1.Add(-time.Hour)}

	mergedByLine := make(map[int]model.DatasetSampleSource, len(inherited))
	for _, s := range inherited {
		s.DatasetID = dsMerged.ID
		mergedByLine[s.LineNo] = s
	}
	secondMap := map[string]map[int]model.DatasetSampleSource{
		dsMerged.ID: mergedByLine,
		dsThird.ID: {
			0: {DatasetID: dsThird.ID, LineNo: 0, Stage: "sft", SourceHash: "H_SHARED", SourcePath: "cfg.go"},
		},
	}

	mergedBytes2, count2, removed2, _, _, err := mergeDatasetFiles(
		dataDir,
		[]*model.Dataset{dsThird, dsMerged},
		"messages",
		false,
		true,
		secondMap,
	)
	if err != nil {
		t.Fatalf("二次合并失败: %v", err)
	}
	if count2 != 5 || removed2 != 1 || strings.Contains(string(mergedBytes2), "第三份更老数据集的问法") {
		t.Fatalf("二次合并未正确继承原文指纹去重: count=%d removed=%d\n%s", count2, removed2, string(mergedBytes2))
	}
}
