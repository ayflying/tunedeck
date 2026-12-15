package controller

import (
	"context"

	"github.com/gogf/gf/v2/net/ghttp"

	exportv1 "tunedeck/server/api/export/v1"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
)

// ExportController 提供单/多 LoRA 模型融合与 HF/GGUF 导出的用户隔离管理接口。
type ExportController struct {
	exportSvc *service.ExportService
}

func NewExportController(exportSvc *service.ExportService) *ExportController {
	return &ExportController{exportSvc: exportSvc}
}

func (c *ExportController) List(ctx context.Context, _ *exportv1.ListExportsReq) (*exportv1.ListExportsRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	items, err := c.exportSvc.ListByUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &exportv1.ListExportsRes{Exports: items}, nil
}

func (c *ExportController) Create(ctx context.Context, req *exportv1.CreateExportReq) (*exportv1.ExportRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	sources := make([]service.CreateExportSourceInput, 0, len(req.Sources))
	for _, s := range req.Sources {
		sources = append(sources, service.CreateExportSourceInput{
			JobID:  s.JobID,
			Weight: s.Weight,
		})
	}
	exp, err := c.exportSvc.CreateAndStart(ctx, user.ID, service.CreateExportInput{
		Name:         req.Name,
		Sources:      sources,
		MergeMethod:  req.MergeMethod,
		ExportFormat: req.ExportFormat,
		Quantization: req.Quantization,
		KeepMergedHF: req.KeepMergedHF,
	})
	if err != nil {
		return nil, err
	}
	return &exportv1.ExportRes{Export: exp}, nil
}

func (c *ExportController) Get(ctx context.Context, req *exportv1.GetExportReq) (*exportv1.ExportRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	exp, err := c.exportSvc.GetForUser(ctx, user.ID, req.ID)
	if err != nil {
		return nil, err
	}
	return &exportv1.ExportRes{Export: exp}, nil
}

func (c *ExportController) Stop(ctx context.Context, req *exportv1.StopExportReq) (*exportv1.OKRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.exportSvc.StopForUser(ctx, user.ID, req.ID); err != nil {
		return nil, err
	}
	return &exportv1.OKRes{OK: true}, nil
}

func (c *ExportController) Delete(ctx context.Context, req *exportv1.DeleteExportReq) (*exportv1.OKRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.exportSvc.DeleteForUser(ctx, user.ID, req.ID); err != nil {
		return nil, err
	}
	return &exportv1.OKRes{OK: true}, nil
}

func (c *ExportController) Logs(ctx context.Context, req *exportv1.GetExportLogsReq) (*exportv1.GetExportLogsRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.exportSvc.ReadLogs(ctx, user.ID, req.ID, req.Offset)
	if err != nil {
		return nil, err
	}
	return &exportv1.GetExportLogsRes{
		Content:    resp.Content,
		NextOffset: resp.NextOffset,
		EOF:        resp.EOF,
	}, nil
}

func (c *ExportController) Artifacts(ctx context.Context, req *exportv1.ListExportArtifactsReq) (*exportv1.ListExportArtifactsRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	files, err := c.exportSvc.ListArtifacts(ctx, user.ID, req.ID)
	if err != nil {
		return nil, err
	}
	return &exportv1.ListExportArtifactsRes{Files: files}, nil
}

// NewExportDownloadHandler 返回流式融合导出产物（GGUF / Modelfile / safetensors）下载处理器，
// 独立于 Controller 方法以避免被 GoFrame Bind 自动注册冲突路由。
func NewExportDownloadHandler(exportSvc *service.ExportService) func(r *ghttp.Request) {
	return func(r *ghttp.Request) {
		user, err := middleware.CurrentUser(r.GetCtx())
		if err != nil {
			r.SetError(err)
			return
		}
		exportID := r.Get("id").String()
		relPath := r.GetQuery("path").String()
		absPath, filename, err := exportSvc.ResolveArtifactFile(r.GetCtx(), user.ID, exportID, relPath)
		if err != nil {
			r.SetError(err)
			return
		}
		r.Response.ServeFileDownload(absPath, filename)
	}
}
