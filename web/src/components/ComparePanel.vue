<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { compareApi } from '@/api/endpoints'
import { streamCompare } from '@/api/compareStream'
import CompareReply from './CompareReply.vue'
import type {
  CompareMessage,
  CompareMode,
  CompareOutput,
  CompareStatus,
  TrainerHealth,
  TrainJob,
} from '@/types/api'

interface CompareTurn {
  id: number
  createdAt: string
  jobId: string
  jobName: string
  modelName: string
  mode: CompareMode | string
  prompt: string
  systemPrompt: string
  carryContext: boolean
  base: CompareOutput | null
  tuned: CompareOutput | null
}

const props = defineProps<{
  jobs: TrainJob[]
  preselectedJobId?: string
  trainerHealth: TrainerHealth | null
  backLabel?: string
}>()

const emit = defineEmits<{
  goWorkbench: []
  selectJob: [jobId: string]
  back: []
}>()

const succeededJobs = computed(() => props.jobs.filter((j) => j.status === 'succeeded'))
const trainingActive = computed(() => Boolean(props.trainerHealth?.activeJobId))

const selectedJobId = ref('')
const mode = ref<CompareMode>('compare')
const carryContext = ref(true)
const prompt = ref('')
const pendingPrompt = ref('')
const emptySide = () => ({ thinking: '', reply: '' })
const live = ref({ base: emptySide(), tuned: emptySide() })
let activeStream: AbortController | null = null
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
const turns = ref<CompareTurn[]>([])
const chatEndRef = ref<HTMLElement | null>(null)

let turnSeq = 1
let elapsedTimer: number | null = null
let statusTimer: number | null = null

const selectedJob = computed(
  () => succeededJobs.value.find((j) => j.id === selectedJobId.value) ?? null,
)

const modeLabels: Record<CompareMode, string> = {
  compare: '左右双屏对比',
  tuned: '仅微调版',
  base: '仅原版',
}

// 统计当前会话已累积的上下文轮数与最新一次输入 Token 消耗
const latestContextTokens = computed(() => {
  const last = turns.value[turns.value.length - 1]
  if (!last) return 0
  return Math.max(last.tuned?.promptTokens ?? 0, last.base?.promptTokens ?? 0)
})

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

/**
 * 为「原始底座」与「微调后」各自构造独立的上下文消息序列：
 * - 左列原版仅看它自己前几轮生成的回复
 * - 右列微调版仅看微调版前几轮生成的回复
 * 这样在多轮长剧情/深度追问中，两侧完全独立延续，不会互相污染风格与设定。
 */
function buildSideHistory(side: 'base' | 'tuned'): CompareMessage[] {
  if (!carryContext.value || turns.value.length === 0) return []
  const out: CompareMessage[] = []
  for (const t of turns.value) {
    const replyObj = side === 'base' ? t.base : t.tuned
    if (!replyObj || !replyObj.reply) continue
    out.push({ role: 'user', content: t.prompt })
    out.push({ role: 'assistant', content: replyObj.reply })
  }
  return out
}

