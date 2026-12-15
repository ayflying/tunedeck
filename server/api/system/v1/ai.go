package v1

import (
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/service"
)

type GetAIConfigReq struct {
	g.Meta `path:"/ai/config" method:"get" tags:"AI配置" summary:"查询当前 OpenAI 兼容接口脱敏配置"`
}

type GetAIConfigRes struct {
	Config *service.AIProviderView `json:"config"`
}

type SaveAIConfigReq struct {
	g.Meta  `path:"/ai/config" method:"put" tags:"AI配置" summary:"保存 OpenAI 兼容接口配置（仅管理员）"`
	BaseURL string `json:"baseUrl" v:"required#请填写 Base URL"`
	APIKey  string `json:"apiKey" dc:"留空则沿用已保存密钥"`
	Model   string `json:"model" v:"required#请填写模型名称"`
}

type SaveAIConfigRes struct {
	Config *service.AIProviderView `json:"config"`
}

type TestAIConfigReq struct {
	g.Meta  `path:"/ai/test" method:"post" tags:"AI配置" summary:"测试 OpenAI 兼容接口连通性（仅管理员）"`
	BaseURL string `json:"baseUrl" dc:"可选，用于保存前预检"`
	APIKey  string `json:"apiKey" dc:"可选，留空沿用已保存密钥"`
	Model   string `json:"model" dc:"可选，用于保存前预检"`
}

type TestAIConfigRes struct {
	OK    bool   `json:"ok"`
	Reply string `json:"reply"`
}
