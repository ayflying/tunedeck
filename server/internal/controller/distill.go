package controller

import (
	"context"

	datasetv1 "tunedeck/server/api/dataset/v1"
	"tunedeck/server/internal/middleware"
)

func (c *DatasetController) DistillScan(ctx context.Context, req *datasetv1.DistillScanReq) (*datasetv1.DistillScanRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	return c.datasetSvc.ScanDistill(ctx, user.ID, req.DistillInput)
}

func (c *IngestController) DistillGenerate(ctx context.Context, req *datasetv1.DistillGenerateReq) (*datasetv1.DistillGenerateRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	return c.ingestSvc.GenerateDistill(ctx, user.ID, req.DistillInput)
}
