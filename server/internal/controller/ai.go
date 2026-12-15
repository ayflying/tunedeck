package controller

import (
	"context"

	systemv1 "tunedeck/server/api/system/v1"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
)

// AIController 负责 OpenAI 兼容接口配置的查询、保存与连通性测试。
type AIController struct {
	aiSvc *service.AIService
}

func NewAIController(aiSvc *service.AIService) *AIController {
	return &AIController{aiSvc: aiSvc}
}

func (c *AIController) GetConfig(ctx context.Context, _ *systemv1.GetAIConfigReq) (*systemv1.GetAIConfigRes, error) {
	view, err := c.aiSvc.GetView(ctx)
	if err != nil {
		return nil, err
	}
	return &systemv1.GetAIConfigRes{Config: view}, nil
}

func (c *AIController) SaveConfig(ctx context.Context, req *systemv1.SaveAIConfigReq) (*systemv1.SaveAIConfigRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := c.aiSvc.SaveConfig(ctx, user, service.AIProviderConfig{
		BaseURL: req.BaseURL,
		APIKey:  req.APIKey,
		Model:   req.Model,
	})
	if err != nil {
		return nil, err
	}
	return &systemv1.SaveAIConfigRes{Config: view}, nil
}

func (c *AIController) TestConfig(ctx context.Context, req *systemv1.TestAIConfigReq) (*systemv1.TestAIConfigRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	var override *service.AIProviderConfig
	if req.BaseURL != "" || req.APIKey != "" || req.Model != "" {
		override = &service.AIProviderConfig{
			BaseURL: req.BaseURL,
			APIKey:  req.APIKey,
			Model:   req.Model,
		}
	}
	reply, err := c.aiSvc.TestConnection(ctx, user, override)
	if err != nil {
		return nil, err
	}
	return &systemv1.TestAIConfigRes{OK: true, Reply: reply}, nil
}
