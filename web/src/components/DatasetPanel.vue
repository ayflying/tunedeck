<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { datasetApi } from '@/api/endpoints'
import { formatBytes, formatTime } from '@/api/http'
import AiConfigCard from '@/components/AiConfigCard.vue'
import AppModal from '@/components/AppModal.vue'
import DistillWizard from '@/components/DistillWizard.vue'
import SmartImportPanel from '@/components/SmartImportPanel.vue'
import type { Dataset } from '@/types/api'

const props = defineProps<{
  datasets: Dataset[]
  isAdmin: boolean
}>()

const emit = defineEmits<{
  changed: []
}>()

const name = ref('')
const selectedFile = ref<File | null>(null)
const uploading = ref(false)
const importing = ref(false)
const merging = ref(false)
const exportingId = ref('')
const deletingId = ref('')
const showDirectUpload = ref(false)
const message = ref('')
const errorMsg = ref('')
const previewDataset = ref<Dataset | null>(null)

// 蒸馏可以混合不同阶段的资料，合并仍要求同阶段。
const distillSources = ref<Dataset[]>([])
const selectedIds = ref<string[]>([])
const mergeName = ref('')
const mergeDeduplicate = ref(true)
const mergeDeleteSources = ref(false)

const selectedDatasets = computed(() =>
  props.datasets.filter((d) => selectedIds.value.includes(d.id)),
)

const mixedStages = computed(() => new Set(selectedDatasets.value.map(d => d.format === 'text')).size > 1)

const selectedTotalSamples = computed(() =>
  selectedDatasets.value.reduce((acc, d) => acc + d.sampleCount, 0),
)

watch(
  () => props.datasets,
  (list) => {
    const valid = new Set(list.map((d) => d.id))
    selectedIds.value = selectedIds.value.filter((id) => valid.has(id))
  },
)

function toggleSelect(ds: Dataset) {
  const idx = selectedIds.value.indexOf(ds.id)
  if (idx >= 0) {
    selectedIds.value.splice(idx, 1)
  } else {
    selectedIds.value.push(ds.id)
  }
}

function clearSelection() {
  selectedIds.value = []
  mergeName.value = ''
  mergeDeleteSources.value = false
}

async function handleMerge() {
  if (selectedIds.value.length < 2 || mixedStages.value) {
    errorMsg.value = '请至少勾选 2 个同阶段数据集后再合并'
    return
  }
  if (
    mergeDeleteSources.value &&
    !window.confirm(`确认合并所选 ${selectedIds.value.length} 份数据集并在成功后删除原零碎数据集吗？`)
  ) {
    return
  }
  merging.value = true
  errorMsg.value = ''
  message.value = ''
  try {
    const res = await datasetApi.merge({
      name: mergeName.value.trim(),
      datasetIds: [...selectedIds.value],
      deduplicate: mergeDeduplicate.value,
      deleteSources: mergeDeleteSources.value,
    })
    const dedupHint =
      res.removedDuplicates && res.removedDuplicates > 0
        ? `，已自动去重 ${res.removedDuplicates} 条`
        : ''
    message.value = `已合并生成数据集「${res.dataset.name}」（共 ${res.dataset.sampleCount} 条 · ${res.dataset.format}${dedupHint}）。`
    clearSelection()
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '合并数据集失败'
  } finally {
    merging.value = false
  }
}

