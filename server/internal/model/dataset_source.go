package model

// DatasetSampleSource 记录单条训练样本与其原始切片的内容指纹映射。
// 这样训练用的 JSONL 文件保持纯净标准格式，不污染训练器输入，同时具备两项能力：
// 1. 采集前按 (user_id, stage, source_hash) 跳过历史已处理切片，避免重复调用 AI 烧 Token；
// 2. 合并数据集时按 source_hash 分组消重，即使 AI 多次润色文案不同也能稳定去重并向下继承。
type DatasetSampleSource struct {
	DatasetID  string `json:"datasetId"`
	UserID     int64  `json:"userId"`
	Stage      string `json:"stage"` // pt / sft
	LineNo     int    `json:"lineNo"`
	SourceHash string `json:"sourceHash"`
	SampleHash string `json:"sampleHash"`
	SourcePath string `json:"sourcePath"`
}
