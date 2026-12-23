package v1

import (
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/service"
)

type AnalyzeIngestReq struct {
	g.Meta      `path:"/datasets/ingest/analyze" method:"post" mime:"multipart/form-data" tags:"智能导入" summary:"上传文件/ZIP 或提交 Git/网页链接，由 AI 自动识别训练模式并试转预览"`
	Name        string `json:"name" dc:"可选，数据集显示名称"`
	SourceType  string `json:"sourceType" d:"files" dc:"来源类型：files / git / urls"`
	Instruction string `json:"instruction" dc:"可选，用户自然语言说明（告诉 AI 想让模型学什么）"`
	GitURL      string `json:"gitUrl" dc:"来源为 git 时的仓库 http/https 地址"`
	GitBranch   string `json:"gitBranch" dc:"可选，Git 分支名"`
	GitUsername   string `json:"gitUsername" dc:"可选，私有仓库登录账号（与密码或令牌配合使用，不落盘）"`
	GitPassword   string `json:"gitPassword" dc:"可选，私有仓库登录密码（不落盘）"`
	GitToken      string `json:"gitToken" dc:"可选，私有仓库访问令牌/密钥（不落盘）"`
	GitMode        string `json:"gitMode" d:"both" dc:"Git 采集模式：both（源码快照+提交历史，推荐双产 PT+SFT）/ commits（仅提交历史）/ snapshot（仅当前源码）"`
	GitCommitStart int    `json:"gitCommitStart" d:"1" dc:"挖掘最近提交范围的起始序号（从最新提交起按 1 开始计数，默认 1）"`
	GitCommitEnd   int    `json:"gitCommitEnd" dc:"挖掘最近提交范围的结束序号（含该条；留空则沿用 gitMaxCommits 或默认 200）"`
	GitMaxCommits  int    `json:"gitMaxCommits" d:"200" dc:"兼容旧参数：当未指定 gitCommitEnd 时作为结束序号（默认 200）"`
	WebURLs       string `json:"webUrls" dc:"来源为 urls 时的网页链接（每行一个）"`
	UploadIDs     string `json:"uploadIds" dc:"可选，已通过分片上传完成的大文件/ZIP 会话 ID 列表（逗号分隔或 JSON 数组）"`
}

type InitIngestUploadReq struct {
	g.Meta    `path:"/datasets/ingest/uploads" method:"post" tags:"智能导入" summary:"初始化大文件/ZIP 分片上传会话"`
	Filename  string `json:"filename" v:"required#缺少文件名"`
	FileSize  int64  `json:"fileSize" v:"required|min:1#文件大小必须大于 0"`
	ChunkSize int64  `json:"chunkSize" dc:"可选，期望分片大小（字节，默认 5MB，范围 1MB~20MB）"`
}

type InitIngestUploadRes struct {
	Upload *service.InitUploadView `json:"upload"`
}

type UploadIngestChunkReq struct {
	g.Meta     `path:"/datasets/ingest/uploads/{id}/chunks" method:"post" mime:"multipart/form-data" tags:"智能导入" summary:"上传单个分片并按偏移量落盘"`
	ID         string `json:"id" in:"path" v:"required#缺少上传会话 ID"`
	ChunkIndex int    `json:"chunkIndex" v:"min:0#分片序号不能小于 0"`
}

type UploadIngestChunkRes struct {
	Chunk *service.UploadChunkView `json:"chunk"`
}

type AbortIngestUploadReq struct {
	g.Meta `path:"/datasets/ingest/uploads/{id}" method:"delete" tags:"智能导入" summary:"取消分片上传并清理服务端临时文件"`
	ID     string `json:"id" in:"path" v:"required#缺少上传会话 ID"`
}

type AnalyzeIngestRes struct {
	Analysis *service.IngestAnalysisView `json:"analysis"`
}

type RePreviewIngestReq struct {
	g.Meta         `path:"/datasets/ingest/{id}/preview" method:"post" tags:"智能导入" summary:"用户手动纠正训练模式或修改要求后，重新试转预览"`
	ID             string `json:"id" in:"path" v:"required#缺少分析会话 ID"`
	Stage          string `json:"stage" v:"required#请选择训练模式（both、sft 或 pt）"`
	Instruction    string `json:"instruction"`
	SystemPrompt   string `json:"systemPrompt"`
	UseAI          *bool  `json:"useAi" dc:"可选，SFT 模式下是否由 AI 润色；设为 false 可从 Git 提交记录零成本直出"`
	SkipDuplicates *bool  `json:"skipDuplicates" dc:"可选，是否跳过历史已采集过的重复原文切片（默认 true，节省 AI Token）"`
}

type StartConvertIngestReq struct {
	g.Meta         `path:"/datasets/ingest/{id}/convert" method:"post" tags:"智能导入" summary:"确认方案后启动后台异步转换并自动入库（both 模式自动拆分为 PT + SFT 双任务）"`
	ID             string `json:"id" in:"path" v:"required#缺少分析会话 ID"`
	Name           string `json:"name"`
	Stage          string `json:"stage"`
	Instruction    string `json:"instruction"`
	SystemPrompt   string `json:"systemPrompt"`
	UseAI          *bool  `json:"useAi" dc:"可选，SFT 模式下是否由 AI 润色；设为 false 可从 Git 提交记录零成本直出"`
	MaxChunks      int    `json:"maxChunks" dc:"可选，SFT 最大处理切片数；留空或 0 表示处理全部"`
	SkipDuplicates *bool  `json:"skipDuplicates" dc:"可选，是否跳过历史已采集过的重复原文切片（默认 true，节省 AI Token）"`
}

type IngestTaskRes struct {
	Task  *service.IngestTaskSnapshot  `json:"task"`
	Tasks []service.IngestTaskSnapshot `json:"tasks,omitempty"`
}

type ListIngestTasksReq struct {
	g.Meta `path:"/datasets/ingest/tasks" method:"get" tags:"智能导入" summary:"查询当前用户的资料智能转换任务列表"`
}

type ListIngestTasksRes struct {
	Tasks []service.IngestTaskSnapshot `json:"tasks"`
}

type GetIngestTaskReq struct {
	g.Meta `path:"/datasets/ingest/tasks/{id}" method:"get" tags:"智能导入" summary:"查询单个资料智能转换任务进度与日志"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type CancelIngestTaskReq struct {
	g.Meta `path:"/datasets/ingest/tasks/{id}/cancel" method:"post" tags:"智能导入" summary:"取消排队中或运行中的资料智能转换任务"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type ResumeIngestTaskReq struct {
	g.Meta `path:"/datasets/ingest/tasks/{id}/resume" method:"post" tags:"智能导入" summary:"从已完成切片断点重新入队续跑资料转换任务"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type DeleteIngestTaskReq struct {
	g.Meta `path:"/datasets/ingest/tasks/{id}" method:"delete" tags:"智能导入" summary:"删除非运行中的资料转换任务（支持删除排队中任务）并清理断点文件"`
	ID     string `json:"id" in:"path" v:"required#缺少任务 ID"`
}

type CancelIngestTaskRes struct {
	OK bool `json:"ok"`
}
