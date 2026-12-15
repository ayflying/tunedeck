package controller

import (
	"context"

	systemv1 "tunedeck/server/api/system/v1"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/model"
	"tunedeck/server/internal/service"
	"tunedeck/server/internal/trainerclient"
)

// HealthController 提供给容器编排健康检查的公开探针接口。
type HealthController struct{}

func NewHealthController() *HealthController {
	return &HealthController{}
}

func (c *HealthController) Health(_ context.Context, _ *systemv1.HealthReq) (*systemv1.HealthRes, error) {
	return &systemv1.HealthRes{Status: "ok"}, nil
}

// SystemController 提供登录后的 GPU/训练器实时状态、仪表盘聚合与底座模型列表。
type SystemController struct {
	trainer      *trainerclient.Client
	modelSvc     *service.ModelService
	dashboardSvc *service.DashboardService
}

func NewSystemController(
	trainer *trainerclient.Client,
	modelSvc *service.ModelService,
	dashboardSvc *service.DashboardService,
) *SystemController {
	return &SystemController{
		trainer:      trainer,
		modelSvc:     modelSvc,
		dashboardSvc: dashboardSvc,
	}
}

func (c *SystemController) Status(ctx context.Context, _ *systemv1.SystemStatusReq) (*systemv1.SystemStatusRes, error) {
	health, err := c.trainer.Health(ctx)
	if err != nil {
		return nil, err
	}
	return &systemv1.SystemStatusRes{
		Trainer:            health,
		DefaultHyperparams: model.DefaultHyperparams(),
	}, nil
}

func (c *SystemController) Dashboard(ctx context.Context, req *systemv1.DashboardReq) (*systemv1.DashboardRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	data, err := c.dashboardSvc.Build(ctx, user.ID, req.JobID)
	if err != nil {
		return nil, err
	}
	return &systemv1.DashboardRes{DashboardData: data}, nil
}

func (c *SystemController) ListModels(ctx context.Context, _ *systemv1.ListModelsReq) (*systemv1.ListModelsRes, error) {
	models, err := c.modelSvc.ListBaseModels(ctx)
	if err != nil {
		return nil, err
	}
	return &systemv1.ListModelsRes{Models: models}, nil
}
