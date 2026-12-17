package service

import (
	"bufio"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// LossPoint 表示训练日志中解析出的单个步骤全维指标点，供前端绘制 Loss、吞吐速率、学习率与梯度曲线。
type LossPoint struct {
	Step          int     `json:"step"`
	Loss          float64 `json:"loss"`
	Epoch         float64 `json:"epoch"`
	LearningRate  float64 `json:"learningRate"`
	GradNorm      float64 `json:"gradNorm"`
	StepsPerSec   float64 `json:"stepsPerSec"`
	SamplesPerSec float64 `json:"samplesPerSec"`
	TokensPerSec  float64 `json:"tokensPerSec"`
}

// TrainSpeed 汇总实时训练速率、累计词元吞吐与预计剩余时间。
type TrainSpeed struct {
	TokensPerSec      float64 `json:"tokensPerSec"`
	TokensExact       bool    `json:"tokensExact"`
	SamplesPerSec     float64 `json:"samplesPerSec"`
	StepsPerSec       float64 `json:"stepsPerSec"`
	SecPerStep        float64 `json:"secPerStep"`
	AvgTokensPerRow   int     `json:"avgTokensPerRow"`
	ProcessedTokens   int64   `json:"processedTokens"`
	TotalTokensEst    int64   `json:"totalTokensEst"`
	ProcessedSamples  int     `json:"processedSamples"`
	ElapsedSeconds    int     `json:"elapsedSeconds"`
	EtaSeconds        int     `json:"etaSeconds"`
	CurrentEpoch      float64 `json:"currentEpoch"`
	CurrentLR         float64 `json:"currentLr"`
	CurrentGradNorm   float64 `json:"currentGradNorm"`
	Phase             string  `json:"phase"`
}

// ParsedLogMetrics 是从单份 train.log 提取出的完整训练可视化指标快照。
type ParsedLogMetrics struct {
	LossCurve []LossPoint
	Speed     TrainSpeed
	LogTail   []string
}

// LogParseContext 提供计算精准 Samples/s 与 Tokens/s 所需的任务上下文。
type LogParseContext struct {
	EffectiveBatchSize int
	AvgTokensPerSample int
	TotalSteps         int
	JobStatus          string
}

var (
	// 兼容 Transformers 4.x（裸数字）与 5.x（单/双引号包裹字符串）及科学计数法日志格式。
	reLossVal      = regexp.MustCompile(`['"]loss['"]\s*:\s*['"]?([0-9]+(?:\.[0-9]+)?(?:[eE][+\-]?[0-9]+)?)['"]?`)
	reEpochVal     = regexp.MustCompile(`['"]epoch['"]\s*:\s*['"]?([0-9]+(?:\.[0-9]+)?(?:[eE][+\-]?[0-9]+)?)['"]?`)
	reLRVal        = regexp.MustCompile(`['"]learning_rate['"]\s*:\s*['"]?([0-9]+(?:\.[0-9]+)?(?:[eE][+\-]?[0-9]+)?)['"]?`)
	reGradNormVal  = regexp.MustCompile(`['"]grad_norm['"]\s*:\s*['"]?([0-9]+(?:\.[0-9]+)?(?:[eE][+\-]?[0-9]+)?)['"]?`)
	reTrainSps     = regexp.MustCompile(`['"]train_samples_per_second['"]\s*:\s*['"]?([0-9]+(?:\.[0-9]+)?(?:[eE][+\-]?[0-9]+)?)['"]?`)
	reTrainTps     = regexp.MustCompile(`['"]train_tokens_per_second['"]\s*:\s*['"]?([0-9]+(?:\.[0-9]+)?(?:[eE][+\-]?[0-9]+)?)['"]?`)
	reTotalOptStep = regexp.MustCompile(`Total optimization steps\s*=\s*(\d+)`)
	reStepPair     = regexp.MustCompile(`\b(\d+)\s*/\s*(\d+)\s*\[`)
	reRateItS      = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*it/s`)
	reRateSIt      = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*s/it`)
	reElapsedClock = regexp.MustCompile(`\[\s*(?:(\d+):)?(\d+):(\d+)\s*<`)
	reEtaClock     = regexp.MustCompile(`<\s*(?:(\d+):)?(\d+):(\d+)`)
)

