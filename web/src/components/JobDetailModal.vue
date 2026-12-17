<script setup lang="ts">
import { onUnmounted, watch } from 'vue'
import { formatBytes } from '@/api/http'
import { jobStatusClass, jobStatusLabel } from '@/utils/jobStatus'
import type { ArtifactFile, TrainJob } from '@/types/api'

const props = defineProps<{
  job: TrainJob | null
  artifacts: ArtifactFile[]
  logContent: string
  loading: boolean
  exporting: boolean
  errorMsg: string
}>()

const emit = defineEmits<{
  close: []
  refresh: []
  downloadFile: [file: ArtifactFile]
  exportArchive: [job: TrainJob]
  goExport: [jobId: string]
}>()

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && props.job) {
    emit('close')
  }
}

watch(
  () => props.job,
  (job) => {
    if (job) {
      window.addEventListener('keydown', onKeydown)
      document.body.style.overflow = 'hidden'
    } else {
      window.removeEventListener('keydown', onKeydown)
      document.body.style.overflow = ''
    }
  },
  { immediate: true },
)

onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown)
  document.body.style.overflow = ''
})
</script>

<template>
  <Teleport to="body">
    <div v-if="job" class="modal-backdrop" role="dialog" aria-modal="true" @click.self="emit('close')">
      <section class="panel modal-card">
        <header class="modal-head">
          <div class="modal-title-wrap">
            <div class="title-row">
              <h2>任务详情：{{ job.name }}</h2>
              <span class="badge" :class="jobStatusClass(job.status)">
                {{ jobStatusLabel(job.status) }}
              </span>
            </div>
            <p class="desc mono">容器输出路径：/output/{{ job.outputRelDir }}</p>
          </div>

          <div class="modal-actions">
            <button
              v-if="job.status === 'succeeded'"
              type="button"
              class="btn btn-primary btn-sm"
              @click="emit('goExport', job.id)"
            >
              去融合导出（GGUF/HF）
            </button>
            <button
              type="button"
              class="btn btn-sm"
              :disabled="exporting"
              @click="emit('exportArchive', job)"
            >
              {{ exporting ? '打包中…' : '一键打包下载 ZIP' }}
            </button>
            <button type="button" class="btn btn-sm" :disabled="loading" @click="emit('refresh')">
              {{ loading ? '刷新中…' : '刷新' }}
            </button>
            <button type="button" class="btn btn-sm" @click="emit('close')">关闭</button>
          </div>
        </header>

        <div class="modal-body">
          <div v-if="errorMsg" class="alert-err" style="margin-bottom: 12px">{{ errorMsg }}</div>

          <div v-if="loading" class="desc">加载产物与日志中…</div>

          <template v-else>
            <h3 class="sub-title">产出文件（{{ artifacts.length }}）</h3>
            <div v-if="artifacts.length === 0" class="desc">当前输出目录尚无权重文件。</div>
            <div v-else class="artifact-list">
              <div v-for="file in artifacts" :key="file.relPath" class="artifact-row">
                <span class="mono artifact-path" :title="file.relPath">{{ file.relPath }}</span>
                <div class="artifact-actions">
                  <span class="mono sub">{{ formatBytes(file.sizeBytes) }}</span>
                  <button type="button" class="btn btn-sm" @click="emit('downloadFile', file)">下载</button>
                </div>
              </div>
            </div>

            <h3 class="sub-title log-heading">训练日志</h3>
            <pre class="log-box mono">{{ logContent || '暂无日志输出' }}</pre>
          </template>
        </div>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
.modal-backdrop {
  position: fixed;
  inset: 0;
  z-index: 1000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px 16px;
  background: rgba(15, 23, 42, 0.48);
  backdrop-filter: blur(2px);
}

.modal-card {
  width: min(920px, 100%);
  max-height: calc(100vh - 48px);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  box-shadow: 0 20px 50px rgba(15, 23, 42, 0.22);
}

.modal-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 18px 20px 14px;
  border-bottom: 1px solid var(--line-subtle);
  flex-shrink: 0;
  flex-wrap: wrap;
}

.modal-title-wrap {
  min-width: 0;
  flex: 1;
}

.title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.title-row h2 {
  margin: 0;
  font-size: 16px;
}

.desc {
  margin: 4px 0 0;
  font-size: 13px;
  color: var(--ink-secondary);
  word-break: break-all;
}

.sub {
  font-size: 12px;
  color: var(--ink-muted);
}

.modal-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  flex-shrink: 0;
}

.modal-actions .btn {
  white-space: nowrap;
}

.modal-body {
  padding: 16px 20px 20px;
  overflow-y: auto;
  flex: 1;
  min-height: 0;
}

.sub-title {
  margin: 0 0 8px;
  font-size: 14px;
}

.log-heading {
  margin-top: 16px;
}

.artifact-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 240px;
  overflow-y: auto;
}

.artifact-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 7px 10px;
  border: 1px solid var(--line-subtle);
  border-radius: var(--radius-sm);
  font-size: 12.5px;
}

.artifact-path {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.artifact-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.log-box {
  margin: 0;
  padding: 14px;
  border-radius: var(--radius-sm);
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12.5px;
  min-height: 180px;
  max-height: 400px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
