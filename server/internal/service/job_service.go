package service

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"
	"github.com/google/uuid"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
	"tunedeck/server/internal/store"
	"tunedeck/server/internal/trainerclient"
)

// CreateJobInput 表示前端提交训练任务所需的业务输入。
type CreateJobInput struct {
	Name           string
	ModelName      string
	DatasetID      string
	DatasetIDs     []string
	Stage          string
	FinetuningType string
	Template       string
	ResumeJobID    string
	Hyperparams    model.TrainHyperparams
}

// JobService 编排训练任务的持久化队列、下发、断点续训、状态同步、日志读取与产物下载。
type JobService struct {
	cfg        *config.AppConfig
	jobs       *store.JobStore
	datasets   *DatasetService
	models     *ModelService
	trainer    *trainerclient.Client
	dispatchMu sync.Mutex
}

func NewJobService(
	cfg *config.AppConfig,
	jobs *store.JobStore,
	datasets *DatasetService,
	models *ModelService,
	trainer *trainerclient.Client,
) *JobService {
	return &JobService{
		cfg:      cfg,
		jobs:     jobs,
		datasets: datasets,
		models:   models,
		trainer:  trainer,
	}
}

type preparedJobSpec struct {
	Name           string
	ModelName      string
	ModelPath      string
	DatasetID      string
	DatasetIDs     []string
	DatasetName    string
	Stage          string
	FinetuningType string
	Template       string
	ResumeJobID    string
	Hyperparams    model.TrainHyperparams
}

// prepareJobSpec 统一校验模型、数据集、阶段匹配、接续来源与超参数，供创建和修改排队任务共同复用。
func (s *JobService) prepareJobSpec(ctx context.Context, userID int64, in CreateJobInput, excludeJobID string) (*preparedJobSpec, error) {
	modelPath, ok := s.models.ResolveModelPath(in.ModelName)
	if !ok {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "所选底座模型不存在或缺少 config.json")
	}
	datasetIDs := mergeJobDatasetIDs(in.DatasetID, in.DatasetIDs)
	datasets, isPT, err := s.resolveJobDatasets(ctx, userID, datasetIDs)
	if err != nil {
		return nil, err
	}

	hp := normalizeHyperparams(in.Hyperparams)
	stage := strings.ToLower(strings.TrimSpace(in.Stage))
	if stage == "" {
		if isPT {
			stage = "pt"
		} else {
			stage = "sft"
		}
	}
	if stage != "sft" && stage != "pt" {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "训练阶段仅支持 sft（指令微调）或 pt（增量预训练）")
	}
	if stage == "sft" && isPT {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "所选数据集是纯文本（text）格式，请将训练模式切换为 PT（增量预训练）")
	}
	if stage == "pt" && !isPT {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "所选数据集是对话/指令格式，请将训练模式切换为 SFT（指令微调）")
	}

	resumeJobID := strings.TrimSpace(in.ResumeJobID)
	if resumeJobID != "" {
		if excludeJobID != "" && resumeJobID == excludeJobID {
			return nil, gerror.NewCode(gcode.CodeInvalidParameter, "不能选择任务自身作为接续微调来源")
		}
		prevJob, prevErr := s.jobs.GetByIDForUser(ctx, resumeJobID, userID)
		if prevErr != nil {
			return nil, prevErr
		}
		if prevJob == nil {
			return nil, gerror.NewCode(gcode.CodeNotFound, "指定的接续微调来源任务不存在或无权访问")
		}
		if prevJob.Status != consts.JobStatusSucceeded {
			return nil, gerror.NewCode(gcode.CodeInvalidParameter, "仅支持从已成功完成的任务继续微调")
		}
		if prevJob.ModelName != in.ModelName {
			return nil, gerror.NewCodef(gcode.CodeInvalidParameter, "接续微调必须使用相同底座模型（来源任务底座为 %s）", prevJob.ModelName)
		}
	}

	ftType := strings.TrimSpace(in.FinetuningType)
	if ftType == "" {
		ftType = "lora"
	}
	tmpl := strings.TrimSpace(in.Template)
	if tmpl == "" {
		tmpl = guessTemplate(in.ModelName)
	}

	jobName := strings.TrimSpace(in.Name)
	if jobName == "" {
		jobName = fmt.Sprintf("%s-%s", in.ModelName, time.Now().Format("0102-1504"))
	}

	return &preparedJobSpec{
		Name:           jobName,
		ModelName:      in.ModelName,
		ModelPath:      modelPath,
		DatasetID:      datasets[0].ID,
		DatasetIDs:     datasetIDs,
		DatasetName:    formatJobDatasetName(datasets),
		Stage:          stage,
		FinetuningType: ftType,
		Template:       tmpl,
		ResumeJobID:    resumeJobID,
		Hyperparams:    hp,
	}, nil
}

