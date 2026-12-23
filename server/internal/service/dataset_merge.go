package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

// MergeDatasetsInput 表示将当前用户的多份同阶段数据集合并为一份新数据集的输入参数。
type MergeDatasetsInput struct {
	Name          string
	DatasetIDs    []string
	Deduplicate   bool
	DeleteSources bool
}

// MergeDatasetsResult 返回合并后的新数据集与本次去重剔除的重复样本条数。
type MergeDatasetsResult struct {
	Dataset           *model.Dataset
	RemovedDuplicates int
}

// MergeForUser 将用户勾选的多份同阶段数据集（全 PT 或全 SFT）合并为一份全新数据集：
// - PT（text）与 PT 合并后保持 text 格式；
// - SFT（messages / sharegpt / alpaca）合并时，若来源格式一致则原样保留，若混合多种 SFT 格式则自动统一归一化为标准 messages；
// - 开启去重时优先按原文切片指纹（source_hash）分组消重（保留最新数据集为该切片生成的整组互补问答，消掉不同数据集里 AI 润色后的同义重复），
//   无原文指纹的旧数据或直传 JSONL 自动回退为归一化样本哈希精确去重；
// - 合并后的新数据集完整继承保留行的原文指纹，即便随后删除原数据集也不会丢失溯源链。
func (s *DatasetService) MergeForUser(ctx context.Context, userID int64, in MergeDatasetsInput) (*MergeDatasetsResult, error) {
	ids := dedupeNonEmptyStrings(in.DatasetIDs)
	if len(ids) < 2 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "请至少选择 2 个数据集进行合并")
	}

	sources := make([]*model.Dataset, 0, len(ids))
	for _, id := range ids {
		ds, err := s.GetForUser(ctx, userID, id)
		if err != nil {
			return nil, err
		}
		sources = append(sources, ds)
	}

	// 校验所有待合并数据集必须属于同一训练阶段（PT 与 SFT 格式不兼容，不能混并）。
	firstIsPT := sources[0].Format == "text"
	sameFormat := true
	for _, ds := range sources[1:] {
		if (ds.Format == "text") != firstIsPT {
			return nil, gerror.NewCode(
				gcode.CodeInvalidParameter,
				"不能将 PT（纯文本 text）与 SFT（对话/指令）数据集混在一起合并，请仅勾选同阶段数据集",
			)
		}
		if ds.Format != sources[0].Format {
			sameFormat = false
		}
	}

	targetFormat := sources[0].Format
	convertToMessages := false
	if !firstIsPT && !sameFormat {
		targetFormat = "messages"
		convertToMessages = true
	}

	// 加载源数据集的样本原文指纹映射；若表查询异常则记日志并优雅回退到样本内容精确去重。
	var sourceMap map[string]map[int]model.DatasetSampleSource
	if s.sourceRepo != nil {
		loaded, loadErr := s.sourceRepo.ListByDatasetIDs(ctx, userID, ids)
		if loadErr != nil {
			g.Log().Warningf(ctx, "读取待合并数据集原文指纹失败（将降级为样本内容精确去重）: %v", loadErr)
		} else {
			sourceMap = loaded
		}
	}

	mergedBytes, count, removedDuplicates, preview, mergedSources, err := mergeDatasetFiles(
		s.cfg.DataDir,
		sources,
		targetFormat,
		convertToMessages,
		in.Deduplicate,
		sourceMap,
	)
	if err != nil {
		return nil, err
	}

	if count == 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "合并后没有有效样本，请检查源数据集内容")
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = fmt.Sprintf("合并数据集-%s", time.Now().Format("0102-1504"))
	}
	filename := sanitizeOutputFilename(name) + ".jsonl"

	merged, err := s.SaveNormalizedWithSources(
		ctx, userID, name, filename, targetFormat, mergedBytes, count, preview, mergedSources,
	)
	if err != nil {
		return nil, err
	}

	// 仅在新数据集及继承后的指纹安全落盘入库后，才按用户选项清理原零碎数据集，避免数据或溯源丢失。
	if in.DeleteSources {
		for _, src := range sources {
			if delErr := s.DeleteForUser(ctx, userID, src.ID); delErr != nil {
				g.Log().Warningf(ctx, "合并后清理源数据集 %s 失败: %v", src.ID, delErr)
			}
		}
	}
	return &MergeDatasetsResult{
		Dataset:           merged,
		RemovedDuplicates: removedDuplicates,
	}, nil
}

