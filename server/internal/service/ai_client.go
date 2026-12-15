package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/model"
)

const aiProviderSettingKey = "ai_provider"

// SettingsKV 抽象系统配置持久化，便于单元测试注入内存实现。
type SettingsKV interface {
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key, value string) error
}

// AIProviderConfig 保存后端实际使用的 OpenAI 兼容接口参数。
type AIProviderConfig struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
	Model   string `json:"model"`
}

// AIProviderView 返回给前端的脱敏配置视图，绝不回传明文 API Key。
type AIProviderView struct {
	Configured bool   `json:"configured"`
	BaseURL    string `json:"baseUrl"`
	Model      string `json:"model"`
	HasAPIKey  bool   `json:"hasApiKey"`
	MaskedKey  string `json:"maskedKey"`
}

// ChatMessage 表示 OpenAI 兼容聊天消息。
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// AIService 管理 OpenAI 兼容接口配置与统一调用，供智能资料分析与数据格式化复用。
type AIService struct {
	cfg     *config.AppConfig
	store   SettingsKV
	httpCli *http.Client

	mu     sync.RWMutex
	cached *AIProviderConfig
}

func NewAIService(cfg *config.AppConfig, kv SettingsKV) *AIService {
	return &AIService{
		cfg:   cfg,
		store: kv,
		httpCli: &http.Client{
			Timeout: 120 * time.Second,
		},
	}
}

// GetView 返回当前生效的 AI 接口脱敏配置。
func (s *AIService) GetView(ctx context.Context) (*AIProviderView, error) {
	resolved, err := s.resolveConfig(ctx)
	if err != nil {
		return nil, err
	}
	return toAIProviderView(resolved), nil
}

// SaveConfig 校验管理员权限与参数后持久化 OpenAI 兼容接口配置。
// 若 apiKey 留空且数据库已有旧 Key，则自动保留旧 Key，避免前端误清空密钥。
func (s *AIService) SaveConfig(ctx context.Context, user *model.User, in AIProviderConfig) (*AIProviderView, error) {
	if err := requireAdmin(user, "修改 OpenAI 兼容接口配置"); err != nil {
		return nil, err
	}
	baseURL, err := normalizeAIBaseURL(in.BaseURL)
	if err != nil {
		return nil, err
	}
	modelName := strings.TrimSpace(in.Model)
	if modelName == "" {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "请填写模型名称（例如 deepseek-chat、qwen-plus 或 gpt-4o-mini）")
	}

	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey == "" {
		if existing, loadErr := s.resolveConfig(ctx); loadErr == nil && existing != nil {
			apiKey = existing.APIKey
		}
	}

	next := AIProviderConfig{
		BaseURL: baseURL,
		APIKey:  apiKey,
		Model:   modelName,
	}
	if s.store != nil {
		raw, marshalErr := json.Marshal(next)
		if marshalErr != nil {
			return nil, gerror.Wrap(marshalErr, "序列化 AI 接口配置失败")
		}
		if err = s.store.Set(ctx, aiProviderSettingKey, string(raw)); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	s.cached = &next
	s.mu.Unlock()
	return toAIProviderView(&next), nil
}

// TestConnection 发起一次极简对话请求验证 OpenAI 兼容接口连通性。
// 允许管理员在保存前直接传入表单参数进行预检；参数留空时使用已保存配置。
func (s *AIService) TestConnection(ctx context.Context, user *model.User, override *AIProviderConfig) (string, error) {
	if err := requireAdmin(user, "测试 OpenAI 兼容接口"); err != nil {
		return "", err
	}
	cfg, err := s.resolveConfig(ctx)
	if err != nil {
		return "", err
	}
	target := *cfg
	if override != nil {
		if strings.TrimSpace(override.BaseURL) != "" {
			normURL, urlErr := normalizeAIBaseURL(override.BaseURL)
			if urlErr != nil {
				return "", urlErr
			}
			target.BaseURL = normURL
		}
		if strings.TrimSpace(override.Model) != "" {
			target.Model = strings.TrimSpace(override.Model)
		}
		if strings.TrimSpace(override.APIKey) != "" {
			target.APIKey = strings.TrimSpace(override.APIKey)
		}
	}
	if !isAIConfigured(&target) {
		return "", gerror.NewCode(gcode.CodeInvalidParameter, "请先填写完整的 Base URL 和模型名称")
	}

	reply, err := s.chatWithConfig(ctx, &target, []ChatMessage{
		{Role: "user", Content: "请仅回复：OK"},
	}, 0.1, 32)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(reply), nil
}

