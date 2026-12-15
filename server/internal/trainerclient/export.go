package trainerclient

import (
	"context"
	"fmt"
	"net/http"

	"tunedeck/server/internal/model"
)

// StartExportRequest 发给 trainer 启动单/多 LoRA 模型融合与导出的完整请求体。
type StartExportRequest struct {
	ExportID     string               `json:"exportId"`
	Name         string               `json:"name"`
	ModelName    string               `json:"modelName"`
	ModelPath    string               `json:"modelPath"`
	Sources      []model.ExportSource `json:"sources"`
	MergeMethod  string               `json:"mergeMethod"`
	ExportFormat string               `json:"exportFormat"`
	Quantization string               `json:"quantization"`
	KeepMergedHF bool                 `json:"keepMergedHf"`
	OutputRelDir string               `json:"outputRelDir"`
	LogRelPath   string               `json:"logRelPath"`
}

// ExportStatusResp trainer 返回的单个融合导出任务实时快照。
type ExportStatusResp struct {
	ExportID        string  `json:"exportId"`
	Status          string  `json:"status"`
	Progress        float64 `json:"progress"`
	StageLabel      string  `json:"stageLabel"`
	ArtifactRelPath string  `json:"artifactRelPath"`
	SizeBytes       int64   `json:"sizeBytes"`
	ExitCode        *int    `json:"exitCode"`
	ErrorMessage    string  `json:"errorMessage"`
}

// StartExport 通知 trainer 启动异步模型融合与导出子进程。
func (c *Client) StartExport(ctx context.Context, req StartExportRequest) error {
	var ack map[string]any
	return c.doJSON(ctx, http.MethodPost, "/exports/start", req, &ack)
}

// ExportStatus 查询指定融合导出任务在 trainer 侧的实时状态与阶段。
func (c *Client) ExportStatus(ctx context.Context, exportID string) (*ExportStatusResp, error) {
	var resp ExportStatusResp
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/exports/%s/status", exportID), nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ExportLogs 按偏移量读取融合导出子进程日志。
func (c *Client) ExportLogs(ctx context.Context, exportID string, offset int64) (*JobLogsResp, error) {
	var resp JobLogsResp
	path := fmt.Sprintf("/exports/%s/logs?offset=%d", exportID, offset)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// StopExport 通知 trainer 中止运行中的融合导出任务。
func (c *Client) StopExport(ctx context.Context, exportID string) error {
	var ack map[string]any
	return c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/exports/%s/stop", exportID), map[string]any{}, &ack)
}
