package service

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/model"
)

// ModelService 扫描宿主机挂载的公共底座模型目录，返回可供训练选择的模型清单。
// 底座模型只读共享，不区分用户；用户微调产出的 LoRA adapter 则严格按用户隔离。
type ModelService struct {
	cfg *config.AppConfig
}

func NewModelService(cfg *config.AppConfig) *ModelService {
	return &ModelService{cfg: cfg}
}

// ListBaseModels 扫描 <modelsDir> 下的一级子目录，识别包含 config.json 的有效模型。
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

// guessTemplate 根据目录名启发式推荐 LLaMA-Factory 对话模板，用户仍可在前端手动调整。
func guessTemplate(name string) string {
	lower := strings.ToLower(name)
	switch {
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
