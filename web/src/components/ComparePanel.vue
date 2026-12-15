<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { compareApi } from '@/api/endpoints'
import type {
  CompareMode,
  CompareOutput,
  CompareStatus,
  TrainerHealth,
  TrainJob,
} from '@/types/api'

interface CompareRound {
  id: number
  createdAt: string
  jobId: string
  jobName: string
  modelName: string
  mode: CompareMode | string
  prompt: string
  systemPrompt: string
  base: CompareOutput | null
  tuned: CompareOutput | null
}

const props = defineProps<{
  jobs: TrainJob[]
  preselectedJobId?: string
  trainerHealth: TrainerHealth | null
}>()

const emit = defineEmits<{
  goWorkbench: []
  selectJob: [jobId: string]
}>()

const succeededJobs = computed(() => props.jobs.filter((j) => j.status === 'succeeded'))
const trainingActive = computed(() => Boolean(props.trainerHealth?.activeJobId))

const selectedJobId = ref('')
const mode = ref<CompareMode>('compare')
const prompt = ref('')
const systemPrompt = ref('')
const showAdvanced = ref(false)
const maxNewTokens = ref(512)
const temperature = ref(0.7)
const topP = ref(0.9)
const repeatPenalty = ref(1.15)
const enableThinking = ref(false)

const status = ref<CompareStatus | null>(null)
const loadingStatus = ref(false)
const running = ref(false)
const unloading = ref(false)
const elapsedSec = ref(0)
const errorMsg = ref('')
const copiedKey = ref('')
const rounds = ref<CompareRound[]>([])

let roundSeq = 1
let elapsedTimer: number | null = null
let statusTimer: number | null = null

const selectedJob = computed(
  () => succeededJobs.value.find((j) => j.id === selectedJobId.value) ?? null,
)

const modeLabels: Record<CompareMode, string> = {
  compare: '左右对比',
  tuned: '仅微调版',
  base: '仅原版',
}

function stageTag(stage: string): string {
  return stage === 'pt' ? 'PT' : 'SFT'
}

function formatIdle(seconds: number): string {
  if (seconds < 60) return `${seconds}秒`
  const mins = Math.floor(seconds / 60)
  const rem = seconds % 60
  return rem > 0 ? `${mins}分${rem}秒` : `${mins}分钟`
}

function formatDuration(ms: number): string {
  if (ms < 1000) return `${ms}ms`
  return `${(ms / 1000).toFixed(2)}s`
}

function formatClock(date: Date): string {
  return date.toLocaleTimeString('zh-CN', { hour12: false })
}

async function loadCompareStatus() {
  loadingStatus.value = true
  try {
    status.value = await compareApi.status()
  } catch {
    status.value = null
  } finally {
    loadingStatus.value = false
  }
}

function handleJobChange() {
  if (selectedJobId.value) {
    emit('selectJob', selectedJobId.value)
  }
}

async function handleUnload() {
  errorMsg.value = ''
  unloading.value = true
  try {
    await compareApi.unload()
    await loadCompareStatus()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '释放显存失败'
  } finally {
    unloading.value = false
  }
}

