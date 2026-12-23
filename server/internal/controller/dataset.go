package controller

import (
	"context"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/net/ghttp"

	datasetv1 "tunedeck/server/api/dataset/v1"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
)

// DatasetController 提供用户隔离的数据集上传、示例导入、查询与删除接口。
type DatasetController struct {
	datasetSvc *service.DatasetService
}

func NewDatasetController(datasetSvc *service.DatasetService) *DatasetController {
	return &DatasetController{datasetSvc: datasetSvc}
}

func (c *DatasetController) List(ctx context.Context, _ *datasetv1.ListDatasetsReq) (*datasetv1.ListDatasetsRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	items, err := c.datasetSvc.ListByUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &datasetv1.ListDatasetsRes{Datasets: items}, nil
}

func (c *DatasetController) Upload(ctx context.Context, req *datasetv1.UploadDatasetReq) (*datasetv1.DatasetRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.File == nil {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "缺少上传文件")
	}
	f, err := req.File.Open()
	if err != nil {
		return nil, gerror.Wrap(err, "打开上传文件失败")
	}
	defer f.Close()

	ds, err := c.datasetSvc.SaveUploaded(ctx, user.ID, req.Name, req.File.Filename, f)
	if err != nil {
		return nil, err
	}
	return &datasetv1.DatasetRes{Dataset: ds}, nil
}

func (c *DatasetController) ImportSample(ctx context.Context, _ *datasetv1.ImportSampleReq) (*datasetv1.DatasetRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	ds, err := c.datasetSvc.ImportSample(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &datasetv1.DatasetRes{Dataset: ds}, nil
}

func (c *DatasetController) Merge(ctx context.Context, req *datasetv1.MergeDatasetsReq) (*datasetv1.DatasetRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	res, err := c.datasetSvc.MergeForUser(ctx, user.ID, service.MergeDatasetsInput{
		Name:          req.Name,
		DatasetIDs:    req.DatasetIDs,
		Deduplicate:   req.Deduplicate,
		DeleteSources: req.DeleteSources,
	})
	if err != nil {
		return nil, err
	}
	return &datasetv1.DatasetRes{
		Dataset:           res.Dataset,
		RemovedDuplicates: res.RemovedDuplicates,
	}, nil
}

func (c *DatasetController) Delete(ctx context.Context, req *datasetv1.DeleteDatasetReq) (*datasetv1.DeleteDatasetRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = c.datasetSvc.DeleteForUser(ctx, user.ID, req.ID); err != nil {
		return nil, err
	}
	return &datasetv1.DeleteDatasetRes{OK: true}, nil
}

// NewDatasetDownloadHandler 返回数据集 JSONL 流式下载处理器（独立于 Controller 绑定，避免路由冲突）。
func NewDatasetDownloadHandler(datasetSvc *service.DatasetService) func(r *ghttp.Request) {
	return func(r *ghttp.Request) {
		user, err := middleware.CurrentUser(r.GetCtx())
		if err != nil {
			r.SetError(err)
			return
		}
		datasetID := r.Get("id").String()
		absPath, filename, err := datasetSvc.ResolveDownloadFile(r.GetCtx(), user.ID, datasetID)
		if err != nil {
			r.SetError(err)
			return
		}
		r.Response.ServeFileDownload(absPath, filename)
	}
}
