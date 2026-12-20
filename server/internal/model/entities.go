package model

import "time"

// User 表示平台注册用户（不含密码明文）。
type User struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	DisplayName  string    `json:"displayName"`
	PasswordHash string    `json:"-"`
	Role         string    `json:"role"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Dataset 表示归属于单个用户的训练数据集元数据。
type Dataset struct {
	ID          string    `json:"id"`
	UserID      int64     `json:"userId"`
	Name        string    `json:"name"`
	Filename    string    `json:"filename"`
	Format      string    `json:"format"`
	SampleCount int       `json:"sampleCount"`
	SizeBytes   int64     `json:"sizeBytes"`
	RelPath     string    `json:"relPath"`
	PreviewJSON string    `json:"previewJson"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// TrainHyperparams 定义单次微调的核心超参数，前后端与 trainer 保持一致字段名。
type TrainHyperparams struct {
	LoraRank             int     `json:"loraRank"`
	LoraAlpha            int     `json:"loraAlpha"`
	LoraDropout          float64 `json:"loraDropout"`
	NumTrainEpochs       float64 `json:"numTrainEpochs"`
	LearningRate         float64 `json:"learningRate"`
	PerDeviceBatchSize   int     `json:"perDeviceBatchSize"`
	GradientAccumulation int     `json:"gradientAccumulation"`
	CutoffLen            int     `json:"cutoffLen"`
	QuantizationBit      int     `json:"quantizationBit"`
	WarmupRatio          float64 `json:"warmupRatio"`
	Bf16                 bool    `json:"bf16"`
}

// DefaultHyperparams 返回面向 24GB 显存单卡（如 RTX 3090）已验证稳妥的默认微调参数。
func DefaultHyperparams() TrainHyperparams {
	return TrainHyperparams{
		LoraRank:             16,
		LoraAlpha:            32,
		LoraDropout:          0.05,
		NumTrainEpochs:       3,
		LearningRate:         1e-4,
		PerDeviceBatchSize:   1,
		GradientAccumulation: 8,
		CutoffLen:            2048,
		QuantizationBit:      4,
		WarmupRatio:          0.1,
		Bf16:                 true,
	}
}

// TrainJob 表示归属于单个用户的训练任务记录。
type TrainJob struct {
	ID                   string           `json:"id"`
	UserID               int64            `json:"userId"`
	Name                 string           `json:"name"`
	ModelName            string           `json:"modelName"`
	ModelPath            string           `json:"modelPath"`
	DatasetID            string           `json:"datasetId"`
	DatasetIDsJSON       string           `json:"-"`
	DatasetIDs           []string         `json:"datasetIds"`
	DatasetName          string           `json:"datasetName"`
	Stage                string           `json:"stage"`
	FinetuningType       string           `json:"finetuningType"`
	Template             string           `json:"template"`
	ResumeJobID          string           `json:"resumeJobId"`
	ResumeFromCheckpoint bool             `json:"resumeFromCheckpoint"`
	HyperparamsJSON      string           `json:"-"`
	Hyperparams          TrainHyperparams `json:"hyperparams"`
	Status               string           `json:"status"`
	Progress             float64          `json:"progress"`
	CurrentStep          int              `json:"currentStep"`
	TotalSteps           int              `json:"totalSteps"`
	CurrentLoss          float64          `json:"currentLoss"`
	OutputRelDir         string           `json:"outputRelDir"`
	OutputSizeBytes      int64            `json:"outputSizeBytes"`
	ArchiveSizeBytes     int64            `json:"archiveSizeBytes"`
	LogRelPath           string           `json:"logRelPath"`
	ErrorMessage         string           `json:"errorMessage"`
	StartedAt            *time.Time       `json:"startedAt"`
	FinishedAt           *time.Time       `json:"finishedAt"`
	CreatedAt            time.Time        `json:"createdAt"`
	UpdatedAt            time.Time        `json:"updatedAt"`
}

// BaseModel 表示扫描到的可用底座模型目录信息。
type BaseModel struct {
	Name                string `json:"name"`
	Path                string `json:"path"`
	SizeBytes           int64  `json:"sizeBytes"`
	RecommendedTemplate string `json:"recommendedTemplate"`
	Ready               bool   `json:"ready"`
}

// ModelDownloadTask 表示 trainer 侧正在运行或已结束的公共底座模型拉取任务。
type ModelDownloadTask struct {
	ID              string  `json:"id"`
	RepoID          string  `json:"repoId"`
	LocalName       string  `json:"localName"`
	Source          string  `json:"source"`
	Revision        string  `json:"revision"`
	TargetPath      string  `json:"targetPath"`
	Status          string  `json:"status"`
	Progress        float64 `json:"progress"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	ErrorMessage    string  `json:"errorMessage"`
	CreatedAt       string  `json:"createdAt"`
	FinishedAt      *string `json:"finishedAt"`
}

// GPUInfo 描述单张显卡的实时状态。
type GPUInfo struct {
	Name          string  `json:"name"`
	MemoryUsedMB  int     `json:"memoryUsedMb"`
	MemoryTotalMB int     `json:"memoryTotalMb"`
	Utilization   int     `json:"utilization"`
	TemperatureC  float64 `json:"temperatureC"`
}

// TrainerHealth 描述内网训练器健康与显卡占用情况。
type TrainerHealth struct {
	Online       bool      `json:"online"`
	ActiveJobID  string    `json:"activeJobId"`
	GPUs         []GPUInfo `json:"gpus"`
	LlamaFactory bool      `json:"llamaFactoryReady"`
	Error        string    `json:"error,omitempty"`
}

// ArtifactFile 描述训练产物目录中的单个文件。
type ArtifactFile struct {
	Name      string    `json:"name"`
	RelPath   string    `json:"relPath"`
	SizeBytes int64     `json:"sizeBytes"`
	ModTime   time.Time `json:"modTime"`
}