async function handleRun() {
  const cleanPrompt = prompt.value.trim()
  if (!selectedJobId.value) {
    errorMsg.value = '请先选择一个已完成的微调任务'
    return
  }
  if (!cleanPrompt) {
    errorMsg.value = '请输入测试提示词'
    return
  }
  if (trainingActive.value) {
    errorMsg.value = '当前 GPU 正在执行训练任务，请等待训练结束或停止后再进行对比'
    return
  }

  errorMsg.value = ''
  running.value = true
  elapsedSec.value = 0
  elapsedTimer = window.setInterval(() => {
    elapsedSec.value += 1
  }, 1000)

  const currentSystem = systemPrompt.value.trim()
  const currentMode = mode.value
  try {
    const res = await compareApi.run({
      jobId: selectedJobId.value,
      prompt: cleanPrompt,
      systemPrompt: currentSystem,
      mode: currentMode,
      maxNewTokens: Number(maxNewTokens.value) || 512,
      temperature: Number.isFinite(Number(temperature.value)) ? Number(temperature.value) : 0.7,
      topP: Number.isFinite(Number(topP.value)) ? Number(topP.value) : 0.9,
      repeatPenalty: Number.isFinite(Number(repeatPenalty.value)) ? Number(repeatPenalty.value) : 1.15,
      enableThinking: enableThinking.value,
    })
    rounds.value.unshift({
      id: roundSeq++,
      createdAt: formatClock(new Date()),
      jobId: res.jobId,
      jobName: res.jobName,
      modelName: res.modelName,
      mode: res.mode,
      prompt: cleanPrompt,
      systemPrompt: currentSystem,
      base: res.base,
      tuned: res.tuned,
    })
    await loadCompareStatus()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '对比推理执行失败'
  } finally {
    running.value = false
    if (elapsedTimer !== null) {
      window.clearInterval(elapsedTimer)
      elapsedTimer = null
    }
  }
}

function handleKeydown(event: KeyboardEvent) {
  if ((event.ctrlKey || event.metaKey) && event.key === 'Enter' && !running.value) {
    event.preventDefault()
    void handleRun()
  }
}

function reusePrompt(item: CompareRound) {
  prompt.value = item.prompt
  if (item.systemPrompt) {
    systemPrompt.value = item.systemPrompt
    showAdvanced.value = true
  }
}

async function copyReply(key: string, text: string) {
  try {
    await navigator.clipboard.writeText(text)
    copiedKey.value = key
    window.setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
    }, 1500)
  } catch {
    errorMsg.value = '浏览器拒绝写入剪贴板，请手动选中复制'
  }
}

watch(
  () => [props.preselectedJobId, succeededJobs.value] as const,
  ([pre, list]) => {
    if (pre && list.some((j) => j.id === pre)) {
      selectedJobId.value = pre
      return
    }
    if (selectedJobId.value && list.some((j) => j.id === selectedJobId.value)) {
      return
    }
    selectedJobId.value = list[0]?.id ?? ''
  },
  { immediate: true },
)

onMounted(() => {
  void loadCompareStatus()
  statusTimer = window.setInterval(() => {
    if (!running.value) void loadCompareStatus()
  }, 10000)
})

onUnmounted(() => {
  if (elapsedTimer !== null) window.clearInterval(elapsedTimer)
  if (statusTimer !== null) window.clearInterval(statusTimer)
})
</script>

