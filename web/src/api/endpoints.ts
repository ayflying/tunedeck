import { getSavedToken, request } from './http'
import type {
  ArtifactFile,
  BaseModel,
  DashboardData,
  Dataset,
  ModelDownloadTask,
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
  dashboard: (jobId = '') => {
    const query = jobId ? `?jobId=${encodeURIComponent(jobId)}` : ''
    return request<DashboardData>(`/dashboard${query}`)
  },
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
  remove: (id: string) => request<{ ok: boolean }>(`/datasets/${id}`, { method: 'DELETE' }),
}

export interface CreateJobPayload {
  name: string
  modelName: string
  datasetId: string
  stage: string
  finetuningType: string
  template: string
  hyperparams: TrainHyperparams
}

export const jobApi = {
  list: () => request<{ jobs: TrainJob[] }>('/jobs'),
  create: (payload: CreateJobPayload) =>
    request<{ job: TrainJob }>('/jobs', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  get: (id: string) => request<{ job: TrainJob }>(`/jobs/${id}`),
  stop: (id: string) => request<{ ok: boolean }>(`/jobs/${id}/stop`, { method: 'POST' }),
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
  async downloadArtifact(id: string, relPath: string, filename: string) {
    const headers: Record<string, string> = {}
    const token = getSavedToken()
    if (token) headers.Authorization = `Bearer ${token}`
    const resp = await fetch(jobApi.downloadUrl(id, relPath), {
      headers,
      credentials: 'include',
    })
    if (!resp.ok) throw new Error('下载文件失败')
    const blob = await resp.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.click()
    URL.revokeObjectURL(url)
  },
}
