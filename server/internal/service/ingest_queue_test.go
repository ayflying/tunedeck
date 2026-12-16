package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/store"
)

type memIngestRepo struct {
	mu    sync.Mutex
	items map[string]*store.IngestTaskRecord
	order []string
}

func newMemIngestRepo() *memIngestRepo {
	return &memIngestRepo{items: make(map[string]*store.IngestTaskRecord)}
}

func (m *memIngestRepo) Create(_ context.Context, task *store.IngestTaskRecord) (*store.IngestTaskRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *task
	cp.Logs = append([]string(nil), task.Logs...)
	m.items[task.ID] = &cp
	m.order = append(m.order, task.ID)
	out := cp
	return &out, nil
}

func (m *memIngestRepo) ListByUser(_ context.Context, userID int64) ([]*store.IngestTaskRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []*store.IngestTaskRecord
	for i := len(m.order) - 1; i >= 0; i-- {
		if r, ok := m.items[m.order[i]]; ok && r.UserID == userID {
			cp := *r
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *memIngestRepo) GetByIDForUser(_ context.Context, id string, userID int64) (*store.IngestTaskRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.items[id]
	if !ok || r.UserID != userID {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (m *memIngestRepo) ListPendingQueue(_ context.Context) ([]*store.IngestTaskRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []*store.IngestTaskRecord
	for _, id := range m.order {
		if r, ok := m.items[id]; ok && (r.Status == "running" || r.Status == "queued") {
			cp := *r
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *memIngestRepo) UpdateProgress(_ context.Context, task *store.IngestTaskRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *task
	cp.Logs = append([]string(nil), task.Logs...)
	m.items[task.ID] = &cp
	return nil
}

func (m *memIngestRepo) DeleteForUser(_ context.Context, id string, userID int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.items[id]
	if !ok || r.UserID != userID {
		return false, nil
	}
	delete(m.items, id)
	return true, nil
}

func TestIngestQueuePersistenceCancelResumeDelete(t *testing.T) {
	dataDir := t.TempDir()
	repo := newMemIngestRepo()
	svc := NewIngestService(&config.AppConfig{DataDir: dataDir}, nil, nil, repo)

	analysis, err := svc.Analyze(context.Background(), 7, AnalyzeIngestInput{
		Name:       "源码PT队列测试",
		SourceType: "files",
		Files: []UploadedSourceFile{
			{Filename: "a.go", Content: []byte("package a\nfunc A() {}\n")},
			{Filename: "b.go", Content: []byte("package b\nfunc B() {}\n")},
		},
	})
	if err != nil {
		t.Fatalf("Analyze 失败: %v", err)
	}

	task, err := svc.StartConvert(context.Background(), 7, analysis.SessionID, StartConvertInput{
		Name:  "源码PT队列测试",
		Stage: "pt",
	})
	if err != nil {
		t.Fatalf("StartConvert 失败: %v", err)
	}
	if task.Status != "queued" || task.TotalChunks != 2 {
		t.Fatalf("新建转换任务应处于 queued 队列状态，实际: %+v", task)
	}

	// 验证切片断点文件已落盘，重启后可重新加载
	workDir := filepath.Join(dataDir, "users", "7", ".ingest", task.ID)
	loadedChunks, err := loadIngestChunks(workDir)
	if err != nil || len(loadedChunks) != 2 {
		t.Fatalf("切片断点落盘读取异常: err=%v len=%d", err, len(loadedChunks))
	}

	// 验证单块结果原子落盘与断点恢复
	sampleRaw := json.RawMessage(`{"messages":[{"role":"user","content":"q"},{"role":"assistant","content":"a"}]}`)
	if err = saveChunkResult(workDir, 0, []json.RawMessage{sampleRaw}); err != nil {
		t.Fatalf("保存单块断点失败: %v", err)
	}
	restored := loadChunkResults(workDir)
	if len(restored[0]) != 1 {
		t.Fatalf("断点恢复单块结果异常: %+v", restored)
	}

	// 取消排队 -> 重新续跑 -> 删除排队中任务并清理磁盘目录
	if err = svc.CancelTask(context.Background(), 7, task.ID); err != nil {
		t.Fatalf("取消排队任务失败: %v", err)
	}
	got, err := svc.GetTask(context.Background(), 7, task.ID)
	if err != nil || got.Status != "cancelled" {
		t.Fatalf("取消后状态应为 cancelled，实际: %+v err=%v", got, err)
	}

	resumed, err := svc.ResumeTask(context.Background(), 7, task.ID)
	if err != nil || resumed.Status != "queued" {
		t.Fatalf("续跑后状态应回到 queued，实际: %+v err=%v", resumed, err)
	}

	if err = svc.DeleteTask(context.Background(), 7, task.ID); err != nil {
		t.Fatalf("删除排队中任务失败: %v", err)
	}
	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Fatalf("删除任务后应同步清理切片断点目录: %s", workDir)
	}
}
