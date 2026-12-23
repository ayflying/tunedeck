package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"
	"github.com/google/uuid"

	"tunedeck/server/internal/model"
	"tunedeck/server/internal/store"
)

// IngestTaskRepo 抽象资料转换任务的持久化队列仓库，生产使用 PostgreSQL，单测可注入内存实现。
type IngestTaskRepo interface {
	Create(ctx context.Context, task *store.IngestTaskRecord) (*store.IngestTaskRecord, error)
	ListByUser(ctx context.Context, userID int64) ([]*store.IngestTaskRecord, error)
	GetByIDForUser(ctx context.Context, id string, userID int64) (*store.IngestTaskRecord, error)
	ListPendingQueue(ctx context.Context) ([]*store.IngestTaskRecord, error)
	UpdateProgress(ctx context.Context, task *store.IngestTaskRecord) error
	DeleteForUser(ctx context.Context, id string, userID int64) (bool, error)
	DeleteSucceeded(ctx context.Context) (int64, error)
}

// StartQueueLoop 启动持久化队列调度器：服务重启后自动拉起未完成的 running/queued 任务，
// 并按先进先出顺序逐个从断点继续执行，避免丢失进度或重复消耗 AI Token。
func (s *IngestService) StartQueueLoop(ctx context.Context) {
	if s.repo == nil {
		return
	}
	// 启动时清理历史已完成的队列记录，只保留待执行、失败或已取消的任务。
	if cleaned, err := s.repo.DeleteSucceeded(ctx); err != nil {
		g.Log().Warningf(ctx, "启动清理已完成资料转换任务失败: %v", err)
	} else if cleaned > 0 {
		g.Log().Infof(ctx, "已自动清理 %d 条历史已完成的资料转换队列记录", cleaned)
	}
	// 服务刚启动时立即检查一次，恢复重启前中断的转换任务。
	s.processPendingOnce(ctx)

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wakeCh:
			s.processPendingOnce(ctx)
		case <-ticker.C:
			s.processPendingOnce(ctx)
		}
	}
}

func (s *IngestService) wakeQueue() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *IngestService) processPendingOnce(ctx context.Context) {
	if s.repo == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		pending, err := s.repo.ListPendingQueue(ctx)
		if err != nil {
			g.Log().Warningf(ctx, "读取资料转换队列失败: %v", err)
			return
		}
		if len(pending) == 0 {
			return
		}
		s.executePersistedTask(ctx, pending[0])
	}
}

// StartConvert 将用户确认后的方案入队并返回首条任务（兼容单模式调用；both 模式请使用 StartConvertBatch）。
func (s *IngestService) StartConvert(ctx context.Context, userID int64, sessionID string, in StartConvertInput) (*IngestTaskSnapshot, error) {
	tasks, err := s.StartConvertBatch(ctx, userID, sessionID, in)
	if err != nil {
		return nil, err
	}
	snap := tasks[0]
	return &snap, nil
}

