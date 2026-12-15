package service

import (
	"context"
	"sync"
	"time"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/model"
	"tunedeck/server/internal/trainerclient"
)

// ResourceSample 表示单个时间点的 GPU 与主机资源快照，供仪表盘实时面积图展示。
type ResourceSample struct {
	Timestamp     string  `json:"timestamp"`
	GPUUtil       int     `json:"gpuUtil"`
	VRAMPercent   float64 `json:"vramPercent"`
	VRAMUsedMB    int     `json:"vramUsedMb"`
	VRAMTotalMB   int     `json:"vramTotalMb"`
	TemperatureC  float64 `json:"temperatureC"`
	HostCPUPercent float64 `json:"hostCpuPercent"`
}

// ResourceSnapshot 聚合当前瞬时资源与最近 60 个采样点的历史曲线。
type ResourceSnapshot struct {
	TrainerOnline     bool             `json:"trainerOnline"`
	LlamaFactoryReady bool             `json:"llamaFactoryReady"`
	ActiveJobID       string           `json:"activeJobId"`
	Error             string           `json:"error,omitempty"`
	GPUs              []model.GPUInfo  `json:"gpus"`
	Host              HostResource     `json:"host"`
	History           []ResourceSample `json:"history"`
}

// TelemetryService 后台定时采样 GPU 与主机资源并缓存最近 60 个点（约 3 分钟趋势）。
type TelemetryService struct {
	cfg     *config.AppConfig
	trainer *trainerclient.Client

	mu      sync.RWMutex
	latest  *model.TrainerHealth
	host    HostResource
	history []ResourceSample
}

func NewTelemetryService(cfg *config.AppConfig, trainer *trainerclient.Client) *TelemetryService {
	return &TelemetryService{
		cfg:     cfg,
		trainer: trainer,
		history: make([]ResourceSample, 0, 60),
	}
}

// StartSampleLoop 启动后台采样协程，每 3 秒更新一次 GPU 显存、利用率与主机资源历史。
func (s *TelemetryService) StartSampleLoop(ctx context.Context) {
	s.sampleOnce(ctx)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sampleOnce(ctx)
		}
	}
}

func (s *TelemetryService) sampleOnce(ctx context.Context) {
	health, _ := s.trainer.Health(ctx)
	host := sampleHostResource(s.cfg.OutputDir)

	var (
		gpuUtil  int
		vramUsed int
		vramTot  int
		vramPct  float64
		tempC    float64
	)
	if health != nil && len(health.GPUs) > 0 {
		g0 := health.GPUs[0]
		gpuUtil = g0.Utilization
		vramUsed = g0.MemoryUsedMB
		vramTot = g0.MemoryTotalMB
		tempC = g0.TemperatureC
		if vramTot > 0 {
			vramPct = roundTo(float64(vramUsed)/float64(vramTot)*100.0, 1)
		}
	}

	point := ResourceSample{
		Timestamp:      time.Now().Format("15:04:05"),
		GPUUtil:        gpuUtil,
		VRAMPercent:    vramPct,
		VRAMUsedMB:     vramUsed,
		VRAMTotalMB:    vramTot,
		TemperatureC:   roundTo(tempC, 1),
		HostCPUPercent: roundTo(host.CPUPercent, 1),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest = health
	s.host = host
	if len(s.history) >= 60 {
		s.history = append(s.history[1:], point)
	} else {
		s.history = append(s.history, point)
	}
}

// Snapshot 返回只读资源快照拷贝，并发安全。
func (s *TelemetryService) Snapshot(ctx context.Context) ResourceSnapshot {
	s.mu.RLock()
	hasLatest := s.latest != nil
	s.mu.RUnlock()
	if !hasLatest {
		s.sampleOnce(ctx)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	snap := ResourceSnapshot{
		Host:    s.host,
		GPUs:    []model.GPUInfo{},
		History: append([]ResourceSample(nil), s.history...),
	}
	if s.latest != nil {
		snap.TrainerOnline = s.latest.Online
		snap.LlamaFactoryReady = s.latest.LlamaFactory
		snap.ActiveJobID = s.latest.ActiveJobID
		snap.Error = s.latest.Error
		if s.latest.GPUs != nil {
			snap.GPUs = append([]model.GPUInfo(nil), s.latest.GPUs...)
		}
	}
	return snap
}
