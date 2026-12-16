package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/google/uuid"
)

// AnalyzeIngestInput 表示一次智能资料分析的输入参数（支持文件/ZIP、Git 仓库、网页链接三类来源）。
type AnalyzeIngestInput struct {
	Name        string
	SourceType  string // files / git / urls
	Instruction string
	GitURL      string
	GitBranch   string
	GitUsername string
	GitPassword string
	GitToken    string
	WebURLs     string
	Files       []UploadedSourceFile
}

// IngestAnalysisView 返回给前端的 AI 识别结果与试转预览，允许用户手动纠正后再全量生成。
type IngestAnalysisView struct {
	SessionID        string            `json:"sessionId"`
	Name             string            `json:"name"`
	SourceType       string            `json:"sourceType"`
	SourceLabel      string            `json:"sourceLabel"`
	TotalFiles       int               `json:"totalFiles"`
	SkippedFiles     int               `json:"skippedFiles"`
	TotalChars       int               `json:"totalChars"`
	TotalChunks      int               `json:"totalChunks"`
	SamplePaths      []string          `json:"samplePaths"`
	DominantKind     string            `json:"dominantKind"`
	AIUsed           bool              `json:"aiUsed"`
	RecommendedStage string            `json:"recommendedStage"` // sft / pt
	Reason           string            `json:"reason"`
	SystemPrompt     string            `json:"systemPrompt"`
	Instruction      string            `json:"instruction"`
	EstimatedSamples int               `json:"estimatedSamples"`
	PreviewSamples   []json.RawMessage `json:"previewSamples"`
	PreviewWarning   string            `json:"previewWarning,omitempty"`
}

// RePreviewInput 表示用户在界面上手动纠正模式、修改提示词或说明后重新试转预览的参数。
type RePreviewInput struct {
	Stage        string
	Instruction  string
	SystemPrompt string
}

// StartConvertInput 表示用户确认方案后发起全量转换的参数。
type StartConvertInput struct {
	Name         string
	Stage        string
	Instruction  string
	SystemPrompt string
}

// IngestTaskSnapshot 描述一个异步资料格式化任务的实时进度与日志。
type IngestTaskSnapshot struct {
	ID               string   `json:"id"`
	SessionID        string   `json:"sessionId"`
	Name             string   `json:"name"`
	SourceType       string   `json:"sourceType"`
	Stage            string   `json:"stage"`
	Format           string   `json:"format"`
	Status           string   `json:"status"` // running / succeeded / failed / cancelled
	ProcessedChunks  int      `json:"processedChunks"`
	TotalChunks      int      `json:"totalChunks"`
	GeneratedSamples int      `json:"generatedSamples"`
	Progress         float64  `json:"progress"`
	DatasetID        string   `json:"datasetId"`
	DatasetName      string   `json:"datasetName"`
	ErrorMessage     string   `json:"errorMessage"`
	Logs             []string `json:"logs"`
	CreatedAt        string   `json:"createdAt"`
	FinishedAt       *string  `json:"finishedAt"`
}

type ingestSession struct {
	ID          string
	UserID      int64
	Name        string
	SourceType  string
	SourceLabel string
	Summary     *CollectSummary
	Chunks      []SourceChunk
	Instruction string
	SystemPrompt string
	Stage       string
	CreatedAt   time.Time
}

type ingestTaskState struct {
	userID   int64
	cancel   context.CancelFunc
	mu       sync.Mutex
	snapshot IngestTaskSnapshot
}

func (t *ingestTaskState) getSnapshot() IngestTaskSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	cp := t.snapshot
	cp.Logs = append([]string(nil), t.snapshot.Logs...)
	return cp
}

func (t *ingestTaskState) appendLog(msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	t.snapshot.Logs = append(t.snapshot.Logs, line)
	if len(t.snapshot.Logs) > 80 {
		t.snapshot.Logs = t.snapshot.Logs[len(t.snapshot.Logs)-80:]
	}
}