// CreateAndStart 校验用户权限与参数后创建任务记录，并通知内网 trainer 拉起 GPU 训练。
func (s *JobService) CreateAndStart(ctx context.Context, userID int64, in CreateJobInput) (*model.TrainJob, error) {
	spec, err := s.prepareJobSpec(ctx, userID, in, "")
	if err != nil {
		return nil, err
	}

	jobID := uuid.NewString()
	outputRelDir := filepath.ToSlash(filepath.Join("users", fmt.Sprintf("%d", userID), "jobs", jobID))
	logRelPath := filepath.ToSlash(filepath.Join(outputRelDir, "train.log"))

	// 先在宿主机共享输出卷创建用户专属输出目录，确保日志文件立即可定位。
	absOutDir, err := safeJoin(s.cfg.OutputDir, outputRelDir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(absOutDir, 0o755); err != nil {
		return nil, gerror.Wrap(err, "创建任务输出目录失败")
	}

	job, err := s.jobs.Create(ctx, &model.TrainJob{
		ID:             jobID,
		UserID:         userID,
		Name:           spec.Name,
		ModelName:      spec.ModelName,
		ModelPath:      spec.ModelPath,
		DatasetID:      spec.DatasetID,
		DatasetIDs:     spec.DatasetIDs,
		DatasetName:    spec.DatasetName,
		Stage:          spec.Stage,
		FinetuningType: spec.FinetuningType,
		Template:       spec.Template,
		ResumeJobID:    spec.ResumeJobID,
		Hyperparams:    spec.Hyperparams,
		Status:         consts.JobStatusQueued,
		OutputRelDir:   outputRelDir,
		LogRelPath:     logRelPath,
	})
	if err != nil {
		return nil, err
	}

	// 先落库为 queued（持久化排队，重启不丢）；若当前 GPU 空闲则立即调度启动，忙则自然排队等待。
	s.dispatchQueuedIfIdle(ctx)
	if refreshed, getErr := s.jobs.GetByIDForUser(ctx, job.ID, userID); getErr == nil && refreshed != nil {
		return refreshed, nil
	}
	return job, nil
}

// UpdateQueuedForUser 在排队任务尚未开始执行前允许原位修改全部训练配置；与后台调度互斥防并发竞态。
func (s *JobService) UpdateQueuedForUser(ctx context.Context, userID int64, jobID string, in CreateJobInput) (*model.TrainJob, error) {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()

	existing, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权修改")
	}
	if existing.Status != consts.JobStatusQueued {
		return nil, gerror.NewCode(gcode.CodeInvalidOperation, "仅排队中尚未开始的任务支持修改配置")
	}

	if strings.TrimSpace(in.Name) == "" {
		in.Name = existing.Name
	}
	spec, err := s.prepareJobSpec(ctx, userID, in, jobID)
	if err != nil {
		return nil, err
	}

	updated, err := s.jobs.UpdateQueuedConfig(ctx, &model.TrainJob{
		ID:             existing.ID,
		UserID:         userID,
		Name:           spec.Name,
		ModelName:      spec.ModelName,
		ModelPath:      spec.ModelPath,
		DatasetID:      spec.DatasetID,
		DatasetIDs:     spec.DatasetIDs,
		DatasetName:    spec.DatasetName,
		Stage:          spec.Stage,
		FinetuningType: spec.FinetuningType,
		Template:       spec.Template,
		ResumeJobID:    spec.ResumeJobID,
		Hyperparams:    spec.Hyperparams,
	})
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, gerror.NewCode(gcode.CodeInvalidOperation, "任务状态已变更，仅排队中尚未开始的任务支持修改配置")
	}
	s.fillOutputSize(updated)
	return updated, nil
}

