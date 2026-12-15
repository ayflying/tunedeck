package service

import "testing"

func TestNormalizeExportOptions(t *testing.T) {
	// 单 LoRA 强制使用 single，GGUF 默认 q4_k_m
	m, f, q := normalizeExportOptions(1, "ties", "", "")
	if m != "single" || f != "gguf" || q != "q4_k_m" {
		t.Fatalf("单 LoRA 默认参数异常: method=%s format=%s quant=%s", m, f, q)
	}

	// 多 LoRA 未知算法回退 ties，HF 格式清空 quantization
	m2, f2, q2 := normalizeExportOptions(2, "unknown", "hf", "q4_k_m")
	if m2 != "ties" || f2 != "hf" || q2 != "" {
		t.Fatalf("多 LoRA HF 参数异常: method=%s format=%s quant=%s", m2, f2, q2)
	}

	// 多 LoRA 支持 dare_ties + q8_0
	m3, f3, q3 := normalizeExportOptions(3, "dare_ties", "gguf", "q8_0")
	if m3 != "dare_ties" || f3 != "gguf" || q3 != "q8_0" {
		t.Fatalf("多 LoRA GGUF 参数异常: method=%s format=%s quant=%s", m3, f3, q3)
	}
}
