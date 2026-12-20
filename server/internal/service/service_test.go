package service

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/consts"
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
	if guessTemplate("Qwen3.5-9B-RANA-abliterated") != "qwen3_5" || guessTemplate("qwen3-8b") != "qwen3" || guessTemplate("Llama-3-8B") != "llama3" {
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

func TestParseTrainLogFile(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "train.log")
	sampleLog := strings.Join([]string{
		`  5/27 [00:17<01:16, 3.49s/it]`,
		`{'loss': 3.8421, 'grad_norm': 5.1, 'learning_rate': 5e-05, 'epoch': 0.55}`,
		` 15/27 [00:52<00:41, 3.45s/it]`,
		`{'loss': 1.4210, 'grad_norm': 2.3, 'learning_rate': 8e-05, 'epoch': 1.66}`,
		` 27/27 [01:33<00:00, 3.40s/it]`,
		`{'loss': 0.4235, 'grad_norm': 1.1, 'learning_rate': 1e-05, 'epoch': 3.0}`,
	}, "\n")
	if err := os.WriteFile(logFile, []byte(sampleLog), 0o644); err != nil {
		t.Fatalf("写入测试日志失败: %v", err)
	}
	metrics := ParseTrainLogFile(logFile, LogParseContext{
		EffectiveBatchSize: 8,
		AvgTokensPerSample: 320,
		TotalSteps:         27,
		JobStatus:          "running",
	})
	if len(metrics.LossCurve) != 3 {
		t.Fatalf("期望 3 个 Loss 点，实际 %d", len(metrics.LossCurve))
	}
	if metrics.LossCurve[0].Step != 5 || metrics.LossCurve[2].Loss != 0.4235 || metrics.LossCurve[2].GradNorm != 1.1 {
		t.Fatalf("解析 Loss/GradNorm 曲线异常: %+v", metrics.LossCurve)
	}
	if metrics.Speed.SecPerStep != 3.4 || metrics.Speed.SamplesPerSec <= 0 || metrics.Speed.TokensPerSec <= 0 {
		t.Fatalf("解析训练吞吐速度异常: %+v", metrics.Speed)
	}
	if metrics.Speed.ProcessedTokens <= 0 || metrics.Speed.Phase != "training" {
		t.Fatalf("累计词元或训练阶段解析异常: %+v", metrics.Speed)
	}
}

func TestParseTrainLogFileTransformersV5QuotedAndIgnoreLoadingBar(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "train_v5.log")
	sampleLog := strings.Join([]string{
		`Loading weights: 100%|██████████| 760/760 [00:09<00:00, 82.87it/s]`,
		`Converting format of dataset: 100%|██████████| 1814/1814 [00:00<00:00, 3400.00 examples/s]`,
		`Running tokenizer on dataset: 100%|██████████| 1814/1814 [00:01<00:00, 1200.00 examples/s]`,
		`[INFO|trainer.py:1469] >> ***** Running training *****`,
		`[INFO|trainer.py:1478] >>   Total optimization steps = 297`,
		`  0%|          | 0/297 [00:00<?, ?it/s]` + "\r" + `  0%|          | 1/297 [00:28<2:20:09, 28.41s/it]`,
		`{'loss': '1.007', 'grad_norm': '0.6737', 'learning_rate': '1.5e-05', 'epoch': '0.01018'}`,
	}, "\n")
	if err := os.WriteFile(logFile, []byte(sampleLog), 0o644); err != nil {
		t.Fatalf("写入测试日志失败: %v", err)
	}
	metrics := ParseTrainLogFile(logFile, LogParseContext{
		EffectiveBatchSize: 8,
		AvgTokensPerSample: 600,
		TotalSteps:         0,
		JobStatus:          "running",
	})
	if len(metrics.LossCurve) != 1 {
		t.Fatalf("期望解析出 1 个 Transformers 5.x 引号 Loss 点，实际 %d", len(metrics.LossCurve))
	}
	pt := metrics.LossCurve[0]
	if pt.Step != 1 || pt.Loss != 1.007 || pt.GradNorm != 0.6737 || pt.LearningRate != 1.5e-05 {
		t.Fatalf("Transformers 5.x 引号数值解析异常: %+v", pt)
	}
	if pt.TokensPerSec <= 0 || pt.TokensPerSec > 5000 {
		t.Fatalf("不应把 Loading weights 82.87it/s 误算入吞吐，实际 TokensPerSec=%.2f", pt.TokensPerSec)
	}
	if metrics.Speed.SecPerStep != 28.41 || metrics.Speed.TotalTokensEst != int64(297*8*600) {
		t.Fatalf("应按真实训练步数 297 与 28.41s/it 计算，实际: %+v", metrics.Speed)
	}
}

