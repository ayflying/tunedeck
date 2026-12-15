package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
)

// ExportStore 封装模型融合与导出任务表的 PostgreSQL 访问，按 user_id 严格隔离。
type ExportStore struct{}

func NewExportStore() *ExportStore {
	return &ExportStore{}
}

const exportSelectColumns = `id, user_id, name, model_name, model_path,
sources_json, merge_method, export_format, quantization, keep_merged_hf,
status, stage_label, progress, size_bytes,
output_rel_dir, log_rel_path, artifact_rel_path, error_message,
started_at, finished_at, created_at, updated_at`

func decodeExport(rec gdb.Record) (*model.ModelExport, error) {
	var exp model.ModelExport
	if err := rec.Struct(&exp); err != nil {
		return nil, gerror.Wrap(err, "解析模型融合导出记录失败")
	}
	exp.Sources = make([]model.ExportSource, 0)
	if exp.SourcesJSON != "" {
		_ = json.Unmarshal([]byte(exp.SourcesJSON), &exp.Sources)
	}
	return &exp, nil
}

// Create 插入一条新的模型融合导出任务记录。
func (s *ExportStore) Create(ctx context.Context, exp *model.ModelExport) (*model.ModelExport, error) {
	srcBytes, err := json.Marshal(exp.Sources)
	if err != nil {
		return nil, gerror.Wrap(err, "序列化融合来源列表失败")
	}
	rec, err := g.DB().GetOne(
		ctx,
		`INSERT INTO td_model_exports (
			id, user_id, name, model_name, model_path,
			sources_json, merge_method, export_format, quantization, keep_merged_hf,
			status, stage_label, output_rel_dir, log_rel_path
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING `+exportSelectColumns,
		exp.ID, exp.UserID, exp.Name, exp.ModelName, exp.ModelPath,
		string(srcBytes), exp.MergeMethod, exp.ExportFormat, exp.Quantization, exp.KeepMergedHF,
		exp.Status, exp.StageLabel, exp.OutputRelDir, exp.LogRelPath,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "创建融合导出任务失败")
	}
	return decodeExport(rec)
}

// ListByUser 返回指定用户的全部融合导出任务（按创建时间倒序）。
func (s *ExportStore) ListByUser(ctx context.Context, userID int64) ([]*model.ModelExport, error) {
	rows, err := g.DB().GetAll(
		ctx,
		`SELECT `+exportSelectColumns+` FROM td_model_exports WHERE user_id = ? ORDER BY created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询用户融合导出列表失败")
	}
	list := make([]*model.ModelExport, 0, len(rows))
	for _, r := range rows {
		item, decErr := decodeExport(r)
		if decErr != nil {
			return nil, decErr
		}
		list = append(list, item)
	}
	return list, nil
}

// GetByIDForUser 按 ID + userID 查询单条融合导出记录，非本人任务返回 (nil, nil)。
func (s *ExportStore) GetByIDForUser(ctx context.Context, id string, userID int64) (*model.ModelExport, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`SELECT `+exportSelectColumns+` FROM td_model_exports WHERE id = ? AND user_id = ?`,
		id, userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询融合导出详情失败")
	}
	if rec.IsEmpty() {
		return nil, nil
	}
	return decodeExport(rec)
}

// ListActive 返回所有处于排队或运行中的融合导出任务，供后台同步协程轮询。
func (s *ExportStore) ListActive(ctx context.Context) ([]*model.ModelExport, error) {
	rows, err := g.DB().GetAll(
		ctx,
		`SELECT `+exportSelectColumns+` FROM td_model_exports WHERE status IN (?, ?) ORDER BY created_at ASC`,
		consts.JobStatusQueued, consts.JobStatusRunning,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询活跃融合导出任务失败")
	}
	list := make([]*model.ModelExport, 0, len(rows))
	for _, r := range rows {
		item, decErr := decodeExport(r)
		if decErr != nil {
			return nil, decErr
		}
		list = append(list, item)
	}
	return list, nil
}

// ExportRuntimeUpdate 承载来自 trainer 的实时导出进度回写。
type ExportRuntimeUpdate struct {
	Status          string
	StageLabel      string
	Progress        float64
	SizeBytes       int64
	ArtifactRelPath string
	ErrorMessage    string
	StartedAt       *time.Time
	FinishedAt      *time.Time
}

// UpdateRuntime 回写融合导出任务状态、阶段文案、体积与产物路径。
func (s *ExportStore) UpdateRuntime(ctx context.Context, id string, upd ExportRuntimeUpdate) error {
	_, err := g.DB().Exec(
		ctx,
		`UPDATE td_model_exports
		 SET status = ?, stage_label = ?, progress = ?, size_bytes = ?,
		     artifact_rel_path = CASE WHEN ? <> '' THEN ? ELSE artifact_rel_path END,
		     error_message = ?,
		     started_at = COALESCE(?, started_at),
		     finished_at = COALESCE(?, finished_at),
		     updated_at = NOW()
		 WHERE id = ?`,
		upd.Status, upd.StageLabel, upd.Progress, upd.SizeBytes,
		upd.ArtifactRelPath, upd.ArtifactRelPath,
		upd.ErrorMessage,
		upd.StartedAt, upd.FinishedAt, id,
	)
	if err != nil {
		return gerror.Wrap(err, "更新融合导出任务状态失败")
	}
	return nil
}

// DeleteForUser 删除属于指定用户的融合导出记录。
func (s *ExportStore) DeleteForUser(ctx context.Context, id string, userID int64) (bool, error) {
	res, err := g.DB().Exec(
		ctx,
		`DELETE FROM td_model_exports WHERE id = ? AND user_id = ?`,
		id, userID,
	)
	if err != nil {
		return false, gerror.Wrap(err, "删除融合导出记录失败")
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}
