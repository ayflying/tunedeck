<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { exportApi, jobApi } from '@/api/endpoints'
import { formatBytes, formatTime } from '@/api/http'
import AppModal from '@/components/AppModal.vue'
import ArtifactExportModal from '@/components/ArtifactExportModal.vue'
import JobDetailModal from '@/components/JobDetailModal.vue'
import { jobStatusClass, jobStatusLabel } from '@/utils/jobStatus'
import type { ArtifactFile, ModelExport, TrainJob } from '@/types/api'

/**
 * ArtifactListPanel 统一产物列表页面（替代原「融合导出」）：
 * - 单一列表聚合展示当前账号的全部「LoRA 微调产物」与「融合导出模型（GGUF / HF）」；
 * - 勾选 1 个或多个同底座 LoRA 产物后，右上角出现「导出 / 合并导出」按钮，点击后弹出统一选项弹框；
 * - 支持直接从产物列表进入「效果对比」，或通过统一弹框查看产物文件、下载与日志。
 */
const props = defineProps<{
  jobs: TrainJob[]
  preselectedJobId?: string
}>()

const emit = defineEmits<{
  changed: []
  compareJob: [jobId: string]
  createJob: []
  clearPreselect: []
}>()

type FilterKind = 'all' | 'lora' | 'merged'

interface UnifiedArtifactRow {
  key: string
  kind: 'lora' | 'merged'
  id: string
  name: string
  modelName: string
  createdAt: string
  sizeBytes: number
  job?: TrainJob
  exp?: ModelExport
}

const filterKind = ref<FilterKind>('all')
const exportsList = ref<ModelExport[]>([])
const loadingList = ref(false)
const errorMsg = ref('')

// 勾选用于合并/导出的 LoRA 任务 ID 列表（仅允许勾选同一底座模型）
const selectedLoraIds = ref<string[]>([])

// 合并/导出选项弹框状态
const exportModalOpen = ref(false)
const exportModalJobs = ref<TrainJob[]>([])

// 融合导出详情弹框状态
const activeExport = ref<ModelExport | null>(null)
const exportArtifacts = ref<ArtifactFile[]>([])
const exportLogContent = ref('')
const exportLogOffset = ref(0)
const loadingExportDetail = ref(false)
const exportDetailError = ref('')
const exportDownloadingPath = ref('')
const copiedCmd = ref(false)
const stoppingExportId = ref('')
const deletingExportId = ref('')

// LoRA 产物详情弹框状态
const activeLoraJob = ref<TrainJob | null>(null)
const loraArtifacts = ref<ArtifactFile[]>([])
const loraLogContent = ref('')
const loadingLoraDetail = ref(false)
const loraDetailError = ref('')
const loraExportingZipId = ref('')
const loraDownloadingPath = ref('')

let pollTimer: number | null = null

const succeededLoraJobs = computed(() => props.jobs.filter((j) => j.status === 'succeeded'))

const hasRunningExport = computed(() =>
  exportsList.value.some((e) => e.status === 'running' || e.status === 'queued'),
)

const selectedLoraJobs = computed(() =>
  succeededLoraJobs.value.filter((j) => selectedLoraIds.value.includes(j.id)),
)

const selectedBaseModel = computed(() => selectedLoraJobs.value[0]?.modelName || '')

const allRows = computed<UnifiedArtifactRow[]>(() => {
  const rows: UnifiedArtifactRow[] = []
  for (const exp of exportsList.value) {
    rows.push({
      key: `merged:${exp.id}`,
      kind: 'merged',
      id: exp.id,
      name: exp.name,
      modelName: exp.modelName,
      createdAt: exp.createdAt,
      sizeBytes: exp.sizeBytes || 0,
      exp,
    })
  }
  for (const job of succeededLoraJobs.value) {
    rows.push({
      key: `lora:${job.id}`,
      kind: 'lora',
      id: job.id,
      name: job.name,
      modelName: job.modelName,
      createdAt: job.createdAt,
      sizeBytes: job.archiveSizeBytes || 0,
      job,
    })
  }
  rows.sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime())
  return rows
})

