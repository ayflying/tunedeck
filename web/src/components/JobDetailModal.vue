<script setup lang="ts">
import { formatBytes } from '@/api/http'
import AppModal from '@/components/AppModal.vue'
import { jobStatusClass, jobStatusLabel } from '@/utils/jobStatus'
import type { ArtifactFile, TrainJob } from '@/types/api'

defineProps<{
  job: TrainJob | null
  artifacts: ArtifactFile[]
  logContent: string
  loading: boolean
  exporting: boolean
  downloadingPath: string
  errorMsg: string
}>()

const emit = defineEmits<{
  close: []
  refresh: []
  downloadFile: [file: ArtifactFile]
  exportArchive: [job: TrainJob]
  goExport: [jobId: string]
}>()
</script>

<template>
  <AppModal
    :open="Boolean(job)"
    :title="job ? `任务详情：${job.name}` : ''"
    :subtitle="job ? `容器输出路径：/output/${job.outputRelDir}` : ''"
    @close="emit('close')"
  >
    <template v-if="job" #title-extra>
      <span class="badge" :class="jobStatusClass(job.status)">
        {{ jobStatusLabel(job.status) }}
      </span>
    </template>

    <template v-if="job" #actions>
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
        :class="{ 'is-loading': exporting }"
        :disabled="exporting"
        @click="emit('exportArchive', job)"
      >
        <span v-if="exporting" class="btn-spinner" aria-hidden="true" />
        {{ exporting ? '打包中…' : '一键打包下载 ZIP' }}
      </button>
      <button
        type="button"
        class="btn btn-sm"
        :class="{ 'is-loading': loading }"
        :disabled="loading"
        @click="emit('refresh')"
      >
        <span v-if="loading" class="btn-spinner" aria-hidden="true" />
        {{ loading ? '刷新中…' : '刷新' }}
      </button>
    </template>

    <div v-if="errorMsg" class="alert-err" style="margin-bottom: 12px">{{ errorMsg }}</div>

    <div v-if="loading" class="inline-loading">
      <span class="btn-spinner" aria-hidden="true" />
      <span>加载产物与日志中…</span>
    </div>

    <template v-else>
      <h3 class="sub-title">产出文件（{{ artifacts.length }}）</h3>
      <div v-if="artifacts.length === 0" class="desc">当前输出目录尚无权重文件。</div>
      <div v-else class="artifact-list">
        <div v-for="file in artifacts" :key="file.relPath" class="artifact-row">
          <span class="mono artifact-path" :title="file.relPath">{{ file.relPath }}</span>
          <div class="artifact-actions">
            <span class="mono sub">{{ formatBytes(file.sizeBytes) }}</span>
            <button
              type="button"
              class="btn btn-sm"
              :class="{ 'is-loading': downloadingPath === file.relPath }"
              :disabled="downloadingPath === file.relPath"
              @click="emit('downloadFile', file)"
            >
              <span v-if="downloadingPath === file.relPath" class="btn-spinner" aria-hidden="true" />
              {{ downloadingPath === file.relPath ? '下载中…' : '下载' }}
            </button>
          </div>
        </div>
      </div>

      <h3 class="sub-title log-heading">训练日志</h3>
      <pre class="log-box mono">{{ logContent || '暂无日志输出' }}</pre>
    </template>
  </AppModal>
</template>

<style scoped>
.desc {
  margin: 4px 0 0;
  font-size: 13px;
  color: var(--ink-secondary);
}

.sub {
  font-size: 12px;
  color: var(--ink-muted);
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
