export interface User {
  id: number
  username: string
  displayName: string
  role: 'admin' | 'user' | string
  createdAt: string
}

export interface TrainHyperparams {
  loraRank: number
  loraAlpha: number
  loraDropout: number
  numTrainEpochs: number
  learningRate: number
  perDeviceBatchSize: number
  gradientAccumulation: number
  cutoffLen: number
  quantizationBit: number
  warmupRatio: number
  bf16: boolean
}

export interface Dataset {
  id: string
  userId: number
  name: string
  filename: string
  format: string
  sampleCount: number
  sizeBytes: number
  relPath: string
  previewJson: string
  createdAt: string
}

export interface TrainJob {
  id: string
  userId: number
  name: string
  modelName: string
  modelPath: string
  datasetId: string
  datasetIds?: string[]
  datasetName: string
  stage: string
  finetuningType: string
  template: string
  resumeJobId?: string
  resumeFromCheckpoint?: boolean
  hyperparams: TrainHyperparams
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled'
  progress: number
  currentStep: number
  totalSteps: number
  currentLoss: number
  outputRelDir: string
  outputSizeBytes?: number
  archiveSizeBytes?: number
  logRelPath: string
  errorMessage: string
  startedAt: string | null
  finishedAt: string | null
  createdAt: string
}

export interface BaseModel {
  name: string
  path: string
  sizeBytes: number
  recommendedTemplate: string
  ready: boolean
}

export type ModelDownloadSource = 'modelscope' | 'hf-mirror' | 'huggingface'

export interface ModelDownloadTask {
  id: string
  repoId: string
  localName: string
  source: ModelDownloadSource | string
  revision: string
  targetPath: string
  status: 'queued' | 'downloading' | 'succeeded' | 'failed' | 'cancelled'
  progress: number
  downloadedBytes: number
  errorMessage: string
  createdAt: string
  finishedAt: string | null
}

export interface StartModelDownloadPayload {
  repoId: string
  localName?: string
  source: ModelDownloadSource
  revision?: string
  token?: string
}

export interface GPUInfo {
  name: string
  memoryUsedMb: number
  memoryTotalMb: number
  utilization: number
  temperatureC: number
}

export interface TrainerHealth {
  online: boolean
  activeJobId: string
  gpus: GPUInfo[]
  llamaFactoryReady: boolean
  error?: string
}

export interface ArtifactFile {
  name: string
  relPath: string
  sizeBytes: number
  modTime: string
}

export interface HostResource {
  cpuPercent: number
  memUsedMb: number
  memTotalMb: number
  diskUsedGb: number
  diskTotalGb: number
}

export interface ResourceSample {
  timestamp: string
  gpuUtil: number
  vramPercent: number
  vramUsedMb: number
  vramTotalMb: number
  temperatureC: number
  hostCpuPercent: number
}

export interface ResourceSnapshot {
  trainerOnline: boolean
  llamaFactoryReady: boolean
  activeJobId: string
  error?: string
  gpus: GPUInfo[]
  host: HostResource
  history: ResourceSample[]
}

export interface LossPoint {
  step: number
  loss: number
  epoch: number
  learningRate: number
  gradNorm: number
  stepsPerSec: number
  samplesPerSec: number
  tokensPerSec: number
}

export interface TrainSpeed {
  tokensPerSec: number
  tokensExact: boolean
  samplesPerSec: number
  stepsPerSec: number
  secPerStep: number
  avgTokensPerRow: number
  processedTokens: number
  totalTokensEst: number
  processedSamples: number
  elapsedSeconds: number
  etaSeconds: number
  currentEpoch: number
  currentLr: number
  currentGradNorm: number
  phase: string
}

export interface DashboardSummary {
  totalJobs: number
  runningJobs: number
  succeededJobs: number
  failedJobs: number
  totalDatasets: number
  totalSamples: number
  readyModels: number
}

export interface DashboardData {
  summary: DashboardSummary
  resources: ResourceSnapshot
  featuredJob: TrainJob | null
  speed: TrainSpeed
  lossCurve: LossPoint[]
  logTail: string[]
  recentJobs: TrainJob[]
}

