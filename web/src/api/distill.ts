import { request } from './http'

export interface DistillInput {
  datasetIds: string[]
  project: string
  aliases: string[]
  brief: string
  target: number
}

export interface Coverage {
  rows: number
  hits: number
  definitions: number
  qa: number
  warnings: string[]
  batches: number
  sampled: number
}

export interface DistillItem {
  category: string
  question: string
  answer: string
  sources: string[]
  evaluation: boolean
}

export interface ReviewItem extends DistillItem {
  batch: number
  approved: boolean
}

export function scanSources(input: DistillInput, signal: AbortSignal) {
  return request<Coverage>('/datasets/distill/scan', {
    method: 'POST', body: JSON.stringify(input), signal,
  })
}

export function generateBatch(input: DistillInput, batch: number, overview: string, excluded: string[], signal: AbortSignal) {
  return request<{ overview: string; items: DistillItem[] }>('/datasets/distill/generate', {
    method: 'POST', body: JSON.stringify({ ...input, batch, overview, excluded }), signal,
  })
}

// 训练导出使用独立白名单：即使误把验收题标为通过，也绝不能混入训练集。
export function trainingFile(items: ReviewItem[]) {
  const rows = items.filter(item => item.approved && item.evaluation === false).map(item =>
    JSON.stringify({ messages: [
      { role: 'user', content: item.question },
      { role: 'assistant', content: item.answer },
    ] }),
  )
  if (!rows.length) throw new Error('请先核对出处并勾选训练问答。')
  return new File([rows.join('\n') + '\n'], 'distilled-sft.jsonl', { type: 'application/x-ndjson' })
}

export function downloadReport(project: string, suffix: string, data: unknown) {
  const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `${project.replace(/[\\/:*?"<>|]+/g, '_')}-${suffix}.json`
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}
