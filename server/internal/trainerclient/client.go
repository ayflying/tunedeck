package trainerclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
)

// Client 负责 Go 后端与内网 Python trainer 容器的 HTTP 通信。
// trainer 容器不对外暴露端口，仅在 Docker 内部网络通过共享密钥头鉴权访问。
type Client struct {
	baseURL    string
	token      string
	httpCli    *http.Client
	compareCli *http.Client
}

func New(baseURL, token string) *Client {
	return &Client{
		baseURL: baseURL,
		token:   token,
		httpCli: &http.Client{Timeout: 15 * time.Second},
		// 首次加载 8B 4-bit 底座 + 连续生成两段回复可能耗时 1~3 分钟，单独给予长超时避免误判超时。
		compareCli: &http.Client{Timeout: 5 * time.Minute},
	}
}

// DatasetSpec 描述单份参与联合训练的数据集文件路径与格式。
type DatasetSpec struct {
	RelPath string `json:"relPath"`
	Format  string `json:"format"`
}

// StartJobRequest 发给 trainer 启动微调任务的完整参数包。
type StartJobRequest struct {
	JobID                string                 `json:"jobId"`
	UserID               int64                  `json:"userId"`
	ModelPath            string                 `json:"modelPath"`
	DatasetRelPath       string                 `json:"datasetRelPath"`
	DatasetFormat        string                 `json:"datasetFormat"`
	Datasets             []DatasetSpec          `json:"datasets,omitempty"`
	OutputRelDir         string                 `json:"outputRelDir"`
	LogRelPath           string                 `json:"logRelPath"`
	Stage                string                 `json:"stage"`
	FinetuningType       string                 `json:"finetuningType"`
	Template             string                 `json:"template"`
	ResumeOutputRelDir   string                 `json:"resumeOutputRelDir,omitempty"`
	ResumeFromCheckpoint bool                   `json:"resumeFromCheckpoint,omitempty"`
	Hyperparams          model.TrainHyperparams `json:"hyperparams"`
}

// JobStatusResp trainer 返回的单个任务实时进度快照。
type JobStatusResp struct {
	JobID        string  `json:"jobId"`
	Status       string  `json:"status"`
	Progress     float64 `json:"progress"`
	CurrentStep  int     `json:"currentStep"`
	TotalSteps   int     `json:"totalSteps"`
	CurrentLoss  float64 `json:"currentLoss"`
	ExitCode     *int    `json:"exitCode"`
	ErrorMessage string  `json:"errorMessage"`
}

// JobLogsResp trainer 返回的增量日志数据。
type JobLogsResp struct {
	Content    string `json:"content"`
	NextOffset int64  `json:"nextOffset"`
	EOF        bool   `json:"eof"`
}

// Health 查询 trainer 在线状态、GPU 显存占用与 LLaMA-Factory 就绪状态。
func (c *Client) Health(ctx context.Context) (*model.TrainerHealth, error) {
	var resp model.TrainerHealth
	if err := c.doJSON(ctx, http.MethodGet, "/health", nil, &resp); err != nil {
		return &model.TrainerHealth{
			Online: false,
			Error:  err.Error(),
		}, nil
	}
	resp.Online = true
	return &resp, nil
}

// StartJob 通知 trainer 在 GPU 上异步拉起指定训练任务。
func (c *Client) StartJob(ctx context.Context, req StartJobRequest) error {
	var ack map[string]any
	return c.doJSON(ctx, http.MethodPost, "/jobs/start", req, &ack)
}

// JobStatus 拉取指定任务在 trainer 侧的实时状态与指标。
func (c *Client) JobStatus(ctx context.Context, jobID string) (*JobStatusResp, error) {
	var resp JobStatusResp
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/jobs/%s/status", jobID), nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// JobLogs 从指定字节偏移量拉取增量训练日志。
func (c *Client) JobLogs(ctx context.Context, jobID string, offset int64) (*JobLogsResp, error) {
	var resp JobLogsResp
	path := fmt.Sprintf("/jobs/%s/logs?offset=%d", jobID, offset)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// StopJob 通知 trainer 安全终止正在运行的训练进程。
func (c *Client) StopJob(ctx context.Context, jobID string) error {
	var ack map[string]any
	return c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/jobs/%s/stop", jobID), nil, &ack)
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
	return c.doJSONWithClient(ctx, c.httpCli, method, path, body, out)
}

func (c *Client) sendJSON(ctx context.Context, cli *http.Client, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, gerror.Wrap(err, "序列化 trainer 请求体失败")
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, gerror.Wrap(err, "构建 trainer HTTP 请求失败")
	}
	req.Header.Set(consts.InternalTokenHeader, c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := cli.Do(req)
	if err != nil {
		return nil, gerror.Wrapf(err, "请求训练器 %s 失败", path)
	}
	return resp, nil
}

func (c *Client) doJSONWithClient(ctx context.Context, cli *http.Client, method, path string, body any, out any) error {
	resp, err := c.sendJSON(ctx, cli, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeResponse(resp, out)
}

func decodeResponse(resp *http.Response, out any) error {
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return gerror.Wrap(err, "读取训练器响应失败")
	}
	if resp.StatusCode >= 400 {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(respBytes, &errBody)
		msg := errBody.Error
		if msg == "" {
			msg = string(respBytes)
		}
		if resp.StatusCode == http.StatusNotFound {
			return gerror.NewCodef(gcode.CodeNotFound, "训练器返回错误 (404): %s", msg)
		}
		return gerror.Newf("训练器返回错误 (%d): %s", resp.StatusCode, msg)
	}
	if out != nil && len(respBytes) > 0 {
		if err = json.Unmarshal(respBytes, out); err != nil {
			return gerror.Wrap(err, "解析训练器 JSON 响应失败")
		}
	}
	return nil
}