const visibleRows = computed(() => {
  if (filterKind.value === 'all') return allRows.value
  return allRows.value.filter((r) => r.kind === filterKind.value)
})

function isRowSelectDisabled(row: UnifiedArtifactRow): boolean {
  if (row.kind !== 'lora') return true
  if (!selectedBaseModel.value) return false
  return row.modelName !== selectedBaseModel.value
}

function toggleSelectRow(row: UnifiedArtifactRow) {
  if (isRowSelectDisabled(row)) return
  const idx = selectedLoraIds.value.indexOf(row.id)
  if (idx >= 0) {
    selectedLoraIds.value.splice(idx, 1)
  } else {
    selectedLoraIds.value.push(row.id)
  }
}

function clearSelection() {
  selectedLoraIds.value = []
}

function openExportModal(targetJobs: TrainJob[]) {
  if (targetJobs.length === 0) return
  exportModalJobs.value = [...targetJobs]
  exportModalOpen.value = true
}

function mergeMethodLabel(method: string): string {
  switch (method) {
    case 'single':
      return '单 LoRA 直融'
    case 'linear':
      return 'Linear 线性加权'
    case 'ties':
      return 'TIES 冲突消歧'
    case 'dare_ties':
      return 'DARE-TIES 防过拟合'
    default:
      return method
  }
}

function slugName(name: string): string {
  return (
    name
      .trim()
      .replace(/[^A-Za-z0-9._-]+/g, '-')
      .replace(/^[-._]+|[-._]+$/g, '')
      .toLowerCase() || 'tunedeck-merged'
  )
}

function buildOllamaCmd(exp: ModelExport): string {
  const tag = slugName(exp.name)
  return `cd /output/${exp.outputRelDir} && ollama create ${tag} -f Modelfile && ollama run ${tag}`
}

async function loadExports() {
  loadingList.value = true
  try {
    const res = await exportApi.list()
    exportsList.value = res.exports
    if (activeExport.value) {
      const updated = res.exports.find((item) => item.id === activeExport.value?.id)
      if (updated) activeExport.value = updated
    }
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '加载产物列表失败'
  } finally {
    loadingList.value = false
  }
}

async function refreshAll() {
  errorMsg.value = ''
  emit('changed')
  await loadExports()
}

async function handleExportCreated(exp: ModelExport) {
  clearSelection()
  await loadExports()
  await inspectExport(exp)
}

async function inspectExport(exp: ModelExport) {
  activeExport.value = exp
  loadingExportDetail.value = true
  exportDetailError.value = ''
  exportLogContent.value = ''
  exportLogOffset.value = 0
  try {
    const [artRes, logRes] = await Promise.all([
      exportApi.artifacts(exp.id),
      exportApi.logs(exp.id, 0),
    ])
    exportArtifacts.value = artRes.files
    exportLogContent.value = logRes.content
    exportLogOffset.value = logRes.nextOffset
  } catch (err) {
    exportDetailError.value = err instanceof Error ? err.message : '加载导出产物与日志失败'
  } finally {
    loadingExportDetail.value = false
  }
}

async function pollActiveExportDetail() {
  if (!activeExport.value) return
  try {
    const [artRes, logRes] = await Promise.all([
      exportApi.artifacts(activeExport.value.id),
      exportApi.logs(activeExport.value.id, exportLogOffset.value),
    ])
    exportArtifacts.value = artRes.files
    if (logRes.content) {
      exportLogContent.value += logRes.content
      exportLogOffset.value = logRes.nextOffset
    }
  } catch {
    // 轮询静默容错
  }
}

async function handleStopExport(exp: ModelExport) {
  errorMsg.value = ''
  stoppingExportId.value = exp.id
  try {
    await exportApi.stop(exp.id)
    await loadExports()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '停止融合导出任务失败'
  } finally {
    stoppingExportId.value = ''
  }
}

