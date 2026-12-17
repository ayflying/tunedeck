<script setup lang="ts">
import { computed, nextTick, onUnmounted, reactive, ref, watch } from 'vue'
import { jobApi } from '@/api/endpoints'
import { formatTime } from '@/api/http'
import { jobStatusClass, jobStatusLabel } from '@/utils/jobStatus'
import type { BaseModel, Dataset, TrainHyperparams, TrainJob } from '@/types/api'

const props = defineProps<{
  models: BaseModel[]
  datasets: Dataset[]
  jobs: TrainJob[]
  preselectedModel?: string
  defaultHyperparams?: TrainHyperparams | null
}>()

const emit = defineEmits<{
  jobCreated: [job: TrainJob]
  jobsChanged: []
  goDatasets: []
}>()

const form = reactive({
  name: '',
  modelName: '',
  datasetIds: [] as string[],
  stage: 'sft' as 'sft' | 'pt',
  template: 'qwen3',
  resumeJobId: '',
  loraRank: 16,
  loraAlpha: 32,
  loraDropout: 0.05,
  numTrainEpochs: 3,
  learningRate: 0.0001,
  perDeviceBatchSize: 2,
  gradientAccumulation: 4,
  cutoffLen: 2048,
  quantizationBit: 4,
  warmupRatio: 0.1,
  bf16: true,
})

const showAdvanced = ref(false)
const submitting = ref(false)
const stopping = ref(false)
const errorMsg = ref('')

// 右侧实时日志监视器状态
const watchedJobId = ref('')
const watchedJob = ref<TrainJob | null>(null)
const logText = ref('')
const logOffset = ref(0)
const logPre = ref<HTMLElement | null>(null)
let pollTimer: number | null = null

const readyModels = computed(() => props.models.filter((m) => m.ready))

// 仅列出同底座、已成功完成的历史任务，供两阶段接续微调（如 PT -> SFT）
const resumableJobs = computed(() =>
  props.jobs.filter((j) => j.status === 'succeeded' && j.modelName === form.modelName),
)

const selectedDatasets = computed(() =>
  props.datasets.filter((d) => form.datasetIds.includes(d.id)),
)

const selectedDatasetSamples = computed(() =>
  selectedDatasets.value.reduce((acc, d) => acc + d.sampleCount, 0),
)

function datasetStage(ds: Dataset): 'pt' | 'sft' {
  return ds.format === 'text' ? 'pt' : 'sft'
}

function isDatasetDisabled(ds: Dataset): boolean {
  if (form.datasetIds.length === 0) return false
  return datasetStage(ds) !== form.stage
}

function toggleDataset(ds: Dataset) {
  const idx = form.datasetIds.indexOf(ds.id)
  if (idx >= 0) {
    form.datasetIds.splice(idx, 1)
    return
  }
  const st = datasetStage(ds)
  if (form.datasetIds.length === 0) {
    form.stage = st
  } else if (st !== form.stage) {
    return
  }
  form.datasetIds.push(ds.id)
}

function selectAllStageDatasets() {
  const sameStage = props.datasets.filter((d) => datasetStage(d) === form.stage)
  form.datasetIds = sameStage.map((d) => d.id)
}

function onStageChange() {
  // 切换训练阶段时仅保留与新阶段匹配的数据集，避免 PT/SFT 混选
  const matched = props.datasets.filter(
    (d) => form.datasetIds.includes(d.id) && datasetStage(d) === form.stage,
  )
  form.datasetIds = matched.map((d) => d.id)
}

watch(
  () => props.preselectedModel,
  (val) => {
    if (val) {
      form.modelName = val
      const found = props.models.find((m) => m.name === val)
      if (found) form.template = found.recommendedTemplate
    }
  },
  { immediate: true },
)

watch(
  () => props.models,
  (list) => {
    if (!form.modelName && list.length > 0) {
      const first = list.find((m) => m.ready) || list[0]
      form.modelName = first.name
      form.template = first.recommendedTemplate
    }
  },
  { immediate: true },
)

watch(
  () => props.datasets,
  (list) => {
    const valid = new Set(list.map((d) => d.id))
    form.datasetIds = form.datasetIds.filter((id) => valid.has(id))
    if (form.datasetIds.length === 0 && list.length > 0) {
      form.datasetIds = [list[0].id]
      form.stage = datasetStage(list[0])
    }
  },
  { immediate: true },
)

