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
	"github.com/gogf/gf/v2/frame/g"
	"github.com/google/uuid"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/model"
)

type ingestDatasetSaver interface {
	SaveNormalized(ctx context.Context, userID int64, name, filename, format string, normalized []byte, count int, preview []json.RawMessage) (*model.Dataset, error)
	SaveNormalizedWithSources(ctx context.Context, userID int64, name, filename, format string, normalized []byte, count int, preview []json.RawMessage, sources []model.DatasetSampleSource) (*model.Dataset, error)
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
	GitMode        string // commits / snapshot / both
	GitCommitStart int    // 提交范围起始序号（1-based，默认 1）
	GitCommitEnd   int    // 提交范围结束序号（1-based，含）
	GitMaxCommits  int    // 兼容旧参数
	WebURLs       string
	Files         []UploadedSourceFile
	UploadIDs     []string // 可选：通过分片上传接口落盘的大文件/ZIP 会话 ID 列表
}

// IngestAnalysisView 返回给前端的 AI 识别结果与试转预览，允许用户手动纠正后再全量生成。
type IngestAnalysisView struct {
	SessionID           string            `json:"sessionId"`
	Name                string            `json:"name"`
	SourceType          string            `json:"sourceType"`
	SourceLabel         string            `json:"sourceLabel"`
	TotalFiles          int               `json:"totalFiles"`
	SkippedFiles        int               `json:"skippedFiles"`
	TruncatedFiles      int               `json:"truncatedFiles"`
	TruncationNotice    string            `json:"truncationNotice,omitempty"`
	TotalChars          int               `json:"totalChars"`
	TotalChunks         int               `json:"totalChunks"`
	PtChunkCount        int               `json:"ptChunkCount"`
	SftChunkCount       int               `json:"sftChunkCount"`
	DuplicatePtChunks   int               `json:"duplicatePtChunks"`
	DuplicateSftChunks  int               `json:"duplicateSftChunks"`
	SkipDuplicates      bool              `json:"skipDuplicates"`
	DefaultSftMaxChunks int               `json:"defaultSftMaxChunks"`
	CommitCount         int               `json:"commitCount"`
	SamplePaths         []string          `json:"samplePaths"`
	DominantKind        string            `json:"dominantKind"`
	AIUsed              bool              `json:"aiUsed"`
	UseAI               bool              `json:"useAi"`
	SupportsDirectSFT   bool              `json:"supportsDirectSft"`
	SupportsBoth        bool              `json:"supportsBoth"`
	RecommendedStage    string            `json:"recommendedStage"` // both / sft / pt
	Reason              string            `json:"reason"`
	SystemPrompt        string            `json:"systemPrompt"`
	Instruction         string            `json:"instruction"`
	EstimatedSamples    int               `json:"estimatedSamples"`
	EstimatedAICalls    int               `json:"estimatedAiCalls"`
	EstimatedAISeconds  int               `json:"estimatedAiSeconds"`
	PreviewSamples      []json.RawMessage `json:"previewSamples"`
	PtPreviewSamples    []json.RawMessage `json:"ptPreviewSamples,omitempty"`
	PreviewWarning      string            `json:"previewWarning,omitempty"`
}

// RePreviewInput 表示用户在界面上手动纠正模式、修改提示词或说明后重新试转预览的参数。
type RePreviewInput struct {
	Stage          string
	Instruction    string
	SystemPrompt   string
	UseAI          *bool
	SkipDuplicates *bool
}

// StartConvertInput 表示用户确认方案后发起全量转换的参数。
type StartConvertInput struct {
	Name           string
	Stage          string
	Instruction    string
	SystemPrompt   string
	UseAI          *bool
	MaxChunks      int   // 可选：最大处理切片数，<=0 表示不限制、处理全部切片
	SkipDuplicates *bool // 可选：是否跳过历史已采集过的重复原文切片（默认 true，直接省 AI Token）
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
	Instruction    string
	SystemPrompt   string
	Stage          string
	UseAI          bool
	SkipDuplicates bool
	CreatedAt      time.Time
}