<template>
  <div class="compare-page">
    <!-- 顶部配置与显存缓存控制栏 -->
    <section class="panel section-box">
      <div class="section-head">
        <div>
          <h2>微调效果对比</h2>
          <p class="desc">
            单份 4-bit 底座通过动态切换 LoRA 适配器同题作答，直观对比「原始底座」与「微调后」差异（首次加载约 20~40 秒，后续同任务毫秒切换，空闲 10 分钟自动释放显存）。
          </p>
        </div>

        <div class="cache-actions">
          <span
            v-if="status?.busy || running"
            class="badge badge-running"
          >
            GPU 生成中…
          </span>
          <span
            v-else-if="status?.loaded"
            class="badge badge-succeeded"
            :title="status.owned ? `已缓存任务：${status.jobName}` : '显存中已缓存模型'"
          >
            显存已加载 · {{ status.owned && status.jobName ? status.jobName : '对比引擎' }} · 空闲 {{ formatIdle(status.idleSeconds) }}
          </span>
          <span v-else class="badge badge-neutral">显存未加载</span>

          <button type="button" class="btn btn-sm" :disabled="loadingStatus || running" @click="loadCompareStatus">
            刷新状态
          </button>
          <button
            type="button"
            class="btn btn-danger btn-sm"
            :disabled="!status?.loaded || status?.busy || running || unloading"
            @click="handleUnload"
          >
            {{ unloading ? '释放中…' : '释放显存' }}
          </button>
        </div>
      </div>

      <div v-if="trainingActive" class="alert-info" style="margin-bottom: 14px">
        当前 GPU 正在运行训练任务，为避免显存溢出已锁定对比推理；训练完成后即可直接测试微调效果。
      </div>

      <div v-if="succeededJobs.length === 0" class="empty-box">
        <p style="margin: 0 0 12px">当前账号还没有已完成的微调任务，完成一次训练后即可在这里快速对比训前与训后效果。</p>
        <button type="button" class="btn btn-primary btn-sm" @click="emit('goWorkbench')">前往训练工作台</button>
      </div>

      <template v-else>
        <div class="toolbar-grid">
          <div>
            <label class="field-label" for="compare-job-select">选择已完成的微调任务（LoRA 产物）</label>
            <select
              id="compare-job-select"
              v-model="selectedJobId"
              class="select"
              :disabled="running"
              @change="handleJobChange"
            >
              <option v-for="job in succeededJobs" :key="job.id" :value="job.id">
                {{ job.name }} · {{ job.modelName }} · {{ stageTag(job.stage) }}
                <template v-if="job.currentLoss"> · loss {{ job.currentLoss.toFixed(4) }}</template>
              </option>
            </select>
          </div>

          <div>
            <span class="field-label">对比模式</span>
            <div class="mode-group">
              <button
                v-for="m in (['compare', 'tuned', 'base'] as CompareMode[])"
                :key="m"
                type="button"
                class="mode-btn"
                :class="{ active: mode === m }"
                :disabled="running"
                @click="mode = m"
              >
                {{ modeLabels[m] }}
              </button>
            </div>
          </div>

          <div class="advanced-toggle-wrap">
            <span class="field-label">高级设置</span>
            <button type="button" class="btn" @click="showAdvanced = !showAdvanced">
              {{ showAdvanced ? '收起采样参数' : '采样参数与系统提示词' }}
            </button>
          </div>
        </div>

        <div v-if="selectedJob" class="job-meta-bar">
          <span class="meta-chip">底座模型：<strong class="mono">{{ selectedJob.modelName }}</strong></span>
          <span class="meta-chip">训练阶段：<strong class="mono">{{ stageTag(selectedJob.stage) }}</strong></span>
          <span class="meta-chip">数据集：<strong>{{ selectedJob.datasetName }}</strong></span>
          <span v-if="selectedJob.currentLoss" class="meta-chip">
            最终 Loss：<strong class="mono">{{ selectedJob.currentLoss.toFixed(4) }}</strong>
          </span>
        </div>

        <div v-if="showAdvanced" class="advanced-box">
          <div class="param-grid">
            <div>
              <label class="field-label" for="cmp-max-tokens">最大生成 Token 数</label>
              <input
                id="cmp-max-tokens"
                v-model.number="maxNewTokens"
                type="number"
                min="16"
                max="2048"
                step="16"
                class="input mono"
              />
            </div>
            <div>
              <label class="field-label" for="cmp-temp">温度（Temperature，0 为确定性输出）</label>
              <input
                id="cmp-temp"
                v-model.number="temperature"
                type="number"
                min="0"
                max="2"
                step="any"
                class="input mono"
              />
            </div>
            <div>
              <label class="field-label" for="cmp-top-p">核采样（Top-P）</label>
              <input
                id="cmp-top-p"
                v-model.number="topP"
                type="number"
                min="0.1"
                max="1"
                step="any"
                class="input mono"
              />
            </div>
            <div>
              <label class="field-label" for="cmp-rep">重复惩罚（Repeat Penalty）</label>
              <input
                id="cmp-rep"
                v-model.number="repeatPenalty"
                type="number"
                min="1"
                max="1.5"
                step="any"
                class="input mono"
              />
            </div>
          </div>

          <div class="advanced-extra">
            <label class="checkbox-row">
              <input v-model="enableThinking" type="checkbox" />
              <span>开启思考过程（适用于 Qwen3 等支持 Thinking 模式的底座，关闭时响应更快）</span>
            </label>

            <div>
              <label class="field-label" for="cmp-sys-prompt">系统提示词（System Prompt，可选，将同时作用于原版与微调版）</label>
              <textarea
                id="cmp-sys-prompt"
                v-model="systemPrompt"
                rows="2"
                class="textarea"
                placeholder="例如：你是一个专业的小说续写助手，请保持第三人称克制细腻的叙事风格。"
              />
            </div>
          </div>
        </div>
      </template>
    </section>

    <!-- 提示词输入区 -->
    <section v-if="succeededJobs.length > 0" class="panel section-box">
      <div class="composer-head">
        <label class="field-label" for="cmp-prompt" style="margin: 0">测试提示词（同一道题同时发给原版与微调版）</label>
        <span class="sub">快捷键：Ctrl + Enter 发送</span>
      </div>

      <textarea
        id="cmp-prompt"
        v-model="prompt"
        rows="4"
        class="textarea prompt-area"
        :disabled="running"
        placeholder="输入你想检验的问题、剧情续写片段或业务指令，点击右侧按钮即可同屏查看微调前后输出差异…"
        @keydown="handleKeydown"
      />

      <div v-if="errorMsg" class="alert-err" style="margin-top: 10px">{{ errorMsg }}</div>

      <div class="composer-footer">
        <div class="sub">
          <template v-if="running">
            正在 GPU 上推理生成（已耗时 <strong class="mono">{{ elapsedSec }}s</strong>，首次加载模型可能需要 20~40 秒）…
          </template>
          <template v-else>
            模式：<strong>{{ modeLabels[mode] }}</strong> · max_tokens={{ maxNewTokens }} · temp={{ temperature }} · repeat={{ repeatPenalty }}
          </template>
        </div>

        <div class="footer-btns">
          <button
            v-if="rounds.length > 0"
            type="button"
            class="btn btn-sm"
            :disabled="running"
            @click="rounds = []"
          >
            清空历史（{{ rounds.length }}）
          </button>
          <button
            type="button"
            class="btn btn-primary"
            :disabled="running || trainingActive || !prompt.trim()"
            @click="handleRun"
          >
            {{ running ? `推理对比中 (${elapsedSec}s)…` : '开始对比生成' }}
          </button>
        </div>
      </div>
    </section>

    <!-- 生成中占位提示 -->
    <section v-if="running" class="panel section-box pending-card">
      <div class="pending-title">正在生成本轮对比结果…（已用时 <span class="mono">{{ elapsedSec }}s</span>）</div>
      <div class="pending-prompt">{{ prompt.trim() }}</div>
      <div class="compare-grid" :class="{ single: mode !== 'compare' }">
        <div v-if="mode === 'compare' || mode === 'base'" class="reply-card base-card loading-shimmer">
          <div class="reply-head">
            <span class="reply-title">原始底座（未微调）</span>
            <span class="badge badge-neutral">推理中</span>
          </div>
          <div class="reply-body muted-text">正在等待原版底座生成回复…</div>
        </div>
        <div v-if="mode === 'compare' || mode === 'tuned'" class="reply-card tuned-card loading-shimmer">
          <div class="reply-head">
            <span class="reply-title">微调后（挂载 LoRA）</span>
            <span class="badge badge-running">推理中</span>
          </div>
          <div class="reply-body muted-text">正在挂载 LoRA 权重生成回复…</div>
        </div>
      </div>
    </section>

    <!-- 历史对比结果列表 -->
    <section v-for="item in rounds" :key="item.id" class="panel section-box round-card">
      <div class="round-head">
        <div class="round-meta">
          <span class="round-num mono">#{{ item.id }}</span>
          <strong class="round-job">{{ item.jobName }}</strong>
          <span class="badge badge-neutral mono">{{ item.modelName }}</span>
          <span class="sub mono">{{ item.createdAt }}</span>
        </div>
        <button type="button" class="btn btn-sm" :disabled="running" @click="reusePrompt(item)">
          重填此题
        </button>
      </div>

      <div class="prompt-quote">
        <div v-if="item.systemPrompt" class="sys-quote">
          <span class="quote-tag">System</span>
          <span>{{ item.systemPrompt }}</span>
        </div>
        <div class="user-quote">
          <span class="quote-tag primary">Prompt</span>
          <span class="user-quote-text">{{ item.prompt }}</span>
        </div>
      </div>

      <div class="compare-grid" :class="{ single: !(item.base && item.tuned) }">
        <article v-if="item.base" class="reply-card base-card">
          <header class="reply-head">
            <div class="reply-title-group">
              <span class="reply-title">原始底座（未微调）</span>
              <span class="badge badge-neutral">Base</span>
            </div>
            <div class="reply-stats mono">
              <span>{{ item.base.tokens }} tok</span>
              <span>·</span>
              <span>{{ formatDuration(item.base.durationMs) }}</span>
              <span>·</span>
              <span>{{ item.base.tokensPerSec }} tok/s</span>
              <button
                type="button"
                class="copy-btn"
                @click="copyReply(`base-${item.id}`, item.base.reply)"
              >
                {{ copiedKey === `base-${item.id}` ? '已复制' : '复制' }}
              </button>
            </div>
          </header>
          <div class="reply-body">{{ item.base.reply || '（模型未输出内容）' }}</div>
        </article>

        <article v-if="item.tuned" class="reply-card tuned-card">
          <header class="reply-head">
            <div class="reply-title-group">
              <span class="reply-title">微调后（挂载 LoRA）</span>
              <span class="badge badge-succeeded">LoRA</span>
            </div>
            <div class="reply-stats mono">
              <span>{{ item.tuned.tokens }} tok</span>
              <span>·</span>
              <span>{{ formatDuration(item.tuned.durationMs) }}</span>
              <span>·</span>
              <span>{{ item.tuned.tokensPerSec }} tok/s</span>
              <button
                type="button"
                class="copy-btn"
                @click="copyReply(`tuned-${item.id}`, item.tuned.reply)"
              >
                {{ copiedKey === `tuned-${item.id}` ? '已复制' : '复制' }}
              </button>
            </div>
          </header>
          <div class="reply-body">{{ item.tuned.reply || '（模型未输出内容）' }}</div>
        </article>
      </div>
    </section>

    <section v-if="succeededJobs.length > 0 && rounds.length === 0 && !running" class="panel empty-history">
      输入一条测试提示词并点击「开始对比生成」，即可同屏左右对比微调前后的回答风格、知识掌握度与输出速度。
    </section>
  </div>
