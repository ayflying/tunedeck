<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef } from 'vue'
import AppModal from './AppModal.vue'
import DistillReview from './DistillReview.vue'
import { datasetApi } from '@/api/endpoints'
import { downloadReport, generateBatch, scanSources, trainingFile } from '@/api/distill'
import type { Coverage, DistillInput, ReviewItem } from '@/api/distill'
import type { Dataset } from '@/types/api'

const props = defineProps<{ datasets: Dataset[] }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const sources = props.datasets.map(({ id, name, filename, format, sampleCount }) => ({ id, name, filename, format, sampleCount }))
const project = ref('')
const aliases = ref('')
const brief = ref('')
const target = ref(30)
const scan = shallowRef<Coverage>()
const consent = ref(false)
const overview = ref('')
const items = ref<ReviewItem[]>([])
const completed = ref(0)
const error = ref('')
const saved = shallowRef<{ id: string; name: string }>()
const busy = ref<'' | 'scan' | 'generate' | 'upload'>('')
let controller: AbortController | null = null

const input = computed<DistillInput>(() => ({
  project: project.value.trim(), brief: brief.value.trim(), target: target.value,
  aliases: [...new Set(aliases.value.split(/[,，、;；\n]/).map(s => s.trim()).filter(Boolean))],
  datasetIds: sources.map(s => s.id),
}))
const evaluation = computed(() => items.value.filter(item => item.evaluation))
const approved = computed(() => items.value.filter(item => !item.evaluation && item.approved).length)
const finished = computed(() => !!scan.value && completed.value >= scan.value.batches)

function guardExit(event: BeforeUnloadEvent) {
  if (items.value.length || busy.value) {
    event.preventDefault()
    event.returnValue = true
  }
}
onMounted(() => window.addEventListener('beforeunload', guardExit))
onUnmounted(() => {
  controller?.abort()
  window.removeEventListener('beforeunload', guardExit)
})

function close() {
  if (busy.value === 'upload') return
  if ((busy.value || items.value.length) && !window.confirm('关闭将停止当前操作并清空本次预览。已入库的数据集不受影响。确认关闭？')) return
  controller?.abort()
  emit('close')
}

async function localScan() {
  if (busy.value) return
  const data = input.value
  if (!data.project) {
    error.value = '请输入项目名称。'
    return
  }
  if (data.aliases.length > 12 || data.aliases.some(s => s.length > 100)) {
    error.value = '最多可填 12 个别名，每个不超过 100 字。'
    return
  }
  if (!Number.isInteger(data.target) || data.target < 10 || data.target > 500) {
    error.value = '目标题数应为 10 至 500 之间的整数。'
    return
  }
  busy.value = 'scan'
  error.value = ''
  controller = new AbortController()
  try {
    scan.value = await scanSources(data, controller.signal)
  } catch (err) {
    error.value = err instanceof Error ? err.message : '扫描失败，请重试。'
  } finally {
    controller = null
    busy.value = ''
  }
}

async function generate() {
  if (!scan.value || busy.value || !consent.value || saved.value) return
  error.value = ''
  busy.value = 'generate'
  controller = new AbortController()
  const { signal } = controller
  try {
    // 仅完整批次推进游标；出错或停止后从原批次续跑，保留前面各批的审核状态。
    while (completed.value < scan.value.batches) {
      const batch = completed.value
      const result = await generateBatch(input.value, batch, overview.value, items.value.map(i => i.question), signal)
      signal.throwIfAborted()
      if (!batch) overview.value = result.overview
      const seen = new Set(items.value.map(i => i.question.trim().toLowerCase()))
      for (const item of result.items ?? []) {
        const key = item.question.trim().toLowerCase()
        if (!key || seen.has(key)) continue
        seen.add(key)
        items.value.push({ ...item, batch, approved: false })
      }
      completed.value++
    }
  } catch (err) {
    error.value = signal.aborted ? '已停止，保留已完成的批次。' : err instanceof Error ? err.message : '生成失败，请重试。'
  } finally {
    controller = null
    busy.value = ''
  }
}

function report() {
  downloadReport(input.value.project, '溯源报告', {
    generatedAt: new Date().toISOString(), ...input.value, sources, scan: scan.value,
    completedBatches: completed.value, overview: overview.value, items: items.value, dataset: saved.value,
  })
}