// IsConfigured 判断当前是否存在可用的 OpenAI 兼容接口配置。
func (s *AIService) IsConfigured(ctx context.Context) bool {
	cfg, err := s.resolveConfig(ctx)
	if err != nil {
		return false
	}
	return isAIConfigured(cfg)
}

// Chat 调用当前已配置的 OpenAI 兼容接口返回文本内容。
func (s *AIService) Chat(ctx context.Context, messages []ChatMessage, temperature float64, maxTokens int) (string, error) {
	cfg, err := s.resolveConfig(ctx)
	if err != nil {
		return "", err
	}
	if !isAIConfigured(cfg) {
		return "", gerror.NewCode(gcode.CodeInvalidOperation, "尚未配置 OpenAI 兼容接口，请先在上方配置 Base URL 和模型名称")
	}
	return s.chatWithConfig(ctx, cfg, messages, temperature, maxTokens)
}

// ChatJSON 调用 AI 并自动提取 JSON 文本块，兼容模型用 ```json ... ``` 包裹输出的情况。
func (s *AIService) ChatJSON(ctx context.Context, messages []ChatMessage, out any, temperature float64, maxTokens int) error {
	raw, err := s.Chat(ctx, messages, temperature, maxTokens)
	if err != nil {
		return err
	}
	cleaned := extractJSONPayload(raw)
	if err = json.Unmarshal([]byte(cleaned), out); err != nil {
		return gerror.Wrapf(err, "AI 返回内容不是合法 JSON: %s", truncateText(raw, 240))
	}
	return nil
}

