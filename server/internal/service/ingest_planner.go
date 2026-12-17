package service

import (
	"math"
	"strings"
)

const (
	// 对于大体积代码/文档仓库，非 Commit 来源的 SFT 默认精选 200 块（约 400 条核心样本，耗时约 6 分钟），
	// 既能充分覆盖各业务模块，又防止数万切片误触发十几个小时的 AI 全量调用。
	defaultRecommendedSftChunks = 200
)

// splitChunksForDualMode 按内容性质自动拆分适合 PT 与 SFT 的切片池：
// - PT 池：所有非 Commit 的原始源码、文档、网页片段（若全部是 Commit 则兜底复用全部）；
// - SFT 池：若存在 Git Commit 提交历史，则 SFT 池专取高质量 Commit 片段（避免对静态源码硬编问答），否则复用全部源码/文档片段。
func splitChunksForDualMode(chunks []SourceChunk) (ptChunks []SourceChunk, sftPool []SourceChunk) {
	if len(chunks) == 0 {
		return nil, nil
	}
	nonCommit := make([]SourceChunk, 0, len(chunks))
	commits := make([]SourceChunk, 0)
	for _, ch := range chunks {
		if ch.Kind == "commit" {
			commits = append(commits, ch)
		} else {
			nonCommit = append(nonCommit, ch)
		}
	}
	if len(nonCommit) > 0 {
		ptChunks = nonCommit
	} else {
		ptChunks = chunks
	}
	if len(commits) > 0 {
		sftPool = commits
	} else {
		sftPool = nonCommit
	}
	return ptChunks, sftPool
}

// selectRepresentativeSFTChunks 在设置切片上限时，跨模块均匀精选最具代表性的切片：
// 优先覆盖提交记录、README/架构文档与不同源码文件的首块，避免只截取字母序最靠前的单一目录。
func selectRepresentativeSFTChunks(pool []SourceChunk, limit int) []SourceChunk {
	if limit <= 0 || limit >= len(pool) {
		out := make([]SourceChunk, len(pool))
		copy(out, pool)
		return out
	}

	primary := make([]SourceChunk, 0, len(pool))
	secondary := make([]SourceChunk, 0, len(pool))
	for _, ch := range pool {
		isFirstPart := !strings.Contains(ch.Content, " (part ") || strings.Contains(ch.Content, " (part 1/")
		if ch.Kind == "commit" || ch.Kind == "markdown" || (ch.Kind == "code" && isFirstPart) {
			primary = append(primary, ch)
		} else {
			secondary = append(secondary, ch)
		}
	}

	picked := sampleEvenly(primary, limit)
	if len(picked) < limit && len(secondary) > 0 {
		picked = append(picked, sampleEvenly(secondary, limit-len(picked))...)
	}
	return picked
}

// sampleEvenly 在有序切片中按等步长均匀抽样，确保覆盖全仓库不同目录与模块。
func sampleEvenly(items []SourceChunk, n int) []SourceChunk {
	if n <= 0 || len(items) == 0 {
		return nil
	}
	if n >= len(items) {
		out := make([]SourceChunk, len(items))
		copy(out, items)
		return out
	}
	out := make([]SourceChunk, 0, n)
	step := float64(len(items)) / float64(n)
	for i := 0; i < n; i++ {
		idx := int(math.Floor(float64(i) * step))
		if idx >= len(items) {
			idx = len(items) - 1
		}
		out = append(out, items[idx])
	}
	return out
}

// canUseBothMode 判断当前采集内容是否支持同时拆分为 PT + SFT 双数据集。
func canUseBothMode(chunks []SourceChunk, commitCount int, isDirectStandard bool) bool {
	if isDirectStandard || len(chunks) < 2 {
		return false
	}
	if commitCount > 0 && commitCount < len(chunks) {
		return true
	}
	return commitCount == 0
}

// computeDefaultSftMaxChunks 计算推荐的默认 SFT 最大切片数（0 表示全量处理无需限额）。
func computeDefaultSftMaxChunks(stage string, sftPool []SourceChunk, commitCount int, useAI, isDirectStandard bool) int {
	if stage == "pt" || isDirectStandard {
		return 0
	}
	if commitCount > 0 {
		// Git 提交记录本身已在采集阶段按 gitMaxCommits（默认 200）控量，直接全量处理即可。
		return 0
	}
	if !useAI {
		return 0
	}
	if len(sftPool) > defaultRecommendedSftChunks {
		return defaultRecommendedSftChunks
	}
	return 0
}

// estimateConvertAISeconds 按 3 并发实测吞吐（约 1.8 秒/切片）预估 AI 改写耗时（秒）。
func estimateConvertAISeconds(aiCalls int) int {
	if aiCalls <= 0 {
		return 0
	}
	return int(math.Ceil(float64(aiCalls) * 1.8))
}