// ResumeForUser 将失败/中断/已取消的任务放回训练队列，并启用最新 Checkpoint 断点续训。
func (s *JobService) ResumeForUser(ctx context.Context, userID int64, jobID string) (*model.TrainJob, error) {
	job, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权操作")
	}
	if job.Status == consts.JobStatusRunning || job.Status == consts.JobStatusQueued {
		return job, nil
	}
	if job.Status == consts.JobStatusSucceeded {
		return nil, gerror.NewCode(gcode.CodeInvalidOperation, "该训练任务已成功完成，无需断点续训")
	}
	if _, ok := s.models.ResolveModelPath(job.ModelName); !ok {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "原底座模型已不存在或缺少 config.json，无法继续训练")
	}
	if _, _, err = s.resolveJobDatasets(ctx, userID, mergeJobDatasetIDs(job.DatasetID, job.DatasetIDs)); err != nil {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "原训练数据集已被删除或不可用，无法继续训练")
	}

	requeued, err := s.jobs.RequeueForResume(ctx, job.ID, userID)
	if err != nil {
		return nil, err
	}
	if requeued == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "训练任务不存在")
	}

	s.dispatchQueuedIfIdle(ctx)
	if refreshed, getErr := s.jobs.GetByIDForUser(ctx, job.ID, userID); getErr == nil && refreshed != nil {
		return refreshed, nil
	}
	return requeued, nil
}

// ListByUser 返回当前用户名下的所有训练任务，并补充实时产物目录大小（字节）。
func (s *JobService) ListByUser(ctx context.Context, userID int64) ([]*model.TrainJob, error) {
	list, err := s.jobs.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, j := range list {
		s.fillOutputSize(j)
	}
	return list, nil
}

// GetForUser 返回属于当前用户的单个训练任务详情，并在活跃时触发一次即时同步。
func (s *JobService) GetForUser(ctx context.Context, userID int64, jobID string) (*model.TrainJob, error) {
	job, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权访问")
	}
	if job.Status == consts.JobStatusRunning {
		s.syncOneJob(ctx, job)
		job, _ = s.jobs.GetByIDForUser(ctx, jobID, userID)
	}
	s.fillOutputSize(job)
	return job, nil
}

// fillOutputSize 统计任务输出目录的实际磁盘占用（含 LoRA 权重、检查点与日志），复用公共 calcDirSize。
func (s *JobService) fillOutputSize(job *model.TrainJob) {
	if job == nil || job.OutputRelDir == "" || s.cfg == nil || s.cfg.OutputDir == "" {
		return
	}
	absDir, err := safeJoin(s.cfg.OutputDir, job.OutputRelDir)
	if err != nil {
		return
	}
	job.OutputSizeBytes = calcDirSize(absDir)
	job.ArchiveSizeBytes = 0
	if job.Status == consts.JobStatusSucceeded {
		entries, err := collectArchiveEntries(absDir)
		if err == nil {
			job.ArchiveSizeBytes = archiveSize(entries)
		}
	}
}

