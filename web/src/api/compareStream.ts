import type { CompareRunPayload, CompareRunResult } from '@/types/api'
import { requestRaw } from './http'

interface Delta {
  type: 'delta'
  side: 'base' | 'tuned'
  field: 'thinking' | 'reply'
  text: string
}

type StreamEvent = Delta | { type: 'done'; result: CompareRunResult } | { type?: 'error'; message: string }

export async function streamCompare(
  payload: CompareRunPayload,
  signal: AbortSignal,
  onDelta: (event: Delta) => void,
): Promise<CompareRunResult> {
  const response = await requestRaw('/compare/stream', {
    method: 'POST',
    body: JSON.stringify(payload),
    signal,
  })
  if (!response.body) throw new Error('未收到对比结果，请重试')
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let tail = ''
  try {
    while (true) {
      const { value, done } = await reader.read()
      // 网络分块可能切在汉字或 JSON 行中间；末行没有换行符也要处理。
      const lines = (tail + decoder.decode(value, { stream: !done })).split('\n')
      tail = done ? '' : lines.pop() ?? ''
      for (const line of lines) {
        if (!line.trim()) continue
        let event: StreamEvent
        try {
          event = JSON.parse(line)
        } catch {
          throw new Error('对比数据格式异常，请重试')
        }
        if (event?.type === 'done' && event.result) {
          const { base, tuned } = event.result
          if ((payload.mode !== 'tuned' && typeof base?.reply !== 'string') ||
              (payload.mode !== 'base' && typeof tuned?.reply !== 'string')) {
            throw new Error('对比结果不完整，请重试')
          }
          return event.result
        }
        // 流建立前的业务错误可能仍使用普通 JSON 响应。
        if (event && (!event.type || event.type === 'error')) {
          throw new Error(event.message || '对比推理失败')
        }
        if (event?.type !== 'delta' || !['base', 'tuned'].includes(event.side) ||
            !['thinking', 'reply'].includes(event.field) || typeof event.text !== 'string') {
          throw new Error('对比数据格式异常，请重试')
        }
        onDelta(event)
      }
      if (done) throw new Error('对比连接中断，未收到完整回答，请重试')
    }
  } finally {
    void reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}
