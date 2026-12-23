package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/google/uuid"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/model"
	"tunedeck/server/internal/store"
)

// DatasetService 管理用户私有数据集的上传、解析校验、示例导入与清理。
// 隔离策略：磁盘按 <dataDir>/users/<userId>/<datasetId>.jsonl 物理隔离，数据库按 user_id 逻辑隔离。
type DatasetService struct {
	cfg        *config.AppConfig
	datasets   *store.DatasetStore
	sourceRepo DatasetSourceRepo
}

func NewDatasetService(cfg *config.AppConfig, datasets *store.DatasetStore) *DatasetService {
	return &DatasetService{cfg: cfg, datasets: datasets}
}

// SetSourceRepo 注入样本原文指纹溯源仓库（用于保存与合并阶段按原文指纹去重及溯源继承）。
func (s *DatasetService) SetSourceRepo(repo DatasetSourceRepo) {
	s.sourceRepo = repo
}

// ListByUser 返回当前用户自己的全部数据集。
func (s *DatasetService) ListByUser(ctx context.Context, userID int64) ([]*model.Dataset, error) {
	return s.datasets.ListByUser(ctx, userID)
}

// GetForUser 查询属于当前用户的单个数据集，越权或不存在时返回明确错误。
func (s *DatasetService) GetForUser(ctx context.Context, userID int64, id string) (*model.Dataset, error) {
	ds, err := s.datasets.GetByIDForUser(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	if ds == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "数据集不存在或无权访问")
	}
	return ds, nil
}

// SaveUploaded 校验并持久化用户上传的 JSONL/JSON 数据集到其专属目录。
func (s *DatasetService) SaveUploaded(ctx context.Context, userID int64, name, filename string, reader io.Reader) (*model.Dataset, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, 200*1024*1024))
	if err != nil {
		return nil, gerror.Wrap(err, "读取上传数据集内容失败")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "上传文件为空")
	}

	normalized, format, count, preview, err := parseAndNormalizeJSONL(raw)
	if err != nil {
		return nil, err
	}
	return s.SaveNormalized(ctx, userID, name, filename, format, normalized, count, preview)
}

// SaveNormalized 将已标准化校验好的 JSONL 写入当前用户的专属目录并落库。
// 普通上传与 AI 智能导入统一复用此入口，确保路径隔离与数据结构完全一致。
func (s *DatasetService) SaveNormalized(
	ctx context.Context,
	userID int64,
	name, filename, format string,
	normalized []byte,
	count int,
	preview []json.RawMessage,
) (*model.Dataset, error) {
	return s.SaveNormalizedWithSources(ctx, userID, name, filename, format, normalized, count, preview, nil)
}

// SaveNormalizedWithSources 将已标准化校验好的 JSONL 落盘入库，并同步写入行级原文指纹溯源记录。
func (s *DatasetService) SaveNormalizedWithSources(
	ctx context.Context,
	userID int64,
	name, filename, format string,
	normalized []byte,
	count int,
	preview []json.RawMessage,
	sources []model.DatasetSampleSource,
) (*model.Dataset, error) {
	datasetID := uuid.NewString()
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	}
	if cleanName == "" {
		cleanName = "未命名数据集"
	}

	relPath := filepath.ToSlash(filepath.Join("users", fmt.Sprintf("%d", userID), datasetID+".jsonl"))
	absPath, err := safeJoin(s.cfg.DataDir, relPath)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, gerror.Wrap(err, "创建用户数据集目录失败")
	}
	if err = os.WriteFile(absPath, normalized, 0o644); err != nil {
		return nil, gerror.Wrap(err, "写入数据集文件失败")
	}

	if preview == nil {
		preview = []json.RawMessage{}
	}
	previewBytes, _ := json.Marshal(preview)
	ds, err := s.datasets.Create(ctx, &model.Dataset{
		ID:          datasetID,
		UserID:      userID,
		Name:        cleanName,
		Filename:    filepath.Base(filename),
		Format:      format,
		SampleCount: count,
		SizeBytes:   int64(len(normalized)),
		RelPath:     relPath,
		PreviewJSON: string(previewBytes),
	})
	if err != nil {
		_ = os.Remove(absPath)
		return nil, err
	}

	if s.sourceRepo != nil && len(sources) > 0 {
		stage := datasetStageFromFormat(ds.Format)
		rows := make([]model.DatasetSampleSource, len(sources))
		for i, src := range sources {
			src.DatasetID = ds.ID
			src.UserID = userID
			if strings.TrimSpace(src.Stage) == "" {
				src.Stage = stage
			}
			rows[i] = src
		}
		if insertErr := s.sourceRepo.BatchInsert(ctx, rows); insertErr != nil {
			// 回滚刚创建的数据集与文件，避免产生丢失指纹溯源的脏数据。
			_, _ = s.datasets.DeleteForUser(ctx, ds.ID, userID)
			_ = os.Remove(absPath)
			return nil, insertErr
		}
	}
	return ds, nil
}