// isNonTrainingProgressLine 判断一行是否为权重加载、数据集转换或分词阶段的 tqdm 进度条，
// 避免将 "Loading weights: 100%|...| 760/760 [00:09<00:00, 82.87it/s]" 误认作训练步数与吞吐。
func isNonTrainingProgressLine(line string) bool {
	lower := strings.ToLower(line)
	for _, kw := range []string{
		"loading weights",
		"loading checkpoint",
		"converting format",
		"running tokenizer",
		"generating ",
		"downloading",
		"fetching ",
		"packing ",
		"preprocessing",
		"saving ",
		"map (",
		"examples [",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	if pctIdx := strings.Index(line, "%|"); pctIdx > 0 {
		prefix := strings.TrimSpace(line[:pctIdx])
		if strings.Contains(prefix, ":") {
			return true
		}
	}
	return false
}

// EstimateDatasetAvgTokens 抽样估算数据集每条样本的平均 token 数（上限为 cutoffLen）。
// 中日韩字符按 0.85 token/字，英文与符号按 0.30 token/字符估算，足够贴近 Qwen/Llama 分词器实际长度。
func EstimateDatasetAvgTokens(path string, cutoffLen int) int {
	if cutoffLen <= 0 {
		cutoffLen = 2048
	}
	f, err := os.Open(path)
	if err != nil {
		return minInt(256, cutoffLen)
	}
	defer f.Close()

	var (
		scanner    = bufio.NewScanner(f)
		sampleCnt  = 0
		totalToken = 0.0
	)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for scanner.Scan() && sampleCnt < 200 {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		toks := estimateLineTokens(line)
		if toks > float64(cutoffLen) {
			toks = float64(cutoffLen)
		}
		totalToken += toks
		sampleCnt++
	}
	if sampleCnt == 0 {
		return minInt(256, cutoffLen)
	}
	avg := int(math.Round(totalToken / float64(sampleCnt)))
	if avg < 16 {
		avg = 16
	}
	return avg
}

func estimateLineTokens(s string) float64 {
	var cjk, other int
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF) {
			cjk++
		} else if !unicode.IsSpace(r) {
			other++
		}
	}
	// JSON 键名与结构字符约占一小部分开销，乘 0.72 抵消包装字段
	est := (float64(cjk)*0.85 + float64(other)*0.26) * 0.85
	if est < 8 {
		return 8
	}
	return est
}