async function save() {
  if (busy.value || saved.value || !approved.value) return
  if (!finished.value && !window.confirm('尚未完成所有批次。仅保存当前已审核的问答并结束本次蒸馏？')) return
  busy.value = 'upload'
  error.value = ''
  try {
    const { dataset } = await datasetApi.upload(`${input.value.project} 项目问答 SFT`, trainingFile(items.value))
    saved.value = { id: dataset.id, name: dataset.name }
    emit('saved')
  } catch (err) {
    error.value = err instanceof Error ? err.message : '保存失败，请重试。'
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <AppModal open title="项目知识蒸馏" :subtitle="`${sources.length} 份资料 · 本地扫描、生成问答、人工审核`" @close="close">
    <div class="wizard">
      <details><summary>查看已选资料（{{ sources.length }}）</summary>
        <div v-for="source in sources" :key="source.id">{{ source.name }} · {{ source.filename }} · {{ source.sampleCount }} 条</div>
      </details>
      <template v-if="!scan">
        <div class="fields" @input="error = ''">
          <label><span class="field-label">项目名称（必填）</span>
            <input v-model="project" class="input" maxlength="100" placeholder="例如 YoYaStar" :disabled="!!busy" />
          </label>
          <label><span class="field-label">别名（用逗号分隔）</span>
            <input v-model="aliases" class="input" placeholder="例如 YoYa Star, YoYa-Star" :disabled="!!busy" />
          </label>
          <label><span class="field-label">目标题数（含验收题）</span>
            <input v-model.number="target" class="input" type="number" min="10" max="500" :disabled="!!busy" />
          </label>
          <label class="brief"><span class="field-label">已核实的项目介绍（选填，最多 4000 字）</span>
            <textarea v-model="brief" class="input" rows="4" maxlength="4000" :disabled="!!busy"
              placeholder="项目是什么、适用人群、主要功能等。仅填写已确认的事实。" />
          </label>
        </div>
        <div class="actions">
          <button class="btn btn-primary" :disabled="!!busy" @click="localScan">{{ busy ? '扫描中…' : '本地扫描' }}</button>
          <span>仅在服务器上检查资料覆盖情况，不调用 AI。可生成 10–500 题。</span>
        </div>
      </template>
      <template v-else>
        <div class="actions">
          <strong>{{ input.project }} · 共 {{ scan.rows }} 条样本</strong>
          <span>名称命中 {{ scan.hits }} · 定义线索 {{ scan.definitions }} · 已有问答（不限项目）{{ scan.qa }}</span>
          <button v-if="!completed && !busy" class="btn btn-sm" @click="scan = undefined; consent = false; error = ''">修改资料</button>
        </div>
        <div v-if="scan.warnings?.length" class="warnings">
          <div v-for="warning in scan.warnings" :key="warning">{{ warning }}</div>
        </div>
        <template v-if="!finished && !saved">
          <label class="consent">
            <input v-model="consent" type="checkbox" :disabled="!!busy" />
            我确认有权将抽样资料（{{ scan.sampled }} 条）、项目资料、概览及已生成的问题发送至当前配置的 AI 模型。调用可能产生费用，请先确认无敏感信息。
          </label>
          <div class="actions">
            <button v-if="busy === 'generate'" class="btn btn-danger" @click="controller?.abort()">停止生成</button>
            <button v-else class="btn btn-primary" :disabled="!!busy || !consent" @click="generate">
              {{ completed ? '继续生成' : '开始生成' }}（目标 {{ input.target }} 题）
            </button>
            <span role="status">已完成 {{ completed }} / {{ scan.batches }} 批，每批最多 10 题</span>
          </div>
        </template>
        <div v-else-if="saved" class="alert-info" role="status">已保存「{{ saved.name }}」，共 {{ approved }} 条训练问答，未启动训练。关闭前请下载验收题和报告。</div>
        <div v-else role="status">生成结束，共 {{ items.length }} / {{ input.target }} 题。{{ items.length < input.target ? '资料不足或去重可能导致题数少于目标。' : '' }}</div>
      </template>
      <div v-if="error" role="alert" class="alert-err">{{ error }}</div>
      <details v-if="overview" open><summary>项目概览（请核对）</summary><div class="overview">{{ overview }}</div></details>
      <div v-if="scan" class="actions tools">
        <button class="btn btn-sm" @click="report">下载溯源报告</button>
        <button v-if="items.length" class="btn btn-sm" :disabled="!evaluation.length"
          @click="downloadReport(input.project, '独立验收题', evaluation)">下载验收题（{{ evaluation.length }}）</button>
        <button v-if="items.length && !saved" class="btn btn-primary btn-sm" :disabled="!!busy || !approved" @click="save">
          {{ busy === 'upload' ? '保存中…' : `保存 SFT 数据集（${approved}）` }}
        </button>
      </div>
      <DistillReview v-if="items.length" :items="items" :locked="!!saved || busy === 'upload'" @toggle="item => item.approved = !item.approved" />
    </div>
  </AppModal>
</template>

<style scoped>
.wizard, .fields { display: grid; gap: 14px; grid-template-columns: minmax(0, 1fr); overflow-wrap: anywhere; }
.fields { grid-template-columns: 1fr 1.2fr 160px; }
.brief { grid-column: 1 / -1; }
textarea.input { resize: vertical; height: auto; padding: 8px 10px; font: inherit; }
.actions { display: flex; gap: 10px; flex-wrap: wrap; align-items: center; }
.actions span { color: var(--ink-secondary); font-size: 13px; }
.tools { position: sticky; top: 0; background: var(--bg-surface); padding: 8px 0; border-bottom: 1px solid var(--line-subtle); }
.warnings { background: var(--signal-run-soft); border-left: 3px solid var(--signal-run); padding: 8px 12px; }
.consent, summary { cursor: pointer; }
.overview { white-space: pre-wrap; padding-top: 6px; color: var(--ink-secondary); }
@media (max-width: 640px) {
  .fields { grid-template-columns: minmax(0, 1fr); }
  .fields .input { font-size: 16px; }
  .tools { position: static; }
}
</style>
