package v1

import (
	"github.com/gogf/gf/v2/frame/g"
	"tunedeck/server/internal/service"
)

type DistillScanReq struct {
	g.Meta `path:"/datasets/distill/scan" method:"post" tags:"数据集" summary:"本地扫描项目知识覆盖情况"`
	service.DistillInput
}
type DistillScanRes = service.DistillScan

type DistillGenerateReq struct {
	g.Meta `path:"/datasets/distill/generate" method:"post" tags:"数据集" summary:"按证据生成一批项目问答与验收题"`
	service.DistillInput
}
type DistillGenerateRes = service.DistillResult