// ParseTrainLogFile 读取训练日志文件，提取 Loss/速率/学习率/梯度曲线、实时吞吐、当前阶段与最新日志尾部。
func ParseTrainLogFile(path string, ctxInfo LogParseContext) ParsedLogMetrics {
	result := ParsedLogMetrics{
		LossCurve: []LossPoint{},
		LogTail:   []string{},
	}
	if ctxInfo.EffectiveBatchSize <= 0 {
		ctxInfo.EffectiveBatchSize = 8
	}
	if ctxInfo.AvgTokensPerSample <= 0 {
		ctxInfo.AvgTokensPerSample = 256
	}

	f, err := os.Open(path)
	if err != nil {
		result.Speed.Phase = inferPhaseFromStatus(ctxInfo.JobStatus, "")
		return result
	}
	defer f.Close()

	if info, statErr := f.Stat(); statErr == nil && info.Size() > 4*1024*1024 {
		_, _ = f.Seek(info.Size()-4*1024*1024, 0)
	}

	var (
		scanner     = bufio.NewScanner(f)
		rawCurve    = make([]LossPoint, 0, 64)
		tailBuf     = make([]string, 0, 18)
		lastStep    = 0
		curStep     = 0
		totSteps    = ctxInfo.TotalSteps
		speed       = TrainSpeed{AvgTokensPerRow: ctxInfo.AvgTokensPerSample}
		phase       = "prepare"
		exactSps    = 0.0
		exactTps    = 0.0
	)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	for scanner.Scan() {
		rawLine := scanner.Text()
		for _, line := range strings.Split(rawLine, "\r") {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				tailBuf = append(tailBuf, trimmed)
				if len(tailBuf) > 16 {
					tailBuf = tailBuf[len(tailBuf)-16:]
				}
				phase = advancePhase(phase, trimmed)
			}

			if m := reTotalOptStep.FindStringSubmatch(line); len(m) == 2 {
				if t, pErr := strconv.Atoi(m[1]); pErr == nil && t > 0 {
					totSteps = t
					curStep = 0
					speed.StepsPerSec = 0
					speed.SecPerStep = 0
					speed.ElapsedSeconds = 0
					speed.EtaSeconds = 0
				}
			}

			if !isNonTrainingProgressLine(line) {
				if m := reStepPair.FindStringSubmatch(line); len(m) == 3 {
					c, _ := strconv.Atoi(m[1])
					t, _ := strconv.Atoi(m[2])
					if t > 0 && c <= t {
						curStep = c
						totSteps = t
						phase = "training"
					}
				}
				if m := reElapsedClock.FindStringSubmatch(line); len(m) == 4 {
					speed.ElapsedSeconds = parseClockSeconds(m[1], m[2], m[3])
				}
				if m := reEtaClock.FindStringSubmatch(line); len(m) == 4 {
					speed.EtaSeconds = parseClockSeconds(m[1], m[2], m[3])
				}
				if m := reRateItS.FindStringSubmatch(line); len(m) == 2 {
					if v, pErr := strconv.ParseFloat(m[1], 64); pErr == nil && v > 0 {
						speed.StepsPerSec = roundTo(v, 3)
						speed.SecPerStep = roundTo(1.0/v, 2)
					}
				} else if m := reRateSIt.FindStringSubmatch(line); len(m) == 2 {
					if v, pErr := strconv.ParseFloat(m[1], 64); pErr == nil && v > 0 {
						speed.SecPerStep = roundTo(v, 2)
						speed.StepsPerSec = roundTo(1.0/v, 3)
					}
				}
			}

			if m := reTrainSps.FindStringSubmatch(line); len(m) == 2 {
				if v, pErr := strconv.ParseFloat(m[1], 64); pErr == nil && v > 0 {
					exactSps = v
				}
			}
			if m := reTrainTps.FindStringSubmatch(line); len(m) == 2 {
				if v, pErr := strconv.ParseFloat(m[1], 64); pErr == nil && v > 0 {
					exactTps = v
				}
			}

			if lm := reLossVal.FindStringSubmatch(line); len(lm) == 2 {
				lossVal, pErr := strconv.ParseFloat(lm[1], 64)
				if pErr != nil {
					continue
				}
				phase = "training"
				step := curStep
				if step <= lastStep {
					step = lastStep + 1
				}
				lastStep = step

				curSps := speed.StepsPerSec * float64(ctxInfo.EffectiveBatchSize)
				curTps := curSps * float64(ctxInfo.AvgTokensPerSample)
				pt := LossPoint{
					Step:          step,
					Loss:          roundTo(lossVal, 4),
					StepsPerSec:   speed.StepsPerSec,
					SamplesPerSec: roundTo(curSps, 2),
					TokensPerSec:  roundTo(curTps, 1),
				}
				if em := reEpochVal.FindStringSubmatch(line); len(em) == 2 {
					pt.Epoch, _ = strconv.ParseFloat(em[1], 64)
					speed.CurrentEpoch = roundTo(pt.Epoch, 2)
				}
				if lrm := reLRVal.FindStringSubmatch(line); len(lrm) == 2 {
					pt.LearningRate, _ = strconv.ParseFloat(lrm[1], 64)
					speed.CurrentLR = pt.LearningRate
				}
				if gm := reGradNormVal.FindStringSubmatch(line); len(gm) == 2 {
					pt.GradNorm, _ = strconv.ParseFloat(gm[1], 64)
					speed.CurrentGradNorm = roundTo(pt.GradNorm, 4)
				}
				rawCurve = append(rawCurve, pt)
			}
		}
	}

	if exactSps > 0 {
		speed.SamplesPerSec = roundTo(exactSps, 2)
	} else if speed.StepsPerSec > 0 {
		speed.SamplesPerSec = roundTo(speed.StepsPerSec*float64(ctxInfo.EffectiveBatchSize), 2)
	}
	if exactTps > 0 {
		speed.TokensPerSec = roundTo(exactTps, 1)
		speed.TokensExact = true
	} else if speed.SamplesPerSec > 0 {
		speed.TokensPerSec = roundTo(speed.SamplesPerSec*float64(ctxInfo.AvgTokensPerSample), 1)
	}

	effSteps := curStep
	if lastStep > effSteps {
		effSteps = lastStep
	}
	speed.ProcessedSamples = effSteps * ctxInfo.EffectiveBatchSize
	speed.ProcessedTokens = int64(speed.ProcessedSamples) * int64(ctxInfo.AvgTokensPerSample)
	if totSteps > 0 {
		speed.TotalTokensEst = int64(totSteps*ctxInfo.EffectiveBatchSize) * int64(ctxInfo.AvgTokensPerSample)
	}
	if speed.EtaSeconds == 0 && speed.SecPerStep > 0 && totSteps > effSteps {
		speed.EtaSeconds = int(math.Round(float64(totSteps-effSteps) * speed.SecPerStep))
	}
	speed.Phase = inferPhaseFromStatus(ctxInfo.JobStatus, phase)

	result.Speed = speed
	result.LossCurve = downsampleLossPoints(rawCurve, 120)
	result.LogTail = tailBuf
	return result
}