// IngestService 负责多来源资料采集、AI 智能分类推荐、试转预览以及持久化队列异步入库。
// 所有分析会话与转换任务严格按 user_id 隔离，任务队列与切片断点持久化在 DB 与磁盘中以防重启丢失。
type IngestService struct {
	cfg        *config.AppConfig
	datasets   ingestDatasetSaver
	sourceRepo DatasetSourceRepo
	ai         *AIService
	repo       IngestTaskRepo
	webCli     *http.Client
	wakeCh     chan struct{}

	mu            sync.RWMutex
	sessions      map[string]*ingestSession
	activeCancels map[string]context.CancelFunc
}

func NewIngestService(cfg *config.AppConfig, datasets *DatasetService, ai *AIService, repo IngestTaskRepo) *IngestService {
	var (
		saver      ingestDatasetSaver
		sourceRepo DatasetSourceRepo
	)
	if datasets != nil {
		saver = datasets
		sourceRepo = datasets.sourceRepo
	}
	return &IngestService{
		cfg:           cfg,
		datasets:      saver,
		sourceRepo:    sourceRepo,
		ai:            ai,
		repo:          repo,
		webCli:        &http.Client{Timeout: 30 * time.Second},
		wakeCh:        make(chan struct{}, 1),
		sessions:      make(map[string]*ingestSession),
		activeCancels: make(map[string]context.CancelFunc),
	}
}

// SetSourceRepo 注入样本原文指纹溯源仓库（用于采集前跳重省 Token）。
func (s *IngestService) SetSourceRepo(repo DatasetSourceRepo) {
	s.sourceRepo = repo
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
			gitMode, in.GitCommitStart, in.GitCommitEnd, in.GitMaxCommits,
		)
		if err == nil {
			modeLabel := map[string]string{
				GitModeCommits:  "提交历史",
				GitModeSnapshot: "源码快照",
				GitModeBoth:     "源码+提交历史",
			}[gitMode]
			if gitMode != GitModeSnapshot {
				startIdx, endIdx, rangeErr := normalizeGitCommitRange(in.GitCommitStart, in.GitCommitEnd, in.GitMaxCommits)
				if rangeErr == nil {
					modeLabel = fmt.Sprintf("%s #%d~%d", modeLabel, startIdx, endIdx)
				}
			}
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
		ID:             uuid.NewString(),
		UserID:         userID,
		Name:           name,
		SourceType:     srcType,
		SourceLabel:    sourceLabel,
		Summary:        summary,
		Chunks:         chunks,
		CommitCount:    commitCount,
		Instruction:    instruction,
		SystemPrompt:   sysPrompt,
		Stage:          stage,
		UseAI:          useAI,
		SkipDuplicates: true,
		CreatedAt:      time.Now(),
	}

	s.mu.Lock()
	s.pruneExpiredSessionsLocked()
	s.sessions[session.ID] = session
	s.mu.Unlock()

	dupInfo := s.inspectDuplicateChunks(ctx, userID, session.Chunks, instruction)
	previews, ptPreviews, warning := s.buildPreviewSamples(ctx, session, stage, instruction, sysPrompt, useAI, session.SkipDuplicates, dupInfo)
	return s.toAnalysisView(session, stage, reason, sysPrompt, instruction, aiUsed, useAI, session.SkipDuplicates, dupInfo, previews, ptPreviews, warning), nil
}

