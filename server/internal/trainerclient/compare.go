package trainerclient

import (
	"context"
	"net/http"
)

// CompareMessage 表示多轮对比对话中的单条历史消息（user 或 assistant）。
type CompareMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// CompareStatusResp 描述 trainer 当前对比推理缓存的显存驻留状态。
type CompareStatusResp struct {
	Loaded      bool   `json:"loaded"`
	Busy        bool   `json:"busy"`
	ModelPath   string `json:"modelPath"`
	JobID       string `json:"jobId"`
	IdleSeconds int    `json:"idleSeconds"`
}

// CompareRunRequest 发给 trainer 执行「原始底座 vs 微调 LoRA」单轮/多轮长对话对比的参数包。
type CompareRunRequest struct {
	JobID            string           `json:"jobId"`
	ModelPath        string           `json:"modelPath"`
	AdapterRelDir    string           `json:"adapterRelDir"`
	Prompt           string           `json:"prompt"`
	SystemPrompt     string           `json:"systemPrompt,omitempty"`
	BaseHistory      []CompareMessage `json:"baseHistory,omitempty"`
	TunedHistory     []CompareMessage `json:"tunedHistory,omitempty"`
	Mode             string           `json:"mode"`
	MaxNewTokens     int              `json:"maxNewTokens"`
	MaxContextTokens int              `json:"maxContextTokens,omitempty"`
	Temperature      float64          `json:"temperature"`
	TopP             float64          `json:"topP"`
	RepeatPenalty    float64          `json:"repeatPenalty"`
	EnableThinking   bool             `json:"enableThinking"`
}

// CompareOutput 单侧模型（原始底座或挂载 LoRA）的生成文本、上下文消耗与吞吐统计。
type CompareOutput struct {
	Thinking        string  `json:"thinking,omitempty"`
	Reply           string  `json:"reply"`
	PromptTokens    int     `json:"promptTokens"`
	HistoryMessages int     `json:"historyMessages"`
	Tokens          int     `json:"tokens"`
	DurationMs      int     `json:"durationMs"`
	TokensPerSec    float64 `json:"tokensPerSec"`
}

// CompareRunResp trainer 返回的一次对比生成完整结果。
type CompareRunResp struct {
	JobID     string         `json:"jobId"`
	ModelPath string         `json:"modelPath"`
	Mode      string         `json:"mode"`
	Base      *CompareOutput `json:"base"`
	Tuned     *CompareOutput `json:"tuned"`
}

// CompareUnloadResp 卸载显存缓存后的回执。
type CompareUnloadResp struct {
	OK       bool `json:"ok"`
	Unloaded bool `json:"unloaded"`
}

// CompareStatus 查询 trainer 对比推理引擎当前的显存缓存状态。
func (c *Client) CompareStatus(ctx context.Context) (*CompareStatusResp, error) {
	var resp CompareStatusResp
	if err := c.doJSON(ctx, http.MethodGet, "/compare/status", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CompareRun 调用 trainer 执行对比生成（使用长超时 HTTP 客户端兼容首次冷加载与长上下文）。
func (c *Client) CompareRun(ctx context.Context, req CompareRunRequest) (*CompareRunResp, error) {
	var resp CompareRunResp
	if err := c.doJSONWithClient(ctx, c.compareCli, http.MethodPost, "/compare/run", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CompareUnload 通知 trainer 立即卸载对比模型并回收 CUDA 显存。
func (c *Client) CompareUnload(ctx context.Context) (*CompareUnloadResp, error) {
	var resp CompareUnloadResp
	if err := c.doJSON(ctx, http.MethodPost, "/compare/unload", map[string]any{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
