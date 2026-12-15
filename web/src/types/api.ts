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
  datasetName: string
  stage: string
  finetuningType: string
  template: string
  hyperparams: TrainHyperparams
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled'
  progress: number
  currentStep: number
  totalSteps: number
  currentLoss: number
  outputRelDir: string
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