</template>

<style scoped>
.compare-page {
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
  gap: 16px;
  flex-wrap: wrap;
  margin-bottom: 16px;
}

.section-head h2 {
  margin: 0;
  font-size: 17px;
  font-weight: 700;
}

.desc {
  margin: 4px 0 0;
  font-size: 13px;
  color: var(--ink-secondary);
}

.sub {
  font-size: 12.5px;
  color: var(--ink-muted);
}

.cache-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.toolbar-grid {
  display: grid;
  grid-template-columns: minmax(280px, 1.5fr) auto auto;
  gap: 14px;
  align-items: end;
}

.mode-group {
  display: inline-flex;
  padding: 3px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--line-strong);
  background: var(--bg-canvas);
  gap: 2px;
}

.mode-btn {
  height: 30px;
  padding: 0 12px;
  border: none;
  border-radius: 4px;
  background: transparent;
  color: var(--ink-secondary);
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  transition: background-color 0.15s ease, color 0.15s ease;
}

.mode-btn:hover:not(:disabled) {
  color: var(--ink-primary);
}

.mode-btn.active {
  background: var(--accent);
  color: #ffffff;
}

.advanced-toggle-wrap {
  display: flex;
  flex-direction: column;
}

.job-meta-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 10px 18px;
  margin-top: 12px;
  padding: 9px 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  border: 1px solid var(--line-subtle);
  font-size: 12.5px;
  color: var(--ink-secondary);
}

