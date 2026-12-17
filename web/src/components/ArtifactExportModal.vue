<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { exportApi, jobApi } from '@/api/endpoints'
import { formatTime } from '@/api/http'
import AppModal from '@/components/AppModal.vue'
import type {
  ExportFormat,
  ExportQuantization,
  MergeMethod,
  ModelExport,
  TrainJob,
} from '@/types/api'

/**
 * ArtifactExportModal 统一承载「单个 LoRA 导出」与「多 LoRA 合并导出」选项弹框。
 * - 单选 LoRA 时：支持导出为 GGUF、HuggingFace 完整模型，或直接打包下载 LoRA ZIP；
 * - 多选同底座 LoRA 时：支持配置各 LoRA 权重、融合算法（TIES / DARE-TIES / Linear）与导出格式。
 */
const props = defineProps<{
  open: boolean
  jobs: TrainJob[]
  hasRunningExport: boolean
}>()

const emit = defineEmits<{
  close: []
  created: [exp: ModelExport]
  downloadedZip: []
}>()

type ModalExportTarget = 'gguf' | 'hf' | 'lora_zip'

const exportName = ref('')
const weightsMap = ref<Record<string, number>>({})
const mergeMethod = ref<MergeMethod>('ties')
const targetFormat = ref<ModalExportTarget>('gguf')
const quantization = ref<ExportQuantization>('q4_k_m')
const keepMergedHf = ref(false)
const submitting = ref(false)
const errorMsg = ref('')

const isMulti = computed(() => props.jobs.length > 1)
const baseModelName = computed(() => props.jobs[0]?.modelName || '')

watch(
  () => [props.open, props.jobs] as const,
  ([visible, list]) => {
    if (!visible) return
    errorMsg.value = ''
    exportName.value = ''
    if (list.length > 1 && targetFormat.value === 'lora_zip') {
      targetFormat.value = 'gguf'
    }
    const nextWeights: Record<string, number> = {}
    for (const j of list) {
      nextWeights[j.id] = weightsMap.value[j.id] ?? 1.0
    }
    weightsMap.value = nextWeights
  },
  { immediate: true },
)

