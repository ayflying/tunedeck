package model

import "time"

// ExportSource 描述参与融合的单个 LoRA 训练任务及其权重占比。
type ExportSource struct {
	JobID        string  `json:"jobId"`
	JobName      string  `json:"jobName"`
	OutputRelDir string  `json:"outputRelDir"`
	Weight       float64 `json:"weight"`
}

// ModelExport 对应 td_model_exports 表，记录单/多 LoRA 融合与 HF/GGUF 导出的完整生命周期。
type ModelExport struct {
	ID              string         `json:"id" orm:"id"`
	UserID          int64          `json:"userId" orm:"user_id"`
	Name            string         `json:"name" orm:"name"`
	ModelName       string         `json:"modelName" orm:"model_name"`
	ModelPath       string         `json:"modelPath" orm:"model_path"`
	SourcesJSON     string         `json:"-" orm:"sources_json"`
	Sources         []ExportSource `json:"sources" orm:"-"`
	MergeMethod     string         `json:"mergeMethod" orm:"merge_method"`
	ExportFormat    string         `json:"exportFormat" orm:"export_format"`
	Quantization    string         `json:"quantization" orm:"quantization"`
	KeepMergedHF    bool           `json:"keepMergedHf" orm:"keep_merged_hf"`
	Status          string         `json:"status" orm:"status"`
	StageLabel      string         `json:"stageLabel" orm:"stage_label"`
	Progress        float64        `json:"progress" orm:"progress"`
	SizeBytes       int64          `json:"sizeBytes" orm:"size_bytes"`
	OutputRelDir    string         `json:"outputRelDir" orm:"output_rel_dir"`
	LogRelPath      string         `json:"logRelPath" orm:"log_rel_path"`
	ArtifactRelPath string         `json:"artifactRelPath" orm:"artifact_rel_path"`
	ErrorMessage    string         `json:"errorMessage" orm:"error_message"`
	StartedAt       *time.Time     `json:"startedAt" orm:"started_at"`
	FinishedAt      *time.Time     `json:"finishedAt" orm:"finished_at"`
	CreatedAt       time.Time      `json:"createdAt" orm:"created_at"`
	UpdatedAt       time.Time      `json:"updatedAt" orm:"updated_at"`
}
