<script setup lang="ts">
import { ref, watch } from 'vue'
import { jobApi } from '@/api/endpoints'
import { formatBytes, formatTime } from '@/api/http'
import JobDetailModal from '@/components/JobDetailModal.vue'
import { jobStatusClass, jobStatusLabel } from '@/utils/jobStatus'
import type { ArtifactFile, TrainJob } from '@/types/api'

const props = defineProps<{
  jobs: TrainJob[]
  loading?: boolean
  inspectJobId?: string
}>()

const emit = defineEmits<{
  changed: []
  createJob: []
  editJob: [job: TrainJob]
  compareJob: [jobId: string]
  exportJob: [jobId: string]
  clearInspect: []
}>()

const activeJob = ref<TrainJob | null>(null)
const artifacts = ref<ArtifactFile[]>([])
const logContent = ref('')
const loadingDetail = ref(false)
const detailErrorMsg = ref('')
const exportingJobId = ref('')
const downloadingPath = ref('')
const resumingJobId = ref('')
const stoppingJobId = ref('')
const deletingJobId = ref('')
const errorMsg = ref('')

async function inspectJob(job: TrainJob) {
  activeJob.value = job
  loadingDetail.value = true
  detailErrorMsg.value = ''
  try {
    const [artRes, logRes] = await Promise.all([
      jobApi.artifacts(job.id),
      jobApi.logs(job.id, 0),
    ])
    artifacts.value = artRes.files
    logContent.value = logRes.content
  } catch (err) {
    detailErrorMsg.value = err instanceof Error ? err.message : '加载任务详情失败'
  } finally {
    loadingDetail.value = false
  }
}

function closeDetail() {
  activeJob.value = null
  detailErrorMsg.value = ''
  if (props.inspectJobId) {
    emit('clearInspect')
  }
}

watch(
  () => [props.inspectJobId, props.jobs] as const,
  ([targetId, list]) => {
    if (!targetId) return
    if (activeJob.value?.id === targetId) return
    const found = list.find((j) => j.id === targetId)
    if (found) {
      void inspectJob(found)
    }
  },
  { immediate: true },
)

function handleGoExportFromModal(jobId: string) {
  closeDetail()
  emit('exportJob', jobId)
}

async function handleStop(job: TrainJob) {
  errorMsg.value = ''
  stoppingJobId.value = job.id
  try {
    await jobApi.stop(job.id)
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '停止任务失败'
  } finally {
    stoppingJobId.value = ''
  }
}

async function handleResume(job: TrainJob) {
  errorMsg.value = ''
  resumingJobId.value = job.id
  try {
    await jobApi.resume(job.id)
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '从断点继续训练失败'
  } finally {
    resumingJobId.value = ''
  }
}

async function handleDelete(job: TrainJob) {
  if (!window.confirm(`确认删除任务「${job.name}」及其输出的 LoRA 文件吗？`)) return
  errorMsg.value = ''
  deletingJobId.value = job.id
  try {
    await jobApi.remove(job.id)
    if (activeJob.value?.id === job.id) activeJob.value = null
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '删除任务失败'
  } finally {
    deletingJobId.value = ''
  }
}

async function handleDownload(file: ArtifactFile) {
  if (!activeJob.value) return
  detailErrorMsg.value = ''
  downloadingPath.value = file.relPath
  try {
    await jobApi.downloadArtifact(activeJob.value.id, file.relPath, file.name)
  } catch (err) {
    detailErrorMsg.value = err instanceof Error ? err.message : '下载失败'
  } finally {
    downloadingPath.value = ''
  }
}