watch(
  () => props.defaultHyperparams,
  (hp) => {
    if (!hp) return
    form.loraRank = hp.loraRank
    form.loraAlpha = hp.loraAlpha
    form.loraDropout = hp.loraDropout
    form.numTrainEpochs = hp.numTrainEpochs
    form.learningRate = hp.learningRate
    form.perDeviceBatchSize = hp.perDeviceBatchSize
    form.gradientAccumulation = hp.gradientAccumulation
    form.cutoffLen = hp.cutoffLen
    form.quantizationBit = hp.quantizationBit
    form.warmupRatio = hp.warmupRatio
    form.bf16 = hp.bf16
  },
  { immediate: true },
)

watch(
  () => props.jobs,
  (list) => {
    if (!watchedJobId.value && list.length > 0) {
      const running = list.find((j) => j.status === 'running' || j.status === 'queued')
      selectWatchJob((running || list[0]).id)
    }
  },
  { immediate: true },
)

function onModelSelect() {
  const found = props.models.find((m) => m.name === form.modelName)
  if (found) {
    form.template = found.recommendedTemplate
  }
  // 切换底座模型时清空不匹配的接续任务
  if (form.resumeJobId && !resumableJobs.value.some((j) => j.id === form.resumeJobId)) {
    form.resumeJobId = ''
  }
}

async function handleStart() {
  errorMsg.value = ''
  if (!form.modelName) {
    errorMsg.value = '请先选择底座模型'
    return
  }
  if (form.datasetIds.length === 0) {
    errorMsg.value = '请至少勾选一个训练数据集'
    return
  }
  const lr = Number(form.learningRate)
  if (!Number.isFinite(lr) || lr <= 0 || lr > 0.1) {
    errorMsg.value = '学习率需大于 0 且不超过 0.1（例如 0.0001 或 5e-5）'
    return
  }

  submitting.value = true
  try {
    const res = await jobApi.create({
      name: form.name.trim(),
      modelName: form.modelName,
      datasetId: form.datasetIds[0],
      datasetIds: [...form.datasetIds],
      stage: form.stage,
      finetuningType: 'lora',
      template: form.template,
      resumeJobId: form.resumeJobId || undefined,
      hyperparams: {
        loraRank: Number(form.loraRank),
        loraAlpha: Number(form.loraAlpha),
        loraDropout: Number(form.loraDropout),
        numTrainEpochs: Number(form.numTrainEpochs),
        learningRate: Number(form.learningRate),
        perDeviceBatchSize: Number(form.perDeviceBatchSize),
        gradientAccumulation: Number(form.gradientAccumulation),
        cutoffLen: Number(form.cutoffLen),
        quantizationBit: Number(form.quantizationBit),
        warmupRatio: Number(form.warmupRatio),
        bf16: form.bf16,
      },
    })
    form.name = ''
    emit('jobCreated', res.job)
    selectWatchJob(res.job.id)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '启动训练失败'
  } finally {
    submitting.value = false
  }
}

function selectWatchJob(jobId: string) {
  stopPolling()
  watchedJobId.value = jobId
  logText.value = ''
  logOffset.value = 0
  if (!jobId) {
    watchedJob.value = null
    return
  }
  void pollOnce()
  pollTimer = window.setInterval(() => {
    void pollOnce()
  }, 2000)
}

async function pollOnce() {
  const id = watchedJobId.value
  if (!id) return
  try {
    const [jobRes, logRes] = await Promise.all([jobApi.get(id), jobApi.logs(id, logOffset.value)])
    watchedJob.value = jobRes.job
    if (logRes.content) {
      logText.value += logRes.content
      logOffset.value = logRes.nextOffset
      await nextTick()
      if (logPre.value) {
        logPre.value.scrollTop = logPre.value.scrollHeight
      }
    }
    if (
      jobRes.job.status !== 'running' &&
      jobRes.job.status !== 'queued' &&
      logRes.eof
    ) {
      stopPolling()
      emit('jobsChanged')
    }
  } catch {
    // 忽略单次轮询网络抖动
  }
}

async function handleStopWatched() {
  if (!watchedJob.value) return
  stopping.value = true
  try {
    await jobApi.stop(watchedJob.value.id)
    await pollOnce()
    emit('jobsChanged')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '停止任务失败'
  } finally {
    stopping.value = false
  }
}

function stopPolling() {
  if (pollTimer !== null) {
    window.clearInterval(pollTimer)
    pollTimer = null
  }
}

onUnmounted(stopPolling)
</script>

