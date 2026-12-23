package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"tunedeck/server/internal/model"
)

// DatasetSourceRepo 抽象样本原文指纹溯源表的读写，生产使用 PostgreSQL，单测可注入内存实现。
type DatasetSourceRepo interface {
	BatchInsert(ctx context.Context, records []model.DatasetSampleSource) error
	FindExistingSourceHashes(ctx context.Context, userID int64, stage string, hashes []string) (map[string]struct{}, error)
	ListByDatasetIDs(ctx context.Context, userID int64, datasetIDs []string) (map[string]map[int]model.DatasetSampleSource, error)
}

// datasetStageFromFormat 将数据集存储格式映射为训练阶段（text -> pt，其余对话/指令格式 -> sft）。
func datasetStageFromFormat(format string) string {
	if strings.EqualFold(strings.TrimSpace(format), "text") {
		return "pt"
	}
	return "sft"
}

// computeSampleHash 计算单行归一化 JSONL 样本的 SHA-256 十六进制指纹。
func computeSampleHash(compactJSON []byte) string {
	sum := sha256.Sum256(compactJSON)
	return hex.EncodeToString(sum[:])
}

// chunkSourceHash 返回切片稳定的原文指纹（优先复用已算好的 SourceHash，兼容旧断点文件按需补算）。
func chunkSourceHash(ch SourceChunk) string {
	if h := strings.TrimSpace(ch.SourceHash); h != "" {
		return h
	}
	return computeChunkSourceHash(ch.Kind, ch.Content)
}

// computeChunkSourceHash 对原始切片正文做归一化后计算 SHA-256 内容指纹。
// 关键设计：
// 1. 剥离系统注入的首行路径头（// file: / # file: / # web:），这样同一份文本即使改名或换目录重复上传也能命中同一指纹；
// 2. 统一换行符、去除行尾空白并折叠连续空行，避免 Windows/Linux 换行或格式微调导致误判为新内容；
// 3. Git Commit 片段自带 Commit Hash 与 Unified Diff，跨分支/跨区间重复拉取时天然稳定命中。
func computeChunkSourceHash(kind, content string) string {
	normalized := normalizeChunkBodyForHash(kind, content)
	if normalized == "" {
		normalized = normalizeTextLines(content)
	}
	prefix := "doc\n"
	if strings.EqualFold(strings.TrimSpace(kind), "commit") {
		prefix = "commit\n"
	}
	sum := sha256.Sum256([]byte(prefix + normalized))
	return hex.EncodeToString(sum[:])
}

func normalizeChunkBodyForHash(kind, content string) string {
	clean := normalizeTextLines(content)
	if clean == "" {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(kind), "commit") {
		return clean
	}
	if firstLine, rest, ok := strings.Cut(clean, "\n"); ok {
		if isSyntheticChunkHeader(firstLine) {
			return strings.TrimSpace(rest)
		}
	}
	return clean
}

func isSyntheticChunkHeader(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "// file: ") ||
		strings.HasPrefix(trimmed, "# file: ") ||
		strings.HasPrefix(trimmed, "# web: ")
}

func normalizeTextLines(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")

	var (
		b          strings.Builder
		blankRun   int
		wroteFirst bool
	)
	for _, line := range lines {
		trimmedRight := strings.TrimRight(line, " \t")
		if strings.TrimSpace(trimmedRight) == "" {
			if !wroteFirst {
				continue
			}
			blankRun++
			if blankRun > 1 {
				continue
			}
			b.WriteByte('\n')
			continue
		}
		blankRun = 0
		if wroteFirst {
			b.WriteByte('\n')
		}
		b.WriteString(trimmedRight)
		wroteFirst = true
	}
	return strings.TrimSpace(b.String())
}

// collectChunkSourceHashes 提取切片列表中的非空原文指纹（去重后用于数据库批量查重）。
func collectChunkSourceHashes(chunks []SourceChunk) []string {
	seen := make(map[string]struct{}, len(chunks))
	out := make([]string, 0, len(chunks))
	for _, ch := range chunks {
		h := chunkSourceHash(ch)
		if h == "" {
			continue
		}
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}

// filterDuplicateChunks 过滤两类重复切片：
// 1. 已存在于当前用户历史同阶段数据集中的原文切片（existing）；
// 2. 本次上传批次内部完全重复的切片（防止同一批里放了两份一样的文件重复消耗 AI Token）。
func filterDuplicateChunks(chunks []SourceChunk, existing map[string]struct{}) (fresh []SourceChunk, skipped int) {
	fresh = make([]SourceChunk, 0, len(chunks))
	seenInBatch := make(map[string]struct{}, len(chunks))
	for _, ch := range chunks {
		h := chunkSourceHash(ch)
		if h != "" {
			if _, ok := existing[h]; ok {
				skipped++
				continue
			}
			if _, ok := seenInBatch[h]; ok {
				skipped++
				continue
			}
			seenInBatch[h] = struct{}{}
			ch.SourceHash = h
		}
		fresh = append(fresh, ch)
	}
	return fresh, skipped
}