// StopForUser 停止当前用户正在运行的训练任务，或直接取消排队中的任务。
func (s *JobService) StopForUser(ctx context.Context, userID int64, jobID string) error {
	job, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return err
	}
	if job == nil {
		return gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权操作")
	}
	if job.Status != consts.JobStatusQueued && job.Status != consts.JobStatusRunning {
		return nil
	}
	if job.Status == consts.JobStatusQueued {
		now := time.Now()
		return s.jobs.UpdateRuntime(ctx, job.ID, store.JobRuntimeUpdate{
			Status:       consts.JobStatusCancelled,
			Progress:     job.Progress,
			CurrentStep:  job.CurrentStep,
			TotalSteps:   job.TotalSteps,
			CurrentLoss:  job.CurrentLoss,
			ErrorMessage: "已取消排队",
			FinishedAt:   &now,
		})
	}
	if err = s.trainer.StopJob(ctx, job.ID); err != nil && gerror.Code(err) != gcode.CodeNotFound {
		return gerror.NewCodef(gcode.CodeOperationFailed, "停止训练失败: %v", err)
	}
	now := time.Now()
	if err = s.jobs.UpdateRuntime(ctx, job.ID, store.JobRuntimeUpdate{
		Status:       consts.JobStatusCancelled,
		Progress:     job.Progress,
		CurrentStep:  job.CurrentStep,
		TotalSteps:   job.TotalSteps,
		CurrentLoss:  job.CurrentLoss,
		ErrorMessage: "已由用户手动停止（可点击从断点继续）",
		FinishedAt:   &now,
	}); err != nil {
		return err
	}
	go s.dispatchQueuedIfIdle(context.Background())
	return nil
}

// DeleteForUser 删除属于当前用户的非运行中任务（支持直接删除排队中与已结束任务）及其输出目录。
func (s *JobService) DeleteForUser(ctx context.Context, userID int64, jobID string) error {
	job, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return err
	}
	if job == nil {
		return gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权删除")
	}
	if job.Status == consts.JobStatusRunning {
		return gerror.NewCode(gcode.CodeInvalidOperation, "请先停止运行中的训练任务再删除")
	}
	deleted, err := s.jobs.DeleteForUser(ctx, jobID, userID)
	if err != nil {
		return err
	}
	if deleted && job.OutputRelDir != "" {
		if absDir, pathErr := safeJoin(s.cfg.OutputDir, job.OutputRelDir); pathErr == nil {
			_ = os.RemoveAll(absDir)
		}
	}
	return nil
}

// ReadLogs 读取任务增量日志；优先直接读取共享输出卷中的日志文件，保证任务结束后日志仍完整可查。
func (s *JobService) ReadLogs(ctx context.Context, userID int64, jobID string, offset int64) (*trainerclient.JobLogsResp, error) {
	job, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权查看日志")
	}
	if offset < 0 {
		offset = 0
	}

	absLogPath, err := safeJoin(s.cfg.OutputDir, job.LogRelPath)
	if err == nil {
		if resp, readErr := readLocalLogChunk(absLogPath, offset, job.Status); readErr == nil {
			return resp, nil
		}
	}
	// 共享卷不可见（如本地纯开发模式）时回退请求 trainer HTTP 日志接口。
	return s.trainer.JobLogs(ctx, job.ID, offset)
}

// ListArtifacts 列出指定任务输出目录中的全部权重与配置文件。
func (s *JobService) ListArtifacts(ctx context.Context, userID int64, jobID string) ([]*model.ArtifactFile, error) {
	job, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权访问")
	}
	absOutDir, err := safeJoin(s.cfg.OutputDir, job.OutputRelDir)
	if err != nil {
		return nil, err
	}
	if _, statErr := os.Stat(absOutDir); os.IsNotExist(statErr) {
		return []*model.ArtifactFile{}, nil
	}

	files := make([]*model.ArtifactFile, 0)
	_ = filepath.WalkDir(absOutDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(absOutDir, path)
		if relErr != nil {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		files = append(files, &model.ArtifactFile{
			Name:      d.Name(),
			RelPath:   filepath.ToSlash(rel),
			SizeBytes: info.Size(),
			ModTime:   info.ModTime(),
		})
		return nil
	})
	sort.Slice(files, func(i, j int) bool {
		return files[i].RelPath < files[j].RelPath
	})
	return files, nil
}