// ImportSample 将挂载在公共目录 <dataDir>/train.jsonl 的示例数据复制到当前用户隔离空间。
// 这样一键部署后新用户无需准备文件，点一下就能导入并立刻跑通首次训练。
func (s *DatasetService) ImportSample(ctx context.Context, userID int64) (*model.Dataset, error) {
	samplePath, err := safeJoin(s.cfg.DataDir, "train.jsonl")
	if err != nil {
		return nil, err
	}
	f, err := os.Open(samplePath)
	if err != nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "未找到内置示例数据集（/data/train.jsonl）")
	}
	defer f.Close()
	return s.SaveUploaded(ctx, userID, "内置中文问答示例", "train.jsonl", f)
}

// DeleteForUser 删除当前用户的指定数据集（含磁盘文件与数据库记录）。
func (s *DatasetService) DeleteForUser(ctx context.Context, userID int64, id string) error {
	ds, err := s.datasets.GetByIDForUser(ctx, id, userID)
	if err != nil {
		return err
	}
	if ds == nil {
		return gerror.NewCode(gcode.CodeNotFound, "数据集不存在或无权删除")
	}
	deleted, err := s.datasets.DeleteForUser(ctx, id, userID)
	if err != nil {
		return err
	}
	if deleted && ds.RelPath != "" {
		if absPath, pathErr := safeJoin(s.cfg.DataDir, ds.RelPath); pathErr == nil {
			_ = os.Remove(absPath)
		}
	}
	return nil
}

// parseAndNormalizeJSONL 支持 JSONL（每行一条）或标准 JSON 数组，自动识别 messages / alpaca 格式并输出标准 JSONL。
func parseAndNormalizeJSONL(raw []byte) ([]byte, string, int, []json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	// 去除 UTF-8 BOM（Windows 编辑器常见问题）
	trimmed = bytes.TrimPrefix(trimmed, []byte{0xEF, 0xBB, 0xBF})

	var records []map[string]any
	if bytes.HasPrefix(trimmed, []byte("[")) {
		if err := json.Unmarshal(trimmed, &records); err != nil {
			return nil, "", 0, nil, gerror.NewCodef(gcode.CodeInvalidParameter, "JSON 数组解析失败: %v", err)
		}
	} else {
		scanner := bufio.NewScanner(bytes.NewReader(trimmed))
		// 允许单条长对话样本高达 4MB
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var item map[string]any
			if err := json.Unmarshal(line, &item); err != nil {
				return nil, "", 0, nil, gerror.NewCodef(gcode.CodeInvalidParameter, "第 %d 行不是合法 JSON: %v", lineNo, err)
			}
			records = append(records, item)
		}
		if err := scanner.Err(); err != nil {
			return nil, "", 0, nil, gerror.NewCodef(gcode.CodeInvalidParameter, "逐行读取数据集失败: %v", err)
		}
	}

	if len(records) == 0 {
		return nil, "", 0, nil, gerror.NewCode(gcode.CodeInvalidParameter, "数据集中没有有效样本")
	}

	// 根据首条记录识别训练格式：messages/sharegpt/alpaca（SFT 指令微调）或 text（PT 增量预训练）
	format := detectDatasetFormat(records[0])
	if format == "" {
		return nil, "", 0, nil, gerror.NewCode(
			gcode.CodeInvalidParameter,
			"无法识别的数据格式：每条记录需包含 messages（对话）、instruction+output（Alpaca）或 text（增量预训练纯文本）",
		)
	}

	var (
		outBuf  bytes.Buffer
		preview = make([]json.RawMessage, 0, 3)
	)
	for i, rec := range records {
		lineBytes, err := json.Marshal(rec)
		if err != nil {
			return nil, "", 0, nil, gerror.Wrapf(err, "序列化第 %d 条样本失败", i+1)
		}
		outBuf.Write(lineBytes)
		outBuf.WriteByte('\n')
		if len(preview) < 3 {
			preview = append(preview, json.RawMessage(lineBytes))
		}
	}
	return outBuf.Bytes(), format, len(records), preview, nil
}

func detectDatasetFormat(sample map[string]any) string {
	if _, ok := sample["messages"]; ok {
		return "messages"
	}
	if _, ok := sample["conversations"]; ok {
		return "sharegpt"
	}
	if _, ok := sample["instruction"]; ok {
		return "alpaca"
	}
	if _, ok := sample["text"]; ok {
		return "text"
	}
	return ""
}
