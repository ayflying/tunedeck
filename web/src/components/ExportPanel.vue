<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { exportApi } from '@/api/endpoints'
import { formatBytes, formatTime } from '@/api/http'
import AppModal from '@/components/AppModal.vue'
import { jobStatusClass, jobStatusLabel } from '@/utils/jobStatus'
import type {
  ArtifactFile,
  ExportFormat,
  ExportQuantization,
  MergeMethod,
  ModelExport,
  TrainJob,
} from '@/types/api'

const props = defineProps<{
  jobs: TrainJob[]
  preselectedJobId?: string
}>()

const emit = defineEmits<{
  goWorkbench: []
}>()

const succeededJobs = computed(() => props.jobs.filter((j) => j.status === 'succeeded'))

// 按底座模型分组，强制仅允许合并同一底座下的 LoRA 任务
const baseModelNames = computed(() => {
  const seen = new Set<string>()
  const names: string[] = []
  for (const job of succeededJobs.value) {
    if (!seen.has(job.modelName)) {
      seen.add(job.modelName)
      names.push(job.modelName)
    }
  }
  return names
})

const selectedBaseModel = ref('')
const candidateJobs = computed(() =>
  succeededJobs.value.filter((j) => j.modelName === selectedBaseModel.value),
)

// 记录被勾选参与融合的任务 ID 及对应权重
const selectedIds = ref<string[]>([])
const weightsMap = ref<Record<string, number>>({})

const exportName = ref('')
const mergeMethod = ref<MergeMethod>('ties')
const exportFormat = ref<ExportFormat>('gguf')
const quantization = ref<ExportQuantization>('q4_k_m')
const keepMergedHf = ref(false)

const exportsList = ref<ModelExport[]>([])
const activeExport = ref<ModelExport | null>(null)
const artifacts = ref<ArtifactFile[]>([])
const logContent = ref('')
const logOffset = ref(0)
const loadingList = ref(false)
const submitting = ref(false)
const loadingDetail = ref(false)
const stoppingId = ref('')
const deletingId = ref('')
const downloadingPath = ref('')
const detailErrorMsg = ref('')
const errorMsg = ref('')
const copiedCmd = ref(false)

let pollTimer: number | null = null

const hasRunningExport = computed(() =>
  exportsList.value.some((e) => e.status === 'running' || e.status === 'queued'),
)

const isMultiSelect = computed(() => selectedIds.value.length > 1)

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
  return name.trim().replace(/[^A-Za-z0-9._-]+/g, '-').replace(/^[-._]+|[-._]+$/g, '').toLowerCase() || 'tunedeck-merged'
}

function buildOllamaCmd(exp: ModelExport): string {
  const tag = slugName(exp.name)
  return `cd /output/${exp.outputRelDir} && ollama create ${tag} -f Modelfile && ollama run ${tag}`
}

function toggleJobSelection(job: TrainJob) {
  const idx = selectedIds.value.indexOf(job.id)
  if (idx >= 0) {
    selectedIds.value.splice(idx, 1)
  } else {
    selectedIds.value.push(job.id)
    if (weightsMap.value[job.id] === undefined) {
      weightsMap.value[job.id] = 1.0
    }
  }
}

function isSelected(jobId: string): boolean {
  return selectedIds.value.includes(jobId)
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
    errorMsg.value = err instanceof Error ? err.message : '加载融合导出列表失败'
  } finally {
    loadingList.value = false
  }
}

async function handleCreate() {
  if (selectedIds.value.length === 0) {
    errorMsg.value = '请至少勾选一个已完成的微调任务'
    return
  }
  errorMsg.value = ''
  submitting.value = true
  try {
    const sources = selectedIds.value.map((jobId) => ({
      jobId,
      weight: Number(weightsMap.value[jobId]) > 0 ? Number(weightsMap.value[jobId]) : 1.0,
    }))
    const res = await exportApi.create({
      name: exportName.value.trim(),
      sources,
      mergeMethod: sources.length > 1 ? mergeMethod.value : 'single',
      exportFormat: exportFormat.value,
      quantization: quantization.value,
      keepMergedHf: exportFormat.value === 'gguf' ? keepMergedHf.value : true,
    })
    exportName.value = ''
    await loadExports()
    await inspectExport(res.export)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '创建融合导出任务失败'
  } finally {
    submitting.value = false
  }
}

