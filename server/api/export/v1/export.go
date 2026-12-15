package v1

import (
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

type ExportSourceInput struct {
	JobID  string  `json:"jobId" v:"required#缺少来源任务 ID"`
	Weight float64 `json:"weight"`
}

type ListExportsReq struct {
	g.Meta `path:"/exports" method:"get" tags:"融合导出" summary:"列出当前用户的模型融合与导出任务"`
}

type ListExportsRes struct {
	Exports []*model.ModelExport `json:"exports"`
}

type CreateExportReq struct {
	g.Meta       `path:"/exports" method:"post" tags:"融合导出" summary:"创建并启动单/多 LoRA 模型融合与导出任务"`
	Name         string              `json:"name" v:"max-length:128#导出名称最多 128 字"`
	Sources      []ExportSourceInput `json:"sources" v:"required#请至少选择一个已完成的微调任务"`
	MergeMethod  string              `json:"mergeMethod" d:"ties" dc:"single / linear / ties / dare_ties"`
	ExportFormat string              `json:"exportFormat" d:"gguf" dc:"gguf / hf"`
	Quantization string              `json:"quantization" d:"q4_k_m" dc:"q4_k_m / q5_k_m / q8_0 / f16"`
	KeepMergedHF bool                `json:"keepMergedHf" dc:"GGUF 导出完成后是否同时保留合并后的 safetensors 权重"`
}

type ExportRes struct {
	Export *model.ModelExport `json:"export"`
}

type GetExportReq struct {
	g.Meta `path:"/exports/{id}" method:"get" tags:"融合导出" summary:"获取单个融合导出任务详情"`
	ID     string `json:"id" in:"path" v:"required#缺少导出任务 ID"`
}

type StopExportReq struct {
	g.Meta `path:"/exports/{id}/stop" method:"post" tags:"融合导出" summary:"中止运行中的融合导出任务"`
	ID     string `json:"id" in:"path" v:"required#缺少导出任务 ID"`
}

type DeleteExportReq struct {
	g.Meta `path:"/exports/{id}" method:"delete" tags:"融合导出" summary:"删除已结束的融合导出任务并释放磁盘空间"`
	ID     string `json:"id" in:"path" v:"required#缺少导出任务 ID"`
}

type OKRes struct {
	OK bool `json:"ok"`
}

type GetExportLogsReq struct {
	g.Meta `path:"/exports/{id}/logs" method:"get" tags:"融合导出" summary:"增量读取模型融合导出日志"`
	ID     string `json:"id" in:"path" v:"required#缺少导出任务 ID"`
	Offset int64  `json:"offset" in:"query" d:"0"`
}

type GetExportLogsRes struct {
	Content    string `json:"content"`
	NextOffset int64  `json:"nextOffset"`
	EOF        bool   `json:"eof"`
}

type ListExportArtifactsReq struct {
	g.Meta `path:"/exports/{id}/artifacts" method:"get" tags:"融合导出" summary:"列出导出产出的 GGUF / Modelfile / 权重文件"`
	ID     string `json:"id" in:"path" v:"required#缺少导出任务 ID"`
}

type ListExportArtifactsRes struct {
	Files []*model.ArtifactFile `json:"files"`
}