export interface AIProviderView {
  configured: boolean
  baseUrl: string
  model: string
  hasApiKey: boolean
  maskedKey: string
}

export type IngestSourceType = 'files' | 'git' | 'urls'
export type GitCollectMode = 'commits' | 'snapshot' | 'both'
export type IngestStageMode = 'both' | 'sft' | 'pt'

export interface IngestAnalysis {
  sessionId: string
  name: string
  sourceType: IngestSourceType | string
  sourceLabel: string
  totalFiles: number
  skippedFiles: number
  truncatedFiles?: number
  truncationNotice?: string
  totalChars: number
  totalChunks: number
  ptChunkCount?: number
  sftChunkCount?: number
  duplicatePtChunks?: number
  duplicateSftChunks?: number
  skipDuplicates?: boolean
  defaultSftMaxChunks?: number
  commitCount: number
  samplePaths: string[]
  dominantKind: string
  aiUsed: boolean
  useAi: boolean
  supportsDirectSft: boolean
  supportsBoth?: boolean
  recommendedStage: IngestStageMode
  reason: string
  systemPrompt: string
  instruction: string
  estimatedSamples: number
  estimatedAiCalls?: number
  estimatedAiSeconds?: number
  previewSamples: unknown[]
  ptPreviewSamples?: unknown[]
  previewWarning?: string
}

export interface IngestUploadInit {
  uploadId: string
  filename: string
  fileSize: number
  chunkSize: number
  totalChunks: number
}

export interface IngestUploadChunkResult {
  uploadId: string
  chunkIndex: number
  uploadedChunks: number
  totalChunks: number
  completed: boolean
}

export interface IngestTask {
  id: string
  sessionId: string
  name: string
  sourceType: string
  stage: 'sft' | 'pt' | string
  format: string
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled'
  processedChunks: number
  totalChunks: number
  generatedSamples: number
  progress: number
  datasetId: string
  datasetName: string
  errorMessage: string
  logs: string[]
  createdAt: string
  finishedAt: string | null
}

export type CompareMode = 'compare' | 'base' | 'tuned'

export interface CompareMessage {
  role: 'user' | 'assistant'
  content: string
}

export interface CompareStatus {
  loaded: boolean
  busy: boolean
  jobId: string
  jobName: string
  modelName: string
  idleSeconds: number
  owned: boolean
}

export interface CompareOutput {
  thinking?: string
  reply: string
  promptTokens?: number
  historyMessages?: number
  tokens: number
  durationMs: number
  tokensPerSec: number
}

export interface CompareRunPayload {
  jobId: string
  prompt: string
  systemPrompt?: string
  baseHistory?: CompareMessage[]
  tunedHistory?: CompareMessage[]
  mode: CompareMode
  maxNewTokens: number
  temperature: number
  topP: number
  repeatPenalty: number
  enableThinking: boolean
}

export interface CompareRunResult {
  jobId: string
  jobName: string
  modelName: string
  mode: CompareMode | string
  base: CompareOutput | null
  tuned: CompareOutput | null
}

export type MergeMethod = 'single' | 'linear' | 'ties' | 'dare_ties'
export type ExportFormat = 'gguf' | 'hf'
export type ExportQuantization = 'q4_k_m' | 'q5_k_m' | 'q8_0' | 'f16'

export interface ExportSource {
  jobId: string
  jobName: string
  outputRelDir: string
  weight: number
}

export interface ModelExport {
  id: string
  userId: number
  name: string
  modelName: string
  modelPath: string
  sources: ExportSource[]
  mergeMethod: MergeMethod | string
  exportFormat: ExportFormat | string
  quantization: ExportQuantization | string
  keepMergedHf: boolean
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled'
  stageLabel: string
  progress: number
  sizeBytes: number
  outputRelDir: string
  logRelPath: string
  artifactRelPath: string
  errorMessage: string
  startedAt: string | null
  finishedAt: string | null
  createdAt: string
}

export interface CreateExportPayload {
  name: string
  sources: Array<{ jobId: string; weight: number }>
  mergeMethod: MergeMethod
  exportFormat: ExportFormat
  quantization: ExportQuantization
  keepMergedHf: boolean
}