async function inspectExport(exp: ModelExport) {
  activeExport.value = exp
  loadingDetail.value = true
  detailErrorMsg.value = ''
  logContent.value = ''
  logOffset.value = 0
  try {
    const [artRes, logRes] = await Promise.all([
      exportApi.artifacts(exp.id),
      exportApi.logs(exp.id, 0),
    ])
    artifacts.value = artRes.files
    logContent.value = logRes.content
    logOffset.value = logRes.nextOffset
  } catch (err) {
    detailErrorMsg.value = err instanceof Error ? err.message : '加载导出产物与日志失败'
  } finally {
    loadingDetail.value = false
  }
}

async function pollActiveDetail() {
  if (!activeExport.value) return
  try {
    const [artRes, logRes] = await Promise.all([
      exportApi.artifacts(activeExport.value.id),
      exportApi.logs(activeExport.value.id, logOffset.value),
    ])
    artifacts.value = artRes.files
    if (logRes.content) {
      logContent.value += logRes.content
      logOffset.value = logRes.nextOffset
    }
  } catch {
    // 轮询静默容错，下次重试
  }
}

async function handleStop(exp: ModelExport) {
  errorMsg.value = ''
  stoppingId.value = exp.id
  try {
    await exportApi.stop(exp.id)
    await loadExports()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '停止融合导出任务失败'
  } finally {
    stoppingId.value = ''
  }
}

async function handleDelete(exp: ModelExport) {
  if (!window.confirm(`确认删除导出任务「${exp.name}」并彻底清理其磁盘文件（${formatBytes(exp.sizeBytes)}）吗？`)) {
    return
  }
  errorMsg.value = ''
  deletingId.value = exp.id
  try {
    await exportApi.remove(exp.id)
    if (activeExport.value?.id === exp.id) {
      activeExport.value = null
      artifacts.value = []
      logContent.value = ''
    }
    await loadExports()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '删除融合导出任务失败'
  } finally {
    deletingId.value = ''
  }
}

async function handleDownload(file: ArtifactFile) {
  if (!activeExport.value) return
  detailErrorMsg.value = ''
  downloadingPath.value = file.relPath
  try {
    await exportApi.downloadArtifact(activeExport.value.id, file.relPath, file.name)
  } catch (err) {
    detailErrorMsg.value = err instanceof Error ? err.message : '下载导出文件失败'
  } finally {
    downloadingPath.value = ''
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
    errorMsg.value = '浏览器拒绝写入剪贴板，请手动复制'
  }
}

watch(
  [() => props.preselectedJobId, succeededJobs],
  ([jobId, list]) => {
    if (!jobId) return
    const target = list.find((j) => j.id === jobId)
    if (!target) return
    selectedBaseModel.value = target.modelName
    selectedIds.value = [target.id]
    if (weightsMap.value[target.id] === undefined) {
      weightsMap.value[target.id] = 1.0
    }
  },
  { immediate: true },
)

watch(
  baseModelNames,
  (names) => {
    if (!names.includes(selectedBaseModel.value)) {
      selectedBaseModel.value = names[0] ?? ''
    }
  },
  { immediate: true },
)

watch(selectedBaseModel, () => {
  // 切换底座模型时保留同底座预选任务，否则默认选中第一个同底座任务，避免跨底座混选
  const validSelected = selectedIds.value.filter((id) =>
    candidateJobs.value.some((j) => j.id === id),
  )
  if (validSelected.length > 0) {
    selectedIds.value = validSelected
    return
  }
  const first = candidateJobs.value[0]
  selectedIds.value = first ? [first.id] : []
  if (first && weightsMap.value[first.id] === undefined) {
    weightsMap.value[first.id] = 1.0
  }
})

