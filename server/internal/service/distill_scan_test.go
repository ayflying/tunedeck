package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func scanFixture(t *testing.T, name, format, data string) distillFile {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.jsonl")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return distillFile{Name: name, Format: format, Path: path}
}

func TestDistillMixedScan(t *testing.T) {
	files := []distillFile{
		scanFixture(t, "代码", "text", `{"text":"普通源码"}
{"text":"Yoya_star 模块"}
{"text":"`+strings.Repeat("长", 3000)+`YoYa-Star 是一款产品。`+strings.Repeat("界", 1200)+`"}`),
		scanFixture(t, "问答", "messages", `{"messages":[{"role":"user","content":"yoya star 是什么？"},{"role":"assistant","content":"测试产品"}]}`),
		scanFixture(t, "说明", "sharegpt", `{"conversations":[{"from":"human","value":"别名？"},{"from":"gpt","value":"星星 is a product"}]}`),
		scanFixture(t, "其他", "alpaca", `{"instruction":"测试","output":"已通过"}`),
	}
	p, err := buildDistillPlan(context.Background(), files, DistillInput{Project: "YoYaStar", Aliases: []string{"星星"}, Target: 15})
	if err != nil {
		t.Fatal(err)
	}
	if s := p.scan; s.Rows != 6 || s.Hits != 4 || s.Definitions != 2 || s.QA != 3 || s.Batches != 2 || s.Sampled != 6 {
		t.Fatalf("统计错误: %+v", s)
	}
	first := p.batch(0)
	if len(first) != 6 || !strings.Contains(first[0].Source, "代码") || !strings.Contains(first[0].Source, "第3行") || !strings.Contains(first[0].Text, "YoYa-Star 是一款产品") || utf8.RuneCountInString(first[0].Text) != 1000 {
		t.Fatal("长文本应保留定义及来源行号，且每行最多 1000 字")
	}
	if !strings.Contains(first[4].Text, "Yoya_star") {
		t.Fatal("名称应在普通源码之前")
	}
}

func TestDistillPlanSampling(t *testing.T) {
	data := strings.Repeat(`{"text":"普通文本"}`+"\n", 100)
	files := []distillFile{scanFixture(t, "A", "text", data), scanFixture(t, "B", "text", data)}
	in := DistillInput{Target: 20, Project: "YoYa.Star+"}
	p, err := buildDistillPlan(context.Background(), files, in)
	if err != nil {
		t.Fatal(err)
	}
	if p.scan.Sampled != 24 || p.scan.Rows != 200 || len(p.scan.Warnings) != 3 {
		t.Fatalf("计划错误: %+v", p.scan)
	}
	seen := map[string]bool{}
	for batch := range 2 {
		items := p.batch(batch)
		if len(items) != 12 {
			t.Fatal("单批数量错误")
		}
		for i, item := range items {
			if seen[item.Source] || !strings.HasPrefix(item.Source, files[i%2].Name) {
				t.Fatalf("取样重复或来源失衡: %s", item.Source)
			}
			seen[item.Source] = true
		}
	}
	other, err := buildDistillPlan(context.Background(), files, in)
	if err != nil || !slices.Equal(p.evidence, other.evidence) {
		t.Fatal("同一组资料应得到确定性的抽样结果")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := buildDistillPlan(ctx, files, in); err == nil {
		t.Fatal("取消后扫描未中止")
	}
}
