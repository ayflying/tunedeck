package controller

import (
	"context"
	"encoding/json"
	"github.com/gogf/gf/v2/net/ghttp"

	comparev1 "tunedeck/server/api/compare/v1"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
	"tunedeck/server/internal/trainerclient"
)

// CompareController 提供微调前（原始底座）与微调后（LoRA）的效果对比接口。
type CompareController struct {
	compareSvc *service.CompareService
}

func NewCompareController(compareSvc *service.CompareService) *CompareController {
	return &CompareController{compareSvc: compareSvc}
}

func (c *CompareController) Status(ctx context.Context, _ *comparev1.CompareStatusReq) (*comparev1.CompareStatusRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	view, err := c.compareSvc.Status(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &comparev1.CompareStatusRes{
		Loaded:      view.Loaded,
		Busy:        view.Busy,
		JobID:       view.JobID,
		JobName:     view.JobName,
		ModelName:   view.ModelName,
		IdleSeconds: view.IdleSeconds,
		Owned:       view.Owned,
	}, nil
}

func (c *CompareController) Run(ctx context.Context, req *comparev1.CompareRunReq) (*comparev1.CompareRunRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	res, err := c.compareSvc.Run(ctx, user.ID, compareInput(req.CompareParams))
	if err != nil {
		return nil, err
	}
	return compareResult(res), nil
}

func compareInput(req comparev1.CompareParams) service.CompareRunInput {
	return service.CompareRunInput{
		JobID:          req.JobID,
		Prompt:         req.Prompt,
		SystemPrompt:   req.SystemPrompt,
		BaseHistory:    req.BaseHistory,
		TunedHistory:   req.TunedHistory,
		Mode:           req.Mode,
		MaxNewTokens:   req.MaxNewTokens,
		Temperature:    req.Temperature,
		TopP:           req.TopP,
		RepeatPenalty:  req.RepeatPenalty,
		EnableThinking: req.EnableThinking,
	}
}

func compareResult(res *service.CompareRunResult) *comparev1.CompareRunRes {
	return &comparev1.CompareRunRes{
		JobID:     res.JobID,
		JobName:   res.JobName,
		ModelName: res.ModelName,
		Mode:      res.Mode,
		Base:      res.Base,
		Tuned:     res.Tuned,
	}
}

func (c *CompareController) Stream(ctx context.Context, req *comparev1.CompareStreamReq) (*comparev1.CompareStreamRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	w := ghttp.RequestFromCtx(ctx).Response
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	enc := json.NewEncoder(w.Writer)
	emit := func(delta trainerclient.CompareDelta) error {
		if err := enc.Encode(delta); err != nil {
			return err
		}
		w.Writer.Flush()
		return nil
	}
	res, err := c.compareSvc.Stream(ctx, user.ID, compareInput(req.CompareParams), emit)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil
		}
		return nil, enc.Encode(map[string]string{"type": "error", "message": err.Error()})
	}
	return nil, enc.Encode(map[string]any{"type": "done", "result": compareResult(res)})
}

func (c *CompareController) Unload(ctx context.Context, _ *comparev1.CompareUnloadReq) (*comparev1.CompareUnloadRes, error) {
	if _, err := middleware.CurrentUser(ctx); err != nil {
		return nil, err
	}
	unloaded, err := c.compareSvc.Unload(ctx)
	if err != nil {
		return nil, err
	}
	return &comparev1.CompareUnloadRes{
		OK:       true,
		Unloaded: unloaded,
	}, nil
}