<template>
  <div class="workbench">
    <section class="panel form-panel">
      <div class="panel-head">
        <h2>新建微调训练</h2>
        <span class="badge badge-neutral">{{ form.stage.toUpperCase() }} · LoRA</span>
      </div>

      <form class="form-body" @submit.prevent="handleStart">
        <div>
          <label class="field-label" for="job-name">任务名称（可选）</label>
          <input
            id="job-name"
            v-model="form.name"
            class="input"
            placeholder="留空自动按模型与时间命名"
          />
        </div>

        <div class="grid-2">
          <div>
            <label class="field-label" for="job-model">底座模型</label>
            <select
              id="job-model"
              v-model="form.modelName"
              class="select"
              @change="onModelSelect"
            >
              <option value="" disabled>选择可用底座模型</option>
              <option v-for="m in readyModels" :key="m.name" :value="m.name">
                {{ m.name }}
              </option>
            </select>
          </div>
          <div>
            <label class="field-label" for="job-stage">训练模式</label>
            <select id="job-stage" v-model="form.stage" class="select" @change="onStageChange">
              <option value="sft">SFT（指令对话微调）</option>
              <option value="pt">PT（纯文本/源码增量预训练）</option>
            </select>
          </div>
        </div>

        <div v-if="form.stage === 'sft'">
          <label class="field-label" for="job-template">对话模板（可下拉选择或手输）</label>
          <input
            id="job-template"
            v-model="form.template"
            class="input mono"
            list="template-options"
            placeholder="例如 qwen3_5 / qwen3 / llama3"
          />
          <datalist id="template-options">
            <option value="qwen3_5" />
            <option value="qwen3_5_nothink" />
            <option value="qwen3" />
            <option value="qwen" />
            <option value="llama3" />
            <option value="deepseek" />
            <option value="mistral" />
            <option value="gemma" />
            <option value="default" />
          </datalist>
        </div>

        <div>
          <div class="label-row">
            <label class="field-label">
              训练数据集（支持多选同阶段联合训练 · 已选 {{ form.datasetIds.length }} 份，共
              {{ selectedDatasetSamples }} 条样本）
            </label>
            <div class="ds-quick-actions">
              <button
                v-if="datasets.length > 0"
                type="button"
                class="link-btn"
                @click="selectAllStageDatasets"
              >
                全选 {{ form.stage.toUpperCase() }}
              </button>
              <button
                v-if="form.datasetIds.length > 0"
                type="button"
                class="link-btn"
                @click="form.datasetIds = []"
              >
                清空
              </button>
              <button type="button" class="link-btn" @click="$emit('goDatasets')">
                AI 智能导入 / 合并
              </button>
            </div>
          </div>

          <div v-if="datasets.length === 0" class="ds-empty-hint">
            暂无数据集，请先在「我的数据集」上传、AI 导入或导入内置示例。
          </div>
          <div v-else class="ds-multi-list">
            <label
              v-for="ds in datasets"
              :key="ds.id"
              class="ds-multi-item"
              :class="{
                selected: form.datasetIds.includes(ds.id),
                disabled: isDatasetDisabled(ds),
              }"
            >
              <input
                type="checkbox"
                :checked="form.datasetIds.includes(ds.id)"
                :disabled="isDatasetDisabled(ds)"
                @change="toggleDataset(ds)"
              />
              <span class="ds-multi-name">{{ ds.name }}</span>
              <span class="badge badge-neutral mono">
                {{ ds.format === 'text' ? 'PT' : 'SFT/' + ds.format }}
              </span>
              <span class="ds-multi-cnt mono">{{ ds.sampleCount }} 条</span>
            </label>
          </div>
        </div>

        <div v-if="resumableJobs.length > 0">
          <label class="field-label" for="job-resume">
            接续已有 LoRA 继续训（选填：如先 PT 后 SFT）
          </label>
          <select id="job-resume" v-model="form.resumeJobId" class="select">
            <option value="">不接续（从原始底座重新微调）</option>
            <option v-for="rj in resumableJobs" :key="rj.id" :value="rj.id">
              接续：{{ rj.name }}（{{ rj.stage.toUpperCase() }} · {{ rj.datasetName }}）
            </option>
          </select>
        </div>

        <div class="grid-2">
          <div>
            <label class="field-label" for="hp-epochs">训练轮数（Epochs）</label>
            <input
              id="hp-epochs"
              v-model.number="form.numTrainEpochs"
              class="input mono"
              type="number"
              min="0.1"
              max="50"
              step="any"
            />
          </div>
          <div>
            <label class="field-label" for="hp-lr">学习率（Learning Rate）</label>
            <input
              id="hp-lr"
              v-model.number="form.learningRate"
              class="input mono"
              type="number"
              min="0.0000001"
              max="0.1"
              step="any"
              placeholder="例如 0.0001 或 5e-5"
            />
          </div>
        </div>

        <div class="grid-2">
          <div>
            <label class="field-label" for="hp-rank">LoRA 秩（Rank）</label>
            <select id="hp-rank" v-model.number="form.loraRank" class="select mono" @change="form.loraAlpha = form.loraRank * 2">
              <option :value="8">8（轻量风格）</option>
              <option :value="16">16（均衡推荐）</option>
              <option :value="32">32（强表达力）</option>
              <option :value="64">64（高容量）</option>
            </select>
          </div>
          <div>
            <label class="field-label" for="hp-quant">量化精度（QLoRA）</label>
            <select id="hp-quant" v-model.number="form.quantizationBit" class="select mono">
              <option :value="4">4-bit（24G 显卡推荐）</option>
              <option :value="8">8-bit</option>
              <option :value="0">不量化（BF16 全精度）</option>
            </select>
          </div>
        </div>

        <div>
          <button
            type="button"
            class="toggle-adv"
            @click="showAdvanced = !showAdvanced"
          >
            {{ showAdvanced ? '收起高阶参数' : '展开高阶参数（Batch / Cutoff / Alpha）' }}
          </button>

          <div v-if="showAdvanced" class="adv-grid">
            <div>
              <label class="field-label" for="hp-alpha">LoRA Alpha</label>
              <input id="hp-alpha" v-model.number="form.loraAlpha" class="input mono" type="number" min="8" max="512" />
            </div>
            <div>
              <label class="field-label" for="hp-cutoff">最大长度（Cutoff）</label>
              <input id="hp-cutoff" v-model.number="form.cutoffLen" class="input mono" type="number" min="128" max="32768" step="1" />
            </div>
            <div>
              <label class="field-label" for="hp-bs">单卡批大小</label>
              <input id="hp-bs" v-model.number="form.perDeviceBatchSize" class="input mono" type="number" min="1" max="32" />
            </div>
            <div>
              <label class="field-label" for="hp-ga">梯度累积步数</label>
              <input id="hp-ga" v-model.number="form.gradientAccumulation" class="input mono" type="number" min="1" max="64" />
            </div>
          </div>
        </div>

        <div v-if="errorMsg" class="alert-err">{{ errorMsg }}</div>

        <button
          type="submit"
          class="btn btn-primary launch-btn"
          :disabled="submitting || readyModels.length === 0 || datasets.length === 0"
        >
          {{ submitting ? '正在加入训练队列…' : '开始微调 / 加入排队' }}
        </button>
      </form>
    </section>

    <section class="panel monitor-panel">
      <div class="panel-head">
        <div>
          <h2>实时训练监视台</h2>
          <p v-if="watchedJob" class="sub-line mono">
            {{ watchedJob.name }} · {{ watchedJob.modelName }} · {{ watchedJob.datasetName }}
          </p>
        </div>
        <div class="monitor-actions">
          <select
            v-if="jobs.length > 0"
            class="select select-compact"
            :value="watchedJobId"
            @change="selectWatchJob(($event.target as HTMLSelectElement).value)"
          >
            <option v-for="j in jobs" :key="j.id" :value="j.id">
              {{ j.name }}（{{ jobStatusLabel(j.status) }}）
            </option>
          </select>
          <button
            v-if="watchedJob && (watchedJob.status === 'running' || watchedJob.status === 'queued')"
            type="button"
            class="btn btn-danger btn-sm"
            :disabled="stopping"
            @click="handleStopWatched"
          >
            {{ stopping ? '停止中…' : watchedJob.status === 'queued' ? '取消排队' : '停止训练' }}
          </button>
        </div>
      </div>

      <div v-if="watchedJob" class="metrics-strip">
        <div class="metric-item">
          <span class="metric-k">状态</span>
          <span class="badge" :class="jobStatusClass(watchedJob.status)">
            {{ jobStatusLabel(watchedJob.status) }}
          </span>
        </div>
        <div class="metric-item">
          <span class="metric-k">进度</span>
          <span class="metric-v mono">{{ watchedJob.progress.toFixed(1) }}%</span>
        </div>
        <div class="metric-item">
          <span class="metric-k">步数</span>
          <span class="metric-v mono">{{ watchedJob.currentStep }} / {{ watchedJob.totalSteps || '—' }}</span>
        </div>
        <div class="metric-item">
          <span class="metric-k">当前 Loss</span>
          <span class="metric-v mono">{{ watchedJob.currentLoss ? watchedJob.currentLoss.toFixed(4) : '—' }}</span>
        </div>
        <div class="metric-item">
          <span class="metric-k">开始时间</span>
          <span class="metric-v mono">{{ formatTime(watchedJob.startedAt || watchedJob.createdAt) }}</span>
        </div>
      </div>

      <div v-if="watchedJob" class="progress-bar">
        <div
          class="progress-fill"
          :class="watchedJob.status"
          :style="{ width: `${Math.max(2, Math.min(100, watchedJob.progress))}%` }"
        />
      </div>

      <div v-if="watchedJob?.errorMessage" class="alert-err" style="margin: 12px 18px 0">
        {{ watchedJob.errorMessage }}
      </div>

      <pre ref="logPre" class="console-log mono">{{
        watchedJob
          ? logText ||
            (watchedJob.status === 'queued'
              ? '当前任务正在队列中等待 GPU 空闲（重启不丢队列）；可继续提交新任务或在「训练任务」页管理队列。'
              : '等待训练进程输出日志…')
          : '暂无运行中的训练任务。在左侧选好底座模型与数据集，点击「开始微调 / 加入排队」后，这里会实时输出训练进度与 Loss 日志。'
      }}</pre>
    </section>
  </div>
