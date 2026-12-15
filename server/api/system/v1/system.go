package v1

import (
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

type HealthReq struct {
	g.Meta `path:"/health" method:"get" tags:"系统" summary:"后端服务健康检查"`
}

type HealthRes struct {
	Status string `json:"status"`
}

type SystemStatusReq struct {
	g.Meta `path:"/system/status" method:"get" tags:"系统" summary:"查询 GPU 与训练器实时状态"`
}

type SystemStatusRes struct {
	Trainer            *model.TrainerHealth   `json:"trainer"`
	DefaultHyperparams model.TrainHyperparams `json:"defaultHyperparams"`
}

type ListModelsReq struct {
	g.Meta `path:"/models" method:"get" tags:"模型" summary:"列出挂载目录中可用的底座模型"`
}

type ListModelsRes struct {
	Models []*model.BaseModel `json:"models"`
}
