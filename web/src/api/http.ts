interface ApiEnvelope<T> {
  code: number
  message: string
  data: T
}

const TOKEN_STORAGE_KEY = 'tunedeck_token'
let unauthorizedHandler: (() => void) | null = null

export function setUnauthorizedHandler(fn: () => void): void {
  unauthorizedHandler = fn
}

export function getSavedToken(): string {
  return localStorage.getItem(TOKEN_STORAGE_KEY) || ''
}

export function saveToken(token: string): void {
  if (token) {
    localStorage.setItem(TOKEN_STORAGE_KEY, token)
  } else {
    localStorage.removeItem(TOKEN_STORAGE_KEY)
  }
}

// 流式请求复用鉴权和登录失效处理，但不能预先消费成功响应的正文。
export async function requestRaw(path: string, init: RequestInit = {}): Promise<Response> {
  const headers = new Headers(init.headers)
  const token = getSavedToken()
  if (token) {
    headers.set('Authorization', `Bearer ${token}`)
  }
  if (!(init.body instanceof FormData) && init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }

  const resp = await fetch(`/api/v1${path}`, {
    ...init,
    headers,
    credentials: 'include',
  })

  if (resp.ok) return resp
  const payload = await resp.json().catch(() => null)
  if (resp.status === 401) {
    saveToken('')
    if (unauthorizedHandler) {
      unauthorizedHandler()
    }
    throw new Error(payload?.message || '登录已失效，请重新登录')
  }
  throw new Error(payload?.message || `请求失败 (${resp.status})`)
}

export async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const resp = await requestRaw(path, init)
  const payload = (await resp.json().catch(() => null)) as ApiEnvelope<T> | null
  if (!payload || payload.code !== 0) {
    throw new Error(payload?.message || `请求失败 (${resp.status})`)
  }
  return payload.data
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let val = bytes
  let idx = 0
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024
    idx++
  }
  return `${val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`
}

export function formatTime(iso: string | null | undefined): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  })
}
