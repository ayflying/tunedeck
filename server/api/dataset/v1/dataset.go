package v1

import (
	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"

	"tunedeck/server/internal/model"
)

type ListDatasetsReq struct {
	g.Meta `path:"/datasets" method:"get" tags:"数据集" summary:"列出当前用户名下的全部数据集"`
}

type ListDatasetsRes struct {
	Datasets []*model.Dataset `json:"datasets"`
}

type UploadDatasetReq struct {
	g.Meta `path:"/datasets/upload" method:"post" mime:"multipart/form-data" tags:"数据集" summary:"上传私有 JSONL/JSON 训练数据集"`
	Name   string            `json:"name" dc:"数据集显示名称"`
	File   *ghttp.UploadFile `json:"file" type:"file" v:"required#请选择要上传的数据集文件"`
}

type DatasetRes struct {
	Dataset           *model.Dataset `json:"dataset"`
	RemovedDuplicates int            `json:"removedDuplicates,omitempty"`
}

type ImportSampleReq struct {
	g.Meta `path:"/datasets/import-sample" method:"post" tags:"数据集" summary:"一键导入内置示例数据集到当前用户空间"`
}

type MergeDatasetsReq struct {
	g.Meta        `path:"/datasets/merge" method:"post" tags:"数据集" summary:"将多份同阶段数据集合并为一份全新数据集"`
	Name          string   `json:"name" v:"max-length:128#数据集名称最多 128 字"`
	DatasetIDs    []string `json:"datasetIds" v:"required#请选择至少 2 个数据集"`
	Deduplicate   bool     `json:"deduplicate" dc:"是否按样本内容自动去重"`
	DeleteSources bool     `json:"deleteSources" dc:"合并成功后是否自动删除原零碎数据集"`
}

type DeleteDatasetReq struct {
	g.Meta `path:"/datasets/{id}" method:"delete" tags:"数据集" summary:"删除当前用户的指定数据集"`
	ID     string `json:"id" in:"path" v:"required#缺少数据集 ID"`
}

type DeleteDatasetRes struct {
	OK bool `json:"ok"`
}