// StartConvertBatch 将用户确认后的切片与方案落盘并持久化进入任务队列：
// - 单模式（pt / sft）：创建 1 个转换任务；
// - 双数据集模式（both）：一次自动拆分为 2 个独立任务（<name>-PT 全量零成本入库 + <name>-SFT 精选或 Commit 问答集）。
func (s *IngestService) StartConvertBatch(ctx context.Context, userID int64, sessionID string, in StartConvertInput) ([]IngestTaskSnapshot, error) {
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

	useAI := sess.UseAI
	if in.UseAI != nil {
		useAI = *in.UseAI
	}
	skipDuplicates := sess.SkipDuplicates
	if in.SkipDuplicates != nil {
		skipDuplicates = *in.SkipDuplicates
	}

	if s.repo == nil {
		return nil, gerror.NewCode(gcode.CodeInternalError, "资料转换任务仓库未初始化")
	}

	ptChunks, sftPool := splitChunksForDualMode(sess.Chunks)
	aiReady := s.ai != nil && s.ai.IsConfigured(ctx)

	directStdNorm, directStdFmt, directStdCnt, directStdPreview, isDirectStandard := tryDetectDirectStandardSFT(sess.Summary.Docs, instruction)

	var (
		skippedPT  int
		skippedSFT int
	)
	if skipDuplicates {
		if stage == "pt" || stage == "both" {
			existingPT := s.lookupExistingSourceHashes(ctx, userID, "pt", ptChunks)
			ptChunks, skippedPT = filterDuplicateChunks(ptChunks, existingPT)
		}
		if (stage == "sft" || stage == "both") && !isDirectStandard {
			existingSFT := s.lookupExistingSourceHashes(ctx, userID, "sft", sftPool)
			sftPool, skippedSFT = filterDuplicateChunks(sftPool, existingSFT)
		}
	}

	type enqueuePlan struct {
		name          string
		stage         string
		chunks        []SourceChunk
		poolTotal     int
		skippedDup    int
		directNorm    []byte
		directFmt     string
		directCnt     int
		directPreview []json.RawMessage
		directSources []model.DatasetSampleSource
		isDirectSFT   bool
	}

	buildSFTPlan := func(dsName string) (*enqueuePlan, error) {
		if !isDirectStandard && len(sftPool) == 0 {
			return nil, nil
		}
		selected := selectRepresentativeSFTChunks(sftPool, in.MaxChunks)
		directNorm, directFmt, directCnt, directPreview, isDirectSFT := directStdNorm, directStdFmt, directStdCnt, directStdPreview, isDirectStandard
		var directSources []model.DatasetSampleSource
		// 若是 SFT 且用户选择了「免 AI 零成本直出」（或未配置 AI 但有 Git Commit 历史），直接由提交记录组装标准 messages 并记录每条原文指纹。
		if !isDirectSFT && sess.CommitCount > 0 && (!useAI || !aiReady) {
			var buf bytes.Buffer
			preview := make([]json.RawMessage, 0, 3)
			directSources = make([]model.DatasetSampleSource, 0, len(selected))
			cnt := 0
			for _, ch := range selected {
				if raw, ok := buildDirectCommitSFTSample(ch, instruction, sysPrompt); ok {
					buf.Write(raw)
					buf.WriteByte('\n')
					directSources = append(directSources, model.DatasetSampleSource{
						LineNo:     cnt,
						Stage:      "sft",
						SourceHash: chunkSourceHash(ch),
						SampleHash: computeSampleHash(raw),
						SourcePath: ch.SourcePath,
					})
					cnt++
					if len(preview) < 3 {
						preview = append(preview, raw)
					}
				}
			}
			if cnt > 0 {
				directNorm = buf.Bytes()
				directFmt = "messages"
				directCnt = cnt
				directPreview = preview
				isDirectSFT = true
			}
		}
		if !isDirectSFT && !aiReady {
			return nil, gerror.NewCode(
				gcode.CodeInvalidOperation,
				"当前未配置 OpenAI 兼容接口，无法将原始资料自动改写为 SFT 对话数据；请先配置 AI 接口，或切换为 PT（增量预训练）模式直接零成本生成",
			)
		}
		return &enqueuePlan{
			name:          dsName,
			stage:         "sft",
			chunks:        selected,
			poolTotal:     len(sftPool),
			skippedDup:    skippedSFT,
			directNorm:    directNorm,
			directFmt:     directFmt,
			directCnt:     directCnt,
			directPreview: directPreview,
			directSources: directSources,
			isDirectSFT:   isDirectSFT,
		}, nil
	}

	plans := make([]*enqueuePlan, 0, 2)
	switch stage {
	case "both":
		sftPlan, sftErr := buildSFTPlan(name + "-SFT")
		if sftErr != nil {
			return nil, sftErr
		}
		if len(ptChunks) > 0 {
			plans = append(plans, &enqueuePlan{
				name:       name + "-PT",
				stage:      "pt",
				chunks:     ptChunks,
				poolTotal:  len(ptChunks),
				skippedDup: skippedPT,
			})
		}
		if sftPlan != nil {
			plans = append(plans, sftPlan)
		}
	case "pt":
		if len(ptChunks) > 0 {
			selectedPT := applyChunkLimit(ptChunks, in.MaxChunks)
			plans = append(plans, &enqueuePlan{
				name:       name,
				stage:      "pt",
				chunks:     selectedPT,
				poolTotal:  len(ptChunks),
				skippedDup: skippedPT,
			})
		}
	default:
		sftPlan, sftErr := buildSFTPlan(name)
		if sftErr != nil {
			return nil, sftErr
		}
		if sftPlan != nil {
			plans = append(plans, sftPlan)
		}
	}

	if len(plans) == 0 {
		return nil, gerror.NewCode(
			gcode.CodeInvalidOperation,
			"全部切片均已存在于你的历史数据集中，已自动跳过（未消耗 AI Token）；如需强制重新生成，请取消勾选「跳过已采集过的重复切片」",
		)
	}

	snapshots := make([]IngestTaskSnapshot, 0, len(plans))
	for _, plan := range plans {
		taskID := uuid.NewString()
		format := "messages"
		if plan.stage == "pt" {
			format = "text"
		} else if plan.isDirectSFT {
			format = plan.directFmt
		}

		workRelDir := filepath.ToSlash(filepath.Join("users", fmt.Sprintf("%d", userID), ".ingest", taskID))
		absWorkDir, pathErr := s.resolveIngestWorkDir(workRelDir)
		if pathErr != nil {
			return nil, pathErr
		}
		if saveErr := saveIngestChunks(absWorkDir, plan.chunks); saveErr != nil {
			return nil, saveErr
		}
		if plan.isDirectSFT {
			if cacheErr := saveIngestDirectCache(absWorkDir, plan.directNorm, plan.directFmt, plan.directCnt, plan.directPreview, plan.directSources); cacheErr != nil {
				_ = os.RemoveAll(absWorkDir)
				return nil, cacheErr
			}
		}

		chunkSummary := fmt.Sprintf("共 %d 个切片（全量）", len(plan.chunks))
		if len(plan.chunks) < plan.poolTotal {
			chunkSummary = fmt.Sprintf("已跨模块精选 %d/%d 个切片", len(plan.chunks), plan.poolTotal)
		}
		if plan.skippedDup > 0 {
			chunkSummary += fmt.Sprintf("，已跳过 %d 个历史重复切片（节省 AI Token）", plan.skippedDup)
		}

		rec := &store.IngestTaskRecord{
			ID:           taskID,
			UserID:       userID,
			SessionID:    sess.ID,
			Name:         plan.name,
			SourceType:   sess.SourceType,
			Stage:        plan.stage,
			Format:       format,
			Instruction:  instruction,
			SystemPrompt: sysPrompt,
			WorkRelDir:   workRelDir,
			Status:       "queued",
			TotalChunks:  len(plan.chunks),
			Logs: []string{
				formatIngestLog(fmt.Sprintf("已加入转换队列：目标模式=%s，%s（支持断点续跑与防重启）", strings.ToUpper(plan.stage), chunkSummary)),
			},
			CreatedAt: time.Now().UTC(),
		}

		created, createErr := s.repo.Create(ctx, rec)
		if createErr != nil {
			_ = os.RemoveAll(absWorkDir)
			return nil, createErr
		}
		snapshots = append(snapshots, recordToIngestSnapshot(created))
	}

	s.wakeQueue()
	return snapshots, nil
}

