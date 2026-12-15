package service

import "testing"

func TestNormalizeCompareParams(t *testing.T) {
	// 默认参数应回退到安全合理的推理配置
	def := normalizeCompareParams(CompareRunInput{})
	if def.mode != "compare" || def.maxNewTokens != 512 || def.temperature != 0.7 || def.topP != 0.9 || def.repeatPenalty != 1.15 {
		t.Fatalf("默认参数异常: %+v", def)
	}

	// temperature=0 代表确定性贪婪解码，不应被覆盖为默认值
	zero := 0.0
	highTopP := 1.8
	lowRep := 0.5
	custom := normalizeCompareParams(CompareRunInput{
		Mode:          "tuned",
		MaxNewTokens:  9999,
		Temperature:   &zero,
		TopP:          &highTopP,
		RepeatPenalty: &lowRep,
	})
	if custom.mode != "tuned" {
		t.Fatalf("期望 mode=tuned，实际=%s", custom.mode)
	}
	if custom.maxNewTokens != 2048 {
		t.Fatalf("期望 maxNewTokens 上限裁剪为 2048，实际=%d", custom.maxNewTokens)
	}
	if custom.temperature != 0 {
		t.Fatalf("期望保留 temperature=0 贪婪解码，实际=%v", custom.temperature)
	}
	if custom.topP != 1.0 {
		t.Fatalf("期望 topP 上限裁剪为 1.0，实际=%v", custom.topP)
	}
	if custom.repeatPenalty != 1.0 {
		t.Fatalf("期望 repeatPenalty 下限裁剪为 1.0，实际=%v", custom.repeatPenalty)
	}
}
