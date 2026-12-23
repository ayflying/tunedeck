package controller

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"

	datasetv1 "tunedeck/server/api/dataset/v1"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
)

// IngestController 提供智能资料采集（文件/ZIP/Git/网页）、AI 分类预览与异步转换入库接口。
type IngestController struct {
	ingestSvc *service.IngestService
}

func NewIngestController(ingestSvc *service.IngestService) *IngestController {
	return &IngestController{ingestSvc: ingestSvc}
}

func (c *IngestController) Analyze(ctx context.Context, req *datasetv1.AnalyzeIngestReq) (*datasetv1.AnalyzeIngestRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}

	var uploaded []service.UploadedSourceFile
	if httpReq := g.RequestFromCtx(ctx); httpReq != nil {
		// 兼容前端字段名 files（多文件）或 file（单文件）
		files := httpReq.GetUploadFiles("files")
		if len(files) == 0 {
			if single := httpReq.GetUploadFile("file"); single != nil {
				files = append(files, single)
			}
		}
		for _, uf := range files {
			f, openErr := uf.Open()
			if openErr != nil {
				return nil, gerror.Wrapf(openErr, "打开上传文件 %s 失败", uf.Filename)
			}
			// 单文件/ZIP 最大读取 201MB 留给服务层做精确上限提示
			raw, readErr := io.ReadAll(io.LimitReader(f, 201*1024*1024))
			_ = f.Close()
			if readErr != nil {
				return nil, gerror.Wrapf(readErr, "读取上传文件 %s 失败", uf.Filename)
			}
			uploaded = append(uploaded, service.UploadedSourceFile{
				Filename: uf.Filename,
				Content:  raw,
			})
		}
	}

	analysis, err := c.ingestSvc.Analyze(ctx, user.ID, service.AnalyzeIngestInput{
		Name:          req.Name,
		SourceType:    req.SourceType,
		Instruction:   req.Instruction,
		GitURL:        req.GitURL,
		GitBranch:     req.GitBranch,
		GitUsername:   req.GitUsername,
		GitPassword:   req.GitPassword,
		GitToken:      req.GitToken,
		GitMode:        req.GitMode,
		GitCommitStart: req.GitCommitStart,
		GitCommitEnd:   req.GitCommitEnd,
		GitMaxCommits:  req.GitMaxCommits,
		WebURLs:       req.WebURLs,
		Files:         uploaded,
		UploadIDs:     parseUploadIDList(req.UploadIDs),
	})
	if err != nil {
		return nil, err
	}
	return &datasetv1.AnalyzeIngestRes{Analysis: analysis}, nil
}

func (c *IngestController) InitUpload(ctx context.Context, req *datasetv1.InitIngestUploadReq) (*datasetv1.InitIngestUploadRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := c.ingestSvc.InitUpload(ctx, user.ID, service.InitUploadInput{
		Filename:  req.Filename,
		FileSize:  req.FileSize,
		ChunkSize: req.ChunkSize,
	})
	if err != nil {
		return nil, err
	}
	return &datasetv1.InitIngestUploadRes{Upload: view}, nil
}

func (c *IngestController) UploadChunk(ctx context.Context, req *datasetv1.UploadIngestChunkReq) (*datasetv1.UploadIngestChunkRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	httpReq := g.RequestFromCtx(ctx)
	if httpReq == nil {
		return nil, gerror.NewCode(gcode.CodeInternalError, "无法获取 HTTP 请求上下文")
	}
	uf := httpReq.GetUploadFile("chunk")
	if uf == nil {
		uf = httpReq.GetUploadFile("file")
	}
	if uf == nil {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "缺少分片文件数据（字段名 chunk）")
	}
	f, err := uf.Open()
	if err != nil {
		return nil, gerror.Wrap(err, "打开分片文件流失败")
	}
	defer f.Close()

	view, err := c.ingestSvc.UploadChunk(ctx, user.ID, req.ID, req.ChunkIndex, f)
	if err != nil {
		return nil, err
	}
	return &datasetv1.UploadIngestChunkRes{Chunk: view}, nil
}

func (c *IngestController) AbortUpload(ctx context.Context, req *datasetv1.AbortIngestUploadReq) (*datasetv1.CancelIngestTaskRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.ingestSvc.AbortUpload(ctx, user.ID, req.ID); err != nil {
		return nil, err
	}
	return &datasetv1.CancelIngestTaskRes{OK: true}, nil
}

func parseUploadIDList(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(s), &arr); err == nil {
			return arr
		}
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if id := strings.TrimSpace(p); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func (c *IngestController) RePreview(ctx context.Context, req *datasetv1.RePreviewIngestReq) (*datasetv1.AnalyzeIngestRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	analysis, err := c.ingestSvc.RePreview(ctx, user.ID, req.ID, service.RePreviewInput{
		Stage:          req.Stage,
		Instruction:    req.Instruction,
		SystemPrompt:   req.SystemPrompt,
		UseAI:          req.UseAI,
		SkipDuplicates: req.SkipDuplicates,
	})
	if err != nil {
		return nil, err
	}
	return &datasetv1.AnalyzeIngestRes{Analysis: analysis}, nil
}

func (c *IngestController) StartConvert(ctx context.Context, req *datasetv1.StartConvertIngestReq) (*datasetv1.IngestTaskRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	tasks, err := c.ingestSvc.StartConvertBatch(ctx, user.ID, req.ID, service.StartConvertInput{
		Name:           req.Name,
		Stage:          req.Stage,
		Instruction:    req.Instruction,
		SystemPrompt:   req.SystemPrompt,
		UseAI:          req.UseAI,
		MaxChunks:      req.MaxChunks,
		SkipDuplicates: req.SkipDuplicates,
	})
	if err != nil {
		return nil, err
	}
	first := tasks[0]
	return &datasetv1.IngestTaskRes{Task: &first, Tasks: tasks}, nil
}

func (c *IngestController) ListTasks(ctx context.Context, _ *datasetv1.ListIngestTasksReq) (*datasetv1.ListIngestTasksRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	tasks, err := c.ingestSvc.ListTasks(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &datasetv1.ListIngestTasksRes{
		Tasks: tasks,
	}, nil
}

func (c *IngestController) GetTask(ctx context.Context, req *datasetv1.GetIngestTaskReq) (*datasetv1.IngestTaskRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	task, err := c.ingestSvc.GetTask(ctx, user.ID, req.ID)
	if err != nil {
		return nil, err
	}
	return &datasetv1.IngestTaskRes{Task: task}, nil
}

func (c *IngestController) CancelTask(ctx context.Context, req *datasetv1.CancelIngestTaskReq) (*datasetv1.CancelIngestTaskRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.ingestSvc.CancelTask(ctx, user.ID, req.ID); err != nil {
		return nil, err
	}
	return &datasetv1.CancelIngestTaskRes{OK: true}, nil
}

func (c *IngestController) ResumeTask(ctx context.Context, req *datasetv1.ResumeIngestTaskReq) (*datasetv1.IngestTaskRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	task, err := c.ingestSvc.ResumeTask(ctx, user.ID, req.ID)
	if err != nil {
		return nil, err
	}
	return &datasetv1.IngestTaskRes{Task: task}, nil
}

func (c *IngestController) DeleteTask(ctx context.Context, req *datasetv1.DeleteIngestTaskReq) (*datasetv1.CancelIngestTaskRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.ingestSvc.DeleteTask(ctx, user.ID, req.ID); err != nil {
		return nil, err
	}
	return &datasetv1.CancelIngestTaskRes{OK: true}, nil
}