// ListTasks 返回当前用户自己的全部持久化资料转换任务（含重启后保留的排队与历史记录）。
func (s *IngestService) ListTasks(ctx context.Context, userID int64) ([]IngestTaskSnapshot, error) {
	if s.repo == nil {
		return []IngestTaskSnapshot{}, nil
	}
	records, err := s.repo.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	list := make([]IngestTaskSnapshot, 0, len(records))
	for _, r := range records {
		list = append(list, recordToIngestSnapshot(r))
	}
	return list, nil
}

// GetTask 返回当前用户指定的单个转换任务状态。
func (s *IngestService) GetTask(ctx context.Context, userID int64, taskID string) (*IngestTaskSnapshot, error) {
	if s.repo == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "转换任务不存在")
	}
	rec, err := s.repo.GetByIDForUser(ctx, strings.TrimSpace(taskID), userID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "转换任务不存在或无权访问")
	}
	snap := recordToIngestSnapshot(rec)
	return &snap, nil
}

// CancelTask 取消当前用户排队中或运行中的转换任务（保留已完成切片断点，支持后续续跑）。
func (s *IngestService) CancelTask(ctx context.Context, userID int64, taskID string) error {
	if s.repo == nil {
		return gerror.NewCode(gcode.CodeNotFound, "转换任务不存在")
	}
	rec, err := s.repo.GetByIDForUser(ctx, strings.TrimSpace(taskID), userID)
	if err != nil {
		return err
	}
	if rec == nil {
		return gerror.NewCode(gcode.CodeNotFound, "转换任务不存在或无权操作")
	}
	if rec.Status == "queued" {
		now := time.Now().UTC()
		rec.Status = "cancelled"
		rec.ErrorMessage = "已取消排队（已保留切片断点，可随时点击续跑）"
		rec.FinishedAt = &now
		rec.Logs = appendIngestLogLine(rec.Logs, "用户取消了排队任务")
		return s.repo.UpdateProgress(ctx, rec)
	}
	if rec.Status != "running" {
		return nil
	}

	s.mu.RLock()
	cancelFn := s.activeCancels[rec.ID]
	s.mu.RUnlock()
	if cancelFn != nil {
		cancelFn()
		return nil
	}

	// 若未命中内存取消句柄（例如刚从异常退出恢复前），直接落库标记已取消。
	now := time.Now().UTC()
	rec.Status = "cancelled"
	rec.ErrorMessage = "转换任务已取消（已保留已完成切片断点）"
	rec.FinishedAt = &now
	rec.Logs = appendIngestLogLine(rec.Logs, "任务已标记取消")
	return s.repo.UpdateProgress(ctx, rec)
}

