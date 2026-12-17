package v1

import (
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

type ListJobsReq struct {
	g.Meta `path:"/jobs" method:"get" tags:"训练任务" summary:"列出当前用户的训练任务"`
}

type ListJobsRes struct {
	Jobs []*model.TrainJob `json:"jobs"`
}

type CreateJobReq struct {
	g.Meta         `path:"/jobs" method:"post" tags:"训练任务" summary:"创建并启动新的模型微调任务"`
	Name           string                 `json:"name" v:"max-length:128#任务名称最多 128 字"`
	ModelName      string                 `json:"modelName" v:"required#请选择底座模型"`
	DatasetID      string                 `json:"datasetId" dc:"单个训练数据集 ID（兼容旧客户端）"`
	DatasetIDs     []string               `json:"datasetIds" dc:"多选联合训练数据集 ID 列表（同阶段可多选）"`
	Stage          string                 `json:"stage" d:"sft"`
	FinetuningType string                 `json:"finetuningType" d:"lora"`
	Template       string                 `json:"template"`
	ResumeJobID    string                 `json:"resumeJobId" dc:"可选，接续微调来源任务 ID（需已完成且同底座）"`
	Hyperparams    model.TrainHyperparams `json:"hyperparams"`
}

type UpdateJobReq struct {
	g.Meta         `path:"/jobs/{id}" method:"put" tags:"训练任务" summary:"修改排队中训练任务的配置"`
	ID             string                 `json:"id" in:"path" v:"required#缺少任务 ID"`
	Name           string                 `json:"name" v:"max-length:128#任务名称最多 128 字"`
	ModelName      string                 `json:"modelName" v:"required#请选择底座模型"`
	DatasetID      string                 `json:"datasetId" dc:"单个训练数据集 ID（兼容旧客户端）"`
	DatasetIDs     []string               `json:"datasetIds" dc:"多选联合训练数据集 ID 列表（同阶段可多选）"`
	Stage          string                 `json:"stage" d:"sft"`
	FinetuningType string                 `json:"finetuningType" d:"lora"`
	Template       string                 `json:"template"`
	ResumeJobID    string                 `json:"resumeJobId" dc:"可选，接续微调来源任务 ID（需已完成且同底座）"`
	Hyperparams    model.TrainHyperparams `json:"hyperparams"`
}

type JobRes struct {
	Job *model.TrainJob `json:"job"`
}

type GetJobReq struct {
	g.Meta `path:"/jobs/{id}" method:"get" tags:"训练任务" summary:"获取单个训练任务详情"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type StopJobReq struct {
	g.Meta `path:"/jobs/{id}/stop" method:"post" tags:"训练任务" summary:"停止正在运行的训练任务或取消排队"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type ResumeJobReq struct {
	g.Meta `path:"/jobs/{id}/resume" method:"post" tags:"训练任务" summary:"从最新 Checkpoint 断点继续训练（空卡立即执行，忙卡进入排队）"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type DeleteJobReq struct {
	g.Meta `path:"/jobs/{id}" method:"delete" tags:"训练任务" summary:"删除非运行中的训练任务（含排队中任务）与输出目录"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type OKRes struct {
	OK bool `json:"ok"`
}

type GetJobLogsReq struct {
	g.Meta `path:"/jobs/{id}/logs" method:"get" tags:"训练任务" summary:"增量读取训练日志"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
	Offset int64  `json:"offset" in:"query" d:"0"`
}

type GetJobLogsRes struct {
	Content    string `json:"content"`
	NextOffset int64  `json:"nextOffset"`
	EOF        bool   `json:"eof"`
}

type ListArtifactsReq struct {
	g.Meta `path:"/jobs/{id}/artifacts" method:"get" tags:"训练任务" summary:"列出任务产出的权重与配置文件"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type ListArtifactsRes struct {
	Files []*model.ArtifactFile `json:"files"`
}
