package trainerclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"tunedeck/server/internal/model"
)

// StartModelDownloadRequest 发给 trainer 启动公共底座模型拉取任务的参数包。
type StartModelDownloadRequest struct {
	RepoID    string `json:"repoId"`
	LocalName string `json:"localName,omitempty"`
	Source    string `json:"source"`
	Revision  string `json:"revision,omitempty"`
	Token     string `json:"token,omitempty"`
}

// ListModelDownloads 查询 trainer 中全部底座模型拉取任务（按创建时间倒序）。
func (c *Client) ListModelDownloads(ctx context.Context) ([]*model.ModelDownloadTask, error) {
	var resp struct {
		Tasks []*model.ModelDownloadTask `json:"tasks"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/models/downloads", nil, &resp); err != nil {
		return nil, err
	}
	if resp.Tasks == nil {
		return []*model.ModelDownloadTask{}, nil
	}
	return resp.Tasks, nil
}

// StartModelDownload 通知 trainer 异步从 ModelScope / HF 镜像 / HF 官方拉取底座权重。
func (c *Client) StartModelDownload(ctx context.Context, req StartModelDownloadRequest) (*model.ModelDownloadTask, error) {
	var resp struct {
		Task *model.ModelDownloadTask `json:"task"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/models/downloads", req, &resp); err != nil {
		return nil, err
	}
	return resp.Task, nil
}

// GetModelDownload 查询单个底座模型下载任务的实时状态与已下载字节数。
func (c *Client) GetModelDownload(ctx context.Context, taskID string) (*model.ModelDownloadTask, error) {
	var resp model.ModelDownloadTask
	path := fmt.Sprintf("/models/downloads/%s", url.PathEscape(taskID))
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ModelDownloadLogs 从指定偏移量增量读取底座模型下载日志。
func (c *Client) ModelDownloadLogs(ctx context.Context, taskID string, offset int64) (*JobLogsResp, error) {
	var resp JobLogsResp
	path := fmt.Sprintf("/models/downloads/%s/logs?offset=%d", url.PathEscape(taskID), offset)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CancelModelDownload 通知 trainer 取消正在进行的底座模型下载任务。
func (c *Client) CancelModelDownload(ctx context.Context, taskID string) error {
	var ack map[string]any
	path := fmt.Sprintf("/models/downloads/%s/cancel", url.PathEscape(taskID))
	return c.doJSON(ctx, http.MethodPost, path, nil, &ack)
}

// DeleteBaseModel 通知 trainer 安全删除已下载的公共底座模型目录。
func (c *Client) DeleteBaseModel(ctx context.Context, modelName string) error {
	var ack map[string]any
	path := fmt.Sprintf("/models/%s", url.PathEscape(modelName))
	return c.doJSON(ctx, http.MethodDelete, path, nil, &ack)
}
