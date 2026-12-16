package service

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
	"tunedeck/server/internal/trainerclient"
)

var (
	repoIDPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
	localNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	revisionPattern  = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,128}$`)
)

// StartModelDownloadInput 表示管理员从控制台发起底座模型下载的业务参数。
type StartModelDownloadInput struct {
	RepoID    string
	LocalName string
	Source    string
	Revision  string
	Token     string
}

// ModelService 扫描宿主机挂载的公共底座模型目录，并协调 trainer 执行底座拉取与删除。
// 底座模型只读共享，不区分用户；写入与删除由管理员授权后统一交给 trainer 串行管理。
type ModelService struct {
	cfg     *config.AppConfig
	trainer *trainerclient.Client
}

func NewModelService(cfg *config.AppConfig, trainer *trainerclient.Client) *ModelService {
	return &ModelService{
		cfg:     cfg,
		trainer: trainer,
	}
}

// ListBaseModels 扫描 <modelsDir> 下的一级子目录，识别包含 config.json 的有效模型。
// 以点开头的隐藏目录（如 .downloading 临时目录）会被自动跳过，避免半成品进入可选列表。
func (s *ModelService) ListBaseModels(_ context.Context) ([]*model.BaseModel, error) {
	entries, err := os.ReadDir(s.cfg.ModelsDir)
	if err != nil {
		// 目录尚未挂载或为空时返回空列表而非报错，避免阻断页面渲染。
		if os.IsNotExist(err) {
			return []*model.BaseModel{}, nil
		}
		return nil, err
	}

	models := make([]*model.BaseModel, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dirPath := filepath.Join(s.cfg.ModelsDir, entry.Name())
		_, cfgErr := os.Stat(filepath.Join(dirPath, "config.json"))
		ready := cfgErr == nil
		sizeBytes := calcDirSize(dirPath)
		models = append(models, &model.BaseModel{
			Name:                entry.Name(),
			Path:                "/models/" + entry.Name(),
			SizeBytes:           sizeBytes,
			RecommendedTemplate: guessTemplate(entry.Name()),
			Ready:               ready,
		})
	}

	sort.Slice(models, func(i, j int) bool {
		return models[i].Name < models[j].Name
	})
	return models, nil
}

// ResolveModelPath 校验模型名是否位于合法底座目录中并返回容器内只读路径。
func (s *ModelService) ResolveModelPath(modelName string) (string, bool) {
	clean := filepath.Base(strings.TrimSpace(modelName))
	if clean == "" || clean == "." || clean == ".." {
		return "", false
	}
	absDir, err := safeJoin(s.cfg.ModelsDir, clean)
	if err != nil {
		return "", false
	}
	if _, err = os.Stat(filepath.Join(absDir, "config.json")); err != nil {
		return "", false
	}
	return "/models/" + clean, true
}

// ListDownloads 返回全部底座模型下载任务快照（所有登录用户均可查看进度）。
func (s *ModelService) ListDownloads(ctx context.Context) ([]*model.ModelDownloadTask, error) {
	if s.trainer == nil {
		return []*model.ModelDownloadTask{}, nil
	}
	tasks, err := s.trainer.ListModelDownloads(ctx)
	if err != nil {
		return nil, gerror.NewCodef(gcode.CodeOperationFailed, "查询模型下载任务失败: %v", err)
	}
	return tasks, nil
}

// StartDownload 校验管理员权限与仓库参数后，下发异步拉取任务给 trainer。
func (s *ModelService) StartDownload(ctx context.Context, user *model.User, in StartModelDownloadInput) (*model.ModelDownloadTask, error) {
	if err := requireAdmin(user, "拉取公共底座模型"); err != nil {
		return nil, err
	}
	if s.trainer == nil {
		return nil, gerror.NewCode(gcode.CodeInternalError, "训练器客户端未初始化")
	}

	var (
		repoID    = strings.TrimSpace(in.RepoID)
		localName = strings.TrimSpace(in.LocalName)
		source    = strings.ToLower(strings.TrimSpace(in.Source))
		revision  = strings.TrimSpace(in.Revision)
		token     = strings.TrimSpace(in.Token)
	)

	if source == "" {
		source = "modelscope"
	}
	if source != "modelscope" && source != "hf-mirror" && source != "huggingface" {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "下载源仅支持 modelscope、hf-mirror 或 huggingface")
	}
	if !repoIDPattern.MatchString(repoID) || strings.Contains(repoID, "..") {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "仓库 ID 格式无效，请填写如 Qwen/Qwen3-8B 的标准仓库名")
	}
	if localName == "" {
		parts := strings.Split(repoID, "/")
		localName = parts[len(parts)-1]
	}
	if !localNamePattern.MatchString(localName) {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "本地目录名仅允许字母、数字、点、下划线与短横线，且不能以点开头")
	}
	if revision != "" && (!revisionPattern.MatchString(revision) || strings.Contains(revision, "..")) {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "分支/版本名格式无效")
	}

	task, err := s.trainer.StartModelDownload(ctx, trainerclient.StartModelDownloadRequest{
		RepoID:    repoID,
		LocalName: localName,
		Source:    source,
		Revision:  revision,
		Token:     token,
	})
	if err != nil {
		return nil, gerror.NewCodef(gcode.CodeInvalidOperation, "启动底座模型下载失败: %v", err)
	}
	return task, nil
}

// GetDownload 查询单个底座模型下载任务的最新状态。
func (s *ModelService) GetDownload(ctx context.Context, taskID string) (*model.ModelDownloadTask, error) {
	if s.trainer == nil {
		return nil, gerror.NewCode(gcode.CodeInternalError, "训练器客户端未初始化")
	}
	cleanID := strings.TrimSpace(taskID)
	if cleanID == "" {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "下载任务 ID 不能为空")
	}
	task, err := s.trainer.GetModelDownload(ctx, cleanID)
	if err != nil {
		return nil, gerror.NewCodef(gcode.CodeNotFound, "获取模型下载任务失败: %v", err)
	}
	return task, nil
}

// ReadDownloadLogs 增量读取底座模型下载日志。
func (s *ModelService) ReadDownloadLogs(ctx context.Context, taskID string, offset int64) (*trainerclient.JobLogsResp, error) {
	if s.trainer == nil {
		return nil, gerror.NewCode(gcode.CodeInternalError, "训练器客户端未初始化")
	}
	if offset < 0 {
		offset = 0
	}
	resp, err := s.trainer.ModelDownloadLogs(ctx, strings.TrimSpace(taskID), offset)
	if err != nil {
		return nil, gerror.NewCodef(gcode.CodeOperationFailed, "读取下载日志失败: %v", err)
	}
	return resp, nil
}

// CancelDownload 校验管理员权限后取消进行中的底座模型下载。
func (s *ModelService) CancelDownload(ctx context.Context, user *model.User, taskID string) error {
	if err := requireAdmin(user, "取消公共底座模型下载"); err != nil {
		return err
	}
	if s.trainer == nil {
		return gerror.NewCode(gcode.CodeInternalError, "训练器客户端未初始化")
	}
	if err := s.trainer.CancelModelDownload(ctx, strings.TrimSpace(taskID)); err != nil {
		return gerror.NewCodef(gcode.CodeInvalidOperation, "取消模型下载失败: %v", err)
	}
	return nil
}

// DeleteBaseModel 校验管理员权限与目录名安全后，通知 trainer 删除指定公共底座模型。
func (s *ModelService) DeleteBaseModel(ctx context.Context, user *model.User, modelName string) error {
	if err := requireAdmin(user, "删除公共底座模型"); err != nil {
		return err
	}
	if s.trainer == nil {
		return gerror.NewCode(gcode.CodeInternalError, "训练器客户端未初始化")
	}
	clean := strings.TrimSpace(modelName)
	if !localNamePattern.MatchString(clean) {
		return gerror.NewCode(gcode.CodeInvalidParameter, "非法的模型目录名")
	}
	if err := s.trainer.DeleteBaseModel(ctx, clean); err != nil {
		return gerror.NewCodef(gcode.CodeInvalidOperation, "删除底座模型失败: %v", err)
	}
	return nil
}

func requireAdmin(user *model.User, action string) error {
	if user == nil || user.Role != consts.RoleAdmin {
		return gerror.NewCodef(gcode.CodeSecurityReason, "仅管理员可%s", action)
	}
	return nil
}

// guessTemplate 根据目录名启发式推荐 LLaMA-Factory 对话模板，用户仍可在前端手动调整。
func guessTemplate(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "qwen3.5") || strings.Contains(lower, "qwen3_5") || strings.Contains(lower, "qwen3-5"):
		return "qwen3_5"
	case strings.Contains(lower, "qwen3"):
		return "qwen3"
	case strings.Contains(lower, "qwen"):
		return "qwen"
	case strings.Contains(lower, "llama3") || strings.Contains(lower, "llama-3"):
		return "llama3"
	case strings.Contains(lower, "deepseek"):
		return "deepseek"
	case strings.Contains(lower, "mistral"):
		return "mistral"
	case strings.Contains(lower, "gemma"):
		return "gemma"
	default:
		return "default"
	}
}

func calcDirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