// ResolveArtifactFile 安全定位任务产物中的单个文件供下载，禁止越出当前用户的任务目录。
func (s *JobService) ResolveArtifactFile(ctx context.Context, userID int64, jobID, fileRelPath string) (string, string, error) {
	job, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return "", "", err
	}
	if job == nil {
		return "", "", gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权下载")
	}
	absOutDir, err := safeJoin(s.cfg.OutputDir, job.OutputRelDir)
	if err != nil {
		return "", "", err
	}
	target, err := safeJoin(absOutDir, fileRelPath)
	if err != nil {
		return "", "", gerror.NewCode(gcode.CodeInvalidParameter, "非法产物路径")
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		return "", "", gerror.NewCode(gcode.CodeNotFound, "目标产物文件不存在")
	}
	return target, info.Name(), nil
}

// StartSyncLoop 后台定时同步所有运行中任务状态，检测 trainer 重启中断并按序调度排队中的训练任务。
func (s *JobService) StartSyncLoop(ctx context.Context) {
	// 启动时先立即巡检一次，尽快清理重启前残留的僵尸 running 任务或衔接排队队列。
	s.syncAndScheduleOnce(ctx)

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.syncAndScheduleOnce(ctx)
		}
	}
}

func (s *JobService) syncAndScheduleOnce(ctx context.Context) {
	jobs, err := s.jobs.ListActiveJobs(ctx)
	if err != nil {
		g.Log().Warningf(ctx, "轮询活跃训练任务失败: %v", err)
		return
	}
	for _, job := range jobs {
		if job.Status == consts.JobStatusRunning {
			s.syncOneJob(ctx, job)
		}
	}
	s.dispatchQueuedIfIdle(ctx)
}

// dispatchQueuedIfIdle 在 GPU 空闲且无活跃运行任务时，按 FIFO 顺序自动拉起队首的 queued 训练任务。
func (s *JobService) dispatchQueuedIfIdle(ctx context.Context) {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()

	activeJobs, err := s.jobs.ListActiveJobs(ctx)
	if err != nil {
		return
	}
	var nextQueued *model.TrainJob
	for _, j := range activeJobs {
		if j.Status == consts.JobStatusRunning {
			return
		}
		if j.Status == consts.JobStatusQueued && nextQueued == nil {
			nextQueued = j
		}
	}
	if nextQueued == nil {
		return
	}

	health, err := s.trainer.Health(ctx)
	if err != nil || health == nil || !health.Online || health.ActiveJobID != "" {
		return
	}
	s.dispatchJobLocked(ctx, nextQueued)
}

