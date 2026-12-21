package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/trainerclient"
)

// CompareStatusView 返回给前端的显存缓存状态视图（按当前用户过滤敏感任务标识）。
type CompareStatusView struct {
	Loaded      bool
	Busy        bool
	JobID       string
	JobName     string
	ModelName   string
	IdleSeconds int
	Owned       bool
}

// CompareRunInput 表示前端发起一次单轮或多轮长对话对比的业务参数。
type CompareRunInput struct {
	JobID          string
	Prompt         string
	SystemPrompt   string
	BaseHistory    []trainerclient.CompareMessage
	TunedHistory   []trainerclient.CompareMessage
	Mode           string
	MaxNewTokens   int
	Temperature    *float64
	TopP           *float64
	RepeatPenalty  *float64
	EnableThinking bool
}

// CompareRunResult 返回给前端的一轮完整对比结果。
type CompareRunResult struct {
	JobID     string
	JobName   string
	ModelName string
	Mode      string
	Base      *trainerclient.CompareOutput
	Tuned     *trainerclient.CompareOutput
}

// CompareService 负责微调效果对比的用户归属校验、产物完整性检查与推理调度。
type CompareService struct {
	cfg     *config.AppConfig
	jobs    *JobService
	trainer *trainerclient.Client
}

func NewCompareService(cfg *config.AppConfig, jobs *JobService, trainer *trainerclient.Client) *CompareService {
	return &CompareService{
		cfg:     cfg,
		jobs:    jobs,
		trainer: trainer,
	}
}

// Status 查询当前显存对比缓存状态；若缓存的是其他用户的任务，则隐藏对方任务信息保持数据隔离。
func (s *CompareService) Status(ctx context.Context, userID int64) (*CompareStatusView, error) {
	raw, err := s.trainer.CompareStatus(ctx)
	if err != nil {
		return nil, err
	}
	view := &CompareStatusView{
		Loaded:      raw.Loaded,
		Busy:        raw.Busy,
		IdleSeconds: raw.IdleSeconds,
	}
	if raw.JobID != "" {
		if job, err := s.jobs.GetForUser(ctx, userID, raw.JobID); err == nil && job != nil {
			view.Owned = true
			view.JobID = job.ID
			view.JobName = job.Name
			view.ModelName = job.ModelName
		}
	}
	return view, nil
}

// Run 校验任务归属与 LoRA 产物后，驱动 trainer 产出原始底座与微调版的对比结果。
func (s *CompareService) Run(ctx context.Context, userID int64, in CompareRunInput) (*CompareRunResult, error) {
	return s.generate(ctx, userID, in, s.trainer.CompareRun)
}

func (s *CompareService) Stream(ctx context.Context, userID int64, in CompareRunInput, emit func(trainerclient.CompareDelta) error) (*CompareRunResult, error) {
	return s.generate(ctx, userID, in, func(ctx context.Context, req trainerclient.CompareRunRequest) (*trainerclient.CompareRunResp, error) {
		return s.trainer.CompareStream(ctx, req, emit)
	})
}

