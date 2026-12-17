package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/google/uuid"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/model"
)

type ingestDatasetSaver interface {
	SaveNormalized(ctx context.Context, userID int64, name, filename, format string, normalized []byte, count int, preview []json.RawMessage) (*model.Dataset, error)
}

// AnalyzeIngestInput 表示一次智能资料分析的输入参数（支持文件/ZIP、Git 仓库、网页链接三类来源）。
type AnalyzeIngestInput struct {
	Name        string
	SourceType  string // files / git / urls
	Instruction string
	GitURL        string
	GitBranch     string
	GitUsername   string
	GitPassword   string
	GitToken      string
	GitMode       string // commits / snapshot / both
	GitMaxCommits int
	WebURLs       string
	Files         []UploadedSourceFile
	UploadIDs     []string // 可选：通过分片上传接口落盘的大文件/ZIP 会话 ID 列表
}

// IngestAnalysisView 返回给前端的 AI 识别结果与试转预览，允许用户手动纠正后再全量生成。
type IngestAnalysisView struct {
	SessionID         string            `json:"sessionId"`
	Name              string            `json:"name"`
	SourceType        string            `json:"sourceType"`
	SourceLabel       string            `json:"sourceLabel"`
	TotalFiles        int               `json:"totalFiles"`
	SkippedFiles      int               `json:"skippedFiles"`
	TruncatedFiles    int               `json:"truncatedFiles"`
	TruncationNotice  string            `json:"truncationNotice,omitempty"`
	TotalChars        int               `json:"totalChars"`
	TotalChunks       int               `json:"totalChunks"`
	CommitCount       int               `json:"commitCount"`
	SamplePaths       []string          `json:"samplePaths"`
	DominantKind      string            `json:"dominantKind"`
	AIUsed            bool              `json:"aiUsed"`
	UseAI             bool              `json:"useAi"`
	SupportsDirectSFT bool              `json:"supportsDirectSft"`
	RecommendedStage  string            `json:"recommendedStage"` // sft / pt
	Reason            string            `json:"reason"`
	SystemPrompt      string            `json:"systemPrompt"`
	Instruction       string            `json:"instruction"`
	EstimatedSamples  int               `json:"estimatedSamples"`
	EstimatedAICalls  int               `json:"estimatedAiCalls"`
	PreviewSamples    []json.RawMessage `json:"previewSamples"`
	PreviewWarning    string            `json:"previewWarning,omitempty"`
}

// RePreviewInput 表示用户在界面上手动纠正模式、修改提示词或说明后重新试转预览的参数。
type RePreviewInput struct {
	Stage        string
	Instruction  string
	SystemPrompt string
	UseAI        *bool
}

// StartConvertInput 表示用户确认方案后发起全量转换的参数。
type StartConvertInput struct {
	Name         string
	Stage        string
	Instruction  string
	SystemPrompt string
	UseAI        *bool
	MaxChunks    int // 可选：最大处理切片数，<=0 表示不限制、处理全部切片
}

// IngestTaskSnapshot 描述一个异步资料格式化任务的实时进度与日志。
type IngestTaskSnapshot struct {
	ID               string   `json:"id"`
	SessionID        string   `json:"sessionId"`
	Name             string   `json:"name"`
	SourceType       string   `json:"sourceType"`
	Stage            string   `json:"stage"`
	Format           string   `json:"format"`
	Status           string   `json:"status"` // queued / running / succeeded / failed / cancelled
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
	ID           string
	UserID       int64
	Name         string
	SourceType   string
	SourceLabel  string
	Summary      *CollectSummary
	Chunks       []SourceChunk
	CommitCount  int
	Instruction  string
	SystemPrompt string
	Stage        string
	UseAI        bool
	CreatedAt    time.Time
}

// IngestService 负责多来源资料采集、AI 智能分类推荐、试转预览以及持久化队列异步入库。
// 所有分析会话与转换任务严格按 user_id 隔离，任务队列与切片断点持久化在 DB 与磁盘中以防重启丢失。
type IngestService struct {
	cfg      *config.AppConfig
	datasets ingestDatasetSaver
	ai       *AIService
	repo     IngestTaskRepo
	webCli   *http.Client
	wakeCh   chan struct{}

	mu            sync.RWMutex
	sessions      map[string]*ingestSession
	activeCancels map[string]context.CancelFunc
}

