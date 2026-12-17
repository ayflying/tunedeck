package service

import (
	"context"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
)

// DashboardSummary 汇总当前登录用户的资产统计，仅统计本人可见数据。
type DashboardSummary struct {
	TotalJobs     int `json:"totalJobs"`
	RunningJobs   int `json:"runningJobs"`
	SucceededJobs int `json:"succeededJobs"`
	FailedJobs    int `json:"failedJobs"`
	TotalDatasets int `json:"totalDatasets"`
	TotalSamples  int `json:"totalSamples"`
	ReadyModels   int `json:"readyModels"`
}

// DashboardData 汇总首页可视化仪表盘所需的全部实时数据。
type DashboardData struct {
	Summary     DashboardSummary  `json:"summary"`
	Resources   ResourceSnapshot  `json:"resources"`
	FeaturedJob *model.TrainJob   `json:"featuredJob"`
	Speed       TrainSpeed        `json:"speed"`
	LossCurve   []LossPoint       `json:"lossCurve"`
	LogTail     []string          `json:"logTail"`
	RecentJobs  []*model.TrainJob `json:"recentJobs"`
}

// DashboardService 聚合当前用户的任务统计、训练速率、Loss 曲线与 GPU/主机资源趋势。
type DashboardService struct {
	cfg       *config.AppConfig
	jobs      *JobService
	datasets  *DatasetService
	models    *ModelService
	telemetry *TelemetryService
}

func NewDashboardService(
	cfg *config.AppConfig,
	jobs *JobService,
	datasets *DatasetService,
	models *ModelService,
	telemetry *TelemetryService,
) *DashboardService {
	return &DashboardService{
		cfg:       cfg,
		jobs:      jobs,
		datasets:  datasets,
		models:    models,
		telemetry: telemetry,
	}
}

// selectDashboardRunningJobs 从用户任务列表中仅筛选正在运行（running）的任务作为首页聚焦与展示对象，
// 不回退到排队中或历史任务。
func selectDashboardRunningJobs(jobs []*model.TrainJob) (*model.TrainJob, []*model.TrainJob) {
	running := make([]*model.TrainJob, 0)
	for _, j := range jobs {
		if j != nil && j.Status == consts.JobStatusRunning {
			running = append(running, j)
		}
	}
	if len(running) == 0 {
		return nil, running
	}
	return running[0], running
}

// Build 为指定用户构建首页仪表盘快照，仅聚焦展示当前正在运行（running）的训练任务。
func (s *DashboardService) Build(ctx context.Context, userID int64, _ string) (*DashboardData, error) {
	jobs, err := s.jobs.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	datasets, err := s.datasets.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	models, err := s.models.ListBaseModels(ctx)
	if err != nil {
		return nil, err
	}

	var summary DashboardSummary
	summary.TotalJobs = len(jobs)
	summary.TotalDatasets = len(datasets)
	for _, ds := range datasets {
		summary.TotalSamples += ds.SampleCount
	}
	for _, m := range models {
		if m.Ready {
			summary.ReadyModels++
		}
	}

	for _, j := range jobs {
		switch j.Status {
		case consts.JobStatusRunning:
			summary.RunningJobs++
		case consts.JobStatusSucceeded:
			summary.SucceededJobs++
		case consts.JobStatusFailed:
			summary.FailedJobs++
		}
	}

	featured, runningJobs := selectDashboardRunningJobs(jobs)

	parsed := ParsedLogMetrics{LossCurve: []LossPoint{}, LogTail: []string{}}
	if featured != nil && featured.LogRelPath != "" {
		effBatch := featured.Hyperparams.PerDeviceBatchSize * featured.Hyperparams.GradientAccumulation
		if effBatch <= 0 {
			effBatch = 8
		}
		avgToks := 256
		for _, ds := range datasets {
			if ds.ID == featured.DatasetID && ds.RelPath != "" {
				if absDS, dsErr := safeJoin(s.cfg.DataDir, ds.RelPath); dsErr == nil {
					avgToks = EstimateDatasetAvgTokens(absDS, featured.Hyperparams.CutoffLen)
				}
				break
			}
		}
		if absLog, pathErr := safeJoin(s.cfg.OutputDir, featured.LogRelPath); pathErr == nil {
			parsed = ParseTrainLogFile(absLog, LogParseContext{
				EffectiveBatchSize: effBatch,
				AvgTokensPerSample: avgToks,
				TotalSteps:         featured.TotalSteps,
				JobStatus:          featured.Status,
			})
		}
	}

	return &DashboardData{
		Summary:     summary,
		Resources:   s.telemetry.Snapshot(ctx),
		FeaturedJob: featured,
		Speed:       parsed.Speed,
		LossCurve:   parsed.LossCurve,
		LogTail:     parsed.LogTail,
		RecentJobs:  runningJobs,
	}, nil
}
