package controller

import (
	"context"

	systemv1 "tunedeck/server/api/system/v1"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
)

// ModelController 负责公共底座模型的异步拉取、日志监视、取消与删除管理。
type ModelController struct {
	modelSvc *service.ModelService
}

func NewModelController(modelSvc *service.ModelService) *ModelController {
	return &ModelController{modelSvc: modelSvc}
}

func (c *ModelController) ListDownloads(ctx context.Context, _ *systemv1.ListModelDownloadsReq) (*systemv1.ListModelDownloadsRes, error) {
	tasks, err := c.modelSvc.ListDownloads(ctx)
	if err != nil {
		return nil, err
	}
	return &systemv1.ListModelDownloadsRes{Tasks: tasks}, nil
}

func (c *ModelController) StartDownload(ctx context.Context, req *systemv1.StartModelDownloadReq) (*systemv1.StartModelDownloadRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	task, err := c.modelSvc.StartDownload(ctx, user, service.StartModelDownloadInput{
		RepoID:    req.RepoID,
		LocalName: req.LocalName,
		Source:    req.Source,
		Revision:  req.Revision,
		Token:     req.Token,
	})
	if err != nil {
		return nil, err
	}
	return &systemv1.StartModelDownloadRes{Task: task}, nil
}

func (c *ModelController) GetDownload(ctx context.Context, req *systemv1.GetModelDownloadReq) (*systemv1.GetModelDownloadRes, error) {
	task, err := c.modelSvc.GetDownload(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	return &systemv1.GetModelDownloadRes{Task: task}, nil
}

func (c *ModelController) DownloadLogs(ctx context.Context, req *systemv1.ModelDownloadLogsReq) (*systemv1.ModelDownloadLogsRes, error) {
	resp, err := c.modelSvc.ReadDownloadLogs(ctx, req.ID, req.Offset)
	if err != nil {
		return nil, err
	}
	return &systemv1.ModelDownloadLogsRes{
		Content:    resp.Content,
		NextOffset: resp.NextOffset,
		EOF:        resp.EOF,
	}, nil
}

func (c *ModelController) CancelDownload(ctx context.Context, req *systemv1.CancelModelDownloadReq) (*systemv1.CancelModelDownloadRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.modelSvc.CancelDownload(ctx, user, req.ID); err != nil {
		return nil, err
	}
	return &systemv1.CancelModelDownloadRes{OK: true}, nil
}

func (c *ModelController) DeleteModel(ctx context.Context, req *systemv1.DeleteModelReq) (*systemv1.DeleteModelRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.modelSvc.DeleteBaseModel(ctx, user, req.Name); err != nil {
		return nil, err
	}
	return &systemv1.DeleteModelRes{OK: true}, nil
}