async function scrollToLatest() {
  await nextTick()
  chatEndRef.value?.scrollIntoView({ block: 'end' })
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

function startNewConversation() {
  activeStream?.abort()
  activeStream = null
  turns.value = []
  turnSeq = 1
  errorMsg.value = ''
}

function handleJobChange() {
  // 切换不同微调产物时重置多轮上下文，避免把旧任务的风格带入新任务对话
  startNewConversation()
  if (selectedJobId.value) {
    emit('selectJob', selectedJobId.value)
  }
}

function undoLastTurn() {
  if (running.value || turns.value.length === 0) return
  const last = turns.value.pop()
  if (last) {
    prompt.value = last.prompt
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

async function handleSend() {
  if (running.value) return
  const cleanPrompt = prompt.value.trim()
  if (!selectedJobId.value) {
    errorMsg.value = '请先选择一个已完成的微调任务'
    return
  }
  if (!cleanPrompt) {
    errorMsg.value = '请输入对话内容'
    return
  }
  if (trainingActive.value) {
    errorMsg.value = '当前 GPU 正在执行训练任务，请等待训练结束或停止后再进行对比'
    return
  }

  const baseHistory = buildSideHistory('base')
  const tunedHistory = buildSideHistory('tuned')
  const currentSystem = systemPrompt.value.trim()
  const currentMode = mode.value
  const currentCarry = carryContext.value

  errorMsg.value = ''
  pendingPrompt.value = cleanPrompt
  const controller = new AbortController()
  activeStream = controller
  live.value = { base: emptySide(), tuned: emptySide() }
  prompt.value = ''
  running.value = true
  elapsedSec.value = 0
  elapsedTimer = window.setInterval(() => {
    elapsedSec.value += 1
  }, 1000)
  void scrollToLatest()

  try {
    const res = await streamCompare({
      jobId: selectedJobId.value,
      prompt: cleanPrompt,
      systemPrompt: currentSystem,
      baseHistory,
      tunedHistory,
      mode: currentMode,
      maxNewTokens: Number(maxNewTokens.value) || 512,
      temperature: Number.isFinite(Number(temperature.value)) ? Number(temperature.value) : 0.7,
      topP: Number.isFinite(Number(topP.value)) ? Number(topP.value) : 0.9,
      repeatPenalty: Number.isFinite(Number(repeatPenalty.value)) ? Number(repeatPenalty.value) : 1.15,
      enableThinking: enableThinking.value,
    }, controller.signal, ({ side, field, text }) => {
      if (controller.signal.aborted) return
      // 仅在用户停留于底部时跟随，避免打断向上翻阅历史。
      const end = chatEndRef.value?.getBoundingClientRect().bottom
      live.value[side][field] += text
      if (end != null && end <= window.innerHeight + 48) void scrollToLatest()
    })
    controller.signal.throwIfAborted()
    // 只提交完整轮次；半途取消或网络中断的片段不能进入下一轮上下文。
    turns.value.push({
      id: turnSeq++,
      createdAt: formatClock(new Date()),
      jobId: res.jobId,
      jobName: res.jobName,
      modelName: res.modelName,
      mode: res.mode,
      prompt: cleanPrompt,
      systemPrompt: currentSystem,
      carryContext: currentCarry,
      base: res.base,
      tuned: res.tuned,
    })
  } catch (err) {
    if (controller !== activeStream) return
    // 失败时把用户刚才发的内容还原回输入框，方便直接重试
    prompt.value = cleanPrompt
    errorMsg.value = controller.signal.aborted ? '已停止接收，本轮未加入对话历史。'
      : err instanceof TypeError ? '对比连接失败或中断，请重试'
      : err instanceof Error ? err.message : '对比推理执行失败'
  } finally {
    if (controller === activeStream) void loadCompareStatus()
    activeStream = null
    pendingPrompt.value = ''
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
    void handleSend()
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
      if (selectedJobId.value && selectedJobId.value !== pre) {
        startNewConversation()
      }
      selectedJobId.value = pre
      return
    }
    if (selectedJobId.value && list.some((j) => j.id === selectedJobId.value)) {
      return
    }
    if (selectedJobId.value) startNewConversation()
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
  activeStream?.abort()
  activeStream = null
  if (elapsedTimer !== null) window.clearInterval(elapsedTimer)
  if (statusTimer !== null) window.clearInterval(statusTimer)
})
</script>

<template>
  <div class="compare-page">
    <!-- 顶部配置与显存缓存栏 -->
    <section class="panel section-box">
      <div class="section-head">
        <div class="head-left">
          <button type="button" class="btn btn-sm" @click="emit('back')">
            ← {{ backLabel || '返回' }}
          </button>
          <div>
            <h2>微调效果对比（支持多轮长对话上下文）</h2>
            <p class="desc">
              左右双通道各自独立维护多轮对话历史：原版顺着原版的剧情续写，微调版顺着微调版的剧情续写，方便深度检验长上下文记忆、文风一致性与防复读效果。
            </p>
          </div>
        </div>

        <div class="cache-actions">
          <span v-if="status?.busy || running" class="badge badge-running">GPU 生成中…</span>
          <span
            v-else-if="status?.loaded"
            class="badge badge-succeeded"
            :title="status.owned ? `已缓存任务：${status.jobName}` : '显存中已缓存模型'"
          >
            显存已加载 · {{ status.owned && status.jobName ? status.jobName : '对比引擎' }} · 空闲 {{ formatIdle(status.idleSeconds) }}
          </span>
          <span v-else class="badge badge-neutral">显存未加载</span>

          <button
            type="button"
            class="btn btn-sm"
            :class="{ 'is-loading': loadingStatus }"
            :disabled="loadingStatus || running"
            @click="loadCompareStatus"
          >
            <span v-if="loadingStatus" class="btn-spinner" aria-hidden="true" />
            {{ loadingStatus ? '刷新中…' : '刷新状态' }}
          </button>
          <button
            type="button"
            class="btn btn-danger btn-sm"
            :class="{ 'is-loading': unloading }"
            :disabled="!status?.loaded || status?.busy || running || unloading"
            @click="handleUnload"
          >
            <span v-if="unloading" class="btn-spinner" aria-hidden="true" />
            {{ unloading ? '释放中…' : '释放显存' }}
          </button>
        </div>
      </div>

      <div v-if="trainingActive" class="alert-info" style="margin-bottom: 14px">
        当前 GPU 正在运行训练任务，为避免显存溢出已锁定对比推理；训练完成后即可继续长对话测试。
      </div>

      <div v-if="succeededJobs.length === 0" class="empty-box">
        <p style="margin: 0 0 12px">当前账号还没有已完成的微调任务，完成一次训练后即可在这里开启多轮效果对比。</p>
        <button type="button" class="btn btn-primary btn-sm" @click="emit('goWorkbench')">新建训练任务</button>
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
            <span class="field-label">参数与设定</span>
            <button type="button" class="btn" @click="showAdvanced = !showAdvanced">
              {{ showAdvanced ? '收起参数与 System Prompt' : '采样参数与系统设定' }}
            </button>
          </div>
        </div>

        <div v-if="selectedJob" class="job-meta-bar">
          <span class="meta-chip">底座：<strong class="mono">{{ selectedJob.modelName }}</strong></span>
          <span class="meta-chip">阶段：<strong class="mono">{{ stageTag(selectedJob.stage) }}</strong></span>
          <span class="meta-chip">数据集：<strong>{{ selectedJob.datasetName }}</strong></span>
          <span class="meta-chip">
            当前会话：<strong class="mono">{{ turns.length }}</strong> 轮
            <template v-if="latestContextTokens > 0">（最近输入约 <strong class="mono">{{ latestContextTokens }}</strong> tok）</template>
          </span>
        </div>

        <div v-if="showAdvanced" class="advanced-box">
          <div class="param-grid">
            <div>
              <label class="field-label" for="cmp-max-tokens">单轮最大生成 Token 数</label>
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
              <label class="field-label" for="cmp-temp">温度（Temperature）</label>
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
              <span>开启思考过程（适用于 Qwen3 等 Thinking 底座，长剧情对话建议保持关闭以加快速度并省上下文）</span>
            </label>

            <div>
              <label class="field-label" for="cmp-sys-prompt">系统设定（System Prompt，整个长对话期间持续生效）</label>
              <textarea
                id="cmp-sys-prompt"
                v-model="systemPrompt"
                rows="2"
                class="textarea"
                placeholder="例如：你是一个专业的小说续写助手，每次续写一段推进剧情，保持角色设定一致且不要重复前文。"
              />
            </div>
          </div>
        </div>
      </template>
    </section>

    <!-- 多轮双屏长对话流（从第 1 轮到最新一轮自然向下展开） -->
    <template v-if="succeededJobs.length > 0">
      <div v-if="turns.length === 0 && !running" class="panel empty-history">
        在下方输入框开启第一句对话（例如设定剧情背景、角色或业务场景），随后直接追问「继续写下一段」「换个视角展开」等，左右两侧会自动各自携带前文上下文连续作答（超 12K tokens 自动平滑滑动窗口防爆显存）。
      </div>

      <div v-else class="chat-stream">
        <section v-for="turn in turns" :key="turn.id" class="panel turn-card">
          <div class="turn-user-bar">
            <div class="turn-user-left">
              <span class="round-num mono">第 {{ turn.id }} 轮</span>
              <span class="badge badge-neutral" v-if="turn.carryContext && turn.id > 1">已携带前文上下文</span>
              <span class="badge badge-neutral" v-else-if="turn.id > 1">单轮独立</span>
              <span class="sub mono">{{ turn.createdAt }}</span>
            </div>
          </div>

          <div class="user-bubble">{{ turn.prompt }}</div>

          <div class="compare-grid" :class="{ single: !(turn.base && turn.tuned) }">
            <article v-if="turn.base" class="reply-card base-card">
              <header class="reply-head">
                <div class="reply-title-group">
                  <span class="reply-title">原始底座（未微调）</span>
                  <span class="badge badge-neutral">Base</span>
                </div>
                <div class="reply-stats mono">
                  <span v-if="turn.base.promptTokens">输入 {{ turn.base.promptTokens }} tok</span>
                  <span v-if="turn.base.promptTokens">·</span>
                  <span>输出 {{ turn.base.tokens }} tok</span>
                  <span>·</span>
                  <span>{{ formatDuration(turn.base.durationMs) }}</span>
                  <span>·</span>
                  <span>{{ turn.base.tokensPerSec }} tok/s</span>
                  <button
                    type="button"
                    class="copy-btn"
                    @click="copyReply(`base-${turn.id}`, turn.base.reply)"
                  >
                    {{ copiedKey === `base-${turn.id}` ? '已复制' : '复制' }}
                  </button>
                </div>
              </header>
              <CompareReply :output="turn.base" />
            </article>

            <article v-if="turn.tuned" class="reply-card tuned-card">
              <header class="reply-head">
                <div class="reply-title-group">
                  <span class="reply-title">微调后（挂载 LoRA）</span>
                  <span class="badge badge-succeeded">LoRA</span>
                </div>
                <div class="reply-stats mono">
                  <span v-if="turn.tuned.promptTokens">输入 {{ turn.tuned.promptTokens }} tok</span>
                  <span v-if="turn.tuned.promptTokens">·</span>
                  <span>输出 {{ turn.tuned.tokens }} tok</span>
                  <span>·</span>
                  <span>{{ formatDuration(turn.tuned.durationMs) }}</span>
                  <span>·</span>
                  <span>{{ turn.tuned.tokensPerSec }} tok/s</span>
                  <button
                    type="button"
                    class="copy-btn"
                    @click="copyReply(`tuned-${turn.id}`, turn.tuned.reply)"
                  >
                    {{ copiedKey === `tuned-${turn.id}` ? '已复制' : '复制' }}
                  </button>
                </div>
              </header>
              <CompareReply :output="turn.tuned" />
            </article>
          </div>
        </section>

        <!-- 当前生成中的实时占位轮次 -->
        <section v-if="running" class="panel turn-card pending-card" aria-busy="true">
          <div class="turn-user-bar">
            <div class="turn-user-left">
              <span class="round-num mono">第 {{ turns.length + 1 }} 轮</span>
              <span class="badge badge-running">GPU 推理中 · {{ elapsedSec }}s</span>
            </div>
          </div>
          <div class="user-bubble">{{ pendingPrompt }}</div>
          <div class="compare-grid" :class="{ single: mode !== 'compare' }">
            <div v-if="mode === 'compare' || mode === 'base'" class="reply-card base-card">
              <div class="reply-head">
                <span class="reply-title">原始底座（未微调）</span>
                <span class="badge badge-neutral">推理中</span>
              </div>
              <CompareReply :output="live.base" pending />
            </div>
            <div v-if="mode === 'compare' || mode === 'tuned'" class="reply-card tuned-card">
              <div class="reply-head">
                <span class="reply-title">微调后（挂载 LoRA）</span>
                <span class="badge badge-running">推理中</span>
              </div>
              <CompareReply :output="live.tuned" pending />
            </div>
          </div>
        </section>

      </div>

      <!-- 底部多轮对话输入区 -->
      <section class="panel composer-box">
        <div class="composer-top">
          <label class="checkbox-row">
            <input v-model="carryContext" type="checkbox" :disabled="running" />
            <span>
              <strong>多轮连续上下文</strong>（已携入 <strong class="mono">{{ turns.length }}</strong> 轮历史，左右双模型各自延续自己的前文）
            </span>
          </label>

          <div class="composer-tools">
            <button
              v-if="turns.length > 0"
              type="button"
              class="btn btn-sm"
              :disabled="running"
              @click="undoLastTurn"
            >
              撤销上一轮重问
            </button>
            <button
              v-if="turns.length > 0"
              type="button"
              class="btn btn-sm"
              :disabled="running"
              @click="startNewConversation"
            >
              开启新对话
            </button>
          </div>
        </div>

        <textarea
          id="cmp-prompt"
          v-model="prompt"
          rows="3"
          class="textarea prompt-area"
          :disabled="running"
          :placeholder="
            turns.length === 0
              ? '输入第一句开启长对话测试（如：帮我写一个悬疑故事开头，主角叫林渊…） · Ctrl + Enter 发送'
              : '继续追问或续写（如：继续写下一段，主角推开门后发现了什么？） · Ctrl + Enter 发送'
          "
          @keydown="handleKeydown"
        />

        <div v-if="errorMsg" role="alert" class="alert-err" style="margin-top: 10px">{{ errorMsg }}</div>

        <div class="composer-footer">
          <div class="sub">
            <template v-if="running">
              {{ modeLabels[mode] }} · 已耗时 <strong class="mono">{{ elapsedSec }}s</strong>，首次加载可能需要较长时间。
            </template>
            <template v-else>
              {{ modeLabels[mode] }} · max_tokens={{ maxNewTokens }} · temp={{ temperature }} · repeat={{ repeatPenalty }} · 快捷键 Ctrl + Enter
            </template>
          </div>

          <button v-if="running" type="button" class="btn btn-danger" @click="activeStream?.abort()">停止接收</button>
          <button
            v-else
            type="button"
            class="btn btn-primary"
            :disabled="trainingActive || !prompt.trim()"
            @click="handleSend"
          >
            {{ turns.length === 0 ? '发送首轮对比' : '继续对话对比' }}
          </button>
        </div>
      </section>
      <div ref="chatEndRef" />
    </template>
  </div>
</template>

<style scoped>
.compare-page {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.section-box {
  padding: 18px 20px;
}

.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
  margin-bottom: 14px;
}

.head-left {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  flex-wrap: wrap;
  flex: 1;
  min-width: 0;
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
  padding: 8px 12px;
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

.chat-stream {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.turn-card {
  padding: 16px 18px;
}

.pending-card {
  border-color: var(--accent-border);
}

.turn-user-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
}

.turn-user-left {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.round-num {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 4px;
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 700;
  font-size: 12px;
}

.user-bubble {
  padding: 11px 14px;
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  border-left: 3px solid var(--accent);
  margin-bottom: 14px;
  font-size: 14px;
  line-height: 1.65;
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--ink-primary);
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
  padding: 9px 14px;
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
  flex-wrap: wrap;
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

.composer-box {
  position: sticky;
  bottom: 14px;
  padding: 16px 18px;
  border-color: var(--line-strong);
  box-shadow: 0 6px 20px rgba(15, 23, 42, 0.08);
}

.composer-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 10px;
}

.composer-tools {
  display: flex;
  align-items: center;
  gap: 8px;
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

.prompt-area {
  min-height: 82px;
}

.composer-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-top: 10px;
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
