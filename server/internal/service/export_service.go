package service

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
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

// CreateExportSourceInput 表示前端选择的单个来源 LoRA 任务及权重。
type CreateExportSourceInput struct {
	JobID  string
	Weight float64
}

// CreateExportInput 表示前端提交的模型融合与导出请求。
type CreateExportInput struct {
	Name         string
	Sources      []CreateExportSourceInput
	MergeMethod  string
	ExportFormat string
	Quantization string
	KeepMergedHF bool
}

// ExportService 编排单/多 LoRA 模型融合与 HF/GGUF 导出的全生命周期，按 user_id 严格隔离。
type ExportService struct {
	cfg     *config.AppConfig
	exports *store.ExportStore
	jobs    *JobService
	trainer *trainerclient.Client
}

func NewExportService(
	cfg *config.AppConfig,
	exports *store.ExportStore,
	jobs *JobService,
	trainer *trainerclient.Client,
) *ExportService {
	return &ExportService{
		cfg:     cfg,
		exports: exports,
		jobs:    jobs,
		trainer: trainer,
	}
}

// CreateAndStart 校验所有来源任务归属、完成状态、同底座一致性与 LoRA 产物后，拉起异步融合导出。
func (s *ExportService) CreateAndStart(ctx context.Context, userID int64, in CreateExportInput) (*model.ModelExport, error) {
	if len(in.Sources) == 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "请至少选择一个已完成的微调任务")
	}
	if len(in.Sources) > 8 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "单次融合最多支持 8 个 LoRA 任务")
	}

	var (
		modelName string
		modelPath string
		seen      = make(map[string]struct{}, len(in.Sources))
		sources   = make([]model.ExportSource, 0, len(in.Sources))
	)
	for _, src := range in.Sources {
		jobID := strings.TrimSpace(src.JobID)
		if jobID == "" {
			return nil, gerror.NewCode(gcode.CodeInvalidParameter, "来源任务 ID 不能为空")
		}
		if _, dup := seen[jobID]; dup {
			return nil, gerror.NewCode(gcode.CodeInvalidParameter, "不能重复选择同一个微调任务")
		}
		seen[jobID] = struct{}{}

		job, err := s.jobs.GetForUser(ctx, userID, jobID)
		if err != nil {
			return nil, err
		}
		if job.Status != consts.JobStatusSucceeded {
			return nil, gerror.NewCodef(gcode.CodeInvalidParameter, "任务「%s」尚未成功完成，无法参与融合", job.Name)
		}
		if modelName == "" {
			modelName = job.ModelName
			modelPath = job.ModelPath
		} else if job.ModelName != modelName {
			return nil, gerror.NewCodef(
				gcode.CodeInvalidParameter,
				"多个融合任务必须使用同一个底座模型（期望 %s，任务「%s」为 %s）",
				modelName, job.Name, job.ModelName,
			)
		}

		absAdapterDir, err := safeJoin(s.cfg.OutputDir, job.OutputRelDir)
		if err != nil {
			return nil, err
		}
		if info, statErr := os.Stat(filepath.Join(absAdapterDir, "adapter_config.json")); statErr != nil || info.IsDir() {
			return nil, gerror.NewCodef(gcode.CodeNotFound, "任务「%s」缺少 adapter_config.json，无法融合", job.Name)
		}

		w := src.Weight
		if w <= 0 {
			w = 1.0
		}
		if w > 5.0 {
			w = 5.0
		}
		sources = append(sources, model.ExportSource{
			JobID:        job.ID,
			JobName:      job.Name,
			OutputRelDir: job.OutputRelDir,
			Weight:       w,
		})
	}

	method, format, quant := normalizeExportOptions(len(sources), in.MergeMethod, in.ExportFormat, in.Quantization)

	exportID := uuid.NewString()
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = fmt.Sprintf("%s-merged-%s", modelName, time.Now().Format("0102-1504"))
	}

	outputRelDir := filepath.ToSlash(filepath.Join("users", fmt.Sprintf("%d", userID), "exports", exportID))
	logRelPath := filepath.ToSlash(filepath.Join(outputRelDir, "export.log"))

	absOutDir, err := safeJoin(s.cfg.OutputDir, outputRelDir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(absOutDir, 0o755); err != nil {
		return nil, gerror.Wrap(err, "创建融合导出输出目录失败")
	}

	exp, err := s.exports.Create(ctx, &model.ModelExport{
		ID:           exportID,
		UserID:       userID,
		Name:         name,
		ModelName:    modelName,
		ModelPath:    modelPath,
		Sources:      sources,
		MergeMethod:  method,
		ExportFormat: format,
		Quantization: quant,
		KeepMergedHF: in.KeepMergedHF,
		Status:       consts.JobStatusQueued,
		StageLabel:   "等待启动融合",
		OutputRelDir: outputRelDir,
		LogRelPath:   logRelPath,
	})
	if err != nil {
		return nil, err
	}

	startReq := trainerclient.StartExportRequest{
		ExportID:     exp.ID,
		Name:         exp.Name,
		ModelName:    exp.ModelName,
		ModelPath:    exp.ModelPath,
		Sources:      exp.Sources,
		MergeMethod:  exp.MergeMethod,
		ExportFormat: exp.ExportFormat,
		Quantization: exp.Quantization,
		KeepMergedHF: exp.KeepMergedHF,
		OutputRelDir: exp.OutputRelDir,
		LogRelPath:   exp.LogRelPath,
	}
	if err = s.trainer.StartExport(ctx, startReq); err != nil {
		now := time.Now()
		_ = s.exports.UpdateRuntime(ctx, exp.ID, store.ExportRuntimeUpdate{
			Status:       consts.JobStatusFailed,
			StageLabel:   "启动失败",
			ErrorMessage: err.Error(),
			FinishedAt:   &now,
		})
		return nil, gerror.NewCodef(gcode.CodeOperationFailed, "下发融合导出任务失败: %v", err)
	}

	now := time.Now()
	_ = s.exports.UpdateRuntime(ctx, exp.ID, store.ExportRuntimeUpdate{
		Status:     consts.JobStatusRunning,
		StageLabel: "已下发至融合引擎",
		StartedAt:  &now,
	})
	exp.Status = consts.JobStatusRunning
	exp.StageLabel = "已下发至融合引擎"
	exp.StartedAt = &now
	return exp, nil
}

