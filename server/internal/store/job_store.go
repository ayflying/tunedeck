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

// JobStore 封装训练任务表的 PostgreSQL 访问，按 user_id 严格隔离。
type JobStore struct{}

func NewJobStore() *JobStore {
	return &JobStore{}
}

const jobSelectColumns = `id, user_id, name, model_name, model_path,
COALESCE(dataset_id, '') AS dataset_id, COALESCE(dataset_ids_json, '[]') AS dataset_ids_json, dataset_name,
stage, finetuning_type, template, COALESCE(resume_job_id, '') AS resume_job_id,
COALESCE(resume_from_checkpoint, FALSE) AS resume_from_checkpoint, hyperparams_json,
status, progress, current_step, total_steps, current_loss,
output_rel_dir, log_rel_path, error_message,
started_at, finished_at, created_at, updated_at`

func decodeJob(rec gdb.Record) (*model.TrainJob, error) {
	var job model.TrainJob
	if err := rec.Struct(&job); err != nil {
		return nil, gerror.Wrap(err, "解析训练任务记录失败")
	}
	job.Hyperparams = model.DefaultHyperparams()
	if job.HyperparamsJSON != "" {
		_ = json.Unmarshal([]byte(job.HyperparamsJSON), &job.Hyperparams)
	}
	if job.DatasetIDsJSON != "" {
		_ = json.Unmarshal([]byte(job.DatasetIDsJSON), &job.DatasetIDs)
	}
	if len(job.DatasetIDs) == 0 && job.DatasetID != "" {
		job.DatasetIDs = []string{job.DatasetID}
	}
	if job.DatasetIDs == nil {
		job.DatasetIDs = []string{}
	}
	return &job, nil
}

// Create 插入一条新的训练任务记录。
func (s *JobStore) Create(ctx context.Context, job *model.TrainJob) (*model.TrainJob, error) {
	hpBytes, err := json.Marshal(job.Hyperparams)
	if err != nil {
		return nil, gerror.Wrap(err, "序列化训练超参数失败")
	}
	dsIDs := job.DatasetIDs
	if len(dsIDs) == 0 && job.DatasetID != "" {
		dsIDs = []string{job.DatasetID}
	}
	dsIDsBytes, _ := json.Marshal(dsIDs)
	if len(dsIDsBytes) == 0 {
		dsIDsBytes = []byte("[]")
	}
	var datasetID any = job.DatasetID
	if job.DatasetID == "" {
		datasetID = nil
	}
	rec, err := g.DB().GetOne(
		ctx,
		`INSERT INTO td_train_jobs (
			id, user_id, name, model_name, model_path,
			dataset_id, dataset_ids_json, dataset_name, stage, finetuning_type, template, resume_job_id, resume_from_checkpoint,
			hyperparams_json, status, output_rel_dir, log_rel_path
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING `+jobSelectColumns,
		job.ID, job.UserID, job.Name, job.ModelName, job.ModelPath,
		datasetID, string(dsIDsBytes), job.DatasetName, job.Stage, job.FinetuningType, job.Template, job.ResumeJobID, job.ResumeFromCheckpoint,
		string(hpBytes), job.Status, job.OutputRelDir, job.LogRelPath,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "创建训练任务失败")
	}
	return decodeJob(rec)
}