// RePreview 允许用户手动纠正训练模式（Both / SFT / PT）、切换 AI 润色/免 AI 直出或修改要求，立即重新试转预览。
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
	skipDuplicates := sess.SkipDuplicates
	if in.SkipDuplicates != nil {
		skipDuplicates = *in.SkipDuplicates
	}

	s.mu.Lock()
	sess.Stage = stage
	sess.Instruction = instruction
	sess.SystemPrompt = sysPrompt
	sess.UseAI = useAI
	sess.SkipDuplicates = skipDuplicates
	s.mu.Unlock()

	dupInfo := s.inspectDuplicateChunks(ctx, userID, sess.Chunks, instruction)
	previews, ptPreviews, warning := s.buildPreviewSamples(ctx, sess, stage, instruction, sysPrompt, useAI, skipDuplicates, dupInfo)
	reason := "已按你的手动选择调整训练模式与预览效果，确认无误后可点击开始生成。"
	if stage == "both" {
		reason = "当前为双数据集模式（PT + SFT）：一次提交自动拆分生成「PT 全量知识库」与「SFT 精选问答集」两份独立数据集，便于先 PT 灌库再接续 SFT 微调。"
	} else if stage == "pt" {
		reason = "当前为 PT（增量预训练）模式：完整保留原文与文件路径头，零 Token 消耗、秒级生成。"
	} else if !useAI && sess.CommitCount > 0 {
		reason = fmt.Sprintf("当前为 SFT 免 AI 直出模式：直接将 %d 条 Git 提交说明与代码 Diff 转为标准对话微调样本，零 Token 消耗、秒级入库。", sess.CommitCount)
	}
	return s.toAnalysisView(sess, stage, reason, sysPrompt, instruction, s.ai != nil && s.ai.IsConfigured(ctx), useAI, skipDuplicates, dupInfo, previews, ptPreviews, warning), nil
}