func NewIngestService(cfg *config.AppConfig, datasets *DatasetService, ai *AIService, repo IngestTaskRepo) *IngestService {
	var saver ingestDatasetSaver
	if datasets != nil {
		saver = datasets
	}
	return &IngestService{
		cfg:           cfg,
		datasets:      saver,
		ai:            ai,
		repo:          repo,
		webCli:        &http.Client{Timeout: 30 * time.Second},
		wakeCh:        make(chan struct{}, 1),
		sessions:      make(map[string]*ingestSession),
		activeCancels: make(map[string]context.CancelFunc),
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
		allFiles := make([]UploadedSourceFile, 0, len(in.Files)+len(in.UploadIDs))
		allFiles = append(allFiles, in.Files...)
		if len(in.UploadIDs) > 0 {
			staged, resolveErr := s.resolveCompletedUploads(userID, in.UploadIDs)
			if resolveErr != nil {
				return nil, resolveErr
			}
			// 分析提取完成后无论成功或失败均立即清理临时大文件目录，避免占用磁盘空间。
			defer func() {
				for _, item := range staged {
					uploadLocks.Delete(item.UploadID)
					_ = os.RemoveAll(item.DirPath)
				}
			}()
			for _, item := range staged {
				allFiles = append(allFiles, UploadedSourceFile{
					Filename:  item.Filename,
					LocalPath: item.PayloadPath,
				})
			}
		}
		summary, err = collectFromUploads(allFiles)
		if err == nil && len(allFiles) > 0 {
			sourceLabel = allFiles[0].Filename
			if len(allFiles) > 1 {
				sourceLabel = fmt.Sprintf("%s 等 %d 个文件", allFiles[0].Filename, len(allFiles))
			}
			defaultName = strings.TrimSuffix(path.Base(strings.ReplaceAll(allFiles[0].Filename, "\\", "/")), path.Ext(allFiles[0].Filename))
		}
	case "git":
		gitMode := normalizeGitMode(in.GitMode)
		summary, err = collectFromGitRepo(
			ctx, in.GitURL, in.GitBranch, in.GitUsername, in.GitPassword, in.GitToken,
			gitMode, in.GitMaxCommits,
		)
		if err == nil {
			modeLabel := map[string]string{
				GitModeCommits:  "提交历史",
				GitModeSnapshot: "源码快照",
				GitModeBoth:     "源码+提交历史",
			}[gitMode]
			sourceLabel = fmt.Sprintf("%s（%s）", strings.TrimSpace(in.GitURL), modeLabel)
			defaultName = guessRepoName(in.GitURL)
			if gitMode == GitModeCommits {
				defaultName += "-commits"
			}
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
	commitCount := countCommitChunks(chunks)
	aiConfigured := s.ai != nil && s.ai.IsConfigured(ctx)
	stage, reason, sysPrompt, aiUsed := s.classifyWithFallback(ctx, summary, chunks, commitCount, instruction)

	// 包含 Git 提交历史且未配置 AI 时，默认采用「免 AI 零成本从 Commit 直出 SFT」；已配置 AI 时默认 AI 润色并允许一键切换。
	useAI := aiConfigured
	if commitCount > 0 && !aiConfigured {
		useAI = false
	}

	session := &ingestSession{
		ID:           uuid.NewString(),
		UserID:       userID,
		Name:         name,
		SourceType:   srcType,
		SourceLabel:  sourceLabel,
		Summary:      summary,
		Chunks:       chunks,
		CommitCount:  commitCount,
		Instruction:  instruction,
		SystemPrompt: sysPrompt,
		Stage:        stage,
		UseAI:        useAI,
		CreatedAt:    time.Now(),
	}

	s.mu.Lock()
	s.pruneExpiredSessionsLocked()
	s.sessions[session.ID] = session
	s.mu.Unlock()

	previews, warning := s.buildPreviewSamples(ctx, session, stage, instruction, sysPrompt, useAI)
	return s.toAnalysisView(session, stage, reason, sysPrompt, instruction, aiUsed, useAI, previews, warning), nil
}

// RePreview 允许用户手动纠正训练模式（SFT <-> PT）、切换 AI 润色/免 AI 直出或修改要求，立即重新试转 3 条预览。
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
	useAI := sess.UseAI
	if in.UseAI != nil {
		useAI = *in.UseAI
	}

	s.mu.Lock()
	sess.Stage = stage
	sess.Instruction = instruction
	sess.SystemPrompt = sysPrompt
	sess.UseAI = useAI
	s.mu.Unlock()

	previews, warning := s.buildPreviewSamples(ctx, sess, stage, instruction, sysPrompt, useAI)
	reason := "已按你的手动选择调整训练模式与预览效果，确认无误后可点击开始全量生成。"
	if stage == "pt" {
		reason = "当前为 PT（增量预训练）模式：完整保留原文与文件路径头，零 Token 消耗、秒级生成。"
	} else if !useAI && sess.CommitCount > 0 {
		reason = fmt.Sprintf("当前为 SFT 免 AI 直出模式：直接将 %d 条 Git 提交说明与代码 Diff 转为标准对话微调样本，零 Token 消耗、秒级入库。", sess.CommitCount)
	}
	return s.toAnalysisView(sess, stage, reason, sysPrompt, instruction, s.ai != nil && s.ai.IsConfigured(ctx), useAI, previews, warning), nil
}

// classifyWithFallback 优先识别 Git 提交历史或调用 AI 判断 SFT/PT；未配置 AI 时使用本地规则降级。
func (s *IngestService) classifyWithFallback(
	ctx context.Context,
	summary *CollectSummary,
	chunks []SourceChunk,
	commitCount int,
	instruction string,
) (stage, reason, sysPrompt string, aiUsed bool) {
	// 如果本身已经是标准对话/指令数据集且用户没要求特别改写，直接识别为 SFT 免调 AI。
	if _, fmtName, _, _, ok := tryDetectDirectStandardSFT(summary.Docs, instruction); ok {
		return "sft", fmt.Sprintf("检测到上传内容已是标准 %s 训练格式，可直接用于 SFT（指令微调），无需额外消耗 AI Token。", fmtName), "", false
	}

	// 采集内容以 Git 提交历史为主时，天然属于「需求 -> 代码改动」的 SFT 任务微调数据，不应错判为 PT。
	if commitCount > 0 && (summary.DominantKind == "commit" || commitCount*2 >= len(chunks)) {
		if s.ai != nil && s.ai.IsConfigured(ctx) {
			return "sft", fmt.Sprintf("已挖掘到 %d 条有效 Git 提交记录（含提交说明与代码 Diff），天然适合 SFT（指令微调）：默认由 AI 润色为高质量开发问答对，也可切换「免 AI 零成本直出」。", commitCount), commitDefaultSysPrompt, false
		}
		return "sft", fmt.Sprintf("已挖掘到 %d 条有效 Git 提交记录（含提交说明与代码 Diff），天然适合 SFT（指令微调）：未配置 AI 也能直接零 Token 转为标准 messages 训练样本。", commitCount), commitDefaultSysPrompt, false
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
	useAI bool,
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

	// 免 AI 零成本直出：直接将 Git 提交记录转为标准 messages 预览。
	if !useAI && sess.CommitCount > 0 {
		previews := make([]json.RawMessage, 0, 3)
		for _, ch := range sess.Chunks {
			if raw, ok := buildDirectCommitSFTSample(ch, instruction, sysPrompt); ok {
				previews = append(previews, raw)
				if len(previews) >= 3 {
					break
				}
			}
		}
		return previews, ""
	}

	if s.ai == nil || !s.ai.IsConfigured(ctx) {
		if sess.CommitCount > 0 {
			previews := make([]json.RawMessage, 0, 3)
			for _, ch := range sess.Chunks {
				if raw, ok := buildDirectCommitSFTSample(ch, instruction, sysPrompt); ok {
					previews = append(previews, raw)
					if len(previews) >= 3 {
						break
					}
				}
			}
			return previews, ""
		}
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
	if chunk.Kind == "commit" {
		codeRule = "\n- 当前片段是一条真实的 Git 提交记录（含 Commit Subject/Description、改动文件与 Unified Diff）：请把提交说明扩写为清晰的真实开发需求或缺陷排查问题描述作为 user，在 assistant 中简述定位/设计思路并忠实给出原 Diff 对应的规范代码改动，严禁凭空编造原 Diff 中不存在的字段或接口。"
	} else if chunk.Kind == "code" {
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
	aiUsed, useAI bool,
	previews []json.RawMessage,
	warning string,
) *IngestAnalysisView {
	est := len(sess.Chunks)
	estAICalls := 0
	if stage == "sft" {
		if _, _, directCnt, _, isDirect := tryDetectDirectStandardSFT(sess.Summary.Docs, instruction); isDirect {
			est = directCnt
			estAICalls = 0
		} else if !useAI && sess.CommitCount > 0 {
			est = sess.CommitCount
			estAICalls = 0
		} else {
			est = len(sess.Chunks) * 2
			estAICalls = len(sess.Chunks)
		}
	}
	if previews == nil {
		previews = []json.RawMessage{}
	}
	return &IngestAnalysisView{
		SessionID:         sess.ID,
		Name:              sess.Name,
		SourceType:        sess.SourceType,
		SourceLabel:       sess.SourceLabel,
		TotalFiles:        sess.Summary.TotalFiles,
		SkippedFiles:      sess.Summary.SkippedFiles,
		TruncatedFiles:    sess.Summary.TruncatedFiles,
		TruncationNotice:  sess.Summary.TruncationNotice,
		TotalChars:        sess.Summary.TotalChars,
		TotalChunks:       len(sess.Chunks),
		CommitCount:       sess.CommitCount,
		SamplePaths:       sess.Summary.SamplePaths,
		DominantKind:      sess.Summary.DominantKind,
		AIUsed:            aiUsed,
		UseAI:             useAI,
		SupportsDirectSFT: sess.CommitCount > 0,
		RecommendedStage:  stage,
		Reason:            reason,
		SystemPrompt:      sysPrompt,
		Instruction:       instruction,
		EstimatedSamples:  est,
		EstimatedAICalls:  estAICalls,
		PreviewSamples:    previews,
		PreviewWarning:    warning,
	}
}

func countCommitChunks(chunks []SourceChunk) int {
	n := 0
	for _, ch := range chunks {
		if ch.Kind == "commit" {
			n++
		}
	}
	return n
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