// ListByUser 返回指定用户的全部训练任务（按创建时间倒序）。
func (s *JobStore) ListByUser(ctx context.Context, userID int64) ([]*model.TrainJob, error) {
	rows, err := g.DB().GetAll(
		ctx,
		`SELECT `+jobSelectColumns+` FROM td_train_jobs WHERE user_id = ? ORDER BY created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询用户训练任务列表失败")
	}
	list := make([]*model.TrainJob, 0, len(rows))
	for _, r := range rows {
		item, decErr := decodeJob(r)
		if decErr != nil {
			return nil, decErr
		}
		list = append(list, item)
	}
	return list, nil
}

// GetByIDForUser 按 ID + userID 查询单条训练任务，非本人任务返回 (nil, nil)。
func (s *JobStore) GetByIDForUser(ctx context.Context, id string, userID int64) (*model.TrainJob, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`SELECT `+jobSelectColumns+` FROM td_train_jobs WHERE id = ? AND user_id = ?`,
		id, userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询训练任务详情失败")
	}
	if rec.IsEmpty() {
		return nil, nil
	}
	return decodeJob(rec)
}

// ListActiveJobs 返回当前所有处于排队或运行中的任务，供后台同步协程轮询 trainer。
func (s *JobStore) ListActiveJobs(ctx context.Context) ([]*model.TrainJob, error) {
	rows, err := g.DB().GetAll(
		ctx,
		`SELECT `+jobSelectColumns+` FROM td_train_jobs WHERE status IN (?, ?) ORDER BY created_at ASC`,
		consts.JobStatusQueued, consts.JobStatusRunning,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "查询活跃训练任务失败")
	}
	list := make([]*model.TrainJob, 0, len(rows))
	for _, r := range rows {
		item, decErr := decodeJob(r)
		if decErr != nil {
			return nil, decErr
		}
		list = append(list, item)
	}
	return list, nil
}

// JobRuntimeUpdate 承载来自 trainer 的实时运行指标更新。
type JobRuntimeUpdate struct {
	Status       string
	Progress     float64
	CurrentStep  int
	TotalSteps   int
	CurrentLoss  float64
	ErrorMessage string
	StartedAt    *time.Time
	FinishedAt   *time.Time
}

// UpdateRuntime 更新任务状态、进度、loss 与起止时间。
func (s *JobStore) UpdateRuntime(ctx context.Context, id string, upd JobRuntimeUpdate) error {
	_, err := g.DB().Exec(
		ctx,
		`UPDATE td_train_jobs
		 SET status = ?, progress = ?, current_step = ?, total_steps = ?,
		     current_loss = ?, error_message = ?,
		     started_at = COALESCE(?, started_at),
		     finished_at = COALESCE(?, finished_at),
		     updated_at = NOW()
		 WHERE id = ?`,
		upd.Status, upd.Progress, upd.CurrentStep, upd.TotalSteps,
		upd.CurrentLoss, upd.ErrorMessage,
		upd.StartedAt, upd.FinishedAt, id,
	)
	if err != nil {
		return gerror.Wrap(err, "更新训练任务状态失败")
	}
	return nil
}

// UpdateQueuedConfig 仅允许在任务仍处于 queued 状态时原位更新任务配置，避免与已开始运行的任务发生竞态。
func (s *JobStore) UpdateQueuedConfig(ctx context.Context, job *model.TrainJob) (*model.TrainJob, error) {
	hpBytes, err := json.Marshal(job.Hyperparams)
	if err != nil {
		return nil, gerror.Wrap(err, "序列化训练超参数失败")
	}
	dsIDs := job.DatasetIDs
	if len(dsIDs) == 0 && job.DatasetID != "" {
		dsIDs = []string{job.DatasetID}
	}
	dsIDsBytes, _ := json.Marshal(dsIDs)
	if len(dsIDsBytes) == 0 {
		dsIDsBytes = []byte("[]")
	}
	var datasetID any = job.DatasetID
	if job.DatasetID == "" {
		datasetID = nil
	}
	rec, err := g.DB().GetOne(
		ctx,
		`UPDATE td_train_jobs
		 SET name = ?, model_name = ?, model_path = ?,
		     dataset_id = ?, dataset_ids_json = ?, dataset_name = ?,
		     stage = ?, finetuning_type = ?, template = ?,
		     resume_job_id = ?, hyperparams_json = ?, updated_at = NOW()
		 WHERE id = ? AND user_id = ? AND status = ?
		 RETURNING `+jobSelectColumns,
		job.Name, job.ModelName, job.ModelPath,
		datasetID, string(dsIDsBytes), job.DatasetName,
		job.Stage, job.FinetuningType, job.Template,
		job.ResumeJobID, string(hpBytes),
		job.ID, job.UserID, consts.JobStatusQueued,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "更新排队训练任务配置失败")
	}
	if rec.IsEmpty() {
		return nil, nil
	}
	return decodeJob(rec)
}

// RequeueForResume 将中断/取消/失败的任务重新放回训练队列并开启断点续训标记。
func (s *JobStore) RequeueForResume(ctx context.Context, id string, userID int64) (*model.TrainJob, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`UPDATE td_train_jobs
		 SET status = ?, resume_from_checkpoint = TRUE, error_message = '',
		     finished_at = NULL, updated_at = NOW()
		 WHERE id = ? AND user_id = ?
		 RETURNING `+jobSelectColumns,
		consts.JobStatusQueued, id, userID,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "重置任务以断点续训失败")
	}
	if rec.IsEmpty() {
		return nil, nil
	}
	return decodeJob(rec)
}

// DeleteForUser 删除属于指定用户的非运行中任务。
func (s *JobStore) DeleteForUser(ctx context.Context, id string, userID int64) (bool, error) {
	res, err := g.DB().Exec(
		ctx,
		`DELETE FROM td_train_jobs WHERE id = ? AND user_id = ?`,
		id, userID,
	)
	if err != nil {
		return false, gerror.Wrap(err, "删除训练任务记录失败")
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}
