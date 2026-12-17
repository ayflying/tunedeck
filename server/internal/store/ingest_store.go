package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"
)

// IngestTaskRecord 表示持久化在 td_ingest_tasks 表中的智能资料切片转换任务。
type IngestTaskRecord struct {
	ID               string
	UserID           int64
	SessionID        string
	Name             string
	SourceType       string
	Stage            string
	Format           string
	Instruction      string
	SystemPrompt     string
	WorkRelDir       string
	Status           string
	ProcessedChunks  int
	TotalChunks      int
	GeneratedSamples int
	Progress         float64
	DatasetID        string
	DatasetName      string
	ErrorMessage     string
	Logs             []string
	CreatedAt        time.Time
	FinishedAt       *time.Time
	UpdatedAt        time.Time
}

// IngestStore 封装 td_ingest_tasks 的 PostgreSQL 持久化访问，按 user_id 严格隔离。
type IngestStore struct{}

func NewIngestStore() *IngestStore {
	return &IngestStore{}
}

const ingestSelectColumns = `id, user_id, session_id, name, source_type, stage, format,
instruction, system_prompt, work_rel_dir, status,
processed_chunks, total_chunks, generated_samples, progress,
dataset_id, dataset_name, error_message, logs_json,
created_at, finished_at, updated_at`

func decodeIngestTask(rec gdb.Record) (*IngestTaskRecord, error) {
	item := &IngestTaskRecord{
		ID:               rec["id"].String(),
		UserID:           rec["user_id"].Int64(),
		SessionID:        rec["session_id"].String(),
		Name:             rec["name"].String(),
		SourceType:       rec["source_type"].String(),
		Stage:            rec["stage"].String(),
		Format:           rec["format"].String(),
		Instruction:      rec["instruction"].String(),
		SystemPrompt:     rec["system_prompt"].String(),
		WorkRelDir:       rec["work_rel_dir"].String(),
		Status:           rec["status"].String(),
		ProcessedChunks:  rec["processed_chunks"].Int(),
		TotalChunks:      rec["total_chunks"].Int(),
		GeneratedSamples: rec["generated_samples"].Int(),
		Progress:         rec["progress"].Float64(),
		DatasetID:        rec["dataset_id"].String(),
		DatasetName:      rec["dataset_name"].String(),
		ErrorMessage:     rec["error_message"].String(),
		Logs:             []string{},
	}
	if !rec["created_at"].IsNil() {
		item.CreatedAt = rec["created_at"].Time()
	}
	if !rec["updated_at"].IsNil() {
		item.UpdatedAt = rec["updated_at"].Time()
	}
	if !rec["finished_at"].IsNil() {
		ft := rec["finished_at"].Time()
		if !ft.IsZero() {
			item.FinishedAt = &ft
		}
	}
	if rawLogs := rec["logs_json"].String(); rawLogs != "" {
		_ = json.Unmarshal([]byte(rawLogs), &item.Logs)
	}
	if item.Logs == nil {
		item.Logs = []string{}
	}
	return item, nil
}

// Create 插入一条新的资料转换队列任务记录。
func (s *IngestStore) Create(ctx context.Context, task *IngestTaskRecord) (*IngestTaskRecord, error) {
	logsBytes, _ := json.Marshal(task.Logs)
	if len(logsBytes) == 0 {
		logsBytes = []byte("[]")
	}
	rec, err := g.DB().GetOne(
		ctx,
		`INSERT INTO td_ingest_tasks (
			id, user_id, session_id, name, source_type, stage, format,
			instruction, system_prompt, work_rel_dir, status,
			processed_chunks, total_chunks, generated_samples, progress,
			dataset_id, dataset_name, error_message, logs_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING `+ingestSelectColumns,
		task.ID, task.UserID, task.SessionID, task.Name, task.SourceType, task.Stage, task.Format,
		task.Instruction, task.SystemPrompt, task.WorkRelDir, task.Status,
		task.ProcessedChunks, task.TotalChunks, task.GeneratedSamples, task.Progress,
		task.DatasetID, task.DatasetName, task.ErrorMessage, string(logsBytes),
	)
	if err != nil {
		return nil, gerror.Wrap(err, "创建资料转换任务失败")
	}
	return decodeIngestTask(rec)
}