// classifyWithFallback 结合资料结构与 AI 判断最适合的模式：
// both（同时拆分 PT + SFT 双数据集）/ sft（仅指令问答）/ pt（仅增量预训练）；未配置 AI 时使用本地规则降级。
func (s *IngestService) classifyWithFallback(
	ctx context.Context,
	summary *CollectSummary,
	chunks []SourceChunk,
	commitCount int,
	instruction string,
) (stage, reason, sysPrompt string, aiUsed bool) {
	// 1. 本身已是标准对话/指令数据集且未要求改写 -> 直接免 AI 走 SFT。
	if _, fmtName, _, _, ok := tryDetectDirectStandardSFT(summary.Docs, instruction); ok {
		return "sft", fmt.Sprintf("检测到上传内容已是标准 %s 训练格式，可直接用于 SFT（指令微调），无需额外消耗 AI Token。", fmtName), "", false
	}

	nonCommitCount := len(chunks) - commitCount
	aiReady := s.ai != nil && s.ai.IsConfigured(ctx)

	// 2. 同时采集到了源码快照与 Git 提交历史 -> 天然最优为「双数据集 both」（全量源码做 PT，提交历史做 SFT）。
	if commitCount > 0 && nonCommitCount > 0 {
		if aiReady {
			return "both", fmt.Sprintf("已同时采集 %d 块项目源码与 %d 条 Git 提交历史，自动推荐「PT + SFT 双数据集」：全量源码零成本生成 PT 知识库，提交历史生成 SFT 开发问答（支持 AI 润色或免 AI 直出）。", nonCommitCount, commitCount), commitDefaultSysPrompt, false
		}
		return "both", fmt.Sprintf("已同时采集 %d 块项目源码与 %d 条 Git 提交历史，自动推荐「PT + SFT 双数据集」：两者均可零 Token 秒级直出（源码生成 PT，提交历史直出 SFT）。", nonCommitCount, commitCount), commitDefaultSysPrompt, false
	}

	// 3. 仅有 Git 提交历史 -> 天然 SFT。
	if commitCount > 0 {
		if aiReady {
			return "sft", fmt.Sprintf("已挖掘到 %d 条有效 Git 提交记录（含提交说明与代码 Diff），天然适合 SFT（指令微调）：默认由 AI 润色为高质量开发问答对，也可切换「免 AI 零成本直出」。", commitCount), commitDefaultSysPrompt, false
		}
		return "sft", fmt.Sprintf("已挖掘到 %d 条有效 Git 提交记录（含提交说明与代码 Diff），天然适合 SFT（指令微调）：未配置 AI 也能直接零 Token 转为标准 messages 训练样本。", commitCount), commitDefaultSysPrompt, false
	}

	if !aiReady {
		if summary.DominantKind == "code" && instruction == "" {
			return "pt", "当前未配置 AI 接口：检测到源码文件，默认推荐 PT（增量预训练）零成本全量切片入库；如需同时生成 SFT 问答集，请先配置 OpenAI 兼容接口。", "你是一位严谨的全栈架构师，请严格遵循项目既有编码规范与模块划分编写高质量代码。", false
		}
		return "pt", "当前未配置 AI 接口，已自动降级为 PT（增量预训练）模式直接切片；若希望 AI 自动生成 SFT 问答对话，请先配置 OpenAI 兼容接口。", "你是专业的技术与业务助手，请基于给定资料给出准确、简洁、可落地的中文回答。", false
	}

	var sampleBuf strings.Builder
	for i := 0; i < len(chunks) && i < 3; i++ {
		sampleBuf.WriteString(fmt.Sprintf("\n--- 抽样片段 %d (%s) ---\n%s\n", i+1, chunks[i].SourcePath, truncateText(chunks[i].Content, 1200)))
	}

	userPrompt := fmt.Sprintf(`请分析以下用户上传的资料与目标说明，为其推荐最合适的大模型微调数据生成模式：
可选三种模式：
1. "both"（同时自动拆分为 PT + SFT 两份独立数据集）：最适合完整代码仓库、多文件技术项目、成体系的技术手册或知识库（PT 零成本全量吃透原始代码/知识，SFT 跨模块精选核心片段生成高质量问答，后续可先 PT 后接续 SFT，省钱且效果最好）。
2. "sft"（仅生成指令/对话微调集）：适合小规模文档（如几篇 FAQ/教程/规范/话术）、对话脚本，或用户明确要求“只生成问答集”。
3. "pt"（仅生成纯文本增量预训练集）：适合长篇小说/散文/原始语料续写，或用户明确要求“只做纯文本预训练、不要问答”。

【用户的话】：%s
【文件概况】：共 %d 个有效文件，切分后共 %d 块，主要类型=%s，总字符数=%d，示例路径=%s
【内容抽样】：%s

请严格返回如下 JSON（不要输出其他解释文字）：
{
  "stage": "both 或 sft 或 pt",
  "reason": "一句直白的中文推荐理由（45~90字，非技术人员也能一眼看懂为什么选这个模式）",
  "systemPrompt": "若包含 sft，推荐给训练样本统一使用的简短中文 system 提示词（30~80字）"
}`,
		fallbackText(instruction, "（用户未填写额外说明）"),
		summary.TotalFiles,
		len(chunks),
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
	}, &resp, 0.2, 420)
	if err != nil {
		fallbackStage := "pt"
		if len(chunks) >= 8 && (summary.DominantKind == "code" || summary.DominantKind == "markdown") {
			fallbackStage = "both"
		} else if instruction != "" {
			fallbackStage = "sft"
		}
		return fallbackStage, fmt.Sprintf("AI 自动分类暂不可用（%s），已给出默认推荐，你可以手动切换训练模式。", truncateText(err.Error(), 90)), "你是专业的技术与业务助手，请严格遵循给定资料的规范作答。", false
	}

	stage = normalizeStage(resp.Stage, "both")
	if stage == "both" && !canUseBothMode(chunks, commitCount, false) {
		stage = "sft"
	}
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

type ingestDuplicateSummary struct {
	FreshPTChunks  []SourceChunk
	FreshSFTChunks []SourceChunk
	DuplicatePT    int
	DuplicateSFT   int
}

// lookupExistingSourceHashes 按用户与训练阶段查询历史已入库数据集的原文指纹；查库异常时降级放行不阻塞主流程。
func (s *IngestService) lookupExistingSourceHashes(
	ctx context.Context,
	userID int64,
	stage string,
	chunks []SourceChunk,
) map[string]struct{} {
	if s.sourceRepo == nil || len(chunks) == 0 {
		return nil
	}
	hashes := collectChunkSourceHashes(chunks)
	if len(hashes) == 0 {
		return nil
	}
	existing, err := s.sourceRepo.FindExistingSourceHashes(ctx, userID, stage, hashes)
	if err != nil {
		g.Log().Warningf(ctx, "查询历史已采集原文指纹失败（已降级跳过去重预检）: %v", err)
		return nil
	}
	return existing
}

