package v1

import (
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/trainerclient"
)

type CompareStatusReq struct {
	g.Meta `path:"/compare/status" method:"get" tags:"效果对比" summary:"查询微调对比推理引擎的显存缓存状态"`
}

type CompareStatusRes struct {
	Loaded      bool   `json:"loaded"`
	Busy        bool   `json:"busy"`
	JobID       string `json:"jobId"`
	JobName     string `json:"jobName"`
	ModelName   string `json:"modelName"`
	IdleSeconds int    `json:"idleSeconds"`
	Owned       bool   `json:"owned"`
}

type CompareRunReq struct {
	g.Meta `path:"/compare/run" method:"post" tags:"效果对比" summary:"执行原始底座与微调 LoRA 的单轮/多轮长对话对比"`
	CompareParams
}

type CompareStreamReq struct {
	g.Meta `path:"/compare/stream" method:"post" tags:"效果对比" summary:"逐段返回模型思考与回答"`
	CompareParams
}

type CompareStreamRes struct{}

type CompareParams struct {
	JobID          string                         `json:"jobId" v:"required#请选择已完成的微调任务"`
	Prompt         string                         `json:"prompt" v:"required|max-length:8000#请输入测试提示词|提示词最多 8000 字"`
	SystemPrompt   string                         `json:"systemPrompt" v:"max-length:4000#系统提示词最多 4000 字"`
	BaseHistory    []trainerclient.CompareMessage `json:"baseHistory" dc:"原始底座独立多轮上下文历史"`
	TunedHistory   []trainerclient.CompareMessage `json:"tunedHistory" dc:"微调版独立多轮上下文历史"`
	Mode           string                         `json:"mode" d:"compare" dc:"compare=左右对比, base=仅原版, tuned=仅微调版"`
	MaxNewTokens   int                            `json:"maxNewTokens" d:"512"`
	Temperature    *float64                       `json:"temperature"`
	TopP           *float64                       `json:"topP"`
	RepeatPenalty  *float64                       `json:"repeatPenalty"`
	EnableThinking bool                           `json:"enableThinking"`
}

type CompareRunRes struct {
	JobID     string                       `json:"jobId"`
	JobName   string                       `json:"jobName"`
	ModelName string                       `json:"modelName"`
	Mode      string                       `json:"mode"`
	Base      *trainerclient.CompareOutput `json:"base"`
	Tuned     *trainerclient.CompareOutput `json:"tuned"`
}

type CompareUnloadReq struct {
	g.Meta `path:"/compare/unload" method:"post" tags:"效果对比" summary:"立即卸载对比缓存并释放显存"`
}

type CompareUnloadRes struct {
	OK       bool `json:"ok"`
	Unloaded bool `json:"unloaded"`
}
