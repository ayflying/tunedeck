package service

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tunedeck/server/internal/model"
)

func TestConvertSFTLineToMessages(t *testing.T) {
	// 1. Alpaca -> messages
	alpaca := []byte(`{"system":"你是助手","instruction":"解释闭包","input":"用 Go 举例","output":"闭包是捕获外部变量的函数。"}`)
	out, ok := convertSFTLineToMessages(alpaca, "alpaca")
	if !ok {
		t.Fatalf("alpaca 转换 messages 失败")
	}
	var parsed struct {
		Messages []ChatMessage `json:"messages"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("反序列化转换结果失败: %v", err)
	}
	if len(parsed.Messages) != 3 ||
		parsed.Messages[0].Role != "system" ||
		!strings.Contains(parsed.Messages[1].Content, "用 Go 举例") ||
		parsed.Messages[2].Role != "assistant" {
		t.Fatalf("alpaca 转换结果异常: %+v", parsed.Messages)
	}

	// 2. ShareGPT -> messages
	sharegpt := []byte(`{"conversations":[{"from":"human","value":"你好"},{"from":"gpt","value":"你好，请问有什么可以帮您？"}]}`)
	out2, ok2 := convertSFTLineToMessages(sharegpt, "sharegpt")
	if !ok2 {
		t.Fatalf("sharegpt 转换 messages 失败")
	}
	parsed.Messages = nil
	if err := json.Unmarshal(out2, &parsed); err != nil {
		t.Fatalf("反序列化 sharegpt 转换结果失败: %v", err)
	}
	if len(parsed.Messages) != 2 || parsed.Messages[0].Role != "user" || parsed.Messages[1].Role != "assistant" {
		t.Fatalf("sharegpt 转换结果异常: %+v", parsed.Messages)
	}
}

func TestMergeJobDatasetIDsAndFormatName(t *testing.T) {
	ids := mergeJobDatasetIDs("ds-1", []string{"ds-2", "ds-1", "  ", "ds-3"})
	if len(ids) != 3 || ids[0] != "ds-2" || ids[1] != "ds-1" || ids[2] != "ds-3" {
		t.Fatalf("多数据集 ID 合并去重异常: %+v", ids)
	}

	label := formatJobDatasetName([]*model.Dataset{
		{Name: "repo-a"},
		{Name: "repo-b"},
	})
	if label != "repo-a + repo-b" {
		t.Fatalf("多数据集名称拼接异常: %s", label)
	}
}

func TestStreamArtifactsArchiveZIP(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "adapter_config.json")
	weightPath := filepath.Join(dir, "adapter_model.safetensors")
	if err := os.WriteFile(cfgPath, []byte(`{"r":16}`), 0o644); err != nil {
		t.Fatalf("写测试配置文件失败: %v", err)
	}
	if err := os.WriteFile(weightPath, []byte("FAKE_WEIGHT_BYTES"), 0o644); err != nil {
		t.Fatalf("写测试权重文件失败: %v", err)
	}

	var buf bytes.Buffer
	err := StreamArtifactsArchive(&buf, []JobArchiveEntry{
		{AbsPath: cfgPath, ZipPath: "adapter_config.json", SizeBytes: 8},
		{AbsPath: weightPath, ZipPath: "adapter_model.safetensors", SizeBytes: 17},
	})
	if err != nil {
		t.Fatalf("打包 LoRA ZIP 失败: %v", err)
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("读取生成的 ZIP 失败: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("期望 ZIP 内含 2 个文件，实际: %d", len(zr.File))
	}
	for _, f := range zr.File {
		if f.Name == "adapter_model.safetensors" && f.Method != zip.Store {
			t.Fatalf("权重文件应使用 zip.Store 零压缩提速，实际: %d", f.Method)
		}
	}
}
