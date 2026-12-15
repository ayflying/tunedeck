package service

import (
	"bufio"
	"math"
	"os"
	"regexp"
	"strconv"
)

// LossPoint 表示训练日志中解析出的单个步骤指标点，供前端绘制 Loss 衰减曲线。
type LossPoint struct {
	Step         int     `json:"step"`
	Loss         float64 `json:"loss"`
	Epoch        float64 `json:"epoch"`
	LearningRate float64 `json:"learningRate"`
}

// TrainSpeed 汇总实时训练速率与预计剩余时间。
type TrainSpeed struct {
	StepsPerSec float64 `json:"stepsPerSec"`
	SecPerStep  float64 `json:"secPerStep"`
	EtaSeconds  int     `json:"etaSeconds"`
}

// ParsedLogMetrics 是从单份 train.log 提取出的完整训练指标快照。
type ParsedLogMetrics struct {
	LossCurve []LossPoint
	Speed     TrainSpeed
}

var (
	reLossVal  = regexp.MustCompile(`['"]loss['"]\s*:\s*([0-9]+(?:\.[0-9]+)?)`)
	reEpochVal = regexp.MustCompile(`['"]epoch['"]\s*:\s*([0-9]+(?:\.[0-9]+)?)`)
	reLRVal    = regexp.MustCompile(`['"]learning_rate['"]\s*:\s*([0-9eE.+\-]+)`)
	reStepPair = regexp.MustCompile(`\b(\d+)\s*/\s*(\d+)\s*\[`)
	reRateItS  = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*it/s`)
	reRateSIt  = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*s/it`)
	reEtaClock = regexp.MustCompile(`<\s*(?:(\d+):)?(\d+):(\d+)`)
)

// ParseTrainLogFile 读取训练日志文件，提取 Loss 变化序列与最新训练速度。
// 对超大日志做尾段安全限制，并自动将曲线点抽样控制在 120 点以内，保持前端 SVG 渲染流畅。
func ParseTrainLogFile(path string) ParsedLogMetrics {
	result := ParsedLogMetrics{
		LossCurve: []LossPoint{},
	}
	f, err := os.Open(path)
	if err != nil {
		return result
	}
	defer f.Close()

	// 日志超过 4MB 时只读尾部 4MB，防止长任务拖慢接口响应。
	if info, statErr := f.Stat(); statErr == nil && info.Size() > 4*1024*1024 {
		_, _ = f.Seek(info.Size()-4*1024*1024, 0)
	}

	var (
		scanner  = bufio.NewScanner(f)
		rawCurve = make([]LossPoint, 0, 64)
		lastStep = 0
		curStep  = 0
		totSteps = 0
		speed    TrainSpeed
	)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if m := reStepPair.FindStringSubmatch(line); len(m) == 3 {
			c, _ := strconv.Atoi(m[1])
			t, _ := strconv.Atoi(m[2])
			if t > 0 && c <= t {
				curStep = c
				totSteps = t
			}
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
		if m := reEtaClock.FindStringSubmatch(line); len(m) == 4 {
			h, _ := strconv.Atoi(m[1])
			min, _ := strconv.Atoi(m[2])
			sec, _ := strconv.Atoi(m[3])
			speed.EtaSeconds = h*3600 + min*60 + sec
		}

		if lm := reLossVal.FindStringSubmatch(line); len(lm) == 2 {
			lossVal, pErr := strconv.ParseFloat(lm[1], 64)
			if pErr != nil {
				continue
			}
			step := curStep
			if step <= lastStep {
				step = lastStep + 1
			}
			lastStep = step
			pt := LossPoint{
				Step: step,
				Loss: roundTo(lossVal, 4),
			}
			if em := reEpochVal.FindStringSubmatch(line); len(em) == 2 {
				pt.Epoch, _ = strconv.ParseFloat(em[1], 64)
			}
			if lrm := reLRVal.FindStringSubmatch(line); len(lrm) == 2 {
				pt.LearningRate, _ = strconv.ParseFloat(lrm[1], 64)
			}
			rawCurve = append(rawCurve, pt)
		}
	}

	// 若进度条未直接给出 ETA 但已知速率与剩余步数，自动推算剩余秒数。
	if speed.EtaSeconds == 0 && speed.SecPerStep > 0 && totSteps > curStep {
		speed.EtaSeconds = int(math.Round(float64(totSteps-curStep) * speed.SecPerStep))
	}

	result.Speed = speed
	result.LossCurve = downsampleLossPoints(rawCurve, 120)
	return result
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