// ResumeTask 将失败或已取消的任务重新放入队列，从磁盘已完成的切片断点接着跑完。
func (s *IngestService) ResumeTask(ctx context.Context, userID int64, taskID string) (*IngestTaskSnapshot, error) {
	if s.repo == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "转换任务不存在")
	}
	rec, err := s.repo.GetByIDForUser(ctx, strings.TrimSpace(taskID), userID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "转换任务不存在或无权操作")
	}
	if rec.Status == "running" || rec.Status == "queued" {
		snap := recordToIngestSnapshot(rec)
		return &snap, nil
	}
	if rec.Status == "succeeded" {
		return nil, gerror.NewCode(gcode.CodeInvalidOperation, "该任务已成功入库，无需续跑")
	}

	absWorkDir, err := s.resolveIngestWorkDir(rec.WorkRelDir)
	if err != nil {
		return nil, err
	}
	if _, loadErr := loadIngestChunks(absWorkDir); loadErr != nil {
		return nil, gerror.NewCode(gcode.CodeInvalidOperation, "该任务的切片断点文件不存在或已清理，请重新采集导入")
	}
	if rec.Stage == "sft" {
		if _, _, _, _, _, isDirect := loadIngestDirectCache(absWorkDir); !isDirect && (s.ai == nil || !s.ai.IsConfigured(ctx)) {
			return nil, gerror.NewCode(gcode.CodeInvalidOperation, "请先配置 OpenAI 兼容接口后再续跑 SFT 转换任务")
		}
	}

	rec.Status = "queued"
	rec.ErrorMessage = ""
	rec.FinishedAt = nil
	rec.Logs = appendIngestLogLine(rec.Logs, "用户手动触发断点续跑，已重新加入队列")
	if err = s.repo.UpdateProgress(ctx, rec); err != nil {
		return nil, err
	}
	s.wakeQueue()
	snap := recordToIngestSnapshot(rec)
	return &snap, nil
}

// DeleteTask 删除当前用户的非运行中任务（支持删除排队中、已完成、失败或已取消任务），并清理断点目录。
func (s *IngestService) DeleteTask(ctx context.Context, userID int64, taskID string) error {
	if s.repo == nil {
		return gerror.NewCode(gcode.CodeNotFound, "转换任务不存在")
	}
	rec, err := s.repo.GetByIDForUser(ctx, strings.TrimSpace(taskID), userID)
	if err != nil {
		return err
	}
	if rec == nil {
		return gerror.NewCode(gcode.CodeNotFound, "转换任务不存在或无权删除")
	}
	if rec.Status == "running" {
		return gerror.NewCode(gcode.CodeInvalidOperation, "请先取消正在转换中的任务，再执行删除")
	}
	deleted, err := s.repo.DeleteForUser(ctx, rec.ID, userID)
	if err != nil {
		return err
	}
	if deleted && rec.WorkRelDir != "" {
		if absDir, pathErr := s.resolveIngestWorkDir(rec.WorkRelDir); pathErr == nil {
			_ = os.RemoveAll(absDir)
		}
	}
	return nil
}