func (s *JobService) dispatchJobLocked(ctx context.Context, job *model.TrainJob) {
	failQueued := func(msg string) {
		now := time.Now()
		_ = s.jobs.UpdateRuntime(ctx, job.ID, store.JobRuntimeUpdate{
			Status:       consts.JobStatusFailed,
			Progress:     job.Progress,
			CurrentStep:  job.CurrentStep,
			TotalSteps:   job.TotalSteps,
			CurrentLoss:  job.CurrentLoss,
			ErrorMessage: msg,
			FinishedAt:   &now,
		})
	}

	modelPath, ok := s.models.ResolveModelPath(job.ModelName)
	if !ok {
		failQueued("底座模型不存在或缺少 config.json，无法启动排队任务")
		return
	}
	jobDatasetIDs := mergeJobDatasetIDs(job.DatasetID, job.DatasetIDs)
	datasets, _, err := s.resolveJobDatasets(ctx, job.UserID, jobDatasetIDs)
	if err != nil {
		failQueued("训练数据集已不存在或无权访问，无法启动排队任务: " + err.Error())
		return
	}

	resumeOutputRelDir := ""
	if job.ResumeJobID != "" {
		prevJob, prevErr := s.jobs.GetByIDForUser(ctx, job.ResumeJobID, job.UserID)
		if prevErr != nil || prevJob == nil || prevJob.Status != consts.JobStatusSucceeded {
			failQueued("接续微调来源任务已不存在或未成功完成")
			return
		}
		resumeOutputRelDir = prevJob.OutputRelDir
	}

	dsSpecs := make([]trainerclient.DatasetSpec, 0, len(datasets))
	for _, item := range datasets {
		dsSpecs = append(dsSpecs, trainerclient.DatasetSpec{
			RelPath: item.RelPath,
			Format:  item.Format,
		})
	}

	startReq := trainerclient.StartJobRequest{
		JobID:                job.ID,
		UserID:               job.UserID,
		ModelPath:            modelPath,
		DatasetRelPath:       datasets[0].RelPath,
		DatasetFormat:        datasets[0].Format,
		Datasets:             dsSpecs,
		OutputRelDir:         job.OutputRelDir,
		LogRelPath:           job.LogRelPath,
		Stage:                job.Stage,
		FinetuningType:       job.FinetuningType,
		Template:             job.Template,
		ResumeOutputRelDir:   resumeOutputRelDir,
		ResumeFromCheckpoint: job.ResumeFromCheckpoint,
		Hyperparams:          job.Hyperparams,
	}
	if err = s.trainer.StartJob(ctx, startReq); err != nil {
		// 若训练器提示 GPU 正忙（例如并发竞态），保持 queued 等待下一轮巡检而非标失败。
		if strings.Contains(err.Error(), "正在运行任务") {
			return
		}
		failQueued("下发训练任务失败: " + err.Error())
		return
	}

	now := time.Now()
	_ = s.jobs.UpdateRuntime(ctx, job.ID, store.JobRuntimeUpdate{
		Status:      consts.JobStatusRunning,
		Progress:    job.Progress,
		CurrentStep: job.CurrentStep,
		TotalSteps:  job.TotalSteps,
		CurrentLoss: job.CurrentLoss,
		StartedAt:   &now,
	})
}

func (s *JobService) syncOneJob(ctx context.Context, job *model.TrainJob) {
	statusResp, err := s.trainer.JobStatus(ctx, job.ID)
	if err != nil {
		// 训练器返回 404 说明 trainer 容器已重启、内存进程已消失：及时结束僵尸 running 状态并引导断点续训。
		if gerror.Code(err) == gcode.CodeNotFound && (job.StartedAt == nil || time.Since(*job.StartedAt) > 5*time.Second) {
			now := time.Now()
			_ = s.jobs.UpdateRuntime(ctx, job.ID, store.JobRuntimeUpdate{
				Status:       consts.JobStatusFailed,
				Progress:     job.Progress,
				CurrentStep:  job.CurrentStep,
				TotalSteps:   job.TotalSteps,
				CurrentLoss:  job.CurrentLoss,
				ErrorMessage: "训练容器已重启导致任务中断，可点击「从断点继续」恢复训练",
				FinishedAt:   &now,
			})
		}
		return
	}
	upd := store.JobRuntimeUpdate{
		Status:       statusResp.Status,
		Progress:     statusResp.Progress,
		CurrentStep:  statusResp.CurrentStep,
		TotalSteps:   statusResp.TotalSteps,
		CurrentLoss:  statusResp.CurrentLoss,
		ErrorMessage: statusResp.ErrorMessage,
	}
	if statusResp.Status == consts.JobStatusSucceeded ||
		statusResp.Status == consts.JobStatusFailed ||
		statusResp.Status == consts.JobStatusCancelled {
		now := time.Now()
		upd.FinishedAt = &now
	}
	if err = s.jobs.UpdateRuntime(ctx, job.ID, upd); err != nil {
		g.Log().Warningf(ctx, "回写任务 %s 状态失败: %v", job.ID, err)
	}
}