</template>

<style scoped>
.workbench {
  display: grid;
  grid-template-columns: 400px 1fr;
  gap: 16px;
  align-items: start;
}

.form-panel {
  padding: 18px;
}

.monitor-panel {
  display: flex;
  flex-direction: column;
  min-height: 580px;
  overflow: hidden;
}

.panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}

.monitor-panel .panel-head {
  padding: 16px 18px 0;
  margin-bottom: 12px;
}

.panel-head h2 {
  margin: 0;
  font-size: 16px;
}

.sub-line {
  margin: 2px 0 0;
  font-size: 12px;
  color: var(--ink-muted);
}

.form-body {
  display: flex;
  flex-direction: column;
  gap: 13px;
}

.grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
}

.label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.link-btn {
  border: none;
  background: none;
  padding: 0;
  color: var(--accent);
  font-size: 12.5px;
  cursor: pointer;
}

.link-btn:hover {
  text-decoration: underline;
}

.toggle-adv {
  border: none;
  background: none;
  padding: 0;
  color: var(--ink-secondary);
  font-size: 12.5px;
  cursor: pointer;
}

.adv-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
  margin-top: 10px;
  padding: 12px;
  background: var(--bg-recessed);
  border-radius: var(--radius-sm);
}

.launch-btn {
  width: 100%;
  height: 40px;
  font-size: 14.5px;
}