onMounted(() => {
  void loadExports()
  pollTimer = window.setInterval(() => {
    if (hasRunningExport.value) {
      void loadExports()
      if (activeExport.value && (activeExport.value.status === 'running' || activeExport.value.status === 'queued')) {
        void pollActiveDetail()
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
  <div class="export-page">
    <!-- 创建融合与导出任务 -->
    <section class="panel section-box">
      <div class="section-head">
        <div>
          <h2>模型融合与导出（Merge &amp; Export）</h2>
          <p class="desc">
            支持将 1 个或多个同底座 LoRA 权重融合进底座模型，并导出为 <strong>GGUF（直接给 Ollama / llama.cpp 使用）</strong> 或 <strong>HuggingFace safetensors 完整权重</strong>；全流程在独立子进程中执行，不占用 GPU 显存。
          </p>
        </div>
      </div>

      <div v-if="errorMsg" class="alert-err" style="margin-bottom: 14px">{{ errorMsg }}</div>

      <div v-if="succeededJobs.length === 0" class="empty-box">
        <p style="margin: 0 0 12px">当前账号还没有已完成的微调任务，完成至少一次微调后即可在这里融合并导出独立模型。</p>
        <button type="button" class="btn btn-primary btn-sm" @click="emit('goWorkbench')">前往训练工作台</button>
      </div>

      <template v-else>
        <div class="form-grid">
          <div>
            <label class="field-label" for="exp-base-model">1. 选择底座模型（仅允许同底座 LoRA 融合）</label>
            <select id="exp-base-model" v-model="selectedBaseModel" class="select" :disabled="submitting">
              <option v-for="m in baseModelNames" :key="m" :value="m">{{ m }}</option>
            </select>
          </div>

          <div>
            <label class="field-label" for="exp-name">2. 导出模型名称（可选，留空自动生成）</label>
            <input
              id="exp-name"
              v-model="exportName"
              type="text"
              class="input"
              placeholder="例如：qwen3-story-v1"
              :disabled="submitting"
            />
          </div>
        </div>

        <div class="source-section">
          <div class="source-header">
            <span class="field-label" style="margin: 0">
              3. 勾选参与融合的微调任务（已选 <strong>{{ selectedIds.length }}</strong> 个，支持多选加权融合）
            </span>
            <span class="sub">权重默认 1.0；例如两个风格各取一半可填 0.6 与 0.4</span>
          </div>

          <div class="source-list">
            <label
              v-for="job in candidateJobs"
              :key="job.id"
              class="source-row"
              :class="{ selected: isSelected(job.id) }"
            >
              <div class="source-left">
                <input
                  type="checkbox"
                  :checked="isSelected(job.id)"
                  :disabled="submitting"
                  @change="toggleJobSelection(job)"
                />
                <div>
                  <div class="source-title">
                    <strong>{{ job.name }}</strong>
                    <span class="badge badge-neutral mono">{{ job.stage === 'pt' ? 'PT' : 'SFT' }}</span>
                    <span v-if="job.currentLoss" class="sub mono">loss {{ job.currentLoss.toFixed(4) }}</span>
                  </div>
                  <div class="sub">{{ job.datasetName }} · {{ formatTime(job.createdAt) }}</div>
                </div>
              </div>

              <div v-if="isSelected(job.id)" class="weight-box" @click.stop>
                <span class="sub">融合权重</span>
                <input
                  v-model.number="weightsMap[job.id]"
                  type="number"
                  min="0.05"
                  max="5"
                  step="any"
                  class="input mono weight-input"
                  :disabled="submitting"
                />
              </div>
            </label>
          </div>
        </div>

        <div class="options-grid">
          <div v-if="isMultiSelect">
            <label class="field-label" for="exp-merge-method">多 LoRA 融合算法</label>
            <select id="exp-merge-method" v-model="mergeMethod" class="select" :disabled="submitting">
              <option value="ties">TIES（冲突参数消歧，多技能融合推荐）</option>
              <option value="dare_ties">DARE-TIES（随机剪枝去冗余，防复读崩坏）</option>
              <option value="linear">Linear（经典线性加权平均）</option>
            </select>
          </div>

          <div>
            <label class="field-label" for="exp-format">导出目标格式</label>
            <select id="exp-format" v-model="exportFormat" class="select" :disabled="submitting">
              <option value="gguf">GGUF（Ollama / llama.cpp 直接运行，自动生成 Modelfile）</option>
              <option value="hf">HuggingFace 完整模型（safetensors，适合 vLLM / 二次微调）</option>
            </select>
          </div>

          <div v-if="exportFormat === 'gguf'">
            <label class="field-label" for="exp-quant">GGUF 量化精度</label>
            <select id="exp-quant" v-model="quantization" class="select" :disabled="submitting">
              <option value="q4_k_m">Q4_K_M（4-bit 均衡推荐，8B 约 4.9GB，速度最快）</option>
              <option value="q5_k_m">Q5_K_M（5-bit 高质量，8B 约 5.7GB）</option>
              <option value="q8_0">Q8_0（8-bit 准无损，8B 约 8.5GB）</option>
              <option value="f16">F16（16-bit 原始半精度，8B 约 16GB）</option>
            </select>
          </div>
        </div>

        <div class="submit-bar">
          <label v-if="exportFormat === 'gguf'" class="checkbox-row">
            <input v-model="keepMergedHf" type="checkbox" :disabled="submitting" />
            <span>同时保留合并后的 HuggingFace safetensors 权重（不勾选则转完 GGUF 自动清理，节省约 16GB 磁盘）</span>
          </label>
          <span v-else class="sub">将输出完整 safetensors + tokenizer 权重目录，可直接用于 vLLM 或继续训练。</span>

          <button
            type="button"
            class="btn btn-primary"
            :class="{ 'is-loading': submitting }"
            :disabled="submitting || selectedIds.length === 0 || hasRunningExport"
            @click="handleCreate"
          >
            <span v-if="submitting" class="btn-spinner" aria-hidden="true" />
            {{ submitting ? '提交中…' : hasRunningExport ? '已有融合任务运行中…' : '开始融合导出' }}
          </button>
        </div>
      </template>
    </section>

    <!-- 导出历史列表 -->
    <section class="panel section-box">
      <div class="section-head">
        <div>
          <h2>我的融合导出记录（{{ exportsList.length }}）</h2>
          <p class="desc">严格按账号隔离；导出完成后可直接下载 GGUF/Modelfile，或按指引一键导入 Ollama。</p>
        </div>
        <button
          type="button"
          class="btn btn-sm"
          :class="{ 'is-loading': loadingList }"
          :disabled="loadingList"
          @click="loadExports"
        >
          <span v-if="loadingList" class="btn-spinner" aria-hidden="true" />
          {{ loadingList ? '刷新中…' : '刷新列表' }}
        </button>
      </div>

      <div v-if="exportsList.length === 0" class="empty-box">
        还没有融合导出记录，在上方勾选已完成的训练任务即可一键融合导出。
      </div>

      <div v-else class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>导出名称 / 来源 LoRA</th>
              <th>融合方式 / 格式</th>
              <th>状态与进度</th>
              <th>产物体积</th>
              <th>创建时间</th>
              <th style="width: 210px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="exp in exportsList" :key="exp.id">
              <td>
                <strong>{{ exp.name }}</strong>
                <div class="sub mono">{{ exp.modelName }}</div>
                <div class="source-tags">
                  <span v-for="s in exp.sources" :key="s.jobId" class="mini-chip">
                    {{ s.jobName }} × {{ s.weight }}
                  </span>
                </div>
              </td>
              <td>
                <div>{{ mergeMethodLabel(exp.mergeMethod) }}</div>
                <div class="sub mono">
                  {{ exp.exportFormat.toUpperCase() }}
                  <template v-if="exp.quantization"> · {{ exp.quantization.toUpperCase() }}</template>
                </div>
              </td>
              <td>
                <div class="status-cell">
                  <span class="badge" :class="jobStatusClass(exp.status)">
                    {{ jobStatusLabel(exp.status) }}
                  </span>
                  <span class="mono sub">{{ exp.progress.toFixed(0) }}%</span>
                </div>
                <div v-if="exp.stageLabel" class="sub" style="margin-top: 3px">{{ exp.stageLabel }}</div>
                <div v-if="exp.status === 'running' || exp.status === 'queued'" class="mini-bar">
                  <div class="mini-bar-fill" :style="{ width: `${Math.min(100, Math.max(4, exp.progress))}%` }" />
                </div>
              </td>
              <td class="mono">{{ exp.sizeBytes > 0 ? formatBytes(exp.sizeBytes) : '-' }}</td>
              <td class="mono">{{ formatTime(exp.createdAt) }}</td>
              <td>
                <div class="row-actions">
                  <button type="button" class="btn btn-sm" @click="inspectExport(exp)">产物与日志</button>
                  <button
                    v-if="exp.status === 'running' || exp.status === 'queued'"
                    type="button"
                    class="btn btn-danger btn-sm"
                    :class="{ 'is-loading': stoppingId === exp.id }"
                    :disabled="stoppingId === exp.id"
                    @click="handleStop(exp)"
                  >
                    <span v-if="stoppingId === exp.id" class="btn-spinner" aria-hidden="true" />
                    {{ stoppingId === exp.id ? '停止中…' : '停止' }}
                  </button>
                  <button
                    v-else
                    type="button"
                    class="btn btn-danger btn-sm"
                    :class="{ 'is-loading': deletingId === exp.id }"
                    :disabled="deletingId === exp.id"
                    @click="handleDelete(exp)"
                  >
                    <span v-if="deletingId === exp.id" class="btn-spinner" aria-hidden="true" />
                    {{ deletingId === exp.id ? '删除中…' : '删除' }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- 导出产物、Ollama 导入命令与实时日志详情（统一模态弹框） -->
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
          :class="{ 'is-loading': loadingDetail }"
          :disabled="loadingDetail"
          @click="inspectExport(activeExport)"
        >
          <span v-if="loadingDetail" class="btn-spinner" aria-hidden="true" />
          {{ loadingDetail ? '刷新中…' : '刷新' }}
        </button>
      </template>

      <div v-if="detailErrorMsg" class="alert-err" style="margin-bottom: 12px">{{ detailErrorMsg }}</div>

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

      <div v-if="loadingDetail" class="inline-loading">
        <span class="btn-spinner" aria-hidden="true" />
        <span>加载产物与日志中…</span>
      </div>

      <template v-else>
        <h3 class="sub-title">导出文件（{{ artifacts.length }}）</h3>
        <div v-if="artifacts.length === 0" class="desc">当前尚无已落盘产物文件。</div>
        <div v-else class="artifact-list">
          <div v-for="file in artifacts" :key="file.relPath" class="artifact-row">
            <span class="mono">{{ file.relPath }}</span>
            <div class="row-actions">
              <span class="mono sub">{{ formatBytes(file.sizeBytes) }}</span>
              <button
                type="button"
                class="btn btn-sm"
                :class="{ 'is-loading': downloadingPath === file.relPath }"
                :disabled="downloadingPath === file.relPath"
                @click="handleDownload(file)"
              >
                <span v-if="downloadingPath === file.relPath" class="btn-spinner" aria-hidden="true" />
                {{ downloadingPath === file.relPath ? '下载中…' : '下载' }}
              </button>
            </div>
          </div>
        </div>

        <h3 class="sub-title" style="margin-top: 16px">融合与量化日志</h3>
        <pre class="log-box mono">{{ logContent || '暂无日志输出' }}</pre>
      </template>
    </AppModal>
  </div>
</template>

<style scoped>
.export-page {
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
  font-size: 16.5px;
  font-weight: 700;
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

.sub-title {
  margin: 0 0 8px;
  font-size: 14px;
}

.form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(220px, 1fr));
  gap: 14px;
  margin-bottom: 16px;
}

.source-section {
  margin-bottom: 16px;
}

.source-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 8px;
}

.source-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 260px;
  overflow-y: auto;
}

.source-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--line-subtle);
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  cursor: pointer;
  transition: border-color 0.15s ease, background-color 0.15s ease;
}

.source-row:hover {
  background: var(--bg-subtle);
}

.source-row.selected {
  border-color: var(--accent-border);
  background: var(--accent-soft);
}

.source-left {
  display: flex;
  align-items: center;
  gap: 10px;
}

.source-title {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.weight-box {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.weight-input {
  width: 82px;
  height: 30px;
}

.options-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
  gap: 14px;
  margin-bottom: 16px;
}

.submit-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding-top: 12px;
  border-top: 1px solid var(--line-subtle);
}

.checkbox-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--ink-secondary);
  cursor: pointer;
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
  width: 140px;
  border-radius: 999px;
  background: var(--bg-recessed);
  overflow: hidden;
}

.mini-bar-fill {
  height: 100%;
  background: var(--accent);
  transition: width 0.3s ease;
}

.row-actions {
  display: flex;
  align-items: center;
  gap: 8px;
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
  max-height: 260px;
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

@media (max-width: 900px) {
  .form-grid {
    grid-template-columns: 1fr;
  }
}
</style>
