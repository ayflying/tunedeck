package service

import (
	"fmt"
	"strings"
)

const (
	// 5200 字符约等于 150~220 行代码，既保留完整类/模块上下文，又能将大仓库切片数降低近一半。
	defaultChunkTargetChars = 5200
)

// SourceChunk 表示切分后的单个可训练/可合成文本块，保留来源路径上下文与归一化原文指纹。
type SourceChunk struct {
	Index      int    `json:"index"`
	SourcePath string `json:"sourcePath"`
	Kind       string `json:"kind"`
	Content    string `json:"content"`
	SourceHash string `json:"sourceHash,omitempty"`
}

// buildSourceChunks 将采集文档全量按换行边界切分为适合 PT 训练或 AI SFT 合成的片段。
// 不再硬截断切片数，确保大型代码仓库完整纳入；若用户想控 AI Token 预算，在转换阶段按 maxChunks 可选限流。
func buildSourceChunks(docs []SourceDoc, targetChars int) []SourceChunk {
	if targetChars <= 400 {
		targetChars = defaultChunkTargetChars
	}
	chunks := make([]SourceChunk, 0, len(docs))

	for _, doc := range docs {
		// Git 提交记录本身已是高度凝练的“需求 + Diff”单元，尽量保持完整单块不拆碎。
		if doc.Kind == "commit" {
			content := strings.TrimSpace(truncateText(doc.Content, 6000))
			chunks = append(chunks, SourceChunk{
				Index:      len(chunks),
				SourcePath: doc.Path,
				Kind:       doc.Kind,
				Content:    content,
				SourceHash: computeChunkSourceHash(doc.Kind, content),
			})
			continue
		}
		header := formatSourceHeader(doc)
		bodyParts := splitByLinesWithBudget(doc.Content, targetChars)
		for partIdx, part := range bodyParts {
			text := header + "\n" + part
			if len(bodyParts) > 1 {
				text = fmt.Sprintf("%s (part %d/%d)\n%s", header, partIdx+1, len(bodyParts), part)
			}
			content := strings.TrimSpace(text)
			chunks = append(chunks, SourceChunk{
				Index:      len(chunks),
				SourcePath: doc.Path,
				Kind:       doc.Kind,
				Content:    content,
				SourceHash: computeChunkSourceHash(doc.Kind, content),
			})
		}
	}
	return chunks
}

// applyChunkLimit 按用户可选上限截取前 N 个切片；maxChunks <= 0 表示不限制、处理全部切片。
func applyChunkLimit(chunks []SourceChunk, maxChunks int) []SourceChunk {
	if maxChunks <= 0 || maxChunks >= len(chunks) {
		return chunks
	}
	out := make([]SourceChunk, maxChunks)
	copy(out, chunks[:maxChunks])
	return out
}

func formatSourceHeader(doc SourceDoc) string {
	if doc.Kind == "code" {
		return "// file: " + doc.Path
	}
	if doc.Kind == "web" {
		return "# web: " + doc.Path
	}
	return "# file: " + doc.Path
}

func splitByLinesWithBudget(text string, budget int) []string {
	if len([]rune(text)) <= budget {
		return []string{text}
	}

	lines := strings.Split(text, "\n")
	var (
		parts   []string
		cur     strings.Builder
		curSize int
	)

	flush := func() {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			parts = append(parts, s)
		}
		cur.Reset()
		curSize = 0
	}

	for _, line := range lines {
		lineRunes := []rune(line)
		// 单行超长（如压缩 JSON）按字符硬切，防止撑爆模型上下文。
		if len(lineRunes) > budget {
			if curSize > 0 {
				flush()
			}
			for start := 0; start < len(lineRunes); start += budget {
				end := start + budget
				if end > len(lineRunes) {
					end = len(lineRunes)
				}
				parts = append(parts, string(lineRunes[start:end]))
			}
			continue
		}

		if curSize > 0 && curSize+len(lineRunes)+1 > budget {
			flush()
		}
		if curSize > 0 {
			cur.WriteByte('\n')
			curSize++
		}
		cur.WriteString(line)
		curSize += len(lineRunes)
	}
	flush()
	return parts
}