// ListByUser 返回当前用户的活跃/待处理/失败/取消资料转换任务（已入库任务自动移出队列，按创建时间倒序）。
func (s *IngestStore) ListByUser(ctx context.Context, userID int64) ([]*IngestTaskRecord, error) {
	rows, err := g.DB().GetAll(
		ctx,
		`SELECT `+ingestSelectColumns+` FROM td_ingest_tasks WHERE user_id = ? AND status <> 'succeeded' ORDER BY created_at DESC LIMIT 100`,
		userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询用户资料转换任务失败")
	}
	list := make([]*IngestTaskRecord, 0, len(rows))
	for _, r := range rows {
		item, decErr := decodeIngestTask(r)
		if decErr != nil {
			return nil, decErr
		}
		list = append(list, item)
	}
	return list, nil
}

// GetByIDForUser 查询属于当前用户的单个资料转换任务。
func (s *IngestStore) GetByIDForUser(ctx context.Context, id string, userID int64) (*IngestTaskRecord, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`SELECT `+ingestSelectColumns+` FROM td_ingest_tasks WHERE id = ? AND user_id = ?`,
		id, userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询资料转换任务详情失败")
	}
	if rec.IsEmpty() {
		return nil, nil
	}
	return decodeIngestTask(rec)
}

// ListPendingQueue 按先进先出顺序返回所有处于 running 或 queued 状态的任务（重启恢复与队列调度共用）。
func (s *IngestStore) ListPendingQueue(ctx context.Context) ([]*IngestTaskRecord, error) {
	rows, err := g.DB().GetAll(
		ctx,
		`SELECT `+ingestSelectColumns+`
		 FROM td_ingest_tasks
		 WHERE status IN ('running', 'queued')
		 ORDER BY CASE WHEN status = 'running' THEN 0 ELSE 1 END, created_at ASC`,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询待执行资料转换队列失败")
	}
	list := make([]*IngestTaskRecord, 0, len(rows))
	for _, r := range rows {
		item, decErr := decodeIngestTask(r)
		if decErr != nil {
			return nil, decErr
		}
		list = append(list, item)
	}
	return list, nil
}

// UpdateProgress 更新任务状态、进度、日志、产物数据集信息与结束时间。
func (s *IngestStore) UpdateProgress(ctx context.Context, task *IngestTaskRecord) error {
	logsBytes, _ := json.Marshal(task.Logs)
	if len(logsBytes) == 0 {
		logsBytes = []byte("[]")
	}
	_, err := g.DB().Exec(
		ctx,
		`UPDATE td_ingest_tasks
		 SET status = ?, format = ?, processed_chunks = ?, total_chunks = ?,
		     generated_samples = ?, progress = ?, dataset_id = ?, dataset_name = ?,
		     error_message = ?, logs_json = ?, finished_at = ?, updated_at = NOW()
		 WHERE id = ?`,
		task.Status, task.Format, task.ProcessedChunks, task.TotalChunks,
		task.GeneratedSamples, task.Progress, task.DatasetID, task.DatasetName,
		task.ErrorMessage, string(logsBytes), task.FinishedAt, task.ID,
	)
	if err != nil {
		return gerror.Wrap(err, "更新资料转换任务进度失败")
	}
	return nil
}

// DeleteForUser 删除属于当前用户的指定资料转换任务记录。
func (s *IngestStore) DeleteForUser(ctx context.Context, id string, userID int64) (bool, error) {
	res, err := g.DB().Exec(
		ctx,
		`DELETE FROM td_ingest_tasks WHERE id = ? AND user_id = ?`,
		id, userID,
	)
	if err != nil {
		return false, gerror.Wrap(err, "删除资料转换任务失败")
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

// DeleteSucceeded 清理历史已入库（succeeded）的资料转换队列记录，保持队列精简。
func (s *IngestStore) DeleteSucceeded(ctx context.Context) (int64, error) {
	res, err := g.DB().Exec(
		ctx,
		`DELETE FROM td_ingest_tasks WHERE status = 'succeeded'`,
	)
	if err != nil {
		return 0, gerror.Wrap(err, "清理已完成资料转换任务失败")
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}
