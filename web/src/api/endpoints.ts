import { getSavedToken, request } from './http'
import type {
  AIProviderView,
  ArtifactFile,
  BaseModel,
  CompareRunPayload,
  CompareRunResult,
  CompareStatus,
  CreateExportPayload,
  DashboardData,
  Dataset,
  GitCollectMode,
  IngestAnalysis,
  IngestSourceType,
  IngestStageMode,
  IngestTask,
  IngestUploadChunkResult,
  IngestUploadInit,
  ModelDownloadTask,
  ModelExport,
  StartModelDownloadPayload,
  TrainHyperparams,
  TrainerHealth,
  TrainJob,
  User,
} from '@/types/api'

export const authApi = {
  config: () => request<{ allowRegister: boolean }>('/auth/config'),
  login: (username: string, password: string) =>
    request<{ token: string; user: User }>('/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),
  register: (username: string, password: string, displayName: string) =>
    request<{ token: string; user: User }>('/auth/register', {
      method: 'POST',
      body: JSON.stringify({ username, password, displayName }),
    }),
  me: () => request<{ user: User }>('/auth/me'),
  logout: () => request<{ ok: boolean }>('/auth/logout', { method: 'POST' }),
}

export const systemApi = {
  status: () =>
    request<{ trainer: TrainerHealth; defaultHyperparams: TrainHyperparams }>('/system/status'),
  dashboard: () => request<DashboardData>('/dashboard'),
  models: () => request<{ models: BaseModel[] }>('/models'),
}

export const modelApi = {
  list: () => request<{ models: BaseModel[] }>('/models'),
  downloads: () => request<{ tasks: ModelDownloadTask[] }>('/models/downloads'),
  startDownload: (payload: StartModelDownloadPayload) =>
    request<{ task: ModelDownloadTask }>('/models/downloads', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getDownload: (id: string) =>
    request<{ task: ModelDownloadTask }>(`/models/downloads/${encodeURIComponent(id)}`),
  downloadLogs: (id: string, offset: number) =>
    request<{ content: string; nextOffset: number; eof: boolean }>(
      `/models/downloads/${encodeURIComponent(id)}/logs?offset=${offset}`,
    ),
  cancelDownload: (id: string) =>
    request<{ ok: boolean }>(`/models/downloads/${encodeURIComponent(id)}/cancel`, {
      method: 'POST',
    }),
  remove: (name: string) =>
    request<{ ok: boolean }>(`/models/${encodeURIComponent(name)}`, {
      method: 'DELETE',
    }),
}

export const aiApi = {
  getConfig: () => request<{ config: AIProviderView }>('/ai/config'),
  saveConfig: (payload: { baseUrl: string; apiKey: string; model: string }) =>
    request<{ config: AIProviderView }>('/ai/config', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  testConfig: (payload?: { baseUrl?: string; apiKey?: string; model?: string }) =>
    request<{ ok: boolean; reply: string }>('/ai/test', {
      method: 'POST',
      body: JSON.stringify(payload || {}),
    }),
}

export interface AnalyzeIngestPayload {
  name?: string
  sourceType: IngestSourceType
  instruction?: string
  gitUrl?: string
  gitBranch?: string
  gitUsername?: string
  gitPassword?: string
  gitToken?: string
  gitMode?: GitCollectMode
  gitCommitStart?: number
  gitCommitEnd?: number
  gitMaxCommits?: number
  webUrls?: string
  files?: File[]
  uploadIds?: string[]
}

export const ingestApi = {
  initUpload: (
    payload: { filename: string; fileSize: number; chunkSize?: number },
    signal?: AbortSignal,
  ) =>
    request<{ upload: IngestUploadInit }>('/datasets/ingest/uploads', {
      method: 'POST',
      body: JSON.stringify(payload),
      signal,
    }),
  uploadChunk: (uploadId: string, chunkIndex: number, blob: Blob, signal?: AbortSignal) => {
    const form = new FormData()
    form.append('chunkIndex', String(chunkIndex))
    form.append('chunk', blob, `chunk-${chunkIndex}.part`)
    return request<{ chunk: IngestUploadChunkResult }>(
      `/datasets/ingest/uploads/${encodeURIComponent(uploadId)}/chunks`,
      {
        method: 'POST',
        body: form,
        signal,
      },
    )
  },
  abortUpload: (uploadId: string) =>
    request<{ ok: boolean }>(`/datasets/ingest/uploads/${encodeURIComponent(uploadId)}`, {
      method: 'DELETE',
    }),
  analyze: (payload: AnalyzeIngestPayload, signal?: AbortSignal) => {
    const form = new FormData()
    form.append('sourceType', payload.sourceType)
    if (payload.name) form.append('name', payload.name)
    if (payload.instruction) form.append('instruction', payload.instruction)
    if (payload.gitUrl) form.append('gitUrl', payload.gitUrl)
    if (payload.gitBranch) form.append('gitBranch', payload.gitBranch)
    if (payload.gitUsername) form.append('gitUsername', payload.gitUsername)
    if (payload.gitPassword) form.append('gitPassword', payload.gitPassword)
    if (payload.gitToken) form.append('gitToken', payload.gitToken)
    if (payload.gitMode) form.append('gitMode', payload.gitMode)
    if (payload.gitCommitStart) form.append('gitCommitStart', String(payload.gitCommitStart))
    if (payload.gitCommitEnd) form.append('gitCommitEnd', String(payload.gitCommitEnd))
    if (payload.gitMaxCommits) form.append('gitMaxCommits', String(payload.gitMaxCommits))
    if (payload.webUrls) form.append('webUrls', payload.webUrls)
    if (payload.uploadIds && payload.uploadIds.length > 0) {
      form.append('uploadIds', payload.uploadIds.join(','))
    }
    if (payload.files) {
      for (const f of payload.files) {
        form.append('files', f)
      }
    }
    return request<{ analysis: IngestAnalysis }>('/datasets/ingest/analyze', {
      method: 'POST',
      body: form,
      signal,
    })
  },
  rePreview: (
    sessionId: string,
    payload: {
      stage: IngestStageMode
      instruction: string
      systemPrompt: string
      useAi?: boolean
      skipDuplicates?: boolean
    },
  ) =>
    request<{ analysis: IngestAnalysis }>(
      `/datasets/ingest/${encodeURIComponent(sessionId)}/preview`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    ),
  startConvert: (
    sessionId: string,
    payload: {
      name: string
      stage: IngestStageMode
      instruction: string
      systemPrompt: string
      useAi?: boolean
      maxChunks?: number
      skipDuplicates?: boolean
    },
  ) =>
    request<{ task: IngestTask; tasks?: IngestTask[] }>(
      `/datasets/ingest/${encodeURIComponent(sessionId)}/convert`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    ),
  listTasks: () => request<{ tasks: IngestTask[] }>('/datasets/ingest/tasks'),
  getTask: (id: string) =>
    request<{ task: IngestTask }>(`/datasets/ingest/tasks/${encodeURIComponent(id)}`),
  cancelTask: (id: string) =>
    request<{ ok: boolean }>(`/datasets/ingest/tasks/${encodeURIComponent(id)}/cancel`, {
      method: 'POST',
    }),
  resumeTask: (id: string) =>
    request<{ task: IngestTask }>(`/datasets/ingest/tasks/${encodeURIComponent(id)}/resume`, {
      method: 'POST',
    }),
  deleteTask: (id: string) =>
    request<{ ok: boolean }>(`/datasets/ingest/tasks/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
}

async function downloadAuthedBlob(
  url: string,
  filename: string,
  errorText: string,
): Promise<void> {
  const headers: Record<string, string> = {}
  const token = getSavedToken()
  if (token) headers.Authorization = `Bearer ${token}`
  const resp = await fetch(url, {
    headers,
    credentials: 'include',
  })
  if (!resp.ok) {
    const payload = (await resp.json().catch(() => null)) as { message?: string } | null
    throw new Error(payload?.message || errorText)
  }
  const blob = await resp.blob()
  const objUrl = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = objUrl
  a.download = filename
  a.click()
  URL.revokeObjectURL(objUrl)
}

export const datasetApi = {
  list: () => request<{ datasets: Dataset[] }>('/datasets'),
  upload: (name: string, file: File) => {
    const form = new FormData()
    form.append('name', name)
    form.append('file', file)
    return request<{ dataset: Dataset }>('/datasets/upload', {
      method: 'POST',
      body: form,
    })
  },
  importSample: () => request<{ dataset: Dataset }>('/datasets/import-sample', { method: 'POST' }),
  merge: (payload: {
    name?: string
    datasetIds: string[]
    deduplicate?: boolean
    deleteSources?: boolean
  }) =>
    request<{ dataset: Dataset; removedDuplicates?: number }>('/datasets/merge', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  download: (id: string, filename: string) =>
    downloadAuthedBlob(
      `/api/v1/datasets/${encodeURIComponent(id)}/download`,
      filename,
      '导出数据集失败',
    ),
  remove: (id: string) => request<{ ok: boolean }>(`/datasets/${id}`, { method: 'DELETE' }),
}

export interface CreateJobPayload {
  name: string
  modelName: string
  datasetId: string
  datasetIds?: string[]
  stage: string
  finetuningType: string
  template: string
  resumeJobId?: string
  hyperparams: TrainHyperparams
}

export const jobApi = {
  list: () => request<{ jobs: TrainJob[] }>('/jobs'),
  create: (payload: CreateJobPayload) =>
    request<{ job: TrainJob }>('/jobs', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  update: (id: string, payload: CreateJobPayload) =>
    request<{ job: TrainJob }>(`/jobs/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  get: (id: string) => request<{ job: TrainJob }>(`/jobs/${id}`),
  stop: (id: string) => request<{ ok: boolean }>(`/jobs/${id}/stop`, { method: 'POST' }),
  resume: (id: string) => request<{ job: TrainJob }>(`/jobs/${id}/resume`, { method: 'POST' }),
  remove: (id: string) => request<{ ok: boolean }>(`/jobs/${id}`, { method: 'DELETE' }),
  logs: (id: string, offset: number) =>
    request<{ content: string; nextOffset: number; eof: boolean }>(
      `/jobs/${id}/logs?offset=${offset}`,
    ),
  artifacts: (id: string) => request<{ files: ArtifactFile[] }>(`/jobs/${id}/artifacts`),
  downloadUrl: (id: string, relPath: string) => {
    const params = new URLSearchParams({ path: relPath })
    return `/api/v1/jobs/${id}/artifacts/download?${params.toString()}`
  },
  downloadArtifact: (id: string, relPath: string, filename: string) =>
    downloadAuthedBlob(jobApi.downloadUrl(id, relPath), filename, '下载文件失败'),
  downloadArchive: (id: string, filename: string) =>
    downloadAuthedBlob(
      `/api/v1/jobs/${encodeURIComponent(id)}/artifacts/archive`,
      filename,
      '打包导出训练结果失败',
    ),
}

export const compareApi = {
  status: () => request<CompareStatus>('/compare/status'),
  run: (payload: CompareRunPayload) =>
    request<CompareRunResult>('/compare/run', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  unload: () => request<{ ok: boolean; unloaded: boolean }>('/compare/unload', { method: 'POST' }),
}

export const exportApi = {
  list: () => request<{ exports: ModelExport[] }>('/exports'),
  create: (payload: CreateExportPayload) =>
    request<{ export: ModelExport }>('/exports', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  get: (id: string) => request<{ export: ModelExport }>(`/exports/${id}`),
  stop: (id: string) => request<{ ok: boolean }>(`/exports/${id}/stop`, { method: 'POST' }),
  remove: (id: string) => request<{ ok: boolean }>(`/exports/${id}`, { method: 'DELETE' }),
  logs: (id: string, offset: number) =>
    request<{ content: string; nextOffset: number; eof: boolean }>(
      `/exports/${id}/logs?offset=${offset}`,
    ),
  artifacts: (id: string) => request<{ files: ArtifactFile[] }>(`/exports/${id}/artifacts`),
  downloadUrl: (id: string, relPath: string) => {
    const params = new URLSearchParams({ path: relPath })
    return `/api/v1/exports/${id}/artifacts/download?${params.toString()}`
  },
  async downloadArtifact(id: string, relPath: string, filename: string) {
    const headers: Record<string, string> = {}
    const token = getSavedToken()
    if (token) headers.Authorization = `Bearer ${token}`
    const resp = await fetch(exportApi.downloadUrl(id, relPath), {
      headers,
      credentials: 'include',
    })
    if (!resp.ok) throw new Error('下载导出产物失败')
    const blob = await resp.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.click()
    URL.revokeObjectURL(url)
  },
}
