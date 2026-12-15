package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tunedeck/server/internal/model"
)

func TestSafeJoinBlocksTraversal(t *testing.T) {
	root := t.TempDir()
	okPath, err := safeJoin(root, "users/1/ds.jsonl")
	if err != nil {
		t.Fatalf("合法路径不应报错: %v", err)
	}
	if !strings.HasPrefix(okPath, root) {
		t.Fatalf("拼接路径未落在根目录下: %s", okPath)
	}

	badCases := []string{
		"../etc/passwd",
		"users/../../secret",
		"..",
		".",
	}
	for _, tc := range badCases {
		if _, err := safeJoin(root, tc); err == nil {
			t.Fatalf("非法路径 %q 应当被阻断", tc)
		}
	}
}

func TestParseAndNormalizeJSONL(t *testing.T) {
	// 带 UTF-8 BOM 的 messages JSONL
	bom := []byte{0xEF, 0xBB, 0xBF}
	body := `{"messages":[{"role":"user","content":"你好"},{"role":"assistant","content":"你好！"}]}` + "\n" +
		`{"messages":[{"role":"user","content":"1+1=?"},{"role":"assistant","content":"2"}]}` + "\n"
	norm, format, count, preview, err := parseAndNormalizeJSONL(append(bom, []byte(body)...))
	if err != nil {
		t.Fatalf("解析 messages JSONL 失败: %v", err)
	}
	if format != "messages" || count != 2 || len(preview) != 2 || len(norm) == 0 {
		t.Fatalf("解析结果不符合预期: format=%s count=%d preview=%d", format, count, len(preview))
	}

	// JSON 数组 alpaca 格式
	alpaca := `[{"instruction":"翻译","input":"hi","output":"你好"}]`
	_, format, count, _, err = parseAndNormalizeJSONL([]byte(alpaca))
	if err != nil {
		t.Fatalf("解析 alpaca JSON 数组失败: %v", err)
	}
	if format != "alpaca" || count != 1 {
		t.Fatalf("期望 alpaca/1，实际 %s/%d", format, count)
	}

	// 非法 JSON 应当报错
	if _, _, _, _, err = parseAndNormalizeJSONL([]byte("{not-json}\n")); err == nil {
		t.Fatalf("非法 JSON 应当返回错误")
	}
}

func TestNormalizeHyperparamsAndTemplate(t *testing.T) {
	hp := normalizeHyperparams(model.TrainHyperparams{LoraRank: 32})
	if hp.LoraAlpha != 64 || hp.NumTrainEpochs != 3 || hp.CutoffLen != 2048 {
		t.Fatalf("超参数默认值兜底异常: %+v", hp)
	}
	if guessTemplate("qwen3-8b") != "qwen3" || guessTemplate("Llama-3-8B") != "llama3" {
		t.Fatalf("模板推断结果异常")
	}

	// 校验已迁移的示例数据文件本身也可通过解析
	sample := filepath.Join("..", "..", "..", "data", "train.jsonl")
	if raw, err := os.ReadFile(sample); err == nil {
		_, fmtName, count, _, parseErr := parseAndNormalizeJSONL(raw)
		if parseErr != nil || fmtName != "messages" || count == 0 {
			t.Fatalf("内置 train.jsonl 校验失败: err=%v fmt=%s count=%d", parseErr, fmtName, count)
		}
	}
}