// mergeDatasetFiles 读取多份源数据集 JSONL 并执行规范化与去重，返回合并后的字节流、保留条数、去重条数、预览和继承后的指纹列表。
func mergeDatasetFiles(
	dataDir string,
	sources []*model.Dataset,
	targetFormat string,
	convertToMessages bool,
	deduplicate bool,
	sourceMap map[string]map[int]model.DatasetSampleSource,
) ([]byte, int, int, []json.RawMessage, []model.DatasetSampleSource, error) {
	ordered := make([]*model.Dataset, len(sources))
	copy(ordered, sources)
	if deduplicate {
		// 去重时优先保留最新创建的数据集（同一原文切片命中多份数据集时，以最新一版问答为准）。
		sort.SliceStable(ordered, func(i, j int) bool {
			return ordered[i].CreatedAt.After(ordered[j].CreatedAt)
		})
	}

	var (
		outBuf            bytes.Buffer
		preview           = make([]json.RawMessage, 0, 3)
		mergedSources     = make([]model.DatasetSampleSource, 0)
		seenSourceOwner   = make(map[string]string)   // source_hash -> 首个占用的最新 dataset_id
		seenSampleHash    = make(map[string]struct{}) // 归一化样本内容哈希精确去重
		targetStage       = datasetStageFromFormat(targetFormat)
		count             int
		removedDuplicates int
	)

	for _, ds := range ordered {
		absPath, err := safeJoin(dataDir, ds.RelPath)
		if err != nil {
			return nil, 0, 0, nil, nil, err
		}
		f, err := os.Open(absPath)
		if err != nil {
			return nil, 0, 0, nil, nil, gerror.Wrapf(err, "读取源数据集「%s」失败", ds.Name)
		}

		byLine := sourceMap[ds.ID]
		scanner := bufio.NewScanner(f)
		// 单条长文本/代码样本可能较大，放宽单行缓冲至 16MB。
		scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		lineNo := 0
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			curLineNo := lineNo
			lineNo++

			var normalizedLine []byte
			if convertToMessages && ds.Format != "messages" {
				conv, ok := convertSFTLineToMessages(line, ds.Format)
				if !ok {
					continue
				}
				normalizedLine = conv
			} else {
				var compact bytes.Buffer
				if err = json.Compact(&compact, line); err != nil {
					continue
				}
				normalizedLine = compact.Bytes()
			}

			meta, hasMeta := byLine[curLineNo]
			sampleHash := computeSampleHash(normalizedLine)

			if deduplicate {
				// 1. 原文指纹分组去重：同一原文切片只保留最新一份数据集生成的整组问答（不误删同切片的互补多条样本）。
				if hasMeta && meta.SourceHash != "" {
					if ownerDS, exists := seenSourceOwner[meta.SourceHash]; exists && ownerDS != ds.ID {
						removedDuplicates++
						continue
					} else if !exists {
						seenSourceOwner[meta.SourceHash] = ds.ID
					}
				}
				// 2. 样本内容精确去重：兜底老数据集、手动上传 JSONL 以及同数据集内完全相同的行。
				if _, exists := seenSampleHash[sampleHash]; exists {
					removedDuplicates++
					continue
				}
				seenSampleHash[sampleHash] = struct{}{}
			}

			outBuf.Write(normalizedLine)
			outBuf.WriteByte('\n')
			if hasMeta && meta.SourceHash != "" {
				mergedSources = append(mergedSources, model.DatasetSampleSource{
					LineNo:     count,
					Stage:      targetStage,
					SourceHash: meta.SourceHash,
					SampleHash: sampleHash,
					SourcePath: meta.SourcePath,
				})
			}
			count++
			if len(preview) < 3 {
				cp := append([]byte(nil), normalizedLine...)
				preview = append(preview, json.RawMessage(cp))
			}
		}
		scanErr := scanner.Err()
		_ = f.Close()
		if scanErr != nil {
			return nil, 0, 0, nil, nil, gerror.Wrapf(scanErr, "解析源数据集「%s」失败", ds.Name)
		}
	}

	return outBuf.Bytes(), count, removedDuplicates, preview, mergedSources, nil
}

// ResolveDownloadFile 安全定位当前用户指定数据集的磁盘 JSONL 文件路径与导出文件名。
func (s *DatasetService) ResolveDownloadFile(ctx context.Context, userID int64, id string) (string, string, error) {
	ds, err := s.GetForUser(ctx, userID, id)
	if err != nil {
		return "", "", err
	}
	absPath, err := safeJoin(s.cfg.DataDir, ds.RelPath)
	if err != nil {
		return "", "", gerror.NewCode(gcode.CodeInvalidParameter, "非法数据集路径")
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		return "", "", gerror.NewCode(gcode.CodeNotFound, "数据集文件不存在")
	}
	downloadName := sanitizeOutputFilename(ds.Name) + ".jsonl"
	return absPath, downloadName, nil
}

// convertSFTLineToMessages 将 alpaca 或 sharegpt 格式的单行 SFT 样本统一转为标准 messages JSON，
// 以便不同来源的 SFT 数据集能够无缝合并与去重。
func convertSFTLineToMessages(raw []byte, srcFormat string) ([]byte, bool) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, false
	}

	var msgs []ChatMessage
	switch srcFormat {
	case "sharegpt":
		convs, ok := obj["conversations"].([]any)
		if !ok || len(convs) == 0 {
			return nil, false
		}
		for _, item := range convs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["from"])))
			content := strings.TrimSpace(fmt.Sprint(m["value"]))
			if content == "" || content == "<nil>" {
				continue
			}
			switch role {
			case "system":
				role = "system"
			case "human", "user":
				role = "user"
			case "gpt", "assistant", "model":
				role = "assistant"
			default:
				continue
			}
			msgs = append(msgs, ChatMessage{Role: role, Content: content})
		}
	case "alpaca":
		if sys, ok := obj["system"].(string); ok && strings.TrimSpace(sys) != "" {
			msgs = append(msgs, ChatMessage{Role: "system", Content: strings.TrimSpace(sys)})
		}
		inst, _ := obj["instruction"].(string)
		inp, _ := obj["input"].(string)
		out, _ := obj["output"].(string)
		userText := strings.TrimSpace(inst)
		if extra := strings.TrimSpace(inp); extra != "" {
			if userText != "" {
				userText += "\n" + extra
			} else {
				userText = extra
			}
		}
		outText := strings.TrimSpace(out)
		if userText == "" || outText == "" {
			return nil, false
		}
		msgs = append(msgs,
			ChatMessage{Role: "user", Content: userText},
			ChatMessage{Role: "assistant", Content: outText},
		)
	default:
		if _, ok := obj["messages"]; !ok {
			return nil, false
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return nil, false
		}
		return compact.Bytes(), true
	}

	if len(msgs) == 0 {
		return nil, false
	}
	encoded, err := json.Marshal(map[string]any{"messages": msgs})
	if err != nil {
		return nil, false
	}
	return encoded, true
}

func dedupeNonEmptyStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