async function handleExport(ds: Dataset) {
  errorMsg.value = ''
  exportingId.value = ds.id
  try {
    const safe = ds.name.replace(/[\\/:*?"<>|]+/g, '_').trim() || ds.id
    await datasetApi.download(ds.id, `${safe}.jsonl`)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '导出数据集失败'
  } finally {
    exportingId.value = ''
  }
}

function onFileChange(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0] || null
  selectedFile.value = file
  if (file && !name.value) {
    name.value = file.name.replace(/\.(jsonl|json)$/i, '')
  }
}

async function handleUpload() {
  if (!selectedFile.value) return
  uploading.value = true
  errorMsg.value = ''
  message.value = ''
  try {
    await datasetApi.upload(name.value, selectedFile.value)
    name.value = ''
    selectedFile.value = null
    message.value = '数据集已上传并校验通过（仅当前账号可见）。'
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '上传失败'
  } finally {
    uploading.value = false
  }
}

async function handleImportSample() {
  importing.value = true
  errorMsg.value = ''
  message.value = ''
  try {
    await datasetApi.importSample()
    message.value = '已导入内置示例数据集到你的私有空间。'
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '导入示例失败'
  } finally {
    importing.value = false
  }
}

async function handleDelete(ds: Dataset) {
  if (!window.confirm(`确认删除数据集「${ds.name}」吗？磁盘文件会一并删除。`)) return
  errorMsg.value = ''
  deletingId.value = ds.id
  try {
    await datasetApi.remove(ds.id)
    if (previewDataset.value?.id === ds.id) previewDataset.value = null
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '删除失败'
  } finally {
    deletingId.value = ''
  }
}

function parsePreview(raw: string): unknown[] {
  try {
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed : []
  } catch {
    return []
  }
}

function formatStageHint(format: string): string {
  return format === 'text' ? 'PT 增量预训练' : 'SFT 指令微调'
}
</script>

<template>
  <div class="stack">
    <AiConfigCard :is-admin="props.isAdmin" />

    <SmartImportPanel @imported="emit('changed')" />

    <section class="panel section-box">
      <div class="section-head">
        <div>
          <h2>我的数据集（{{ datasets.length }}）</h2>
          <p class="desc">
            数据仅当前账号可见。勾选 1–12 份资料可进行项目知识蒸馏；同阶段数据集还可合并。
          </p>
        </div>
        <div class="head-actions">
          <button type="button" class="btn btn-sm" @click="showDirectUpload = !showDirectUpload">
            {{ showDirectUpload ? '收起直传 JSONL' : '直接上传标准 JSONL' }}
          </button>
          <button
            type="button"
            class="btn btn-sm"
            :class="{ 'is-loading': importing }"
            :disabled="importing"
            @click="handleImportSample"
          >
            <span v-if="importing" class="btn-spinner" aria-hidden="true" />
            {{ importing ? '导入中…' : '一键导入内置示例' }}
          </button>
        </div>
      </div>

      <form v-if="showDirectUpload" class="upload-row" @submit.prevent="handleUpload">
        <div class="col-name">
          <label class="field-label" for="ds-name">数据集名称</label>
          <input id="ds-name" v-model="name" class="input" placeholder="例如：中文对话微调集 v1" />
        </div>
        <div class="col-file">
          <label class="field-label" for="ds-file">选择文件（messages / alpaca / text 格式 JSONL）</label>
          <input
            id="ds-file"
            class="input file-input"
            type="file"
            accept=".jsonl,.json,application/json"
            @change="onFileChange"
          />
        </div>
        <div class="col-action">
          <button
            type="submit"
            class="btn btn-primary"
            :class="{ 'is-loading': uploading }"
            :disabled="!selectedFile || uploading"
          >
            <span v-if="uploading" class="btn-spinner" aria-hidden="true" />
            {{ uploading ? '校验上传中…' : '上传并校验' }}
          </button>
        </div>
      </form>

      <div v-if="errorMsg" class="alert-err" style="margin-bottom: 12px">{{ errorMsg }}</div>
      <div v-if="message" class="alert-info" style="margin-bottom: 12px">{{ message }}</div>

      <div v-if="selectedIds.length > 0" class="merge-bar">
        <div class="merge-summary">
          <strong>已勾选 {{ selectedIds.length }} 份数据集，合计 {{ selectedTotalSamples }} 条样本</strong>
          <span v-if="mixedStages" class="sub-file">PT 和 SFT 可混合蒸馏，不可合并。</span>
          <span v-if="selectedIds.length > 12" class="sub-file">每次蒸馏最多选 12 份。</span>
          <button type="button" class="btn btn-primary btn-sm" :disabled="merging || selectedIds.length > 12"
            @click="distillSources = [...selectedDatasets]">项目知识蒸馏</button>
          <button type="button" class="btn btn-sm" :disabled="merging" @click="clearSelection">取消勾选</button>
        </div>
        <div v-if="!mixedStages && selectedIds.length >= 2" class="merge-controls">
          <input
            v-model="mergeName"
            class="input merge-name-input"
            placeholder="新数据集名称（留空自动命名）"
          />
          <label
            class="check-opt"
            title="按原文切片指纹与样本内容自动去重：同一段原文即使被 AI 多次润色为不同问答，也能识别并按最新数据集优先保留"
          >
            <input v-model="mergeDeduplicate" type="checkbox" />
            <span>按原文指纹与内容去重</span>
          </label>
          <label class="check-opt">
            <input v-model="mergeDeleteSources" type="checkbox" />
            <span>合并后删除原数据集</span>
          </label>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            :class="{ 'is-loading': merging }"
            :disabled="selectedIds.length < 2 || merging"
            @click="handleMerge"
          >
            <span v-if="merging" class="btn-spinner" aria-hidden="true" />
            {{ merging ? '合并中…' : `合并所选（${selectedIds.length}）` }}
          </button>
        </div>
      </div>

      <div v-if="datasets.length === 0" class="empty-box">
        还没有数据集。你可以在上方直接上传源码/文档/链接让 AI 自动整理，或点击右上角「一键导入内置示例」立即体验训练。
      </div>

      <div v-else class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th style="width: 38px">选</th>
              <th>名称</th>
              <th>适用模式 / 格式</th>
              <th>样本条数</th>
              <th>体积</th>
              <th>上传时间</th>
              <th style="width: 220px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="ds in datasets"
              :key="ds.id"
            >
              <td>
                <input
                  type="checkbox"
                  :checked="selectedIds.includes(ds.id)"
                  :disabled="merging"
                  :aria-label="`勾选数据集 ${ds.name}`"
                  title="勾选参与项目知识蒸馏或同阶段合并"
                  @change="toggleSelect(ds)"
                />
              </td>
              <td>
                <strong>{{ ds.name }}</strong>
                <div class="sub-file mono">{{ ds.filename }}</div>
              </td>
              <td>
                <div class="fmt-cell">
                  <span
                    class="badge"
                    :class="ds.format === 'text' ? 'badge-running' : 'badge-succeeded'"
                  >
                    {{ formatStageHint(ds.format) }}
                  </span>
                  <span class="badge badge-neutral mono">{{ ds.format }}</span>
                </div>
              </td>
              <td class="mono">{{ ds.sampleCount }}</td>
              <td class="mono">{{ formatBytes(ds.sizeBytes) }}</td>
              <td class="mono">{{ formatTime(ds.createdAt) }}</td>
              <td>
                <div class="row-actions">
                  <button type="button" class="btn btn-sm" @click="previewDataset = ds">预览</button>
                  <button
                    type="button"
                    class="btn btn-sm"
                    :class="{ 'is-loading': exportingId === ds.id }"
                    :disabled="exportingId === ds.id"
                    @click="handleExport(ds)"
                  >
                    <span v-if="exportingId === ds.id" class="btn-spinner" aria-hidden="true" />
                    {{ exportingId === ds.id ? '导出中…' : '导出' }}
                  </button>
                  <button
                    type="button"
                    class="btn btn-danger btn-sm"
                    :class="{ 'is-loading': deletingId === ds.id }"
                    :disabled="deletingId === ds.id"
                    @click="handleDelete(ds)"
                  >
                    <span v-if="deletingId === ds.id" class="btn-spinner" aria-hidden="true" />
                    {{ deletingId === ds.id ? '删除中…' : '删除' }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <DistillWizard v-if="distillSources.length" :datasets="distillSources"
      @close="distillSources = []" @saved="emit('changed')" />
    <AppModal
      :open="Boolean(previewDataset)"
      :title="previewDataset ? `样本预览：${previewDataset.name}（前 3 条）` : ''"
      :subtitle="
        previewDataset
          ? `${previewDataset.filename} · ${previewDataset.sampleCount} 条 · ${formatBytes(previewDataset.sizeBytes)}`
          : ''
      "
      @close="previewDataset = null"
    >
      <template v-if="previewDataset" #title-extra>
        <span
          class="badge"
          :class="previewDataset.format === 'text' ? 'badge-running' : 'badge-succeeded'"
        >
          {{ formatStageHint(previewDataset.format) }}
        </span>
        <span class="badge badge-neutral mono">{{ previewDataset.format }}</span>
      </template>

      <template v-if="previewDataset" #actions>
        <button
          type="button"
          class="btn btn-sm"
          :class="{ 'is-loading': exportingId === previewDataset.id }"
          :disabled="exportingId === previewDataset.id"
          @click="handleExport(previewDataset)"
        >
          <span v-if="exportingId === previewDataset.id" class="btn-spinner" aria-hidden="true" />
          {{ exportingId === previewDataset.id ? '导出中…' : '导出 JSONL' }}
        </button>
      </template>

      <pre v-if="previewDataset" class="preview-code mono">{{
        JSON.stringify(parsePreview(previewDataset.previewJson), null, 2)
      }}</pre>
    </AppModal>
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
  flex-wrap: wrap;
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

.head-actions {
  display: flex;
  gap: 8px;
}

.upload-row {
  display: grid;
  grid-template-columns: 1fr 1.2fr auto;
  gap: 12px;
  align-items: end;
  padding: 12px;
  margin-bottom: 14px;
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  border: 1px solid var(--line-subtle);
}

.file-input {
  padding-top: 6px;
}

.sub-file {
  font-size: 12px;
  color: var(--ink-muted);
}

.fmt-cell {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.row-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
}

.row-actions .btn {
  white-space: nowrap;
  flex-shrink: 0;
}

.merge-bar {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px 14px;
  margin-bottom: 14px;
  border: 1px solid var(--accent-border);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
}

.merge-summary {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 13px;
}

.merge-controls {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}

.merge-name-input {
  width: 240px;
  max-width: 100%;
}

.check-opt {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  color: var(--ink-secondary);
  cursor: pointer;
}

.empty-box {
  padding: 26px;
  text-align: center;
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
  color: var(--ink-secondary);
}

.preview-code {
  margin: 0;
  padding: 14px;
  border-radius: var(--radius-sm);
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12.5px;
  overflow: auto;
  max-height: 62vh;
  white-space: pre-wrap;
  word-break: break-word;
}

@media (max-width: 760px) {
  .upload-row {
    grid-template-columns: 1fr;
  }
}
</style>
