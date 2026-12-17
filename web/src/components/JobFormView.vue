<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { jobApi } from '@/api/endpoints'
import DatasetMultiSelect from '@/components/DatasetMultiSelect.vue'
import type { BaseModel, Dataset, TrainHyperparams, TrainJob } from '@/types/api'

/**
 * JobFormView 统一承载「新建训练任务」与「修改排队中任务配置」两类表单流程。
 * 提交成功后自动通知父组件刷新并返回「训练任务」列表。
 */
const props = defineProps<{
  models: BaseModel[]
  datasets: Dataset[]
  jobs: TrainJob[]
  editJob?: TrainJob | null
  preselectedModel?: string
  defaultHyperparams?: TrainHyperparams | null
}>()

const emit = defineEmits<{
  saved: [job: TrainJob]
  cancel: []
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
  perDeviceBatchSize: 1,
  gradientAccumulation: 8,
  cutoffLen: 2048,
  quantizationBit: 4,
  warmupRatio: 0.1,
  bf16: true,
})

const showAdvanced = ref(false)
const submitting = ref(false)
const errorMsg = ref('')
const userClearedDatasets = ref(false)
const initializedEditId = ref('')

const isEditMode = computed(() => Boolean(props.editJob))
const readyModels = computed(() => props.models.filter((m) => m.ready))

// 仅列出同底座、已成功完成的历史任务，供两阶段接续微调（如 PT -> SFT）
const resumableJobs = computed(() =>
  props.jobs.filter(
    (j) =>
      j.status === 'succeeded' &&
      j.modelName === form.modelName &&
      j.id !== props.editJob?.id,
  ),
)

function datasetStage(ds: Dataset): 'pt' | 'sft' {
  return ds.format === 'text' ? 'pt' : 'sft'
}

// 仅展示与当前训练模式匹配的数据集（PT 只显示纯文本，SFT 只显示对话/指令集）
const stageDatasets = computed(() =>
  props.datasets.filter((d) => datasetStage(d) === form.stage),
)

const selectedDatasets = computed(() =>
  stageDatasets.value.filter((d) => form.datasetIds.includes(d.id)),
)

const selectedDatasetSamples = computed(() =>
  selectedDatasets.value.reduce((acc, d) => acc + d.sampleCount, 0),
)

function applyHyperparams(hp: TrainHyperparams) {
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
}

function hydrateFromEditJob(job: TrainJob) {
  initializedEditId.value = job.id
  errorMsg.value = ''
  userClearedDatasets.value = false
  form.name = job.name
  form.modelName = job.modelName
  form.stage = job.stage === 'pt' ? 'pt' : 'sft'
  form.template = job.template || 'qwen3'
  form.resumeJobId = job.resumeJobId || ''
  form.datasetIds =
    job.datasetIds && job.datasetIds.length > 0
      ? [...job.datasetIds]
      : job.datasetId
        ? [job.datasetId]
        : []
  applyHyperparams(job.hyperparams)

  const def = props.defaultHyperparams
  if (def) {
    showAdvanced.value =
      job.hyperparams.loraAlpha !== job.hyperparams.loraRank * 2 ||
      job.hyperparams.cutoffLen !== def.cutoffLen ||
      job.hyperparams.perDeviceBatchSize !== def.perDeviceBatchSize ||
      job.hyperparams.gradientAccumulation !== def.gradientAccumulation
  }
}

function resetForCreate() {
  initializedEditId.value = ''
  errorMsg.value = ''
  userClearedDatasets.value = false
  form.name = ''
  form.resumeJobId = ''
  showAdvanced.value = false

  if (props.defaultHyperparams) {
    applyHyperparams(props.defaultHyperparams)
  }

  if (props.preselectedModel) {
    form.modelName = props.preselectedModel
    const found = props.models.find((m) => m.name === props.preselectedModel)
    if (found) form.template = found.recommendedTemplate
  } else if (props.models.length > 0) {
    const first = props.models.find((m) => m.ready) || props.models[0]
    form.modelName = first.name
    form.template = first.recommendedTemplate
  }

  if (props.datasets.length > 0) {
    const sameStageFirst = props.datasets.find((d) => datasetStage(d) === form.stage)
    if (sameStageFirst) {
      form.datasetIds = [sameStageFirst.id]
    } else {
      form.stage = datasetStage(props.datasets[0])
      form.datasetIds = [props.datasets[0].id]
    }
  } else {
    form.datasetIds = []
  }
}