// IngestService 负责多来源资料采集、AI 智能分类推荐、试转预览以及后台异步全量入库。
// 所有会话与转换任务严格按 user_id 隔离。
type IngestService struct {
	datasets *DatasetService
	ai       *AIService
	webCli   *http.Client

	mu        sync.RWMutex
	sessions  map[string]*ingestSession
	tasks     map[string]*ingestTaskState
	taskOrder []string
}

func NewIngestService(datasets *DatasetService, ai *AIService) *IngestService {
	return &IngestService{
		datasets: datasets,
		ai:       ai,
		webCli:   &http.Client{Timeout: 30 * time.Second},
		sessions: make(map[string]*ingestSession),
		tasks:    make(map[string]*ingestTaskState),
	}
}

// Analyze 采集用户资料（文件/ZIP/Git/网页），结合用户说明调用 AI 推荐训练模式并试转 3 条预览。
func (s *IngestService) Analyze(ctx context.Context, userID int64, in AnalyzeIngestInput) (*IngestAnalysisView, error) {
	srcType := strings.ToLower(strings.TrimSpace(in.SourceType))
	if srcType == "" {
		srcType = "files"
	}

	var (
		summary     *CollectSummary
		sourceLabel string
		defaultName string
		err         error
	)

	switch srcType {
	case "files":
		summary, err = collectFromUploads(in.Files)
		if err == nil && len(in.Files) > 0 {
			sourceLabel = in.Files[0].Filename
			if len(in.Files) > 1 {
				sourceLabel = fmt.Sprintf("%s 等 %d 个文件", in.Files[0].Filename, len(in.Files))
			}
			defaultName = strings.TrimSuffix(path.Base(strings.ReplaceAll(in.Files[0].Filename, "\\", "/")), path.Ext(in.Files[0].Filename))
		}
	case "git":
		summary, err = collectFromGitRepo(ctx, in.GitURL, in.GitBranch, in.GitUsername, in.GitPassword, in.GitToken)
		if err == nil {
			sourceLabel = strings.TrimSpace(in.GitURL)
			defaultName = guessRepoName(in.GitURL)
		}
	case "urls":
		summary, err = collectFromWebURLs(ctx, []string{in.WebURLs}, s.webCli)
		if err == nil {
			sourceLabel = fmt.Sprintf("%d 个网页链接", summary.TotalFiles)
			defaultName = guessWebBatchName(summary.SamplePaths)
		}
	default:
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "不支持的资料来源类型（仅支持 files / git / urls）")
	}
	if err != nil {
		return nil, err
	}

	chunks := buildSourceChunks(summary.Docs, defaultChunkTargetChars)
	if len(chunks) == 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "采集到的内容为空，无法切分")
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = defaultName
	}
	if name == "" {
		name = "智能导入数据集"
	}

	instruction := strings.TrimSpace(in.Instruction)
	stage, reason, sysPrompt, aiUsed := s.classifyWithFallback(ctx, summary, chunks, instruction)

	session := &ingestSession{
		ID:           uuid.NewString(),
		UserID:       userID,
		Name:         name,
		SourceType:   srcType,
		SourceLabel:  sourceLabel,
		Summary:      summary,
		Chunks:       chunks,
		Instruction:  instruction,
		SystemPrompt: sysPrompt,
		Stage:        stage,
		CreatedAt:    time.Now(),
	}

	s.mu.Lock()
	s.pruneExpiredSessionsLocked()
	s.sessions[session.ID] = session
	s.mu.Unlock()

	previews, warning := s.buildPreviewSamples(ctx, session, stage, instruction, sysPrompt)
	return s.toAnalysisView(session, stage, reason, sysPrompt, instruction, aiUsed, previews, warning), nil
}