async function handleSubmit() {
  if (props.jobs.length === 0) return
  errorMsg.value = ''
  submitting.value = true
  try {
    // 单选且选择直接下载 LoRA 权重包（ZIP）
    if (!isMulti.value && targetFormat.value === 'lora_zip') {
      const job = props.jobs[0]
      const safe = job.name.replace(/[\\/:*?"<>|]+/g, '_').trim() || job.id
      await jobApi.downloadArchive(job.id, `${safe}-lora.zip`)
      emit('downloadedZip')
      emit('close')
      return
    }

    const sources = props.jobs.map((job) => ({
      jobId: job.id,
      weight: Number(weightsMap.value[job.id]) > 0 ? Number(weightsMap.value[job.id]) : 1.0,
    }))
    const format: ExportFormat = targetFormat.value === 'hf' ? 'hf' : 'gguf'
    const res = await exportApi.create({
      name: exportName.value.trim(),
      sources,
      mergeMethod: sources.length > 1 ? mergeMethod.value : 'single',
      exportFormat: format,
      quantization: quantization.value,
      keepMergedHf: format === 'gguf' ? keepMergedHf.value : true,
    })
    emit('created', res.export)
    emit('close')
  } catch (err) {
    errorMsg.value =
      err instanceof Error
        ? err.message
        : targetFormat.value === 'lora_zip'
          ? '打包下载 LoRA 失败'
          : '创建融合导出任务失败'
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <AppModal
    :open="open"
    :title="isMulti ? `合并并导出模型（已选 ${jobs.length} 个 LoRA）` : '导出模型产物'"
    :subtitle="baseModelName ? `底座模型：${baseModelName}（全流程独立子进程执行，不占用 GPU 显存）` : ''"
    max-width="760px"
    @close="emit('close')"
  >
    <div v-if="errorMsg" class="alert-err" style="margin-bottom: 14px">{{ errorMsg }}</div>

    <div v-if="hasRunningExport && targetFormat !== 'lora_zip'" class="alert-info" style="margin-bottom: 14px">
      当前已有融合导出任务正在执行，请等待完成后再发起新的 GGUF / HF 融合导出（LoRA ZIP 打包可随时下载）。
    </div>

    <form class="modal-form" @submit.prevent="handleSubmit">
      <!-- 已选来源 LoRA 列表 -->
      <div>
        <div class="section-label">
          <span>参与导出的 LoRA 产物（{{ jobs.length }}）</span>
          <span v-if="isMulti" class="sub">权重默认 1.0；如两个风格各取一半可填 0.6 与 0.4</span>
        </div>
        <div class="source-list">
          <div v-for="job in jobs" :key="job.id" class="source-row">
            <div class="source-meta">
              <div class="source-title">
                <strong>{{ job.name }}</strong>
                <span class="badge badge-neutral mono">{{ job.stage === 'pt' ? 'PT' : 'SFT' }}</span>
                <span v-if="job.currentLoss" class="sub mono">loss {{ job.currentLoss.toFixed(4) }}</span>
              </div>
              <div class="sub">{{ job.datasetName }} · {{ formatTime(job.createdAt) }}</div>
            </div>
            <div v-if="isMulti" class="weight-box">
              <span class="sub">权重</span>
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
          </div>
        </div>
      </div>

      <!-- 导出格式选择 -->
      <div class="grid-2">
        <div>
          <label class="field-label" for="modal-exp-format">导出目标格式</label>
          <select id="modal-exp-format" v-model="targetFormat" class="select" :disabled="submitting">
            <option value="gguf">GGUF（Ollama / llama.cpp 直接运行，自动生成 Modelfile）</option>
            <option value="hf">HuggingFace 完整模型（safetensors，适合 vLLM / 二次微调）</option>
            <option v-if="!isMulti" value="lora_zip">LoRA 权重包（直接打包下载 ZIP）</option>
          </select>
        </div>

        <div v-if="targetFormat !== 'lora_zip'">
          <label class="field-label" for="modal-exp-name">导出产物名称（可选）</label>
          <input
            id="modal-exp-name"
            v-model="exportName"
            type="text"
            class="input"
            placeholder="留空自动按底座与时间命名"
            :disabled="submitting"
          />
        </div>
      </div>

      <!-- 多 LoRA 算法 / GGUF 量化精度 -->
      <div v-if="targetFormat !== 'lora_zip'" class="grid-2">
        <div v-if="isMulti">
          <label class="field-label" for="modal-exp-method">多 LoRA 融合算法</label>
          <select id="modal-exp-method" v-model="mergeMethod" class="select" :disabled="submitting">
            <option value="ties">TIES（冲突参数消歧，多技能融合推荐）</option>
            <option value="dare_ties">DARE-TIES（随机剪枝去冗余，防复读崩坏）</option>
            <option value="linear">Linear（经典线性加权平均）</option>
          </select>
        </div>

        <div v-if="targetFormat === 'gguf'">
          <label class="field-label" for="modal-exp-quant">GGUF 量化精度</label>
          <select id="modal-exp-quant" v-model="quantization" class="select" :disabled="submitting">
            <option value="q4_k_m">Q4_K_M（4-bit 均衡推荐，8B 约 4.9GB，速度最快）</option>
            <option value="q5_k_m">Q5_K_M（5-bit 高质量，8B 约 5.7GB）</option>
            <option value="q8_0">Q8_0（8-bit 准无损，8B 约 8.5GB）</option>
            <option value="f16">F16（16-bit 原始半精度，8B 约 16GB）</option>
          </select>
        </div>
      </div>

      <label v-if="targetFormat === 'gguf'" class="checkbox-row">
        <input v-model="keepMergedHf" type="checkbox" :disabled="submitting" />
        <span>同时保留合并后的 HuggingFace safetensors 权重（不勾选则转完 GGUF 自动清理，节省约 16GB 磁盘）</span>
      </label>

      <div class="modal-footer">
        <button type="button" class="btn btn-sm" :disabled="submitting" @click="emit('close')">
          取消
        </button>
        <button
          type="submit"
          class="btn btn-primary btn-sm"
          :class="{ 'is-loading': submitting }"
          :disabled="submitting || jobs.length === 0 || (hasRunningExport && targetFormat !== 'lora_zip')"
        >
          <span v-if="submitting" class="btn-spinner" aria-hidden="true" />
          {{
            submitting
              ? targetFormat === 'lora_zip'
                ? '打包下载中…'
                : '提交中…'
              : targetFormat === 'lora_zip'
                ? '立即打包下载 ZIP'
                : isMulti
                  ? '开始合并导出'
                  : '开始融合导出'
          }}
        </button>
      </div>
    </form>
  </AppModal>
</template>

<style scoped>
.modal-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.section-label {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 8px;
  font-size: 13px;
  font-weight: 600;
  color: var(--ink-secondary);
}

.sub {
  font-size: 12px;
  font-weight: 400;
  color: var(--ink-muted);
}

.source-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 200px;
  overflow-y: auto;
}

.source-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 9px 12px;
  border: 1px solid var(--line-subtle);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
}

.source-meta {
  min-width: 0;
}

.source-title {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.weight-box {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.weight-input {
  width: 78px;
  height: 30px;
}

.grid-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.checkbox-row {
  display: inline-flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12.5px;
  color: var(--ink-secondary);
  cursor: pointer;
}

.modal-footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px solid var(--line-subtle);
}

@media (max-width: 640px) {
  .grid-2 {
    grid-template-columns: 1fr;
  }
}
</style>