.meta-chip strong {
  color: var(--ink-primary);
}

.advanced-box {
  margin-top: 14px;
  padding: 14px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--line-subtle);
  background: var(--bg-subtle);
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.param-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(150px, 1fr));
  gap: 12px;
}

.advanced-extra {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.checkbox-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--ink-primary);
  cursor: pointer;
}

.textarea {
  width: 100%;
  padding: 10px 12px;
  border: 1px solid var(--line-strong);
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  resize: vertical;
  outline: none;
  line-height: 1.6;
  transition: border-color 0.15s ease, box-shadow 0.15s ease;
}

.textarea:focus {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.composer-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}

.prompt-area {
  min-height: 96px;
}

.composer-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-top: 12px;
}

.footer-btns {
  display: flex;
  align-items: center;
  gap: 10px;
}

.pending-card {
  border-color: var(--accent-border);
}

.pending-title {
  font-weight: 600;
  color: var(--accent);
  margin-bottom: 8px;
}

.pending-prompt {
  padding: 8px 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  color: var(--ink-secondary);
  font-size: 13px;
  margin-bottom: 14px;
  white-space: pre-wrap;
}

.round-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}

.round-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.round-num {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 2px 7px;
  border-radius: 4px;
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 700;
  font-size: 12px;
}

.round-job {
  font-size: 14px;
}