// RePreview 允许用户手动纠正训练模式（SFT <-> PT）或修改要求/系统提示词，立即重新试转 3 条预览。
func (s *IngestService) RePreview(ctx context.Context, userID int64, sessionID string, in RePreviewInput) (*IngestAnalysisView, error) {
	sess, err := s.getSessionForUser(userID, sessionID)
	if err != nil {
		return nil, err
	}

	stage := normalizeStage(in.Stage, sess.Stage)
	instruction := strings.TrimSpace(in.Instruction)
	sysPrompt := strings.TrimSpace(in.SystemPrompt)
	if sysPrompt == "" {
		sysPrompt = sess.SystemPrompt
	}

	s.mu.Lock()
	sess.Stage = stage
	sess.Instruction = instruction
	sess.SystemPrompt = sysPrompt
	s.mu.Unlock()

	previews, warning := s.buildPreviewSamples(ctx, sess, stage, instruction, sysPrompt)
	reason := "已按你的手动选择调整训练模式与预览效果，确认无误后可点击开始全量生成。"
	if stage == "pt" {
		reason = "当前为 PT（增量预训练）模式：完整保留原文与文件路径头，零 Token 消耗、秒级生成。"
	}
	return s.toAnalysisView(sess, stage, reason, sysPrompt, instruction, s.ai != nil && s.ai.IsConfigured(ctx), previews, warning), nil
}

// StartConvert 按用户最终确认的模式与说明启动后台全量转换任务，完成后自动入库到「我的数据集」。
func (s *IngestService) StartConvert(ctx context.Context, userID int64, sessionID string, in StartConvertInput) (*IngestTaskSnapshot, error) {
	sess, err := s.getSessionForUser(userID, sessionID)
	if err != nil {
		return nil, err
	}

	stage := normalizeStage(in.Stage, sess.Stage)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = sess.Name
	}
	instruction := strings.TrimSpace(in.Instruction)
	if instruction == "" {
		instruction = sess.Instruction
	}
	sysPrompt := strings.TrimSpace(in.SystemPrompt)
	if sysPrompt == "" {
		sysPrompt = sess.SystemPrompt
	}

	// 如果是 SFT 且原始资料不是现成标准 JSONL，需确认已配置 AI 接口
	directNorm, directFmt, directCnt, directPreview, isDirectSFT := tryDetectDirectStandardSFT(sess.Summary.Docs, instruction)
	if stage == "sft" && !isDirectSFT && (s.ai == nil || !s.ai.IsConfigured(ctx)) {
		return nil, gerror.NewCode(
			gcode.CodeInvalidOperation,
			"当前未配置 OpenAI 兼容接口，无法将原始资料自动改写为 SFT 对话数据；请先配置 AI 接口，或切换为 PT（增量预训练）模式直接零成本生成",
		)
	}

	taskCtx, cancel := context.WithCancel(context.Background())
	taskID := uuid.NewString()
	format := "messages"
	if stage == "pt" {
		format = "text"
	} else if isDirectSFT {
		format = directFmt
	}

	state := &ingestTaskState{
		userID: userID,
		cancel: cancel,
		snapshot: IngestTaskSnapshot{
			ID:          taskID,
			SessionID:   sess.ID,
			Name:        name,
			SourceType:  sess.SourceType,
			Stage:       stage,
			Format:      format,
			Status:      "running",
			TotalChunks: len(sess.Chunks),
			CreatedAt:   time.Now().UTC().Format(time.RFC3339),
			Logs:        []string{},
		},
	}
	state.appendLog(fmt.Sprintf("已启动全量转换：目标模式=%s，共 %d 个切片", strings.ToUpper(stage), len(sess.Chunks)))

	s.mu.Lock()
	s.tasks[taskID] = state
	s.taskOrder = append(s.taskOrder, taskID)
	s.mu.Unlock()

	// 复制一份切片避免并发修改
	chunksCopy := append([]SourceChunk(nil), sess.Chunks...)
	go s.runConvertTask(taskCtx, state, userID, name, stage, instruction, sysPrompt, chunksCopy, directNorm, directFmt, directCnt, directPreview, isDirectSFT)

	snap := state.getSnapshot()
	return &snap, nil
}

// ListTasks 返回当前用户自己的全部资料转换任务（按创建时间倒序）。
func (s *IngestService) ListTasks(userID int64) []IngestTaskSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := make([]IngestTaskSnapshot, 0)
	for i := len(s.taskOrder) - 1; i >= 0; i-- {
		t := s.tasks[s.taskOrder[i]]
		if t != nil && t.userID == userID {
			list = append(list, t.getSnapshot())
		}
	}
	return list
}

