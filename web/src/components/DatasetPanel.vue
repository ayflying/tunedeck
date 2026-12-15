<script setup lang="ts">
import { ref } from 'vue'
import { datasetApi } from '@/api/endpoints'
import { formatBytes, formatTime } from '@/api/http'
import AiConfigCard from '@/components/AiConfigCard.vue'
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
const showDirectUpload = ref(false)
const message = ref('')
const errorMsg = ref('')
const previewDataset = ref<Dataset | null>(null)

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
  try {
    await datasetApi.remove(ds.id)
    if (previewDataset.value?.id === ds.id) previewDataset.value = null
    emit('changed')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '删除失败'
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
            严格按当前账号隔离存储；已有标准 <code>.jsonl</code> / <code>.json</code> 也可直接上传或导入内置示例。
          </p>
        </div>
        <div class="head-actions">
          <button type="button" class="btn btn-sm" @click="showDirectUpload = !showDirectUpload">
            {{ showDirectUpload ? '收起直传 JSONL' : '直接上传标准 JSONL' }}
          </button>
          <button type="button" class="btn btn-sm" :disabled="importing" @click="handleImportSample">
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
          <button type="submit" class="btn btn-primary" :disabled="!selectedFile || uploading">
            {{ uploading ? '校验上传中…' : '上传并校验' }}
          </button>
        </div>
      </form>

      <div v-if="errorMsg" class="alert-err" style="margin-bottom: 12px">{{ errorMsg }}</div>
      <div v-if="message" class="alert-info" style="margin-bottom: 12px">{{ message }}</div>

      <div v-if="datasets.length === 0" class="empty-box">
        还没有数据集。你可以在上方直接上传源码/文档/链接让 AI 自动整理，或点击右上角「一键导入内置示例」立即体验训练。
      </div>

      <div v-else class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>名称</th>
              <th>适用模式 / 格式</th>
              <th>样本条数</th>
              <th>体积</th>
              <th>上传时间</th>
              <th style="width: 160px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="ds in datasets" :key="ds.id">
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
                  <button type="button" class="btn btn-danger btn-sm" @click="handleDelete(ds)">
                    删除
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section v-if="previewDataset" class="panel section-box">
      <div class="section-head">
        <h2>样本预览：{{ previewDataset.name }}（前 3 条）</h2>
        <button type="button" class="btn btn-sm" @click="previewDataset = null">关闭</button>
      </div>
      <pre class="preview-code mono">{{ JSON.stringify(parsePreview(previewDataset.previewJson), null, 2) }}</pre>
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
  gap: 8px;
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
  overflow-x: auto;
  max-height: 360px;
}

@media (max-width: 760px) {
  .upload-row {
    grid-template-columns: 1fr;
  }
}
</style>