func TestJobServiceFillOutputSize(t *testing.T) {
	outRoot := t.TempDir()
	jobDir := filepath.Join(outRoot, "users", "2", "jobs", "j1")
	ckptDir := filepath.Join(jobDir, "checkpoint-25")
	if err := os.MkdirAll(ckptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, "adapter_model.safetensors"), make([]byte, 1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ckptDir, "trainer_state.json"), make([]byte, 256), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := &JobService{cfg: &config.AppConfig{OutputDir: outRoot}}
	job := &model.TrainJob{OutputRelDir: "users/2/jobs/j1"}
	svc.fillOutputSize(job)
	if job.OutputSizeBytes != 1280 {
		t.Fatalf("期望统计产物总大小 1280 字节，实际: %d", job.OutputSizeBytes)
	}
	if job.ArchiveSizeBytes != 0 {
		t.Fatal("未完成任务不应显示下载大小")
	}
	if err := os.WriteFile(filepath.Join(jobDir, "训练配置.json"), make([]byte, 512), 0o644); err != nil {
		t.Fatal(err)
	}
	job.Status = consts.JobStatusSucceeded
	svc.fillOutputSize(job)
	entries, err := collectArchiveEntries(jobDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("应只导出权重与配置，实际: %+v, %v", entries, err)
	}
	var buf bytes.Buffer
	if err := StreamArtifactsArchive(&buf, entries); err != nil {
		t.Fatal(err)
	}
	if job.ArchiveSizeBytes != int64(buf.Len()) {
		t.Fatalf("列表大小 %d 与实际 ZIP %d 不符", job.ArchiveSizeBytes, buf.Len())
	}
}

func TestSelectDashboardRunningJobs(t *testing.T) {
	// 场景 1：排队中的新任务排在最前，首页仍必须聚焦正在运行中的任务，且不返回排队/历史任务。
	jobs := []*model.TrainJob{
		{ID: "queued-new", Name: "yoya star", Status: consts.JobStatusQueued},
		{ID: "running-1", Name: "yoya_time_server-PT", Status: consts.JobStatusRunning},
		{ID: "done-old", Name: "测试2", Status: consts.JobStatusSucceeded},
	}
	featured, running := selectDashboardRunningJobs(jobs)
	if featured == nil || featured.ID != "running-1" {
		t.Fatalf("期望聚焦运行中任务 running-1，实际: %+v", featured)
	}
	if len(running) != 1 || running[0].ID != "running-1" {
		t.Fatalf("期望运行中任务列表仅含 running-1，实际: %+v", running)
	}

	// 场景 2：仅存在排队与历史任务时，首页聚焦任务为空且列表为空切片（非 nil）。
	idleJobs := []*model.TrainJob{
		{ID: "queued-only", Name: "排队任务", Status: consts.JobStatusQueued},
		{ID: "succeeded-only", Name: "历史成功任务", Status: consts.JobStatusSucceeded},
		{ID: "failed-only", Name: "历史失败任务", Status: consts.JobStatusFailed},
	}
	featuredIdle, runningIdle := selectDashboardRunningJobs(idleJobs)
	if featuredIdle != nil {
		t.Fatalf("无运行中任务时不应回退到排队或历史任务，实际: %+v", featuredIdle)
	}
	if runningIdle == nil || len(runningIdle) != 0 {
		t.Fatalf("无运行中任务时应返回空非 nil 切片，实际: %#v", runningIdle)
	}
}
