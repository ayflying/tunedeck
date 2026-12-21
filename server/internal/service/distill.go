package service

import (
	"strings"
	"unicode/utf8"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
)

// DistillInput 不接受文件路径或原始证据；每批都由服务端按用户权限取样。
type DistillInput struct {
	DatasetIDs []string `json:"datasetIds"`
	Project    string   `json:"project"`
	Aliases    []string `json:"aliases"`
	Brief      string   `json:"brief"`
	Target     int      `json:"target"`
	Batch      int      `json:"batch"`
	Overview   string   `json:"overview"`
	Excluded   []string `json:"excluded"`
}

type DistillScan struct {
	Rows        int      `json:"rows"`
	Hits        int      `json:"hits"`
	Definitions int      `json:"definitions"`
	QA          int      `json:"qa"`
	Batches     int      `json:"batches"`
	Sampled     int      `json:"sampled"`
	Warnings    []string `json:"warnings"`
}

type DistillEvidence struct{ Source, Text string }
type DistillItem struct {
	Category   string   `json:"category"`
	Question   string   `json:"question"`
	Answer     string   `json:"answer"`
	Sources    []string `json:"sources"`
	Evaluation bool     `json:"evaluation"`
}
type DistillResult struct {
	Overview string        `json:"overview"`
	Items    []DistillItem `json:"items"`
}

func (in *DistillInput) Validate() error {
	invalid := func(msg string) error { return gerror.NewCode(gcode.CodeInvalidParameter, msg) }
	in.Project = strings.TrimSpace(in.Project)
	in.Brief = strings.TrimSpace(in.Brief)
	if in.Project == "" || utf8.RuneCountInString(in.Project) > 100 {
		return invalid("项目名称应为 1～100 字")
	}
	if len(in.DatasetIDs) < 1 || len(in.DatasetIDs) > 12 {
		return invalid("请选择 1～12 个数据集")
	}
	seen := make(map[string]bool)
	for i, id := range in.DatasetIDs {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > 128 || seen[id] {
			return invalid("数据集编号无效或重复")
		}
		seen[id] = true
		in.DatasetIDs[i] = id
	}
	if len(in.Aliases) > 12 {
		return invalid("项目别名最多 12 个")
	}
	for i, a := range in.Aliases {
		a = strings.TrimSpace(a)
		if a == "" || utf8.RuneCountInString(a) > 100 {
			return invalid("每个别名应为 1～100 字")
		}
		in.Aliases[i] = a
	}
	if in.Target < 10 || in.Target > 500 || in.Batch < 0 || in.Batch >= (in.Target+9)/10 {
		return invalid("目标题数应为 10～500，批次不能超出计划")
	}
	if utf8.RuneCountInString(in.Brief) > 4000 || utf8.RuneCountInString(in.Overview) > 4000 {
		return invalid("项目介绍和概览各不能超过 4000 字")
	}
	if len(in.Excluded) > 500 {
		return invalid("排除问题最多 500 条")
	}
	for _, q := range in.Excluded {
		if utf8.RuneCountInString(q) > 500 {
			return invalid("排除问题单条最多 500 字")
		}
	}
	return nil
}