// GetTask 返回当前用户指定的单个转换任务状态。
func (s *IngestService) GetTask(userID int64, taskID string) (*IngestTaskSnapshot, error) {
	s.mu.RLock()
	t := s.tasks[taskID]
	s.mu.RUnlock()
	if t == nil || t.userID != userID {
		return nil, gerror.NewCode(gcode.CodeNotFound, "转换任务不存在或无权访问")
	}
	snap := t.getSnapshot()
	return &snap, nil
}

// CancelTask 取消当前用户正在运行的转换任务。
func (s *IngestService) CancelTask(userID int64, taskID string) error {
	s.mu.RLock()
	t := s.tasks[taskID]
	s.mu.RUnlock()
	if t == nil || t.userID != userID {
		return gerror.NewCode(gcode.CodeNotFound, "转换任务不存在或无权操作")
	}
	t.cancel()
	t.appendLog("收到取消指令，正在停止转换…")
	return nil
}

func (s *IngestService) runConvertTask(
	ctx context.Context,
	state *ingestTaskState,
	userID int64,
	name, stage, instruction, sysPrompt string,
	chunks []SourceChunk,
	directNorm []byte,
	directFmt string,
	directCnt int,
	directPreview []json.RawMessage,
	isDirectSFT bool,
) {
	finishErr := func(status, msg string) {
		now := time.Now().UTC().Format(time.RFC3339)
		state.appendLog(msg)
		state.mu.Lock()
		state.snapshot.Status = status
		state.snapshot.ErrorMessage = msg
		state.snapshot.FinishedAt = &now
		state.mu.Unlock()
	}

	var (
		normalized []byte
		format     string
		count      int
		preview    []json.RawMessage
	)

	if stage == "pt" {
		format = "text"
		var buf bytes.Buffer
		preview = make([]json.RawMessage, 0, 3)
		for i, ch := range chunks {
			if ctx.Err() != nil {
				finishErr("cancelled", "转换任务已取消")
				return
			}
			lineBytes, _ := json.Marshal(map[string]string{"text": ch.Content})
			buf.Write(lineBytes)
			buf.WriteByte('\n')
			count++
			if len(preview) < 3 {
				preview = append(preview, json.RawMessage(lineBytes))
			}
			state.mu.Lock()
			state.snapshot.ProcessedChunks = i + 1
			state.snapshot.GeneratedSamples = count
			state.snapshot.Progress = float64(i+1) / float64(len(chunks)) * 95.0
			state.mu.Unlock()
		}
		normalized = buf.Bytes()
		state.appendLog(fmt.Sprintf("PT 切片完成，共生成 %d 条纯文本样本", count))
	} else if isDirectSFT {
		normalized = directNorm
		format = directFmt
		count = directCnt
		preview = directPreview
		state.mu.Lock()
		state.snapshot.ProcessedChunks = len(chunks)
		state.snapshot.GeneratedSamples = count
		state.snapshot.Progress = 95.0
		state.mu.Unlock()
		state.appendLog(fmt.Sprintf("检测到标准 %s 数据集，免 AI 直接归一化 %d 条样本", format, count))
	} else {
		format = "messages"
		samples, err := s.synthesizeAllSFT(ctx, state, chunks, instruction, sysPrompt)
		if err != nil {
			if ctx.Err() != nil {
				finishErr("cancelled", "转换任务已手动取消")
				return
			}
			finishErr("failed", err.Error())
			return
		}
		if len(samples) == 0 {
			finishErr("failed", "AI 未能从资料中生成有效问答样本，请检查 AI 接口响应或调整要求")
			return
		}
		var buf bytes.Buffer
		preview = make([]json.RawMessage, 0, 3)
		for _, item := range samples {
			buf.Write(item)
			buf.WriteByte('\n')
			if len(preview) < 3 {
				preview = append(preview, item)
			}
		}
		normalized = buf.Bytes()
		count = len(samples)
	}

	if ctx.Err() != nil {
		finishErr("cancelled", "转换任务已取消")
		return
	}

	filename := sanitizeOutputFilename(name) + ".jsonl"
	ds, err := s.datasets.SaveNormalized(context.Background(), userID, name, filename, format, normalized, count, preview)
	if err != nil {
		finishErr("failed", "保存生成的数据集失败: "+err.Error())
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	state.appendLog(fmt.Sprintf("数据集已入库：%s（%d 条 · %s）", ds.Name, ds.SampleCount, ds.Format))
	state.mu.Lock()
	state.snapshot.Status = "succeeded"
	state.snapshot.Progress = 100.0
	state.snapshot.DatasetID = ds.ID
	state.snapshot.DatasetName = ds.Name
	state.snapshot.GeneratedSamples = ds.SampleCount
	state.snapshot.FinishedAt = &now
	state.mu.Unlock()
}

// synthesizeAllSFT 使用 3 并发调用 OpenAI 兼容接口，将文本/源码切片批量合成为标准 messages 样本。
func (s *IngestService) synthesizeAllSFT(
	ctx context.Context,
	state *ingestTaskState,
	chunks []SourceChunk,
	instruction, sysPrompt string,
) ([]json.RawMessage, error) {
	const workerCount = 3
	type chunkResult struct {
		index   int
		samples []json.RawMessage
		err     error
	}

	jobs := make(chan SourceChunk)
	results := make(chan chunkResult, len(chunks))

	var wg sync.WaitGroup
	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ch := range jobs {
				if ctx.Err() != nil {
					return
				}
				items, err := s.synthesizeChunkSFT(ctx, ch, instruction, sysPrompt, 2)
				results <- chunkResult{index: ch.Index, samples: items, err: err}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for _, ch := range chunks {
			select {
			case <-ctx.Done():
				return
			case jobs <- ch:
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	ordered := make([][]json.RawMessage, len(chunks))
	var (
		processed   int
		totalSample int
		failedCount int
		lastErr     error
	)

	for res := range results {
		processed++
		if res.err != nil {
			failedCount++
			lastErr = res.err
			state.appendLog(fmt.Sprintf("切片 #%d 生成失败（已跳过）: %v", res.index+1, truncateText(res.err.Error(), 120)))
		} else {
			ordered[res.index] = res.samples
			totalSample += len(res.samples)
			if processed == 1 || processed%5 == 0 || processed == len(chunks) {
				state.appendLog(fmt.Sprintf("已完成 %d/%d 个切片，累计生成 %d 条 SFT 样本", processed, len(chunks), totalSample))
			}
		}
		state.mu.Lock()
		state.snapshot.ProcessedChunks = processed
		state.snapshot.GeneratedSamples = totalSample
		state.snapshot.Progress = float64(processed) / float64(len(chunks)) * 95.0
		state.mu.Unlock()
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	all := make([]json.RawMessage, 0, totalSample)
	for _, list := range ordered {
		all = append(all, list...)
	}
	if len(all) == 0 && lastErr != nil {
		return nil, fmt.Errorf("全部 %d 个切片合成均失败，最后错误: %v", failedCount, lastErr)
	}
	return all, nil
}

// classifyWithFallback 优先用 AI 根据用户那段话 + 内容抽样判断 SFT/PT；未配置 AI 时使用本地规则降级。
func (s *IngestService) classifyWithFallback(
	ctx context.Context,
	summary *CollectSummary,
	chunks []SourceChunk,
	instruction string,
) (stage, reason, sysPrompt string, aiUsed bool) {
	// 如果本身已经是标准对话/指令数据集且用户没要求特别改写，直接识别为 SFT 免调 AI。
	if _, fmtName, _, _, ok := tryDetectDirectStandardSFT(summary.Docs, instruction); ok {
		return "sft", fmt.Sprintf("检测到上传内容已是标准 %s 训练格式，可直接用于 SFT（指令微调），无需额外消耗 AI Token。", fmtName), "", false
	}

	if s.ai == nil || !s.ai.IsConfigured(ctx) {
		if summary.DominantKind == "code" && instruction == "" {
			return "pt", "当前未配置 AI 接口：检测到大量源码文件，默认推荐 PT（增量预训练）直接零成本切片入库；如需自动生成代码问答对（SFT），请先在上方配置 OpenAI 兼容接口。", "你是一位严谨的全栈架构师，请严格遵循项目既有编码规范与模块划分编写高质量代码。", false
		}
		return "pt", "当前未配置 AI 接口，已自动降级为 PT（增量预训练）模式直接切片；若希望 AI 结合你的要求自动整理成 SFT 问答对话，请先配置 OpenAI 兼容接口。", "你是专业的技术与业务助手，请基于给定资料给出准确、简洁、可落地的中文回答。", false
	}

	var sampleBuf strings.Builder
	for i := 0; i < len(chunks) && i < 3; i++ {
		sampleBuf.WriteString(fmt.Sprintf("\n--- 抽样片段 %d (%s) ---\n%s\n", i+1, chunks[i].SourcePath, truncateText(chunks[i].Content, 1200)))
	}

	userPrompt := fmt.Sprintf(`请分析以下用户上传的资料与目标说明，为其推荐最合适的大模型微调模式：
- 仅可二选一："sft"（监督指令/对话微调，适合按规范写代码、问答、客服、任务执行）或 "pt"（增量预训练，适合纯语料灌输、代码续写、大量原始文档先注入知识）。
- 若用户明确表达“想让模型学会按这套规范写代码 / 回答问题 / 整理成问答”，优先推荐 "sft"。
- 若用户希望原封不动灌入海量代码库/小说/文档做续写或知识注入，推荐 "pt"。

【用户的话】：%s
【文件概况】：共 %d 个有效文件，主要类型=%s，总字符数=%d，示例路径=%s
【内容抽样】：%s

请严格返回如下 JSON（不要输出其他解释文字）：
{
  "stage": "sft 或 pt",
  "reason": "一句直白的中文推荐理由（40~80字，非技术人员也能看懂）",
  "systemPrompt": "若采用 sft，推荐给训练样本统一使用的简短中文 system 提示词（30~80字）"
}`,
		fallbackText(instruction, "（用户未填写额外说明）"),
		summary.TotalFiles,
		summary.DominantKind,
		summary.TotalChars,
		strings.Join(summary.SamplePaths, ", "),
		sampleBuf.String(),
	)

	var resp struct {
		Stage        string `json:"stage"`
		Reason       string `json:"reason"`
		SystemPrompt string `json:"systemPrompt"`
	}
	err := s.ai.ChatJSON(ctx, []ChatMessage{
		{Role: "system", Content: "你是 TuneDeck 大模型微调数据架构师，只输出严格 JSON。"},
		{Role: "user", Content: userPrompt},
	}, &resp, 0.2, 400)
	if err != nil {
		// AI 临时失败时不阻断上传流程，回退本地推荐并在理由里提示原因
		fallbackStage := "pt"
		if instruction != "" {
			fallbackStage = "sft"
		}
		return fallbackStage, fmt.Sprintf("AI 自动分类暂不可用（%s），已给出默认推荐，你可以手动切换训练模式。", truncateText(err.Error(), 90)), "你是专业的技术与业务助手，请严格遵循给定资料的规范作答。", false
	}

	stage = normalizeStage(resp.Stage, "sft")
	reason = strings.TrimSpace(resp.Reason)
	if reason == "" {
		reason = "AI 已结合你的说明与资料内容给出推荐模式，如有偏差可随时手动切换。"
	}
	sysPrompt = strings.TrimSpace(resp.SystemPrompt)
	if sysPrompt == "" {
		sysPrompt = "你是专业的技术与业务助手，请严格遵循项目既有规范给出准确解答。"
	}
	return stage, reason, sysPrompt, true
}

func (s *IngestService) buildPreviewSamples(
	ctx context.Context,
	sess *ingestSession,
	stage, instruction, sysPrompt string,
) ([]json.RawMessage, string) {
	if stage == "pt" {
		previews := make([]json.RawMessage, 0, 3)
		for i := 0; i < len(sess.Chunks) && i < 3; i++ {
			b, _ := json.Marshal(map[string]string{"text": truncateText(sess.Chunks[i].Content, 900)})
			previews = append(previews, json.RawMessage(b))
		}
		return previews, ""
	}

	if _, _, _, directPreview, ok := tryDetectDirectStandardSFT(sess.Summary.Docs, instruction); ok {
		return directPreview, ""
	}

	if s.ai == nil || !s.ai.IsConfigured(ctx) {
		return []json.RawMessage{}, "未配置 OpenAI 兼容接口，暂无法生成 SFT 试转预览；请先配置接口或切为 PT 模式。"
	}

	previews := make([]json.RawMessage, 0, 3)
	var lastErr error
	for i := 0; i < len(sess.Chunks) && len(previews) < 3 && i < 2; i++ {
		items, err := s.synthesizeChunkSFT(ctx, sess.Chunks[i], instruction, sysPrompt, 3-len(previews))
		if err != nil {
			lastErr = err
			continue
		}
		for _, item := range items {
			previews = append(previews, item)
			if len(previews) >= 3 {
				break
			}
		}
	}
	if len(previews) == 0 && lastErr != nil {
		return previews, "AI 试转预览失败：" + truncateText(lastErr.Error(), 180)
	}
	return previews, ""
}

// synthesizeChunkSFT 调用 AI 将单个资料切片转化为 1~maxSamples 条标准 messages 训练样本。
func (s *IngestService) synthesizeChunkSFT(
	ctx context.Context,
	chunk SourceChunk,
	instruction, sysPrompt string,
	maxSamples int,
) ([]json.RawMessage, error) {
	if maxSamples <= 0 {
		maxSamples = 2
	}

	codeRule := ""
	if chunk.Kind == "code" {
		codeRule = "\n- 当前片段是源码：请基于真实代码反推具体的开发需求、代码审查或故障排查问题作为 user，assistant 中给出的代码必须忠实于原片段的写法、字段名与架构，严禁凭空编造不存在的 API。"
	}

	prompt := fmt.Sprintf(`请根据用户要求与给定资料片段，生成 %d 条高质量的大模型 SFT 微调样本。
要求：
- 严格遵循用户的意图说明：%s
- 每条样本必须是标准 OpenAI messages 结构，包含 system（若已给系统提示词则直接使用）、user、assistant 三段；内容自然、准确、可直接用于微调。%s
- 只返回 JSON 数组，不要输出任何额外解释，格式严格如下：
[
  {
    "messages": [
      {"role": "system", "content": "%s"},
      {"role": "user", "content": "具体问题或开发需求"},
      {"role": "assistant", "content": "准确、完整的回答或代码"}
    ]
  }
]

【资料来源】：%s
【资料片段】：
%s`,
		maxSamples,
		fallbackText(instruction, "提炼该资料中的核心知识、用法或实现方式，形成高质量问答对"),
		codeRule,
		strings.ReplaceAll(fallbackText(sysPrompt, "你是专业的技术与业务助手。"), `"`, `'`),
		chunk.SourcePath,
		chunk.Content,
	)

	var rawItems []struct {
		Messages []ChatMessage `json:"messages"`
	}
	if err := s.ai.ChatJSON(ctx, []ChatMessage{
		{Role: "system", Content: "你是大模型训练数据构造引擎，严格输出合法 JSON 数组。"},
		{Role: "user", Content: prompt},
	}, &rawItems, 0.3, 3000); err != nil {
		return nil, err
	}

	valid := make([]json.RawMessage, 0, len(rawItems))
	for _, item := range rawItems {
		cleaned := normalizeSampleMessages(item.Messages, sysPrompt)
		if len(cleaned) < 2 {
			continue
		}
		b, err := json.Marshal(map[string]any{"messages": cleaned})
		if err == nil {
			valid = append(valid, json.RawMessage(b))
		}
	}
	return valid, nil
}

func normalizeSampleMessages(msgs []ChatMessage, defaultSys string) []ChatMessage {
	var (
		hasUser      bool
		hasAssistant bool
		hasSystem    bool
		out          = make([]ChatMessage, 0, len(msgs)+1)
	)
	for _, m := range msgs {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		if role != "system" && role != "user" && role != "assistant" {
			continue
		}
		if role == "system" {
			hasSystem = true
		}
		if role == "user" {
			hasUser = true
		}
		if role == "assistant" {
			hasAssistant = true
		}
		out = append(out, ChatMessage{Role: role, Content: content})
	}
	if !hasUser || !hasAssistant {
		return nil
	}
	if !hasSystem && strings.TrimSpace(defaultSys) != "" {
		out = append([]ChatMessage{{Role: "system", Content: strings.TrimSpace(defaultSys)}}, out...)
	}
	return out
}

// tryDetectDirectStandardSFT 判断上传的单个 JSON/JSONL 文件是否本身就是标准 SFT 格式且无额外改写要求。
func tryDetectDirectStandardSFT(docs []SourceDoc, instruction string) ([]byte, string, int, []json.RawMessage, bool) {
	if len(docs) != 1 || docs[0].Kind != "json" || strings.TrimSpace(instruction) != "" {
		return nil, "", 0, nil, false
	}
	norm, fmtName, count, preview, err := parseAndNormalizeJSONL([]byte(docs[0].Content))
	if err != nil || fmtName == "" || fmtName == "text" {
		return nil, "", 0, nil, false
	}
	return norm, fmtName, count, preview, true
}

func (s *IngestService) getSessionForUser(userID int64, sessionID string) (*ingestSession, error) {
	s.mu.RLock()
	sess := s.sessions[strings.TrimSpace(sessionID)]
	s.mu.RUnlock()
	if sess == nil || sess.UserID != userID {
		return nil, gerror.NewCode(gcode.CodeNotFound, "分析会话已过期或不存在，请重新上传/抓取资料")
	}
	return sess, nil
}

func (s *IngestService) pruneExpiredSessionsLocked() {
	cutoff := time.Now().Add(-2 * time.Hour)
	for id, sess := range s.sessions {
		if sess.CreatedAt.Before(cutoff) {
			delete(s.sessions, id)
		}
	}
}

func (s *IngestService) toAnalysisView(
	sess *ingestSession,
	stage, reason, sysPrompt, instruction string,
	aiUsed bool,
	previews []json.RawMessage,
	warning string,
) *IngestAnalysisView {
	est := len(sess.Chunks)
	if stage == "sft" {
		est = len(sess.Chunks) * 2
	}
	if previews == nil {
		previews = []json.RawMessage{}
	}
	return &IngestAnalysisView{
		SessionID:        sess.ID,
		Name:             sess.Name,
		SourceType:       sess.SourceType,
		SourceLabel:      sess.SourceLabel,
		TotalFiles:       sess.Summary.TotalFiles,
		SkippedFiles:     sess.Summary.SkippedFiles,
		TotalChars:       sess.Summary.TotalChars,
		TotalChunks:      len(sess.Chunks),
		SamplePaths:      sess.Summary.SamplePaths,
		DominantKind:     sess.Summary.DominantKind,
		AIUsed:           aiUsed,
		RecommendedStage: stage,
		Reason:           reason,
		SystemPrompt:     sysPrompt,
		Instruction:      instruction,
		EstimatedSamples: est,
		PreviewSamples:   previews,
		PreviewWarning:   warning,
	}
}

func normalizeStage(input, fallback string) string {
	s := strings.ToLower(strings.TrimSpace(input))
	if s == "pt" || s == "sft" {
		return s
	}
	if fallback == "pt" || fallback == "sft" {
		return fallback
	}
	return "sft"
}

func fallbackText(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return strings.TrimSpace(s)
}

func guessRepoName(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "git-repo"
	}
	base := path.Base(strings.TrimSuffix(parsed.Path, "/"))
	base = strings.TrimSuffix(base, ".git")
	if base == "" || base == "/" || base == "." {
		return "git-repo"
	}
	return base
}

func guessWebBatchName(paths []string) string {
	if len(paths) == 0 {
		return "网页抓取资料"
	}
	parsed, err := url.Parse(paths[0])
	if err != nil || parsed.Host == "" {
		return "网页抓取资料"
	}
	return parsed.Host + "-网页资料"
}

func sanitizeOutputFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r >= 0x4e00 && r <= 0x9fff {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "dataset"
	}
	return out
}