func readLocalLogChunk(path string, offset int64, status string) (*trainerclient.JobLogsResp, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if offset > size {
		offset = size
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	// 单次最多拉取 256KB，防止超大日志撑爆单次 HTTP 响应。
	buf := make([]byte, 256*1024)
	n, readErr := f.Read(buf)
	if readErr != nil && readErr != io.EOF {
		return nil, readErr
	}
	finished := status != consts.JobStatusQueued && status != consts.JobStatusRunning
	nextOffset := offset + int64(n)
	return &trainerclient.JobLogsResp{
		Content:    string(buf[:n]),
		NextOffset: nextOffset,
		EOF:        finished && nextOffset >= size,
	}, nil
}

func normalizeHyperparams(in model.TrainHyperparams) model.TrainHyperparams {
	def := model.DefaultHyperparams()
	if in.LoraRank <= 0 || in.LoraRank > 256 {
		in.LoraRank = def.LoraRank
	}
	if in.LoraAlpha <= 0 || in.LoraAlpha > 512 {
		in.LoraAlpha = in.LoraRank * 2
	}
	if in.LoraDropout < 0 || in.LoraDropout > 0.5 {
		in.LoraDropout = def.LoraDropout
	}
	if in.NumTrainEpochs <= 0 || in.NumTrainEpochs > 50 {
		in.NumTrainEpochs = def.NumTrainEpochs
	}
	if in.LearningRate <= 0 || in.LearningRate > 1e-1 {
		in.LearningRate = def.LearningRate
	}
	if in.PerDeviceBatchSize <= 0 || in.PerDeviceBatchSize > 64 {
		in.PerDeviceBatchSize = def.PerDeviceBatchSize
	}
	if in.GradientAccumulation <= 0 || in.GradientAccumulation > 64 {
		in.GradientAccumulation = def.GradientAccumulation
	}
	if in.CutoffLen < 128 || in.CutoffLen > 32768 {
		in.CutoffLen = def.CutoffLen
	}
	if in.QuantizationBit != 0 && in.QuantizationBit != 4 && in.QuantizationBit != 8 {
		in.QuantizationBit = def.QuantizationBit
	}
	if in.WarmupRatio < 0 || in.WarmupRatio > 0.5 {
		in.WarmupRatio = def.WarmupRatio
	}
	return in
}

func mergeJobDatasetIDs(primary string, list []string) []string {
	merged := make([]string, 0, len(list)+1)
	merged = append(merged, list...)
	if strings.TrimSpace(primary) != "" {
		merged = append(merged, primary)
	}
	return dedupeNonEmptyStrings(merged)
}

func (s *JobService) resolveJobDatasets(ctx context.Context, userID int64, ids []string) ([]*model.Dataset, bool, error) {
	if len(ids) == 0 {
		return nil, false, gerror.NewCode(gcode.CodeInvalidParameter, "请至少选择一个训练数据集")
	}
	items := make([]*model.Dataset, 0, len(ids))
	for _, id := range ids {
		ds, err := s.datasets.GetForUser(ctx, userID, id)
		if err != nil {
			return nil, false, err
		}
		items = append(items, ds)
	}
	isPT := items[0].Format == "text"
	for _, ds := range items[1:] {
		if (ds.Format == "text") != isPT {
			return nil, false, gerror.NewCode(
				gcode.CodeInvalidParameter,
				"单次训练不支持混选 PT（纯文本）与 SFT（对话/指令）数据集，请仅勾选同阶段数据集",
			)
		}
	}
	return items, isPT, nil
}

func formatJobDatasetName(datasets []*model.Dataset) string {
	if len(datasets) == 0 {
		return ""
	}
	if len(datasets) == 1 {
		return truncateRunes(datasets[0].Name, 120)
	}
	names := make([]string, 0, len(datasets))
	for _, ds := range datasets {
		names = append(names, ds.Name)
	}
	joined := strings.Join(names, " + ")
	if len([]rune(joined)) <= 120 {
		return joined
	}
	prefix := truncateRunes(datasets[0].Name, 80)
	return fmt.Sprintf("%s 等 %d 份数据集", prefix, len(datasets))
}

func truncateRunes(s string, maxLen int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxLen {
		return string(runes)
	}
	return string(runes[:maxLen])
}