.monitor-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.select-compact {
  height: 30px;
  width: auto;
  max-width: 240px;
  font-size: 12.5px;
}

.metrics-strip {
  display: flex;
  flex-wrap: wrap;
  gap: 18px;
  padding: 10px 18px;
  border-top: 1px solid var(--line-subtle);
  border-bottom: 1px solid var(--line-subtle);
  background: var(--bg-subtle);
}

.metric-item {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.metric-k {
  font-size: 11.5px;
  color: var(--ink-muted);
}

.metric-v {
  font-size: 13.5px;
  font-weight: 600;
}

.progress-bar {
  height: 4px;
  background: var(--bg-recessed);
}

.progress-fill {
  height: 100%;
  background: var(--accent);
  transition: width 0.3s ease;
}

.progress-fill.running,
.progress-fill.queued {
  background: var(--signal-run);
}

.progress-fill.failed {
  background: var(--signal-err);
}

.console-log {
  margin: 0;
  flex: 1;
  min-height: 400px;
  max-height: 560px;
  padding: 16px 18px;
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12.5px;
  line-height: 1.55;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}

.ds-quick-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}

.ds-empty-hint {
  padding: 10px 12px;
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
  font-size: 12.5px;
  color: var(--ink-secondary);
}

.ds-multi-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 196px;
  overflow-y: auto;
  padding: 8px;
  border: 1px solid var(--line-strong);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
}

.ds-multi-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 6px;
  border: 1px solid transparent;
  background: var(--bg-surface);
  font-size: 13px;
  cursor: pointer;
}

.ds-multi-item.selected {
  border-color: var(--accent-border);
  background: var(--accent-soft, rgba(37, 99, 235, 0.06));
}

.ds-multi-item.disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.ds-multi-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ds-multi-cnt {
  font-size: 12px;
  color: var(--ink-muted);
  flex-shrink: 0;
}

@media (max-width: 1080px) {
  .workbench {
    grid-template-columns: 1fr;
  }
}
</style>