func (s *IngestService) inspectDuplicateChunks(
	ctx context.Context,
	userID int64,
	chunks []SourceChunk,
	instruction string,
) ingestDuplicateSummary {
	ptChunks, sftPool := splitChunksForDualMode(chunks)
	existingPT := s.lookupExistingSourceHashes(ctx, userID, "pt", ptChunks)
	freshPT, dupPT := filterDuplicateChunks(ptChunks, existingPT)

	existingSFT := s.lookupExistingSourceHashes(ctx, userID, "sft", sftPool)
	freshSFT, dupSFT := filterDuplicateChunks(sftPool, existingSFT)

	// 若未配置原文指纹仓库且批次内部无重复，dupPT/dupSFT 自然为 0。
	_ = instruction
	return ingestDuplicateSummary{
		FreshPTChunks:  freshPT,
		FreshSFTChunks: freshSFT,
		DuplicatePT:    dupPT,
		DuplicateSFT:   dupSFT,
	}
}

func (s *IngestService) buildPreviewSamples(
	ctx context.Context,
	sess *ingestSession,
	stage, instruction, sysPrompt string,
	useAI, skipDuplicates bool,
	dupInfo ingestDuplicateSummary,
) ([]json.RawMessage, []json.RawMessage, string) {
	ptChunks, sftPool := splitChunksForDualMode(sess.Chunks)
	if skipDuplicates && len(dupInfo.FreshPTChunks) > 0 {
		ptChunks = dupInfo.FreshPTChunks
	}
	previewSftPool := sftPool
	if skipDuplicates {
		previewSftPool = dupInfo.FreshSFTChunks
	}

	buildPTPreview := func(limit int) []json.RawMessage {
		out := make([]json.RawMessage, 0, limit)
		for i := 0; i < len(ptChunks) && i < limit; i++ {
			b, _ := json.Marshal(map[string]string{"text": truncateText(ptChunks[i].Content, 900)})
			out = append(out, json.RawMessage(b))
		}
		return out
	}

	if stage == "pt" {
		return buildPTPreview(3), nil, ""
	}

	var ptPreviews []json.RawMessage
	if stage == "both" {
		ptPreviews = buildPTPreview(2)
	}

	if _, _, _, directPreview, ok := tryDetectDirectStandardSFT(sess.Summary.Docs, instruction); ok {
		return directPreview, ptPreviews, ""
	}

	// 开启跳重且全部 SFT 切片均已存在于历史数据集时，不再消耗预览 AI Token，直接给出友好提示。
	if skipDuplicates && len(previewSftPool) == 0 && len(sftPool) > 0 {
		return []json.RawMessage{}, ptPreviews, "检测到全部 SFT 切片均已存在于历史数据集中，已跳过试转预览以节省 AI Token；如需强制重新生成，请取消勾选「跳过已采集过的重复切片」。"
	}

	// 免 AI 零成本直出：直接将 Git 提交记录转为标准 messages 预览。
	if !useAI && sess.CommitCount > 0 {
		previews := make([]json.RawMessage, 0, 3)
		for _, ch := range previewSftPool {
			if raw, ok := buildDirectCommitSFTSample(ch, instruction, sysPrompt); ok {
				previews = append(previews, raw)
				if len(previews) >= 3 {
					break
				}
			}
		}
		return previews, ptPreviews, ""
	}

	if s.ai == nil || !s.ai.IsConfigured(ctx) {
		if sess.CommitCount > 0 {
			previews := make([]json.RawMessage, 0, 3)
			for _, ch := range previewSftPool {
				if raw, ok := buildDirectCommitSFTSample(ch, instruction, sysPrompt); ok {
					previews = append(previews, raw)
					if len(previews) >= 3 {
						break
					}
				}
			}
			return previews, ptPreviews, ""
		}
		return []json.RawMessage{}, ptPreviews, "未配置 OpenAI 兼容接口，暂无法生成 SFT 试转预览；请先配置接口或切为 PT 模式。"
	}

	samplePool := selectRepresentativeSFTChunks(previewSftPool, 3)
	previews := make([]json.RawMessage, 0, 3)
	var lastErr error
	for i := 0; i < len(samplePool) && len(previews) < 3 && i < 2; i++ {
		items, err := s.synthesizeChunkSFT(ctx, samplePool[i], instruction, sysPrompt, 3-len(previews))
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
		return previews, ptPreviews, "AI 试转预览失败：" + truncateText(lastErr.Error(), 180)
	}
	return previews, ptPreviews, ""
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
	aiUsed, useAI, skipDuplicates bool,
	dupInfo ingestDuplicateSummary,
	previews []json.RawMessage,
	ptPreviews []json.RawMessage,
	warning string,
) *IngestAnalysisView {
	ptChunks, sftPool := splitChunksForDualMode(sess.Chunks)
	_, _, directCnt, _, isDirectStandard := tryDetectDirectStandardSFT(sess.Summary.Docs, instruction)
	supportsBoth := canUseBothMode(sess.Chunks, sess.CommitCount, isDirectStandard)
	defaultSftMax := computeDefaultSftMaxChunks(stage, sftPool, sess.CommitCount, useAI, isDirectStandard)

	dupPT := dupInfo.DuplicatePT
	dupSFT := dupInfo.DuplicateSFT
	if isDirectStandard {
		dupSFT = 0
	}

	effectivePTChunks := len(ptChunks)
	effectiveSftChunks := len(sftPool)
	if skipDuplicates {
		effectivePTChunks = len(dupInfo.FreshPTChunks)
		if !isDirectStandard {
			effectiveSftChunks = len(dupInfo.FreshSFTChunks)
		}
	}
	if defaultSftMax > 0 && defaultSftMax < effectiveSftChunks {
		effectiveSftChunks = defaultSftMax
	}

	est := effectivePTChunks
	estAICalls := 0
	if stage == "sft" || stage == "both" {
		if isDirectStandard {
			est = directCnt
			estAICalls = 0
		} else if !useAI && sess.CommitCount > 0 {
			est = effectiveSftChunks
			estAICalls = 0
		} else {
			est = effectiveSftChunks * 2
			estAICalls = effectiveSftChunks
		}
	}
	if previews == nil {
		previews = []json.RawMessage{}
	}
	return &IngestAnalysisView{
		SessionID:           sess.ID,
		Name:                sess.Name,
		SourceType:          sess.SourceType,
		SourceLabel:         sess.SourceLabel,
		TotalFiles:          sess.Summary.TotalFiles,
		SkippedFiles:        sess.Summary.SkippedFiles,
		TruncatedFiles:      sess.Summary.TruncatedFiles,
		TruncationNotice:    sess.Summary.TruncationNotice,
		TotalChars:          sess.Summary.TotalChars,
		TotalChunks:         len(sess.Chunks),
		PtChunkCount:        len(ptChunks),
		SftChunkCount:       len(sftPool),
		DuplicatePtChunks:   dupPT,
		DuplicateSftChunks:  dupSFT,
		SkipDuplicates:      skipDuplicates,
		DefaultSftMaxChunks: defaultSftMax,
		CommitCount:         sess.CommitCount,
		SamplePaths:         sess.Summary.SamplePaths,
		DominantKind:        sess.Summary.DominantKind,
		AIUsed:              aiUsed,
		UseAI:               useAI,
		SupportsDirectSFT:   sess.CommitCount > 0,
		SupportsBoth:        supportsBoth,
		RecommendedStage:    stage,
		Reason:              reason,
		SystemPrompt:        sysPrompt,
		Instruction:         instruction,
		EstimatedSamples:    est,
		EstimatedAICalls:    estAICalls,
		EstimatedAISeconds:  estimateConvertAISeconds(estAICalls),
		PreviewSamples:      previews,
		PtPreviewSamples:    ptPreviews,
		PreviewWarning:      warning,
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
	if s == "pt" || s == "sft" || s == "both" {
		return s
	}
	if fallback == "pt" || fallback == "sft" || fallback == "both" {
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