async function handleExportArchive(job: TrainJob) {
  errorMsg.value = ''
  detailErrorMsg.value = ''
  exportingJobId.value = job.id
  try {
    const safe = job.name.replace(/[\\/:*?"<>|]+/g, '_').trim() || job.id
    await jobApi.downloadArchive(job.id, `${safe}-lora.zip`)
  } catch (err) {
    const msg = err instanceof Error ? err.message : '打包导出 LoRA 失败'
    if (activeJob.value?.id === job.id) {
      detailErrorMsg.value = msg
    } else {
      errorMsg.value = msg
    }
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
            支持多任务持久化排队（重启不丢队列）；排队中尚未开始的任务可随时修改配置；训练每 25 步自动存 Checkpoint，中断或重启后可点击「从断点继续」手动恢复。
          </p>
        </div>
        <div class="head-actions">
          <button
            type="button"
            class="btn btn-sm"
            :class="{ 'is-loading': loading }"
            :disabled="loading"
            @click="$emit('changed')"
          >
            <span v-if="loading" class="btn-spinner" aria-hidden="true" />
            {{ loading ? '刷新中…' : '刷新列表' }}
          </button>
          <button type="button" class="btn btn-primary btn-sm" @click="emit('createJob')">
            + 新建训练任务
          </button>
        </div>
      </div>

      <div v-if="errorMsg" class="alert-err" style="margin-bottom: 12px">{{ errorMsg }}</div>

      <div v-if="jobs.length === 0" class="empty-box">
        还没有训练任务记录，点击右上角「+ 新建训练任务」启动你的第一次微调吧。
      </div>

      <div v-else class="table-wrap">
        <table class="data-table job-table">
          <thead>
            <tr>
              <th>任务名称</th>
              <th>底座模型 / 数据集</th>
              <th class="col-nowrap">状态</th>
              <th class="col-nowrap">进度 / Loss</th>
              <th class="col-nowrap">LoRA 下载大小</th>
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
              <td class="mono col-nowrap" :title="job.outputSizeBytes ? `磁盘占用（含检查点）：${formatBytes(job.outputSizeBytes)}` : ''">
                {{ job.archiveSizeBytes ? formatBytes(job.archiveSizeBytes) : '—' }}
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
                    :class="{ 'is-loading': exportingJobId === job.id }"
                    :disabled="exportingJobId === job.id"
                    @click="handleExportArchive(job)"
                  >
                    <span v-if="exportingJobId === job.id" class="btn-spinner" aria-hidden="true" />
                    {{ exportingJobId === job.id ? '打包中…' : '导出 LoRA' }}
                  </button>
                  <button
                    v-if="job.status === 'failed' || job.status === 'cancelled'"
                    type="button"
                    class="btn btn-primary btn-sm"
                    :class="{ 'is-loading': resumingJobId === job.id }"
                    :disabled="resumingJobId === job.id"
                    @click="handleResume(job)"
                  >
                    <span v-if="resumingJobId === job.id" class="btn-spinner" aria-hidden="true" />
                    {{ resumingJobId === job.id ? '恢复中…' : '从断点继续' }}
                  </button>
                  <button
                    v-if="job.status === 'queued'"
                    type="button"
                    class="btn btn-sm"
                    @click="emit('editJob', job)"
                  >
                    修改配置
                  </button>
                  <button type="button" class="btn btn-sm" @click="inspectJob(job)">产物与日志</button>
                  <button
                    v-if="job.status === 'running' || job.status === 'queued'"
                    type="button"
                    class="btn btn-danger btn-sm"
                    :class="{ 'is-loading': stoppingJobId === job.id }"
                    :disabled="stoppingJobId === job.id"
                    @click="handleStop(job)"
                  >
                    <span v-if="stoppingJobId === job.id" class="btn-spinner" aria-hidden="true" />
                    {{
                      stoppingJobId === job.id
                        ? '处理中…'
                        : job.status === 'queued'
                          ? '取消排队'
                          : '停止'
                    }}
                  </button>
                  <button
                    v-if="job.status !== 'running'"
                    type="button"
                    class="btn btn-danger btn-sm"
                    :class="{ 'is-loading': deletingJobId === job.id }"
                    :disabled="deletingJobId === job.id"
                    @click="handleDelete(job)"
                  >
                    <span v-if="deletingJobId === job.id" class="btn-spinner" aria-hidden="true" />
                    {{ deletingJobId === job.id ? '删除中…' : '删除' }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <JobDetailModal
      :job="activeJob"
      :artifacts="artifacts"
      :log-content="logContent"
      :loading="loadingDetail"
      :exporting="Boolean(activeJob && exportingJobId === activeJob.id)"
      :downloading-path="downloadingPath"
      :error-msg="detailErrorMsg"
      @close="closeDetail"
      @refresh="activeJob && inspectJob(activeJob)"
      @download-file="handleDownload"
      @export-archive="handleExportArchive"
      @go-export="handleGoExportFromModal"
    />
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

.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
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
</style>