// ListByUser 返回当前用户的全部融合导出记录。
func (s *ExportService) ListByUser(ctx context.Context, userID int64) ([]*model.ModelExport, error) {
	return s.exports.ListByUser(ctx, userID)
}

// GetForUser 查询属于当前用户的单个融合导出详情，活跃状态时实时同步一次。
func (s *ExportService) GetForUser(ctx context.Context, userID int64, exportID string) (*model.ModelExport, error) {
	exp, err := s.exports.GetByIDForUser(ctx, exportID, userID)
	if err != nil {
		return nil, err
	}
	if exp == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "融合导出任务不存在或无权访问")
	}
	if exp.Status == consts.JobStatusQueued || exp.Status == consts.JobStatusRunning {
		s.syncOne(ctx, exp)
		exp, _ = s.exports.GetByIDForUser(ctx, exportID, userID)
	}
	return exp, nil
}

// StopForUser 中止当前用户正在运行的融合导出任务。
func (s *ExportService) StopForUser(ctx context.Context, userID int64, exportID string) error {
	exp, err := s.exports.GetByIDForUser(ctx, exportID, userID)
	if err != nil {
		return err
	}
	if exp == nil {
		return gerror.NewCode(gcode.CodeNotFound, "融合导出任务不存在或无权操作")
	}
	if exp.Status != consts.JobStatusQueued && exp.Status != consts.JobStatusRunning {
		return nil
	}
	if err = s.trainer.StopExport(ctx, exp.ID); err != nil {
		return gerror.NewCodef(gcode.CodeOperationFailed, "停止融合导出任务失败: %v", err)
	}
	now := time.Now()
	return s.exports.UpdateRuntime(ctx, exp.ID, store.ExportRuntimeUpdate{
		Status:       consts.JobStatusCancelled,
		StageLabel:   "已手动停止",
		Progress:     exp.Progress,
		SizeBytes:    exp.SizeBytes,
		ErrorMessage: "已由用户手动停止",
		FinishedAt:   &now,
	})
}

// DeleteForUser 删除属于当前用户的已结束融合导出任务并清理磁盘产物释放空间。
func (s *ExportService) DeleteForUser(ctx context.Context, userID int64, exportID string) error {
	exp, err := s.exports.GetByIDForUser(ctx, exportID, userID)
	if err != nil {
		return err
	}
	if exp == nil {
		return gerror.NewCode(gcode.CodeNotFound, "融合导出任务不存在或无权删除")
	}
	if exp.Status == consts.JobStatusRunning || exp.Status == consts.JobStatusQueued {
		return gerror.NewCode(gcode.CodeInvalidOperation, "请先停止运行中的融合导出任务再删除")
	}
	deleted, err := s.exports.DeleteForUser(ctx, exportID, userID)
	if err != nil {
		return err
	}
	if deleted && exp.OutputRelDir != "" {
		if absDir, pathErr := safeJoin(s.cfg.OutputDir, exp.OutputRelDir); pathErr == nil {
			_ = os.RemoveAll(absDir)
		}
	}
	return nil
}

