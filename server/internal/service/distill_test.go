package service

import (
	"strings"
	"testing"
)

func TestDistillInputBounds(t *testing.T) {
	valid := func() DistillInput {
		return DistillInput{DatasetIDs: []string{"a", "b"}, Project: " YoYaStar ", Aliases: []string{" 星 "}, Target: 11, Batch: 1}
	}
	in := valid()
	if err := in.Validate(); err != nil || in.Project != "YoYaStar" || in.Aliases[0] != "星" {
		t.Fatalf("末尾不足一批应可用：%v", err)
	}
	for name, mutate := range map[string]func(*DistillInput){
		"重复数据集": func(in *DistillInput) { in.DatasetIDs = []string{"a", " a "} },
		"空项目":   func(in *DistillInput) { in.Project = " " },
		"超大任务":  func(in *DistillInput) { in.Target = 501 },
		"负批次":   func(in *DistillInput) { in.Batch = -1 },
		"批次越界":  func(in *DistillInput) { in.Target = 10 },
		"过长补充":  func(in *DistillInput) { in.Brief = strings.Repeat("字", 4001) },
		"无效别名":  func(in *DistillInput) { in.Aliases = []string{" "} },
	} {
		t.Run(name, func(t *testing.T) {
			in := valid()
			mutate(&in)
			if in.Validate() == nil {
				t.Fatal("应在扫描或请求模型前拒绝")
			}
		})
	}
}
