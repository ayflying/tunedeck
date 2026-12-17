<script setup lang="ts">
import { ref } from 'vue'
import { jobApi } from '@/api/endpoints'
import { formatBytes, formatTime } from '@/api/http'
import { jobStatusClass, jobStatusLabel } from '@/utils/jobStatus'
import type { ArtifactFile, TrainJob } from '@/types/api'

defineProps<{
  jobs: TrainJob[]
}>()

const emit = defineEmits<{
  changed: []
  compareJob: [jobId: string]
  exportJob: [jobId: string]
}>()

const activeJob = ref<TrainJob | null>(null)
const artifacts = ref<ArtifactFile[]>([])
const logContent = ref('')
const loadingDetail = ref(false)
const exportingJobId = ref('')
const errorMsg = ref('')

async function inspectJob(job: TrainJob) {
  activeJob.value = job
  loadingDetail.value = true
  errorMsg.value = ''
  try {
    const [artRes, logRes] = await Promise.all([
      jobApi.artifacts(job.id),
      jobApi.logs(job.id, 0),
    ])
    artifacts.value = artRes.files
    logContent.value = logRes.content
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '加载任务详情失败'
  } finally {
    loadingDetail.value = false
  }
}

async function handleStop(job: TrainJob) {
  errorMsg.value = ''
  try {
    await jobApi.stop(job.id)
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '停止任务失败'
  }
}

async function handleResume(job: TrainJob) {
  errorMsg.value = ''
  try {
    await jobApi.resume(job.id)
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '从断点继续训练失败'
  }
}

async function handleDelete(job: TrainJob) {
  if (!window.confirm(`确认删除任务「${job.name}」及其输出的 LoRA 文件吗？`)) return
  errorMsg.value = ''
  try {
    await jobApi.remove(job.id)
    if (activeJob.value?.id === job.id) activeJob.value = null
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '删除任务失败'
  }
}

async function handleDownload(file: ArtifactFile) {
  if (!activeJob.value) return
  try {
    await jobApi.downloadArtifact(activeJob.value.id, file.relPath, file.name)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '下载失败'
  }
}