func (s *IngestService) executePersistedTask(parentCtx context.Context, rec *store.IngestTaskRecord) {
	taskCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	s.mu.Lock()
	s.activeCancels[rec.ID] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.activeCancels, rec.ID)
		s.mu.Unlock()
	}()

	var taskMu sync.Mutex
	persist := func() {
		taskMu.Lock()
		cp := *rec
		cp.Logs = append([]string(nil), rec.Logs...)
		taskMu.Unlock()
		_ = s.repo.UpdateProgress(context.Background(), &cp)
	}
	appendLog := func(msg string) {
		taskMu.Lock()
		rec.Logs = appendIngestLogLine(rec.Logs, msg)
		taskMu.Unlock()
	}
	finishErr := func(status, msg string) {
		now := time.Now().UTC()
		taskMu.Lock()
		rec.Status = status
		rec.ErrorMessage = msg
		rec.FinishedAt = &now
		rec.Logs = appendIngestLogLine(rec.Logs, msg)
		taskMu.Unlock()
		persist()
	}

	// 启动前若服务是重启恢复进来的，记录一条清晰续跑日志。
	resumedFromRestart := rec.Status == "running"
	rec.Status = "running"
	rec.ErrorMessage = ""
	if resumedFromRestart {
		appendLog("检测到服务重启，正在从已完成切片断点自动续跑…")
	} else {
		appendLog(fmt.Sprintf("开始执行全量转换（%s），共 %d 个切片", strings.ToUpper(rec.Stage), rec.TotalChunks))
	}
	persist()

	absWorkDir, err := s.resolveIngestWorkDir(rec.WorkRelDir)
	if err != nil {
		finishErr("failed", "定位断点目录失败: "+err.Error())
		return
	}
	chunks, err := loadIngestChunks(absWorkDir)
	if err != nil || len(chunks) == 0 {
		finishErr("failed", "切片断点文件缺失，无法继续转换，请重新导入资料")
		return
	}
	rec.TotalChunks = len(chunks)

	var (
		normalized    []byte
		format        string
		count         int
		preview       []json.RawMessage
		sampleSources []model.DatasetSampleSource
	)

	directNorm, directFmt, directCnt, directPreview, directSources, isDirectSFT := loadIngestDirectCache(absWorkDir)

	if rec.Stage == "pt" {
		format = "text"
		var buf bytes.Buffer
		preview = make([]json.RawMessage, 0, 3)
		sampleSources = make([]model.DatasetSampleSource, 0, len(chunks))
		for i, ch := range chunks {
			if taskCtx.Err() != nil {
				if parentCtx.Err() != nil {
					// 进程正在退出重启，保持 running 状态以便重启后自动续跑。
					persist()
					return
				}
				finishErr("cancelled", "转换任务已取消")
				return
			}
			lineBytes, _ := json.Marshal(map[string]string{"text": ch.Content})
			buf.Write(lineBytes)
			buf.WriteByte('\n')
			sampleSources = append(sampleSources, model.DatasetSampleSource{
				LineNo:     count,
				Stage:      "pt",
				SourceHash: chunkSourceHash(ch),
				SampleHash: computeSampleHash(lineBytes),
				SourcePath: ch.SourcePath,
			})
			count++
			if len(preview) < 3 {
				preview = append(preview, json.RawMessage(lineBytes))
			}
			rec.ProcessedChunks = i + 1
			rec.GeneratedSamples = count
			rec.Progress = float64(i+1) / float64(len(chunks)) * 95.0
		}
		normalized = buf.Bytes()
		appendLog(fmt.Sprintf("PT 切片完成，共生成 %d 条纯文本样本", count))
		persist()
	} else if isDirectSFT {
		normalized = directNorm
		format = directFmt
		count = directCnt
		preview = directPreview
		sampleSources = directSources
		rec.ProcessedChunks = len(chunks)
		rec.GeneratedSamples = count
		rec.Progress = 95.0
		appendLog(fmt.Sprintf("检测到标准 %s 数据集，免 AI 直接归一化 %d 条样本", format, count))
		persist()
	} else {
		format = "messages"
		samples, synthErr := s.synthesizeAllSFTWithCheckpoint(
			taskCtx, parentCtx, absWorkDir, rec, &taskMu, persist, appendLog, chunks,
		)
		if synthErr != nil {
			if parentCtx.Err() != nil {
				// 容器优雅关闭：不标失败/取消，保持 running，下次启动自动从断点接着跑！
				appendLog("服务正在重启，已保存当前切片断点，待重启后自动续跑")
				persist()
				return
			}
			if taskCtx.Err() != nil {
				finishErr("cancelled", "转换任务已手动取消（已完成切片已保留，可随时续跑）")
				return
			}
			finishErr("failed", synthErr.Error())
			return
		}
		if len(samples) == 0 {
			finishErr("failed", "AI 未能从资料中生成有效问答样本，请检查 AI 接口响应或调整要求")
			return
		}
		var buf bytes.Buffer
		preview = make([]json.RawMessage, 0, 3)
		sampleSources = make([]model.DatasetSampleSource, 0, len(samples))
		for idx, item := range samples {
			buf.Write(item.Raw)
			buf.WriteByte('\n')
			sampleSources = append(sampleSources, model.DatasetSampleSource{
				LineNo:     idx,
				Stage:      "sft",
				SourceHash: item.SourceHash,
				SampleHash: computeSampleHash(item.Raw),
				SourcePath: item.SourcePath,
			})
			if len(preview) < 3 {
				preview = append(preview, item.Raw)
			}
		}
		normalized = buf.Bytes()
		count = len(samples)
	}

	if taskCtx.Err() != nil {
		if parentCtx.Err() != nil {
			persist()
			return
		}
		finishErr("cancelled", "转换任务已取消")
		return
	}

	if s.datasets == nil {
		finishErr("failed", "数据集服务未初始化，无法保存生成的数据集")
		return
	}
	filename := sanitizeOutputFilename(rec.Name) + ".jsonl"
	ds, err := s.datasets.SaveNormalizedWithSources(
		context.Background(), rec.UserID, rec.Name, filename, format, normalized, count, preview, sampleSources,
	)
	if err != nil {
		finishErr("failed", "保存生成的数据集失败: "+err.Error())
		return
	}

	// 入库成功后清理临时切片断点目录，并自动从转换队列移除该已完成任务。
	_ = os.RemoveAll(absWorkDir)
	if _, delErr := s.repo.DeleteForUser(context.Background(), rec.ID, rec.UserID); delErr != nil {
		g.Log().Warningf(context.Background(), "自动移除已完成资料转换任务失败 (task=%s): %v", rec.ID, delErr)
		// 兜底落为 succeeded，避免任务残留在 running 状态导致重启后重复入库。
		now := time.Now().UTC()
		taskMu.Lock()
		rec.Status = "succeeded"
		rec.Format = ds.Format
		rec.Progress = 100.0
		rec.ProcessedChunks = len(chunks)
		rec.GeneratedSamples = ds.SampleCount
		rec.DatasetID = ds.ID
		rec.DatasetName = ds.Name
		rec.ErrorMessage = ""
		rec.FinishedAt = &now
		rec.Logs = appendIngestLogLine(rec.Logs, fmt.Sprintf("数据集已入库：%s（%d 条 · %s）", ds.Name, ds.SampleCount, ds.Format))
		taskMu.Unlock()
		persist()
	}
}

