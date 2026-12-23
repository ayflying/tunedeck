package service

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gogf/gf/v2/errors/gerror"

	"tunedeck/server/internal/model"
)

// ingestCheckpointManifest 保存免 AI 直接归一化标准 SFT 文件的磁盘元数据（便于排队与断点恢复）。
type ingestDirectMeta struct {
	Format  string            `json:"format"`
	Count   int               `json:"count"`
	Preview []json.RawMessage `json:"preview"`
}

// saveIngestChunks 将原始切片列表写入任务断点目录，支持服务重启后无缝恢复排队与续跑。
func saveIngestChunks(workDir string, chunks []SourceChunk) error {
	if err := os.MkdirAll(filepath.Join(workDir, "results"), 0o755); err != nil {
		return gerror.Wrap(err, "创建切片断点目录失败")
	}
	raw, err := json.Marshal(chunks)
	if err != nil {
		return gerror.Wrap(err, "序列化切片数据失败")
	}
	return writeFileAtomic(filepath.Join(workDir, "chunks.json"), raw)
}

// loadIngestChunks 从任务断点目录恢复原始切片列表。
func loadIngestChunks(workDir string) ([]SourceChunk, error) {
	raw, err := os.ReadFile(filepath.Join(workDir, "chunks.json"))
	if err != nil {
		return nil, gerror.Wrap(err, "读取切片断点文件失败（原始切片可能已被清理）")
	}
	var chunks []SourceChunk
	if err = json.Unmarshal(raw, &chunks); err != nil {
		return nil, gerror.Wrap(err, "解析切片断点文件失败")
	}
	return chunks, nil
}

// saveIngestDirectCache 保存免 AI 直入的标准 SFT 文件内容、元数据与行级原文指纹（支持重启后完整入库）。
func saveIngestDirectCache(
	workDir string,
	norm []byte,
	format string,
	count int,
	preview []json.RawMessage,
	sources []model.DatasetSampleSource,
) error {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return gerror.Wrap(err, "创建标准数据断点目录失败")
	}
	if err := writeFileAtomic(filepath.Join(workDir, "direct.jsonl"), norm); err != nil {
		return err
	}
	metaRaw, err := json.Marshal(ingestDirectMeta{
		Format:  format,
		Count:   count,
		Preview: preview,
	})
	if err != nil {
		return gerror.Wrap(err, "序列化标准数据元信息失败")
	}
	if err = writeFileAtomic(filepath.Join(workDir, "direct_meta.json"), metaRaw); err != nil {
		return err
	}
	if len(sources) > 0 {
		srcRaw, err := json.Marshal(sources)
		if err != nil {
			return gerror.Wrap(err, "序列化样本原文指纹失败")
		}
		if err = writeFileAtomic(filepath.Join(workDir, "direct_sources.json"), srcRaw); err != nil {
			return err
		}
	}
	return nil
}

// loadIngestDirectCache 尝试加载免 AI 直入的标准 SFT 缓存及可选行级原文指纹；不存在时返回 ok=false。
func loadIngestDirectCache(workDir string) ([]byte, string, int, []json.RawMessage, []model.DatasetSampleSource, bool) {
	metaRaw, err := os.ReadFile(filepath.Join(workDir, "direct_meta.json"))
	if err != nil {
		return nil, "", 0, nil, nil, false
	}
	var meta ingestDirectMeta
	if err = json.Unmarshal(metaRaw, &meta); err != nil {
		return nil, "", 0, nil, nil, false
	}
	norm, err := os.ReadFile(filepath.Join(workDir, "direct.jsonl"))
	if err != nil {
		return nil, "", 0, nil, nil, false
	}
	var sources []model.DatasetSampleSource
	if srcRaw, readErr := os.ReadFile(filepath.Join(workDir, "direct_sources.json")); readErr == nil {
		_ = json.Unmarshal(srcRaw, &sources)
	}
	return norm, meta.Format, meta.Count, meta.Preview, sources, true
}

// saveChunkResult 将单个已完成切片的 SFT 样本原子落盘，容器重启后跳过该切片避免重复消耗 Token。
func saveChunkResult(workDir string, chunkIndex int, samples []json.RawMessage) error {
	if workDir == "" {
		return nil
	}
	resDir := filepath.Join(workDir, "results")
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(samples)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(resDir, fmt.Sprintf("%d.json", chunkIndex)), raw)
}

// loadChunkResults 恢复断点目录中所有已完成的切片结果（key 为切片序号）。
func loadChunkResults(workDir string) map[int][]json.RawMessage {
	done := make(map[int][]json.RawMessage)
	if workDir == "" {
		return done
	}
	resDir := filepath.Join(workDir, "results")
	entries, err := os.ReadDir(resDir)
	if err != nil {
		return done
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		idxStr := strings.TrimSuffix(entry.Name(), ".json")
		idx, parseErr := strconv.Atoi(idxStr)
		if parseErr != nil || idx < 0 {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(resDir, entry.Name()))
		if readErr != nil {
			continue
		}
		var samples []json.RawMessage
		if jsonErr := json.Unmarshal(raw, &samples); jsonErr != nil {
			continue
		}
		done[idx] = samples
	}
	return done
}

// writeFileAtomic 先写临时文件再原子重命名，防止容器强制重启留下半截损坏的 JSON。
func writeFileAtomic(targetPath string, content []byte) error {
	tmpPath := targetPath + ".tmp"
	if err := os.WriteFile(tmpPath, content, 0o644); err != nil {
		return gerror.Wrapf(err, "写入断点临时文件失败: %s", targetPath)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return gerror.Wrapf(err, "提交断点文件失败: %s", targetPath)
	}
	return nil
}