async function handleDeleteExport(exp: ModelExport) {
  if (
    !window.confirm(
      `确认删除融合模型「${exp.name}」并彻底清理其磁盘文件（${formatBytes(exp.sizeBytes)}）吗？`,
    )
  ) {
    return
  }
  errorMsg.value = ''
  deletingExportId.value = exp.id
  try {
    await exportApi.remove(exp.id)
    if (activeExport.value?.id === exp.id) {
      activeExport.value = null
      exportArtifacts.value = []
      exportLogContent.value = ''
    }
    await loadExports()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '删除融合模型失败'
  } finally {
    deletingExportId.value = ''
  }
}

async function handleDownloadExportFile(file: ArtifactFile) {
  if (!activeExport.value) return
  exportDetailError.value = ''
  exportDownloadingPath.value = file.relPath
  try {
    await exportApi.downloadArtifact(activeExport.value.id, file.relPath, file.name)
  } catch (err) {
    exportDetailError.value = err instanceof Error ? err.message : '下载导出文件失败'
  } finally {
    exportDownloadingPath.value = ''
  }
}

async function copyOllamaCmd(exp: ModelExport) {
  try {
    await navigator.clipboard.writeText(buildOllamaCmd(exp))
    copiedCmd.value = true
    window.setTimeout(() => {
      copiedCmd.value = false
    }, 1500)
  } catch {
    exportDetailError.value = '浏览器拒绝写入剪贴板，请手动复制'
  }
}

async function inspectLoraJob(job: TrainJob) {
  activeLoraJob.value = job
  loadingLoraDetail.value = true
  loraDetailError.value = ''
  try {
    const [artRes, logRes] = await Promise.all([
      jobApi.artifacts(job.id),
      jobApi.logs(job.id, 0),
    ])
    loraArtifacts.value = artRes.files
    loraLogContent.value = logRes.content
  } catch (err) {
    loraDetailError.value = err instanceof Error ? err.message : '加载 LoRA 产物与日志失败'
  } finally {
    loadingLoraDetail.value = false
  }
}

async function handleDownloadLoraFile(file: ArtifactFile) {
  if (!activeLoraJob.value) return
  loraDetailError.value = ''
  loraDownloadingPath.value = file.relPath
  try {
    await jobApi.downloadArtifact(activeLoraJob.value.id, file.relPath, file.name)
  } catch (err) {
    loraDetailError.value = err instanceof Error ? err.message : '下载文件失败'
  } finally {
    loraDownloadingPath.value = ''
  }
}

