import { ingestApi } from '@/api/endpoints'

/** 单文件或批量总大小达到该阈值（5MB）时自动启用分片上传，兼容反向代理体积限制并支持进度与重试 */
export const CHUNKED_UPLOAD_THRESHOLD_BYTES = 5 * 1024 * 1024
export const DEFAULT_UPLOAD_CHUNK_BYTES = 5 * 1024 * 1024

export interface ChunkUploadProgress {
  fileName: string
  fileIndex: number
  fileCount: number
  uploadedChunks: number
  totalChunks: number
  uploadedBytes: number
  totalBytes: number
  percent: number
}

export interface ChunkUploadBatchResult {
  uploadIds: string[]
  directFiles: File[]
}

export function shouldUseChunkedUpload(files: File[]): boolean {
  let total = 0
  for (const f of files) {
    if (f.size >= CHUNKED_UPLOAD_THRESHOLD_BYTES) return true
    total += f.size
  }
  return total >= CHUNKED_UPLOAD_THRESHOLD_BYTES
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException('已取消上传', 'AbortError'))
      return
    }
    const timer = window.setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = () => {
      window.clearTimeout(timer)
      reject(new DOMException('已取消上传', 'AbortError'))
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

async function uploadSingleChunkWithRetry(
  uploadId: string,
  chunkIndex: number,
  blob: Blob,
  signal?: AbortSignal,
  maxAttempts = 3,
): Promise<void> {
  let lastErr: unknown
  for (let attempt = 1; attempt <= maxAttempts; attempt++) {
    if (signal?.aborted) {
      throw new DOMException('已取消上传', 'AbortError')
    }
    try {
      await ingestApi.uploadChunk(uploadId, chunkIndex, blob, signal)
      return
    } catch (err) {
      if (signal?.aborted || (err instanceof DOMException && err.name === 'AbortError')) {
        throw err
      }
      lastErr = err
      if (attempt < maxAttempts) {
        await sleep(500 * attempt, signal)
      }
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('分片上传失败')
}

/**
 * 将一批文件按需分片上传到服务端暂存目录：
 * - 支持大体积 ZIP/源码文件（最高 2GB），每片 5MB、2 并发上传、单分片失败自动重试 3 次；
 * - 任一环节失败或用户主动取消时，自动清理本次已创建的服务端临时分片会话。
 */
export async function uploadFilesInChunks(
  files: File[],
  onProgress?: (progress: ChunkUploadProgress) => void,
  signal?: AbortSignal,
): Promise<ChunkUploadBatchResult> {
  if (!shouldUseChunkedUpload(files)) {
    return { uploadIds: [], directFiles: files }
  }

  const nonEmptyFiles = files.filter((f) => f.size > 0)
  if (nonEmptyFiles.length === 0) {
    return { uploadIds: [], directFiles: files }
  }

  const totalBytes = nonEmptyFiles.reduce((acc, f) => acc + f.size, 0)
  let uploadedBytesAll = 0
  const createdUploadIds: string[] = []

  try {
    for (let fileIdx = 0; fileIdx < nonEmptyFiles.length; fileIdx++) {
      const file = nonEmptyFiles[fileIdx]
      if (signal?.aborted) {
        throw new DOMException('已取消上传', 'AbortError')
      }

      const initRes = await ingestApi.initUpload(
        {
          filename: file.name,
          fileSize: file.size,
          chunkSize: DEFAULT_UPLOAD_CHUNK_BYTES,
        },
        signal,
      )
      const { uploadId, chunkSize, totalChunks } = initRes.upload
      createdUploadIds.push(uploadId)

      let completedChunks = 0
      const emitProgress = () => {
        onProgress?.({
          fileName: file.name,
          fileIndex: fileIdx + 1,
          fileCount: nonEmptyFiles.length,
          uploadedChunks: completedChunks,
          totalChunks,
          uploadedBytes: Math.min(uploadedBytesAll, totalBytes),
          totalBytes,
          percent: totalBytes > 0 ? Math.min(100, Math.round((uploadedBytesAll / totalBytes) * 100)) : 100,
        })
      }
      emitProgress()

      // 2 并发上传分片，兼顾速度与反向代理/弱网稳定性。
      const concurrency = Math.min(2, totalChunks)
      let nextIndex = 0
      const worker = async () => {
        while (true) {
          if (signal?.aborted) {
            throw new DOMException('已取消上传', 'AbortError')
          }
          const idx = nextIndex++
          if (idx >= totalChunks) return

          const start = idx * chunkSize
          const end = Math.min(file.size, start + chunkSize)
          const blob = file.slice(start, end)
          await uploadSingleChunkWithRetry(uploadId, idx, blob, signal)
          completedChunks++
          uploadedBytesAll += end - start
          emitProgress()
        }
      }

      await Promise.all(Array.from({ length: concurrency }, () => worker()))
    }

    return { uploadIds: createdUploadIds, directFiles: [] }
  } catch (err) {
    // 清理本次中途失败或取消的服务端临时分片目录
    await Promise.allSettled(createdUploadIds.map((id) => ingestApi.abortUpload(id)))
    throw err
  }
}