func (s *AIService) chatWithConfig(
	ctx context.Context,
	cfg *AIProviderConfig,
	messages []ChatMessage,
	temperature float64,
	maxTokens int,
) (string, error) {
	endpoint := buildChatCompletionsURL(cfg.BaseURL)
	reqBody := map[string]any{
		"model":       cfg.Model,
		"messages":    messages,
		"temperature": temperature,
	}
	if maxTokens > 0 {
		reqBody["max_tokens"] = maxTokens
	}

	rawBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", gerror.Wrap(err, "序列化 AI 请求失败")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return "", gerror.Wrap(err, "构建 AI HTTP 请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}

	resp, err := s.httpCli.Do(req)
	if err != nil {
		return "", gerror.Wrap(err, "请求 OpenAI 兼容接口失败")
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return "", gerror.Wrap(err, "读取 AI 接口响应失败")
	}
	if resp.StatusCode >= 400 {
		return "", gerror.NewCodef(
			gcode.CodeOperationFailed,
			"AI 接口返回错误 (%d): %s",
			resp.StatusCode,
			truncateText(strings.TrimSpace(string(respBytes)), 280),
		)
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err = json.Unmarshal(respBytes, &parsed); err != nil {
		return "", gerror.Wrapf(err, "解析 AI 接口响应失败: %s", truncateText(string(respBytes), 200))
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return "", gerror.NewCodef(gcode.CodeOperationFailed, "AI 接口返回异常: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return "", gerror.NewCode(gcode.CodeOperationFailed, "AI 接口返回空结果（choices 为空）")
	}
	return parsed.Choices[0].Message.Content, nil
}

func (s *AIService) resolveConfig(ctx context.Context) (*AIProviderConfig, error) {
	s.mu.RLock()
	if s.cached != nil {
		cp := *s.cached
		s.mu.RUnlock()
		return &cp, nil
	}
	s.mu.RUnlock()

	resolved := AIProviderConfig{}
	if s.cfg != nil {
		resolved.BaseURL = strings.TrimRight(strings.TrimSpace(s.cfg.AIBaseURL), "/")
		resolved.APIKey = strings.TrimSpace(s.cfg.AIAPIKey)
		resolved.Model = strings.TrimSpace(s.cfg.AIModel)
	}

	if s.store != nil {
		raw, found, err := s.store.Get(ctx, aiProviderSettingKey)
		if err != nil {
			return nil, err
		}
		if found && strings.TrimSpace(raw) != "" {
			var stored AIProviderConfig
			if unmarshalErr := json.Unmarshal([]byte(raw), &stored); unmarshalErr == nil {
				if strings.TrimSpace(stored.BaseURL) != "" {
					resolved.BaseURL = strings.TrimRight(strings.TrimSpace(stored.BaseURL), "/")
				}
				if strings.TrimSpace(stored.APIKey) != "" {
					resolved.APIKey = strings.TrimSpace(stored.APIKey)
				}
				if strings.TrimSpace(stored.Model) != "" {
					resolved.Model = strings.TrimSpace(stored.Model)
				}
			}
		}
	}

	s.mu.Lock()
	s.cached = &resolved
	s.mu.Unlock()
	cp := resolved
	return &cp, nil
}

func normalizeAIBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", gerror.NewCode(gcode.CodeInvalidParameter, "请填写 OpenAI 兼容接口的 Base URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", gerror.NewCode(gcode.CodeInvalidParameter, "Base URL 必须是合法的 http:// 或 https:// 地址")
	}
	return trimmed, nil
}

// buildChatCompletionsURL 兼容填写根域名、带 /v1、或已含 /chat/completions 的常见网关地址。
func buildChatCompletionsURL(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(trimmed, "/chat/completions") {
		return trimmed
	}
	if strings.HasSuffix(trimmed, "/v1") || strings.Contains(trimmed, "/v1/") {
		return trimmed + "/chat/completions"
	}
	return trimmed + "/v1/chat/completions"
}

func isAIConfigured(cfg *AIProviderConfig) bool {
	return cfg != nil && strings.TrimSpace(cfg.BaseURL) != "" && strings.TrimSpace(cfg.Model) != ""
}

func toAIProviderView(cfg *AIProviderConfig) *AIProviderView {
	if cfg == nil {
		return &AIProviderView{}
	}
	return &AIProviderView{
		Configured: isAIConfigured(cfg),
		BaseURL:    cfg.BaseURL,
		Model:      cfg.Model,
		HasAPIKey:  cfg.APIKey != "",
		MaskedKey:  maskSecret(cfg.APIKey),
	}
}

func maskSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "****"
	}
	return fmt.Sprintf("%s****%s", s[:4], s[len(s)-4:])
}

// extractJSONPayload 从模型自由文本回复中剥离 Markdown 代码围栏，提取外层 JSON 对象或数组。
func extractJSONPayload(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if idx := strings.Index(s, "\n"); idx >= 0 {
			s = s[idx+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	objStart := strings.IndexByte(s, '{')
	arrStart := strings.IndexByte(s, '[')
	start := -1
	endChar := byte(0)
	if objStart >= 0 && (arrStart < 0 || objStart < arrStart) {
		start = objStart
		endChar = '}'
	} else if arrStart >= 0 {
		start = arrStart
		endChar = ']'
	}
	if start >= 0 {
		if end := strings.LastIndexByte(s, endChar); end > start {
			return strings.TrimSpace(s[start : end+1])
		}
	}
	return s
}

func truncateText(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