// synthesizedSample 携带单条 AI 合成样本及其来源切片指纹，确保落库时每行都准确绑定原文溯源。
type synthesizedSample struct {
	Raw        json.RawMessage
	SourceHash string
	SourcePath string
}

// synthesizeAllSFTWithCheckpoint 结合磁盘断点缓存进行 3 并发 AI 合成：
// 跳过已落盘的切片序号，每完成 1 块立即原子落盘并回写进度，重启后绝不重复烧 Token。
func (s *IngestService) synthesizeAllSFTWithCheckpoint(
	taskCtx, parentCtx context.Context,
	workDir string,
	rec *store.IngestTaskRecord,
	taskMu *sync.Mutex,
	persist func(),
	appendLog func(string),
	chunks []SourceChunk,
) ([]synthesizedSample, error) {
	cached := loadChunkResults(workDir)
	ordered := make([][]json.RawMessage, len(chunks))
	todo := make([]SourceChunk, 0, len(chunks))

	var (
		processed   int
		totalSample int
	)
	for i, ch := range chunks {
		if items, ok := cached[i]; ok {
			ordered[i] = items
			processed++
			totalSample += len(items)
		} else {
			ch.Index = i
			todo = append(todo, ch)
		}
	}

	flattenOrdered := func() []synthesizedSample {
		all := make([]synthesizedSample, 0, totalSample)
		for i, list := range ordered {
			if len(list) == 0 {
				continue
			}
			srcHash := chunkSourceHash(chunks[i])
			srcPath := chunks[i].SourcePath
			for _, raw := range list {
				all = append(all, synthesizedSample{
					Raw:        raw,
					SourceHash: srcHash,
					SourcePath: srcPath,
				})
			}
		}
		return all
	}

	if processed > 0 {
		appendLog(fmt.Sprintf("已从断点恢复 %d/%d 个已完成切片（累计 %d 条样本），跳过重复请求", processed, len(chunks), totalSample))
		taskMu.Lock()
		rec.ProcessedChunks = processed
		rec.GeneratedSamples = totalSample
		rec.Progress = float64(processed) / float64(len(chunks)) * 95.0
		taskMu.Unlock()
		persist()
	}

	if len(todo) == 0 {
		return flattenOrdered(), nil
	}

	const workerCount = 3
	type chunkResult struct {
		index   int
		samples []json.RawMessage
		err     error
	}

	jobs := make(chan SourceChunk)
	results := make(chan chunkResult, len(todo))

	var wg sync.WaitGroup
	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ch := range jobs {
				if taskCtx.Err() != nil {
					return
				}
				items, err := s.synthesizeChunkSFT(taskCtx, ch, rec.Instruction, rec.SystemPrompt, 2)
				results <- chunkResult{index: ch.Index, samples: items, err: err}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for _, ch := range todo {
			select {
			case <-taskCtx.Done():
				return
			case jobs <- ch:
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	var (
		failedCount int
		lastErr     error
	)

	for res := range results {
		if res.err != nil {
			if taskCtx.Err() != nil || parentCtx.Err() != nil {
				continue
			}
			failedCount++
			lastErr = res.err
			processed++
			appendLog(fmt.Sprintf("切片 #%d 生成失败（已跳过）: %v", res.index+1, truncateText(res.err.Error(), 120)))
		} else {
			ordered[res.index] = res.samples
			processed++
			totalSample += len(res.samples)
			// 每完成一块立即原子落盘，保障重启后断点精确到单块切片。
			if saveErr := saveChunkResult(workDir, res.index, res.samples); saveErr != nil {
				appendLog(fmt.Sprintf("切片 #%d 断点落盘警告: %v", res.index+1, saveErr))
			}
			if processed == 1 || processed%3 == 0 || processed == len(chunks) {
				appendLog(fmt.Sprintf("已完成 %d/%d 个切片，累计生成 %d 条 SFT 样本", processed, len(chunks), totalSample))
			}
		}
		taskMu.Lock()
		rec.ProcessedChunks = processed
		rec.GeneratedSamples = totalSample
		rec.Progress = float64(processed) / float64(len(chunks)) * 95.0
		taskMu.Unlock()
		persist()
	}

	if taskCtx.Err() != nil {
		return nil, taskCtx.Err()
	}
	all := flattenOrdered()
	if len(all) == 0 && lastErr != nil {
		return nil, fmt.Errorf("全部 %d 个切片合成均失败，最后错误: %v", failedCount, lastErr)
	}
	return all, nil
}

func (s *IngestService) resolveIngestWorkDir(relDir string) (string, error) {
	baseDir := "/data"
	if s.cfg != nil && strings.TrimSpace(s.cfg.DataDir) != "" {
		baseDir = s.cfg.DataDir
	}
	return safeJoin(baseDir, relDir)
}

func recordToIngestSnapshot(rec *store.IngestTaskRecord) IngestTaskSnapshot {
	snap := IngestTaskSnapshot{
		ID:               rec.ID,
		SessionID:        rec.SessionID,
		Name:             rec.Name,
		SourceType:       rec.SourceType,
		Stage:            rec.Stage,
		Format:           rec.Format,
		Status:           rec.Status,
		ProcessedChunks:  rec.ProcessedChunks,
		TotalChunks:      rec.TotalChunks,
		GeneratedSamples: rec.GeneratedSamples,
		Progress:         rec.Progress,
		DatasetID:        rec.DatasetID,
		DatasetName:      rec.DatasetName,
		ErrorMessage:     rec.ErrorMessage,
		Logs:             append([]string(nil), rec.Logs...),
		CreatedAt:        rec.CreatedAt.UTC().Format(time.RFC3339),
	}
	if snap.Logs == nil {
		snap.Logs = []string{}
	}
	if rec.FinishedAt != nil {
		s := rec.FinishedAt.UTC().Format(time.RFC3339)
		snap.FinishedAt = &s
	}
	return snap
}

func formatIngestLog(msg string) string {
	return fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
}

func appendIngestLogLine(logs []string, msg string) []string {
	logs = append(logs, formatIngestLog(msg))
	if len(logs) > 80 {
		logs = logs[len(logs)-80:]
	}
	return logs
}