// ReadLogs 增量读取融合导出日志，优先从共享输出卷读取保证完成后仍可完整查阅。
func (s *ExportService) ReadLogs(ctx context.Context, userID int64, exportID string, offset int64) (*trainerclient.JobLogsResp, error) {
	exp, err := s.exports.GetByIDForUser(ctx, exportID, userID)
	if err != nil {
		return nil, err
	}
	if exp == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "融合导出任务不存在或无权查看日志")
	}
	if offset < 0 {
		offset = 0
	}
	if absLogPath, err := safeJoin(s.cfg.OutputDir, exp.LogRelPath); err == nil {
		if resp, readErr := readLocalLogChunk(absLogPath, offset, exp.Status); readErr == nil {
			return resp, nil
		}
	}
	return s.trainer.ExportLogs(ctx, exp.ID, offset)
}

// ListArtifacts 列出导出目录中可供下载的 GGUF、Modelfile 或 safetensors 权重文件（过滤隐藏临时文件）。
func (s *ExportService) ListArtifacts(ctx context.Context, userID int64, exportID string) ([]*model.ArtifactFile, error) {
	exp, err := s.exports.GetByIDForUser(ctx, exportID, userID)
	if err != nil {
		return nil, err
	}
	if exp == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "融合导出任务不存在或无权访问")
	}
	absOutDir, err := safeJoin(s.cfg.OutputDir, exp.OutputRelDir)
	if err != nil {
		return nil, err
	}
	if _, statErr := os.Stat(absOutDir); os.IsNotExist(statErr) {
		return []*model.ArtifactFile{}, nil
	}

	files := make([]*model.ArtifactFile, 0)
	_ = filepath.WalkDir(absOutDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && path != absOutDir {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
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

// ResolveArtifactFile 安全定位单个导出产物文件供流式下载。
func (s *ExportService) ResolveArtifactFile(ctx context.Context, userID int64, exportID, fileRelPath string) (string, string, error) {
	exp, err := s.exports.GetByIDForUser(ctx, exportID, userID)
	if err != nil {
		return "", "", err
	}
	if exp == nil {
		return "", "", gerror.NewCode(gcode.CodeNotFound, "融合导出任务不存在或无权下载")
	}
	absOutDir, err := safeJoin(s.cfg.OutputDir, exp.OutputRelDir)
	if err != nil {
		return "", "", err
	}
	target, err := safeJoin(absOutDir, fileRelPath)
	if err != nil {
		return "", "", gerror.NewCode(gcode.CodeInvalidParameter, "非法产物路径")
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		return "", "", gerror.NewCode(gcode.CodeNotFound, "目标导出文件不存在")
	}
	return target, info.Name(), nil
}

// StartSyncLoop 后台每 3 秒同步活跃融合导出任务的进度、阶段文案和终态。
func (s *ExportService) StartSyncLoop(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			items, err := s.exports.ListActive(ctx)
			if err != nil {
				g.Log().Warningf(ctx, "轮询活跃融合导出任务失败: %v", err)
				continue
			}
			for _, item := range items {
				s.syncOne(ctx, item)
			}
		}
	}
}

func (s *ExportService) syncOne(ctx context.Context, exp *model.ModelExport) {
	statusResp, err := s.trainer.ExportStatus(ctx, exp.ID)
	if err != nil {
		return
	}
	upd := store.ExportRuntimeUpdate{
		Status:          statusResp.Status,
		StageLabel:      statusResp.StageLabel,
		Progress:        statusResp.Progress,
		SizeBytes:       statusResp.SizeBytes,
		ArtifactRelPath: statusResp.ArtifactRelPath,
		ErrorMessage:    statusResp.ErrorMessage,
	}
	if statusResp.Status == consts.JobStatusSucceeded ||
		statusResp.Status == consts.JobStatusFailed ||
		statusResp.Status == consts.JobStatusCancelled {
		now := time.Now()
		upd.FinishedAt = &now
	}
	if err = s.exports.UpdateRuntime(ctx, exp.ID, upd); err != nil {
		g.Log().Warningf(ctx, "回写融合导出 %s 状态失败: %v", exp.ID, err)
	}
}

func normalizeExportOptions(sourceCount int, mergeMethod, exportFormat, quantization string) (string, string, string) {
	method := strings.ToLower(strings.TrimSpace(mergeMethod))
	if sourceCount <= 1 {
		method = "single"
	} else if method != "linear" && method != "ties" && method != "dare_ties" {
		method = "ties"
	}

	format := strings.ToLower(strings.TrimSpace(exportFormat))
	if format != "hf" && format != "gguf" {
		format = "gguf"
	}

	quant := ""
	if format == "gguf" {
		quant = strings.ToLower(strings.TrimSpace(quantization))
		if quant != "q4_k_m" && quant != "q5_k_m" && quant != "q8_0" && quant != "f16" {
			quant = "q4_k_m"
		}
	}
	return method, format, quant
}