function onDatasetSelectionUpdate(ids: string[]) {
  form.datasetIds = ids
  userClearedDatasets.value = ids.length === 0
}

function onStageChange() {
  userClearedDatasets.value = false
  const matched = stageDatasets.value.filter((d) => form.datasetIds.includes(d.id))
  if (matched.length > 0) {
    form.datasetIds = matched.map((d) => d.id)
  } else if (stageDatasets.value.length > 0) {
    form.datasetIds = [stageDatasets.value[0].id]
  } else {
    form.datasetIds = []
  }
}

function onModelSelect() {
  const found = props.models.find((m) => m.name === form.modelName)
  if (found) {
    form.template = found.recommendedTemplate
  }
  if (form.resumeJobId && !resumableJobs.value.some((j) => j.id === form.resumeJobId)) {
    form.resumeJobId = ''
  }
}

watch(
  () => props.editJob,
  (job) => {
    if (job) {
      if (initializedEditId.value !== job.id) {
        hydrateFromEditJob(job)
      }
    } else {
      resetForCreate()
    }
  },
  { immediate: true },
)

watch(
  () => props.preselectedModel,
  (val) => {
    if (isEditMode.value || !val) return
    form.modelName = val
    const found = props.models.find((m) => m.name === val)
    if (found) form.template = found.recommendedTemplate
  },
  { immediate: true },
)

watch(
  () => props.models,
  (list) => {
    if (isEditMode.value) return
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
    if (list.length === 0) return
    const validSameStage = new Set(
      list.filter((d) => datasetStage(d) === form.stage).map((d) => d.id),
    )
    form.datasetIds = form.datasetIds.filter((id) => validSameStage.has(id))
    if (!isEditMode.value && form.datasetIds.length === 0 && !userClearedDatasets.value) {
      const sameStageFirst = list.find((d) => datasetStage(d) === form.stage)
      if (sameStageFirst) {
        form.datasetIds = [sameStageFirst.id]
      } else {
        form.stage = datasetStage(list[0])
        form.datasetIds = [list[0].id]
      }
    }
  },
  { immediate: true },
)

watch(
  () => props.defaultHyperparams,
  (hp) => {
    if (isEditMode.value || !hp) return
    applyHyperparams(hp)
  },
  { immediate: true },
)

