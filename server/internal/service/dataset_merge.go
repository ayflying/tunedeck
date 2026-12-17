package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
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

// MergeForUser 将用户勾选的多份同阶段数据集（全 PT 或全 SFT）合并为一份全新数据集：
// - PT（text）与 PT 合并后保持 text 格式；
// - SFT（messages / sharegpt / alpaca）合并时，若来源格式一致则原样保留，若混合多种 SFT 格式则自动统一归一化为标准 messages；
// - 支持按样本内容精确去重，以及合并成功后自动清理原零碎数据集。
func (s *DatasetService) MergeForUser(ctx context.Context, userID int64, in MergeDatasetsInput) (*model.Dataset, error) {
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

	var (
		outBuf   bytes.Buffer
		preview  = make([]json.RawMessage, 0, 3)
		seenHash = make(map[[32]byte]struct{})
		count    int
	)

	for _, ds := range sources {
		absPath, err := safeJoin(s.cfg.DataDir, ds.RelPath)
		if err != nil {
			return nil, err
		}
		f, err := os.Open(absPath)
		if err != nil {
			return nil, gerror.Wrapf(err, "读取源数据集「%s」失败", ds.Name)
		}

		scanner := bufio.NewScanner(f)
		// 单条长文本/代码样本可能较大，放宽单行缓冲至 16MB。
		scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}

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

			if in.Deduplicate {
				sum := sha256.Sum256(normalizedLine)
				if _, exists := seenHash[sum]; exists {
					continue
				}
				seenHash[sum] = struct{}{}
			}

			outBuf.Write(normalizedLine)
			outBuf.WriteByte('\n')
			count++
			if len(preview) < 3 {
				cp := append([]byte(nil), normalizedLine...)
				preview = append(preview, json.RawMessage(cp))
			}
		}
		scanErr := scanner.Err()
		_ = f.Close()
		if scanErr != nil {
			return nil, gerror.Wrapf(scanErr, "解析源数据集「%s」失败", ds.Name)
		}
	}

	if count == 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "合并后没有有效样本，请检查源数据集内容")
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = fmt.Sprintf("合并数据集-%s", time.Now().Format("0102-1504"))
	}
	filename := sanitizeOutputFilename(name) + ".jsonl"

	merged, err := s.SaveNormalized(ctx, userID, name, filename, targetFormat, outBuf.Bytes(), count, preview)
	if err != nil {
		return nil, err
	}

	// 仅在新数据集安全落盘并入库后，才按用户选项清理原零碎数据集，避免数据丢失。
	if in.DeleteSources {
		for _, src := range sources {
			if delErr := s.DeleteForUser(ctx, userID, src.ID); delErr != nil {
				g.Log().Warningf(ctx, "合并后清理源数据集 %s 失败: %v", src.ID, delErr)
			}
		}
	}
	return merged, nil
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