.prompt-quote {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  border: 1px solid var(--line-subtle);
  margin-bottom: 14px;
  font-size: 13.5px;
}

.sys-quote,
.user-quote {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.user-quote-text {
  white-space: pre-wrap;
  word-break: break-word;
}

.quote-tag {
  flex-shrink: 0;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-recessed);
  color: var(--ink-secondary);
  font-size: 11.5px;
  font-weight: 600;
}

.quote-tag.primary {
  background: var(--accent-soft);
  color: var(--accent);
}

.compare-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}

.compare-grid.single {
  grid-template-columns: minmax(0, 1fr);
}

.reply-card {
  display: flex;
  flex-direction: column;
  border-radius: var(--radius-sm);
  border: 1px solid var(--line-subtle);
  overflow: hidden;
  background: var(--bg-surface);
}

.tuned-card {
  border-color: var(--accent-border);
}

.reply-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  padding: 10px 14px;
  border-bottom: 1px solid var(--line-subtle);
  background: var(--bg-subtle);
}

.tuned-card .reply-head {
  background: var(--accent-soft);
  border-bottom-color: var(--accent-border);
}

.reply-title-group {
  display: flex;
  align-items: center;
  gap: 8px;
}

.reply-title {
  font-weight: 600;
  font-size: 13.5px;
}

.reply-stats {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--ink-muted);
}

.copy-btn {
  margin-left: 4px;
  padding: 2px 8px;
  border: 1px solid var(--line-strong);
  border-radius: 4px;
  background: var(--bg-surface);
  color: var(--ink-secondary);
  font-size: 11.5px;
  cursor: pointer;
}

.copy-btn:hover {
  background: var(--bg-recessed);
  color: var(--ink-primary);
}

.reply-body {
  padding: 14px 16px;
  font-size: 14px;
  line-height: 1.72;
  white-space: pre-wrap;
  word-break: break-word;
  min-height: 120px;
  color: var(--ink-primary);
}

.muted-text {
  color: var(--ink-muted);
}

.empty-box,
.empty-history {
  padding: 32px 20px;
  text-align: center;
  color: var(--ink-secondary);
  font-size: 13.5px;
}

.empty-box {
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
}

@media (max-width: 1024px) {
  .toolbar-grid {
    grid-template-columns: 1fr;
  }

  .param-grid {
    grid-template-columns: repeat(2, minmax(140px, 1fr));
  }

  .compare-grid {
    grid-template-columns: 1fr;
  }
}
</style>
