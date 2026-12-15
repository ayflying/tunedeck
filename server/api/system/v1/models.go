package v1

import (
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

type ListModelDownloadsReq struct {
	g.Meta `path:"/models/downloads" method:"get" tags:"模型" summary:"查询公共底座模型拉取任务列表"`
}

type ListModelDownloadsRes struct {
	Tasks []*model.ModelDownloadTask `json:"tasks"`
}

type StartModelDownloadReq struct {
	g.Meta    `path:"/models/downloads" method:"post" tags:"模型" summary:"从魔搭或 HuggingFace 一键拉取公共底座模型（仅管理员）"`
	RepoID    string `json:"repoId" v:"required#请填写模型仓库 ID，例如 Qwen/Qwen3-8B"`
	LocalName string `json:"localName" dc:"可选，本地保存目录名，留空自动取仓库名"`
	Source    string `json:"source" d:"modelscope" dc:"下载源：modelscope / hf-mirror / huggingface"`
	Revision  string `json:"revision" dc:"可选，指定分支或标签"`
	Token     string `json:"token" dc:"可选，私有或受限模型访问令牌，仅透传给本次下载进程且不落盘"`
}

type StartModelDownloadRes struct {
	Task *model.ModelDownloadTask `json:"task"`
}

type GetModelDownloadReq struct {
	g.Meta `path:"/models/downloads/{id}" method:"get" tags:"模型" summary:"查询单个底座模型拉取任务状态"`
	ID     string `json:"id" in:"path" v:"required"`
}

type GetModelDownloadRes struct {
	Task *model.ModelDownloadTask `json:"task"`
}

type ModelDownloadLogsReq struct {
	g.Meta `path:"/models/downloads/{id}/logs" method:"get" tags:"模型" summary:"增量拉取底座模型下载日志"`
	ID     string `json:"id" in:"path" v:"required"`
	Offset int64  `json:"offset" in:"query" d:"0"`
}

type ModelDownloadLogsRes struct {
	Content    string `json:"content"`
	NextOffset int64  `json:"nextOffset"`
	EOF        bool   `json:"eof"`
}

type CancelModelDownloadReq struct {
	g.Meta `path:"/models/downloads/{id}/cancel" method:"post" tags:"模型" summary:"取消进行中的底座模型下载任务（仅管理员）"`
	ID     string `json:"id" in:"path" v:"required"`
}

type CancelModelDownloadRes struct {
	OK bool `json:"ok"`
}

type DeleteModelReq struct {
	g.Meta `path:"/models/{name}" method:"delete" tags:"模型" summary:"删除已下载的公共底座模型目录（仅管理员）"`
	Name   string `json:"name" in:"path" v:"required"`
}

type DeleteModelRes struct {
	OK bool `json:"ok"`
}