func advancePhase(current, line string) string {
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "saving model checkpoint") || strings.Contains(lower, "train_runtime"):
		return "saving"
	case strings.Contains(lower, "running training") || strings.Contains(lower, "'loss':"):
		return "training"
	case strings.Contains(lower, "converting format of dataset") || strings.Contains(lower, "running tokenizer on dataset"):
		if current == "prepare" || current == "loading_model" || current == "lora_setup" {
			return "dataset"
		}
	case strings.Contains(lower, "trainable params"):
		if current == "prepare" || current == "loading_model" {
			return "lora_setup"
		}
	case strings.Contains(lower, "loading checkpoint shards") || strings.Contains(lower, "loading weights"):
		if current == "prepare" {
			return "loading_model"
		}
	}
	return current
}

func inferPhaseFromStatus(status, parsedPhase string) string {
	switch status {
	case "succeeded":
		return "done"
	case "failed":
		return "failed"
	case "cancelled":
		return "cancelled"
	case "queued":
		return "prepare"
	default:
		if parsedPhase == "" {
			return "prepare"
		}
		return parsedPhase
	}
}

func parseClockSeconds(hStr, mStr, sStr string) int {
	h, _ := strconv.Atoi(hStr)
	m, _ := strconv.Atoi(mStr)
	s, _ := strconv.Atoi(sStr)
	return h*3600 + m*60 + s
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func downsampleLossPoints(points []LossPoint, maxPoints int) []LossPoint {
	if len(points) <= maxPoints || maxPoints < 2 {
		return points
	}
	out := make([]LossPoint, 0, maxPoints)
	step := float64(len(points)-1) / float64(maxPoints-1)
	for i := 0; i < maxPoints-1; i++ {
		idx := int(math.Round(float64(i) * step))
		out = append(out, points[idx])
	}
	out = append(out, points[len(points)-1])
	return out
}

func roundTo(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(v*p) / p
}