async function handleSubmit() {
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

  const payload = {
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
  }

  submitting.value = true
  try {
    const res = props.editJob
      ? await jobApi.update(props.editJob.id, payload)
      : await jobApi.create(payload)
    emit('saved', res.job)
  } catch (err) {
    errorMsg.value =
      err instanceof Error
        ? err.message
        : props.editJob
          ? '保存排队任务配置失败'
          : '启动训练失败'
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="job-form-page">
    <section class="panel form-card">
      <div class="panel-head">
        <div class="head-left">
          <button type="button" class="btn btn-sm" :disabled="submitting" @click="emit('cancel')">
            ← 返回任务列表
          </button>
          <div>
            <h2>{{ isEditMode ? `修改排队任务配置` : '新建训练任务' }}</h2>
            <p class="desc">
              {{
                isEditMode
                  ? '排队中尚未开始执行的任务可随时调整模型、数据集与超参数，保存后按最新配置顺序执行。'
                  : '配置好模型、数据集与超参数后点击开始训练，GPU 空闲将立即启动，忙碌时自动加入持久化队列。'
              }}
            </p>
          </div>
        </div>
        <span class="badge badge-neutral">{{ form.stage.toUpperCase() }} · LoRA</span>
      </div>

      <form class="form-body" @submit.prevent="handleSubmit">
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
          <div class="label-row ds-label-row">
            <label class="field-label ds-label-text">
              训练数据集（{{ form.stage.toUpperCase() }} · 已选 {{ form.datasetIds.length }} 份，共
              {{ selectedDatasetSamples }} 条）
            </label>
            <button type="button" class="link-btn nowrap" @click="emit('goDatasets')">
              AI 智能导入 / 合并
            </button>
          </div>

          <DatasetMultiSelect
            :datasets="stageDatasets"
            :model-value="form.datasetIds"
            :stage="form.stage"
            @update:model-value="onDatasetSelectionUpdate"
          />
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
            <select
              id="hp-rank"
              v-model.number="form.loraRank"
              class="select mono"
              @change="form.loraAlpha = form.loraRank * 2"
            >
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
              <input
                id="hp-alpha"
                v-model.number="form.loraAlpha"
                class="input mono"
                type="number"
                min="8"
                max="512"
              />
            </div>
            <div>
              <label class="field-label" for="hp-cutoff">最大长度（Cutoff）</label>
              <input
                id="hp-cutoff"
                v-model.number="form.cutoffLen"
                class="input mono"
                type="number"
                min="128"
                max="32768"
                step="1"
              />
            </div>
            <div>
              <label class="field-label" for="hp-bs">单卡批大小</label>
              <input
                id="hp-bs"
                v-model.number="form.perDeviceBatchSize"
                class="input mono"
                type="number"
                min="1"
                max="32"
              />
            </div>
            <div>
              <label class="field-label" for="hp-ga">梯度累积步数</label>
              <input
                id="hp-ga"
                v-model.number="form.gradientAccumulation"
                class="input mono"
                type="number"
                min="1"
                max="64"
              />
            </div>
          </div>
        </div>

        <div v-if="errorMsg" class="alert-err">{{ errorMsg }}</div>

        <div class="form-footer">
          <button type="button" class="btn" :disabled="submitting" @click="emit('cancel')">
            取消
          </button>
          <button
            type="submit"
            class="btn btn-primary submit-btn"
            :class="{ 'is-loading': submitting }"
            :disabled="
              submitting ||
              readyModels.length === 0 ||
              stageDatasets.length === 0 ||
              form.datasetIds.length === 0
            "
          >
            <span v-if="submitting" class="btn-spinner" aria-hidden="true" />
            {{
              submitting
                ? isEditMode
                  ? '正在保存配置…'
                  : '正在提交训练任务…'
                : isEditMode
                  ? '保存任务配置'
                  : '开始训练 / 加入排队'
            }}
          </button>
        </div>
      </form>
    </section>
  </div>
</template>

<style scoped>
.job-form-page {
  max-width: 820px;
  margin: 0 auto;
}

.form-card {
  padding: 22px 24px;
}

.panel-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding-bottom: 16px;
  margin-bottom: 18px;
  border-bottom: 1px solid var(--line-subtle);
  flex-wrap: wrap;
}

.head-left {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  flex-wrap: wrap;
  flex: 1;
  min-width: 0;
}

.panel-head h2 {
  margin: 0;
  font-size: 17px;
  font-weight: 700;
}

.desc {
  margin: 4px 0 0;
  font-size: 13px;
  color: var(--ink-secondary);
}

.form-body {
  display: flex;
  flex-direction: column;
  gap: 15px;
}

.grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 14px;
}

.label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 5px;
}

.ds-label-row {
  flex-wrap: nowrap;
}

.ds-label-text {
  margin: 0;
  min-width: 0;
}

.link-btn {
  border: none;
  background: transparent;
  padding: 0;
  font-size: 12.5px;
  color: var(--accent);
  cursor: pointer;
}

.link-btn:hover {
  text-decoration: underline;
}

.nowrap {
  white-space: nowrap;
  flex-shrink: 0;
}

.toggle-adv {
  border: none;
  background: transparent;
  padding: 0;
  color: var(--accent);
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
}

.toggle-adv:hover {
  text-decoration: underline;
}

.adv-grid {
  margin-top: 10px;
  padding: 12px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--line-subtle);
  background: var(--bg-subtle);
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.form-footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 10px;
  padding-top: 12px;
  border-top: 1px solid var(--line-subtle);
}

.submit-btn {
  min-width: 170px;
}

@media (max-width: 680px) {
  .grid-2,
  .adv-grid {
    grid-template-columns: 1fr;
  }
}
</style>