async function handleDownloadLoraZip(job: TrainJob) {
  errorMsg.value = ''
  loraDetailError.value = ''
  loraExportingZipId.value = job.id
  try {
    const safe = job.name.replace(/[\\/:*?"<>|]+/g, '_').trim() || job.id
    await jobApi.downloadArchive(job.id, `${safe}-lora.zip`)
  } catch (err) {
    const msg = err instanceof Error ? err.message : '打包下载 LoRA 失败'
    if (activeLoraJob.value?.id === job.id) {
      loraDetailError.value = msg
    } else {
      errorMsg.value = msg
    }
  } finally {
    loraExportingZipId.value = ''
  }
}

function handleGoExportFromLoraModal(jobId: string) {
  const found = succeededLoraJobs.value.find((j) => j.id === jobId)
  activeLoraJob.value = null
  if (found) {
    openExportModal([found])
  }
}

watch(
  succeededLoraJobs,
  (list) => {
    const valid = new Set(list.map((j) => j.id))
    selectedLoraIds.value = selectedLoraIds.value.filter((id) => valid.has(id))
  },
)

watch(
  [() => props.preselectedJobId, succeededLoraJobs],
  ([jobId, list]) => {
    if (!jobId) return
    const target = list.find((j) => j.id === jobId)
    if (!target) return
    selectedLoraIds.value = [target.id]
    openExportModal([target])
    emit('clearPreselect')
  },
  { immediate: true },
)

onMounted(() => {
  void loadExports()
  pollTimer = window.setInterval(() => {
    if (hasRunningExport.value) {
      void loadExports()
      if (
        activeExport.value &&
        (activeExport.value.status === 'running' || activeExport.value.status === 'queued')
      ) {
        void pollActiveExportDetail()
      }
    }
  }, 3000)
})

onUnmounted(() => {
  if (pollTimer !== null) {
    window.clearInterval(pollTimer)
  }
})
</script>

<template>
  <div class="artifacts-page">
    <section class="panel section-box">
      <div class="section-head">
        <div>
          <h2>产物列表（{{ allRows.length }}）</h2>
          <p class="desc">
            集中管理全部微调 LoRA 产物与融合导出模型（GGUF / HF）；勾选同底座 LoRA 后，可在右上角直接合并或导出。
          </p>
        </div>

        <div class="head-actions">
          <template v-if="selectedLoraJobs.length > 0">
            <span class="sel-hint mono">已选 {{ selectedLoraJobs.length }} 个 LoRA</span>
            <button
              type="button"
              class="btn btn-primary btn-sm"
              @click="openExportModal(selectedLoraJobs)"
            >
              {{ selectedLoraJobs.length > 1 ? `合并并导出（${selectedLoraJobs.length}）` : '导出 / 融合' }}
            </button>
            <button
              v-if="selectedLoraJobs.length === 1"
              type="button"
              class="btn btn-sm"
              :class="{ 'is-loading': loraExportingZipId === selectedLoraJobs[0].id }"
              :disabled="loraExportingZipId === selectedLoraJobs[0].id"
              @click="handleDownloadLoraZip(selectedLoraJobs[0])"
            >
              <span
                v-if="loraExportingZipId === selectedLoraJobs[0].id"
                class="btn-spinner"
                aria-hidden="true"
              />
              {{ loraExportingZipId === selectedLoraJobs[0].id ? '打包中…' : '下载 LoRA ZIP' }}
            </button>
            <button type="button" class="btn btn-sm" @click="clearSelection">取消勾选</button>
          </template>

          <button
            type="button"
            class="btn btn-sm"
            :class="{ 'is-loading': loadingList }"
            :disabled="loadingList"
            @click="refreshAll"
          >
            <span v-if="loadingList" class="btn-spinner" aria-hidden="true" />
            {{ loadingList ? '刷新中…' : '刷新列表' }}
          </button>
        </div>
      </div>

      <div class="filter-bar">
        <button
          type="button"
          class="filter-pill"
          :class="{ active: filterKind === 'all' }"
          @click="filterKind = 'all'"
        >
          全部（{{ allRows.length }}）
        </button>
        <button
          type="button"
          class="filter-pill"
          :class="{ active: filterKind === 'lora' }"
          @click="filterKind = 'lora'"
        >
          LoRA 产物（{{ succeededLoraJobs.length }}）
        </button>
        <button
          type="button"
          class="filter-pill"
          :class="{ active: filterKind === 'merged' }"
          @click="filterKind = 'merged'"
        >
          融合导出模型（{{ exportsList.length }}）
        </button>
      </div>

      <div v-if="errorMsg" class="alert-err" style="margin-bottom: 12px">{{ errorMsg }}</div>

      <div v-if="visibleRows.length === 0" class="empty-box">
        <p style="margin: 0 0 12px">
          {{
            allRows.length === 0
              ? '当前还没有模型产物。完成一次微调训练后，LoRA 产物会自动出现在这里，可进行效果对比、多 LoRA 合并与 GGUF/HF 导出。'
              : '当前筛选分类下暂无产物记录。'
          }}
        </p>
        <button
          v-if="allRows.length === 0"
          type="button"
          class="btn btn-primary btn-sm"
          @click="emit('createJob')"
        >
          新建训练任务
        </button>
      </div>

      <div v-else class="table-wrap">
        <table class="data-table artifact-table">
          <thead>
            <tr>
              <th style="width: 38px">选</th>
              <th>产物名称 / 路径</th>
              <th>类型 / 底座模型</th>
              <th class="col-nowrap">状态 / 指标</th>
              <th class="col-nowrap">文件大小</th>
              <th class="col-nowrap">创建时间</th>
              <th class="col-nowrap">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="row in visibleRows"
              :key="row.key"
              :class="{ 'row-dim': selectedLoraIds.length > 0 && isRowSelectDisabled(row) }"
            >
              <td>
                <input
                  type="checkbox"
                  :checked="row.kind === 'lora' && selectedLoraIds.includes(row.id)"
                  :disabled="isRowSelectDisabled(row)"
                  :title="
                    row.kind !== 'lora'
                      ? '已是融合导出模型，仅 LoRA 产物支持勾选合并或导出'
                      : isRowSelectDisabled(row)
                        ? `仅支持勾选同底座模型（${selectedBaseModel}）的 LoRA 产物`
                        : '勾选用于合并或导出'
                  "
                  @change="toggleSelectRow(row)"
                />
              </td>

              <td class="col-name">
                <strong class="ellipsis-line" :title="row.name">{{ row.name }}</strong>
                <div
                  v-if="row.kind === 'lora' && row.job"
                  class="sub mono ellipsis-line"
                  :title="row.job.outputRelDir"
                >
                  {{ row.job.datasetName }}
                </div>
                <div v-else-if="row.kind === 'merged' && row.exp" class="source-tags">
                  <span v-for="s in row.exp.sources" :key="s.jobId" class="mini-chip">
                    {{ s.jobName }} × {{ s.weight }}
                  </span>
                </div>
              </td>

              <td class="col-model">
                <div class="type-row">
                  <template v-if="row.kind === 'lora' && row.job">
                    <span class="badge badge-succeeded">LoRA</span>
                    <span class="badge badge-neutral mono">{{ row.job.stage.toUpperCase() }}</span>
                  </template>
                  <template v-else-if="row.kind === 'merged' && row.exp">
                    <span class="badge badge-running mono">
                      {{ row.exp.exportFormat.toUpperCase() }}
                      <template v-if="row.exp.quantization">
                        · {{ row.exp.quantization.toUpperCase() }}
                      </template>
                    </span>
                    <span class="sub">{{ mergeMethodLabel(row.exp.mergeMethod) }}</span>
                  </template>
                </div>
                <div class="sub mono ellipsis-line" :title="row.modelName">{{ row.modelName }}</div>
              </td>

              <td class="col-nowrap">
                <template v-if="row.kind === 'lora' && row.job">
                  <span class="badge badge-succeeded">就绪</span>
                  <span v-if="row.job.currentLoss" class="sub mono" style="margin-left: 6px">
                    loss {{ row.job.currentLoss.toFixed(4) }}
                  </span>
                </template>
                <template v-else-if="row.kind === 'merged' && row.exp">
                  <div class="status-cell">
                    <span class="badge" :class="jobStatusClass(row.exp.status)">
                      {{ jobStatusLabel(row.exp.status) }}
                    </span>
                    <span class="mono sub">{{ row.exp.progress.toFixed(0) }}%</span>
                  </div>
                  <div v-if="row.exp.stageLabel" class="sub" style="margin-top: 2px">
                    {{ row.exp.stageLabel }}
                  </div>
                  <div
                    v-if="row.exp.status === 'running' || row.exp.status === 'queued'"
                    class="mini-bar"
                  >
                    <div
                      class="mini-bar-fill"
                      :style="{ width: `${Math.min(100, Math.max(4, row.exp.progress))}%` }"
                    />
                  </div>
                </template>
              </td>

              <td class="mono col-nowrap">
                {{ row.sizeBytes > 0 ? formatBytes(row.sizeBytes) : '—' }}
              </td>

              <td class="mono col-nowrap">{{ formatTime(row.createdAt) }}</td>

              <td class="col-actions">
                <div v-if="row.kind === 'lora' && row.job" class="row-actions">
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    @click="emit('compareJob', row.job.id)"
                  >
                    效果对比
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm"
                    @click="openExportModal([row.job])"
                  >
                    导出
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm"
                    @click="inspectLoraJob(row.job)"
                  >
                    产物与日志
                  </button>
                </div>

                <div v-else-if="row.kind === 'merged' && row.exp" class="row-actions">
                  <button
                    v-if="row.exp.status === 'succeeded' && row.exp.sources.length === 1"
                    type="button"
                    class="btn btn-primary btn-sm"
                    @click="emit('compareJob', row.exp.sources[0].jobId)"
                  >
                    效果对比
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm"
                    @click="inspectExport(row.exp)"
                  >
                    产物与日志
                  </button>
                  <button
                    v-if="row.exp.status === 'running' || row.exp.status === 'queued'"
                    type="button"
                    class="btn btn-danger btn-sm"
                    :class="{ 'is-loading': stoppingExportId === row.exp.id }"
                    :disabled="stoppingExportId === row.exp.id"
                    @click="handleStopExport(row.exp)"
                  >
                    <span
                      v-if="stoppingExportId === row.exp.id"
                      class="btn-spinner"
                      aria-hidden="true"
                    />
                    {{ stoppingExportId === row.exp.id ? '停止中…' : '停止' }}
                  </button>
                  <button
                    v-else
                    type="button"
                    class="btn btn-danger btn-sm"
                    :class="{ 'is-loading': deletingExportId === row.exp.id }"
                    :disabled="deletingExportId === row.exp.id"
                    @click="handleDeleteExport(row.exp)"
                  >
                    <span
                      v-if="deletingExportId === row.exp.id"
                      class="btn-spinner"
                      aria-hidden="true"
                    />
                    {{ deletingExportId === row.exp.id ? '删除中…' : '删除' }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- 合并 / 导出选项弹框 -->
    <ArtifactExportModal
      :open="exportModalOpen"
      :jobs="exportModalJobs"
      :has-running-export="hasRunningExport"
      @close="exportModalOpen = false"
      @created="handleExportCreated"
      @downloaded-zip="clearSelection"
    />

    <!-- LoRA 产物与日志弹框 -->
    <JobDetailModal
      :job="activeLoraJob"
      :artifacts="loraArtifacts"
      :log-content="loraLogContent"
      :loading="loadingLoraDetail"
      :exporting="Boolean(activeLoraJob && loraExportingZipId === activeLoraJob.id)"
      :downloading-path="loraDownloadingPath"
      :error-msg="loraDetailError"
      @close="activeLoraJob = null"
      @refresh="activeLoraJob && inspectLoraJob(activeLoraJob)"
      @download-file="handleDownloadLoraFile"
      @export-archive="handleDownloadLoraZip"
      @go-export="handleGoExportFromLoraModal"
    />

    <!-- 融合导出详情与日志弹框 -->
    <AppModal
      :open="Boolean(activeExport)"
      :title="activeExport ? `导出详情：${activeExport.name}` : ''"
      :subtitle="activeExport ? `容器输出目录：/output/${activeExport.outputRelDir}` : ''"
      @close="activeExport = null"
    >
      <template v-if="activeExport" #title-extra>
        <span class="badge" :class="jobStatusClass(activeExport.status)">
          {{ jobStatusLabel(activeExport.status) }}
        </span>
      </template>

      <template v-if="activeExport" #actions>
        <button
          type="button"
          class="btn btn-sm"
          :class="{ 'is-loading': loadingExportDetail }"
          :disabled="loadingExportDetail"
          @click="inspectExport(activeExport)"
        >
          <span v-if="loadingExportDetail" class="btn-spinner" aria-hidden="true" />
          {{ loadingExportDetail ? '刷新中…' : '刷新' }}
        </button>
      </template>

      <div v-if="exportDetailError" class="alert-err" style="margin-bottom: 12px">
        {{ exportDetailError }}
      </div>

      <div v-if="activeExport?.errorMessage" class="alert-err" style="margin-bottom: 14px">
        {{ activeExport.errorMessage }}
      </div>

      <div
        v-if="activeExport && activeExport.status === 'succeeded' && activeExport.exportFormat === 'gguf'"
        class="ollama-card"
      >
        <div class="ollama-head">
          <strong>Ollama 一键导入命令（在宿主机或已挂载该目录的 Ollama 环境执行）</strong>
          <button type="button" class="btn btn-sm" @click="copyOllamaCmd(activeExport)">
            {{ copiedCmd ? '已复制' : '复制命令' }}
          </button>
        </div>
        <pre class="ollama-cmd mono">{{ buildOllamaCmd(activeExport) }}</pre>
      </div>

      <div v-if="loadingExportDetail" class="inline-loading">
        <span class="btn-spinner" aria-hidden="true" />
        <span>加载产物与日志中…</span>
      </div>

      <template v-else>
        <h3 class="sub-title">导出文件（{{ exportArtifacts.length }}）</h3>
        <div v-if="exportArtifacts.length === 0" class="desc">当前尚无已落盘产物文件。</div>
        <div v-else class="artifact-list">
          <div v-for="file in exportArtifacts" :key="file.relPath" class="artifact-row">
            <span class="mono artifact-path" :title="file.relPath">{{ file.relPath }}</span>
            <div class="row-actions">
              <span class="mono sub">{{ formatBytes(file.sizeBytes) }}</span>
              <button
                type="button"
                class="btn btn-sm"
                :class="{ 'is-loading': exportDownloadingPath === file.relPath }"
                :disabled="exportDownloadingPath === file.relPath"
                @click="handleDownloadExportFile(file)"
              >
                <span
                  v-if="exportDownloadingPath === file.relPath"
                  class="btn-spinner"
                  aria-hidden="true"
                />
                {{ exportDownloadingPath === file.relPath ? '下载中…' : '下载' }}
              </button>
            </div>
          </div>
        </div>

        <h3 class="sub-title" style="margin-top: 16px">融合与量化日志</h3>
        <pre class="log-box mono">{{ exportLogContent || '暂无日志输出' }}</pre>
      </template>
    </AppModal>
  </div>
</template>

<style scoped>
.artifacts-page {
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
  flex-wrap: wrap;
  margin-bottom: 12px;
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

.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  flex-shrink: 0;
}

.sel-hint {
  font-size: 12.5px;
  color: var(--accent);
  font-weight: 600;
}

.filter-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  margin-bottom: 14px;
}

.filter-pill {
  height: 28px;
  padding: 0 11px;
  border-radius: 999px;
  border: 1px solid var(--line-subtle);
  background: var(--bg-subtle);
  color: var(--ink-secondary);
  font-size: 12.5px;
  cursor: pointer;
  transition: all 0.15s ease;
}

.filter-pill:hover {
  border-color: var(--line-strong);
  color: var(--ink-primary);
}

.filter-pill.active {
  border-color: var(--accent-border);
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 600;
}

.sub {
  font-size: 12px;
  color: var(--ink-muted);
}

.sub-title {
  margin: 0 0 8px;
  font-size: 14px;
}

.artifact-table th {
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

.type-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  margin-bottom: 2px;
}

.source-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin-top: 4px;
}

.mini-chip {
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-recessed);
  color: var(--ink-secondary);
  font-size: 11.5px;
}

.status-cell {
  display: flex;
  align-items: center;
  gap: 8px;
}

.mini-bar {
  margin-top: 5px;
  height: 5px;
  width: 130px;
  border-radius: 999px;
  background: var(--bg-recessed);
  overflow: hidden;
}

.mini-bar-fill {
  height: 100%;
  background: var(--accent);
  transition: width 0.3s ease;
}

.row-dim {
  opacity: 0.48;
}

.row-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: nowrap;
}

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

.ollama-card {
  margin-bottom: 16px;
  padding: 12px 14px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--accent-border);
  background: var(--accent-soft);
}

.ollama-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 8px;
  font-size: 13px;
  color: var(--accent);
}

.ollama-cmd {
  margin: 0;
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12.5px;
  overflow-x: auto;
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
