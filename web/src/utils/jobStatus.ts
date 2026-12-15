import type { TrainJob } from '@/types/api'

export function jobStatusLabel(status: TrainJob['status']): string {
  switch (status) {
    case 'queued':
      return '排队中'
    case 'running':
      return '训练中'
    case 'succeeded':
      return '已完成'
    case 'failed':
      return '失败'
    case 'cancelled':
      return '已停止'
    default:
      return status
  }
}

export function jobStatusClass(status: TrainJob['status']): string {
  switch (status) {
    case 'queued':
    case 'running':
      return 'badge-running'
    case 'succeeded':
      return 'badge-succeeded'
    case 'failed':
      return 'badge-failed'
    default:
      return 'badge-neutral'
  }
}
