package controller

import (
	"context"
	"fmt"
	"net/url"

	"github.com/gogf/gf/v2/net/ghttp"

	jobv1 "tunedeck/server/api/job/v1"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
)

// JobController 提供用户隔离的训练任务全生命周期管理接口。
type JobController struct {
	jobSvc *service.JobService
}

func NewJobController(jobSvc *service.JobService) *JobController {
	return &JobController{jobSvc: jobSvc}
}

func (c *JobController) List(ctx context.Context, _ *jobv1.ListJobsReq) (*jobv1.ListJobsRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	items, err := c.jobSvc.ListByUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &jobv1.ListJobsRes{Jobs: items}, nil
}

func (c *JobController) Create(ctx context.Context, req *jobv1.CreateJobReq) (*jobv1.JobRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	job, err := c.jobSvc.CreateAndStart(ctx, user.ID, service.CreateJobInput{
		Name:           req.Name,
		ModelName:      req.ModelName,
		DatasetID:      req.DatasetID,
		DatasetIDs:     req.DatasetIDs,
		Stage:          req.Stage,
		FinetuningType: req.FinetuningType,
		Template:       req.Template,
		ResumeJobID:    req.ResumeJobID,
		Hyperparams:    req.Hyperparams,
	})
	if err != nil {
		return nil, err
	}
	return &jobv1.JobRes{Job: job}, nil
}

func (c *JobController) Update(ctx context.Context, req *jobv1.UpdateJobReq) (*jobv1.JobRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	job, err := c.jobSvc.UpdateQueuedForUser(ctx, user.ID, req.ID, service.CreateJobInput{
		Name:           req.Name,
		ModelName:      req.ModelName,
		DatasetID:      req.DatasetID,
		DatasetIDs:     req.DatasetIDs,
		Stage:          req.Stage,
		FinetuningType: req.FinetuningType,
		Template:       req.Template,
		ResumeJobID:    req.ResumeJobID,
		Hyperparams:    req.Hyperparams,
	})
	if err != nil {
		return nil, err
	}
	return &jobv1.JobRes{Job: job}, nil
}

func (c *JobController) Get(ctx context.Context, req *jobv1.GetJobReq) (*jobv1.JobRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	job, err := c.jobSvc.GetForUser(ctx, user.ID, req.ID)
	if err != nil {
		return nil, err
	}
	return &jobv1.JobRes{Job: job}, nil
}

func (c *JobController) Stop(ctx context.Context, req *jobv1.StopJobReq) (*jobv1.OKRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.jobSvc.StopForUser(ctx, user.ID, req.ID); err != nil {
		return nil, err
	}
	return &jobv1.OKRes{OK: true}, nil
}

func (c *JobController) Resume(ctx context.Context, req *jobv1.ResumeJobReq) (*jobv1.JobRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	job, err := c.jobSvc.ResumeForUser(ctx, user.ID, req.ID)
	if err != nil {
		return nil, err
	}
	return &jobv1.JobRes{Job: job}, nil
}

func (c *JobController) Delete(ctx context.Context, req *jobv1.DeleteJobReq) (*jobv1.OKRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.jobSvc.DeleteForUser(ctx, user.ID, req.ID); err != nil {
		return nil, err
	}
	return &jobv1.OKRes{OK: true}, nil
}

func (c *JobController) Logs(ctx context.Context, req *jobv1.GetJobLogsReq) (*jobv1.GetJobLogsRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.jobSvc.ReadLogs(ctx, user.ID, req.ID, req.Offset)
	if err != nil {
		return nil, err
	}
	return &jobv1.GetJobLogsRes{
		Content:    resp.Content,
		NextOffset: resp.NextOffset,
		EOF:        resp.EOF,
	}, nil
}

func (c *JobController) Artifacts(ctx context.Context, req *jobv1.ListArtifactsReq) (*jobv1.ListArtifactsRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	files, err := c.jobSvc.ListArtifacts(ctx, user.ID, req.ID)
	if err != nil {
		return nil, err
	}
	return &jobv1.ListArtifactsRes{Files: files}, nil
}

// NewJobDownloadHandler 返回流式任务产物下载处理器（独立于 Controller 方法，避免被 GoFrame Bind 自动注册冲突路由）。
func NewJobDownloadHandler(jobSvc *service.JobService) func(r *ghttp.Request) {
	return func(r *ghttp.Request) {
		user, err := middleware.CurrentUser(r.GetCtx())
		if err != nil {
			r.SetError(err)
			return
		}
		jobID := r.Get("id").String()
		relPath := r.GetQuery("path").String()
		absPath, filename, err := jobSvc.ResolveArtifactFile(r.GetCtx(), user.ID, jobID, relPath)
		if err != nil {
			r.SetError(err)
			return
		}
		r.Response.ServeFileDownload(absPath, filename)
	}
}

// NewJobArchiveHandler 将指定训练任务的最终 LoRA 产物一键打包为 ZIP 流式下载。
func NewJobArchiveHandler(jobSvc *service.JobService) func(r *ghttp.Request) {
	return func(r *ghttp.Request) {
		user, err := middleware.CurrentUser(r.GetCtx())
		if err != nil {
			r.SetError(err)
			return
		}
		jobID := r.Get("id").String()
		archiveName, entries, err := jobSvc.PrepareArtifactsArchive(r.GetCtx(), user.ID, jobID)
		if err != nil {
			r.SetError(err)
			return
		}
		escaped := url.PathEscape(archiveName)
		r.Response.Header().Set("Content-Type", "application/zip")
		r.Response.Header().Set(
			"Content-Disposition",
			fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, archiveName, escaped),
		)
		if err = service.StreamArtifactsArchive(r.Response.Writer, entries); err != nil {
			r.SetError(err)
		}
	}
}