// 两种传输方式共用同一套用户归属、历史裁剪与参数校验。
func (s *CompareService) generate(ctx context.Context, userID int64, in CompareRunInput, run func(context.Context, trainerclient.CompareRunRequest) (*trainerclient.CompareRunResp, error)) (*CompareRunResult, error) {
	job, err := s.jobs.GetForUser(ctx, userID, strings.TrimSpace(in.JobID))
	if err != nil {
		return nil, err
	}
	if job.Status != consts.JobStatusSucceeded {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "仅支持对已成功完成的微调任务进行效果对比")
	}

	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "请输入测试提示词")
	}

	absOutDir, err := safeJoin(s.cfg.OutputDir, job.OutputRelDir)
	if err != nil {
		return nil, err
	}
	adapterCfg := filepath.Join(absOutDir, "adapter_config.json")
	if info, statErr := os.Stat(adapterCfg); statErr != nil || info.IsDir() {
		return nil, gerror.NewCode(gcode.CodeNotFound, "该任务输出目录缺少 adapter_config.json，无法挂载 LoRA 对比")
	}

	norm := normalizeCompareParams(in)
	resp, err := run(ctx, trainerclient.CompareRunRequest{
		JobID:            job.ID,
		ModelPath:        job.ModelPath,
		AdapterRelDir:    job.OutputRelDir,
		Prompt:           prompt,
		SystemPrompt:     strings.TrimSpace(in.SystemPrompt),
		BaseHistory:      sanitizeCompareHistory(in.BaseHistory),
		TunedHistory:     sanitizeCompareHistory(in.TunedHistory),
		Mode:             norm.mode,
		MaxNewTokens:     norm.maxNewTokens,
		MaxContextTokens: 12288,
		Temperature:      norm.temperature,
		TopP:             norm.topP,
		RepeatPenalty:    norm.repeatPenalty,
		EnableThinking:   in.EnableThinking,
	})
	if err != nil {
		return nil, err
	}

	return &CompareRunResult{
		JobID:     job.ID,
		JobName:   job.Name,
		ModelName: job.ModelName,
		Mode:      resp.Mode,
		Base:      resp.Base,
		Tuned:     resp.Tuned,
	}, nil
}

// Unload 立即卸载对比模型缓存并回收显存。
func (s *CompareService) Unload(ctx context.Context) (bool, error) {
	resp, err := s.trainer.CompareUnload(ctx)
	if err != nil {
		return false, err
	}
	return resp.Unloaded, nil
}

type normalizedCompareParams struct {
	mode          string
	maxNewTokens  int
	temperature   float64
	topP          float64
	repeatPenalty float64
}

func normalizeCompareParams(in CompareRunInput) normalizedCompareParams {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != "compare" && mode != "base" && mode != "tuned" {
		mode = "compare"
	}

	maxTokens := in.MaxNewTokens
	if maxTokens <= 0 {
		maxTokens = 512
	}
	if maxTokens < 16 {
		maxTokens = 16
	}
	if maxTokens > 2048 {
		maxTokens = 2048
	}

	temperature := 0.7
	if in.Temperature != nil {
		temperature = *in.Temperature
	}
	if temperature < 0 {
		temperature = 0
	}
	if temperature > 2.0 {
		temperature = 2.0
	}

	topP := 0.9
	if in.TopP != nil {
		topP = *in.TopP
	}
	if topP < 0.1 {
		topP = 0.1
	}
	if topP > 1.0 {
		topP = 1.0
	}

	repeatPenalty := 1.15
	if in.RepeatPenalty != nil {
		repeatPenalty = *in.RepeatPenalty
	}
	if repeatPenalty < 1.0 {
		repeatPenalty = 1.0
	}
	if repeatPenalty > 1.5 {
		repeatPenalty = 1.5
	}

	return normalizedCompareParams{
		mode:          mode,
		maxNewTokens:  maxTokens,
		temperature:   temperature,
		topP:          topP,
		repeatPenalty: repeatPenalty,
	}
}

// sanitizeCompareHistory 过滤非法角色与空消息，并截取最近 40 条消息（约 20 轮对话）防止超大请求体。
func sanitizeCompareHistory(in []trainerclient.CompareMessage) []trainerclient.CompareMessage {
	if len(in) == 0 {
		return nil
	}
	out := make([]trainerclient.CompareMessage, 0, len(in))
	for _, msg := range in {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		content := strings.TrimSpace(msg.Content)
		if (role != "user" && role != "assistant") || content == "" {
			continue
		}
		out = append(out, trainerclient.CompareMessage{
			Role:    role,
			Content: content,
		})
	}
	const maxMessages = 40
	if len(out) > maxMessages {
		out = out[len(out)-maxMessages:]
	}
	return out
}