async function handleExportArchive(job: TrainJob) {
  errorMsg.value = ''
  exportingJobId.value = job.id
  try {
    const safe = job.name.replace(/[\\/:*?"<>|]+/g, '_').trim() || job.id
    await jobApi.downloadArchive(job.id, `${safe}-lora.zip`)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '打包导出 LoRA 失败'
  } finally {
    exportingJobId.value = ''
  }
}
</script>

<template>
  <div class="stack">
    <section class="panel section-box">
      <div class="section-head">
        <div>
          <h2>我的训练任务与队列（{{ jobs.length }}）</h2>
          <p class="desc">
            支持多任务持久化排队（重启不丢队列）；训练每 25 步自动存 Checkpoint，中断或重启后可点击「从断点继续」手动恢复。
          </p>
        </div>
        <button type="button" class="btn btn-sm" @click="$emit('changed')">刷新列表</button>
      </div>

      <div v-if="errorMsg" class="alert-err" style="margin-bottom: 12px">{{ errorMsg }}</div>

      <div v-if="jobs.length === 0" class="empty-box">
        还没有训练任务记录，去「训练工作台」启动你的第一次微调吧。
      </div>

      <div v-else class="table-wrap">
        <table class="data-table job-table">
          <thead>
            <tr>
              <th>任务名称</th>
              <th>底座模型 / 数据集</th>
              <th class="col-nowrap">状态</th>
              <th class="col-nowrap">进度 / Loss</th>
              <th class="col-nowrap">文件大小</th>
              <th class="col-nowrap">创建时间</th>
              <th class="col-nowrap">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="job in jobs" :key="job.id">
              <td class="col-name">
                <strong class="ellipsis-line" :title="job.name">{{ job.name }}</strong>
                <div class="sub mono ellipsis-line" :title="job.outputRelDir">{{ job.outputRelDir }}</div>
              </td>
              <td class="col-model">
                <div class="ellipsis-line" :title="job.modelName">{{ job.modelName }}</div>
                <div class="sub ellipsis-line" :title="job.datasetName">{{ job.datasetName }}</div>
              </td>
              <td class="col-nowrap">
                <span class="badge" :class="jobStatusClass(job.status)">
                  {{ jobStatusLabel(job.status) }}
                </span>
                <div v-if="job.errorMessage" class="err-hint">{{ job.errorMessage }}</div>
              </td>
              <td class="mono col-nowrap">
                {{ job.progress.toFixed(0) }}%
                <span v-if="job.currentLoss" class="sub">· loss {{ job.currentLoss.toFixed(4) }}</span>
              </td>
              <td class="mono col-nowrap">
                {{ job.outputSizeBytes && job.outputSizeBytes > 0 ? formatBytes(job.outputSizeBytes) : '—' }}
              </td>
              <td class="mono col-nowrap">{{ formatTime(job.createdAt) }}</td>
              <td class="col-actions">
                <div class="row-actions">
                  <button
                    v-if="job.status === 'succeeded'"
                    type="button"
                    class="btn btn-primary btn-sm"
                    @click="emit('compareJob', job.id)"
                  >
                    效果对比
                  </button>
                  <button
                    v-if="job.status === 'succeeded'"
                    type="button"
                    class="btn btn-sm"
                    @click="emit('exportJob', job.id)"
                  >
                    融合导出
                  </button>
                  <button
                    v-if="job.status === 'succeeded'"
                    type="button"
                    class="btn btn-sm"
                    :disabled="exportingJobId === job.id"
                    @click="handleExportArchive(job)"
                  >
                    {{ exportingJobId === job.id ? '打包中…' : '导出 LoRA' }}
                  </button>
                  <button
                    v-if="job.status === 'failed' || job.status === 'cancelled'"
                    type="button"
                    class="btn btn-primary btn-sm"
                    @click="handleResume(job)"
                  >
                    从断点继续
                  </button>
                  <button type="button" class="btn btn-sm" @click="inspectJob(job)">产物与日志</button>
                  <button
                    v-if="job.status === 'running' || job.status === 'queued'"
                    type="button"
                    class="btn btn-danger btn-sm"
                    @click="handleStop(job)"
                  >
                    {{ job.status === 'queued' ? '取消排队' : '停止' }}
                  </button>
                  <button
                    v-if="job.status !== 'running'"
                    type="button"
                    class="btn btn-danger btn-sm"
                    @click="handleDelete(job)"
                  >
                    删除
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section v-if="activeJob" class="panel section-box">
      <div class="section-head">
        <div>
          <h2>任务详情：{{ activeJob.name }}</h2>
          <p class="desc mono">容器输出路径：/output/{{ activeJob.outputRelDir }}</p>
        </div>
        <div class="row-actions">
          <button
            v-if="activeJob.status === 'succeeded'"
            type="button"
            class="btn btn-primary btn-sm"
            @click="emit('exportJob', activeJob.id)"
          >
            去融合导出（GGUF/HF）
          </button>
          <button
            type="button"
            class="btn btn-sm"
            :disabled="exportingJobId === activeJob.id"
            @click="handleExportArchive(activeJob)"
          >
            {{ exportingJobId === activeJob.id ? '打包中…' : '一键打包下载 ZIP' }}
          </button>
          <button type="button" class="btn btn-sm" @click="activeJob = null">关闭详情</button>
        </div>
      </div>

      <div v-if="loadingDetail" class="desc">加载产物与日志中…</div>

      <template v-else>
        <h3 class="sub-title">产出文件（{{ artifacts.length }}）</h3>
        <div v-if="artifacts.length === 0" class="desc">当前输出目录尚无权重文件。</div>
        <div v-else class="artifact-list">
          <div v-for="file in artifacts" :key="file.relPath" class="artifact-row">
            <span class="mono">{{ file.relPath }}</span>
            <div class="row-actions">
              <span class="mono sub">{{ formatBytes(file.sizeBytes) }}</span>
              <button type="button" class="btn btn-sm" @click="handleDownload(file)">下载</button>
            </div>
          </div>
        </div>

        <h3 class="sub-title" style="margin-top: 16px">训练日志</h3>
        <pre class="log-box mono">{{ logContent || '暂无日志输出' }}</pre>
      </template>
    </section>
  </div>
</template>

<style scoped>
.stack {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.section-box {
  padding: 20px;
}

.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}

.section-head h2 {
  margin: 0;
  font-size: 16px;
}

.desc {
  margin: 4px 0 0;
  font-size: 13px;
  color: var(--ink-secondary);
}

.sub {
  font-size: 12px;
  color: var(--ink-muted);
}

.err-hint {
  margin-top: 4px;
  max-width: 240px;
  font-size: 11.5px;
  color: var(--signal-err);
  line-height: 1.4;
  word-break: break-word;
}

.sub-title {
  margin: 0 0 8px;
  font-size: 14px;
}

.table-wrap {
  width: 100%;
  overflow-x: auto;
}

.job-table th {
  white-space: nowrap;
}

.col-nowrap {
  white-space: nowrap;
}

.col-name {
  max-width: 240px;
}

.col-model {
  max-width: 220px;
}

.col-actions {
  white-space: nowrap;
}

.ellipsis-line {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: nowrap;
}

.row-actions :deep(.btn),
.row-actions .btn {
  white-space: nowrap;
  flex-shrink: 0;
}

.empty-box {
  padding: 28px;
  text-align: center;
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
  color: var(--ink-secondary);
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
  padding: 7px 10px;
  border: 1px solid var(--line-subtle);
  border-radius: var(--radius-sm);
  font-size: 12.5px;
}

.log-box {
  margin: 0;
  padding: 14px;
  border-radius: var(--radius-sm);
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12.5px;
  max-height: 360px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
