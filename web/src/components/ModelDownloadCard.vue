<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref } from 'vue'
import { modelApi } from '@/api/endpoints'
import { formatBytes, formatTime } from '@/api/http'
import type { ModelDownloadSource, ModelDownloadTask } from '@/types/api'

const props = defineProps<{
  isAdmin: boolean
}>()

const emit = defineEmits<{
  completed: []
}>()

// 常见开源微调底座快捷预设（点击自动填入仓库 ID 与最合适的下载源）
const PRESET_REPOS: Array<{ label: string; repoId: string; source: ModelDownloadSource }> = [
  { label: 'Qwen3.5-9B-RANA (无限制)', repoId: 'abliterant/Qwen3.5-9B-RANA-abliterated', source: 'hf-mirror' },
  { label: 'Qwen3-8B-Base (纯白纸)', repoId: 'Qwen/Qwen3-8B-Base', source: 'modelscope' },
  { label: 'Qwen3-8B', repoId: 'Qwen/Qwen3-8B', source: 'modelscope' },
  { label: 'Qwen3-4B', repoId: 'Qwen/Qwen3-4B', source: 'modelscope' },
  { label: 'DeepSeek-R1-Distill-Qwen-7B', repoId: 'deepseek-ai/DeepSeek-R1-Distill-Qwen-7B', source: 'modelscope' },
]

const SOURCE_LABELS: Record<string, string> = {
  modelscope: 'ModelScope 魔搭',
  'hf-mirror': 'HF 国内镜像',
  huggingface: 'HuggingFace 官方',
}

const form = reactive({
  repoId: '',
  localName: '',
  source: 'modelscope' as ModelDownloadSource,
  revision: '',
  token: '',
})

const showAdvanced = ref(false)
const submitting = ref(false)
const cancellingId = ref('')
const errorMsg = ref('')
const tasks = ref<ModelDownloadTask[]>([])

// 当前展开查看实时日志的下载任务
const watchedTaskId = ref('')
const logText = ref('')
const logOffset = ref(0)
const logPre = ref<HTMLElement | null>(null)

let pollTimer: number | null = null
const activeIdsBefore = new Set<string>()

const hasActiveTask = computed(() =>
  tasks.value.some((t) => t.status === 'downloading' || t.status === 'queued'),
)

const watchedTask = computed(
  () => tasks.value.find((t) => t.id === watchedTaskId.value) ?? null,
)

function statusLabel(status: ModelDownloadTask['status']): string {
  switch (status) {
    case 'queued':
      return '排队中'
    case 'downloading':
      return '拉取中'
    case 'succeeded':
      return '已入库'
    case 'failed':
      return '失败'
    case 'cancelled':
      return '已取消'
    default:
      return status
  }
}

function statusClass(status: ModelDownloadTask['status']): string {
  switch (status) {
    case 'queued':
    case 'downloading':
      return 'badge-running'
    case 'succeeded':
      return 'badge-succeeded'
    case 'failed':
      return 'badge-failed'
    default:
      return 'badge-neutral'
  }
}

function applyPreset(item: { repoId: string; source: ModelDownloadSource }) {
  form.repoId = item.repoId
  form.source = item.source
  form.localName = ''
  errorMsg.value = ''
}

async function fetchTasks() {
  try {
    const res = await modelApi.downloads()
    const list = res.tasks || []
    let newlyCompleted = false
    for (const task of list) {
      if (task.status === 'succeeded' && activeIdsBefore.has(task.id)) {
        newlyCompleted = true
      }
    }
    activeIdsBefore.clear()
    for (const task of list) {
      if (task.status === 'downloading' || task.status === 'queued') {
        activeIdsBefore.add(task.id)
      }
    }
    tasks.value = list

    if (!watchedTaskId.value && list.length > 0) {
      const active = list.find((t) => t.status === 'downloading' || t.status === 'queued')
      if (active) {
        selectWatchTask(active.id)
      }
    }

    if (newlyCompleted) {
      emit('completed')
    }

    if (watchedTaskId.value) {
      await fetchLogsOnce(watchedTaskId.value)
    }

    syncPollingState()
  } catch {
    // 忽略单次轮询抖动，避免打断表单填写
  }
}

async function fetchLogsOnce(taskId: string) {
  try {
    const res = await modelApi.downloadLogs(taskId, logOffset.value)
    if (res.content) {
      logText.value += res.content
      logOffset.value = res.nextOffset
      await nextTick()
      if (logPre.value) {
        logPre.value.scrollTop = logPre.value.scrollHeight
      }
    }
  } catch {
    // 忽略日志接口单次波动
  }
}

function selectWatchTask(taskId: string) {
  if (watchedTaskId.value === taskId) {
    watchedTaskId.value = ''
    logText.value = ''
    logOffset.value = 0
    return
  }
  watchedTaskId.value = taskId
  logText.value = ''
  logOffset.value = 0
  void fetchLogsOnce(taskId)
}

function syncPollingState() {
  const needPoll = hasActiveTask.value
  if (needPoll && pollTimer === null) {
    pollTimer = window.setInterval(() => {
      void fetchTasks()
    }, 2000)
  } else if (!needPoll && pollTimer !== null) {
    window.clearInterval(pollTimer)
    pollTimer = null
  }
}

async function handleSubmit() {
  errorMsg.value = ''
  const repoId = form.repoId.trim()
  if (!repoId) {
    errorMsg.value = '请填写模型仓库 ID，例如 Qwen/Qwen3-8B'
    return
  }

  submitting.value = true
  try {
    const res = await modelApi.startDownload({
      repoId,
      localName: form.localName.trim() || undefined,
      source: form.source,
      revision: form.revision.trim() || undefined,
      token: form.token.trim() || undefined,
    })
    form.token = ''
    activeIdsBefore.add(res.task.id)
    watchedTaskId.value = res.task.id
    logText.value = ''
    logOffset.value = 0
    await fetchTasks()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '发起模型下载失败'
  } finally {
    submitting.value = false
  }
}

async function handleCancel(task: ModelDownloadTask) {
  errorMsg.value = ''
  cancellingId.value = task.id
  try {
    await modelApi.cancelDownload(task.id)
    await fetchTasks()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '取消下载失败'
  } finally {
    cancellingId.value = ''
  }
}

onMounted(() => {
  void fetchTasks()
})

onUnmounted(() => {
  if (pollTimer !== null) {
    window.clearInterval(pollTimer)
    pollTimer = null
  }
})
</script>

<template>
  <section class="panel download-card">
    <div class="card-head">
      <div>
        <h2>在线拉取底座模型</h2>
        <p class="desc">
          自动下载标准 HuggingFace / 魔搭 <code>safetensors</code> 权重至临时目录，通过
          <code>config.json</code> 校验后原子入库到 <code>/models</code>；中断后重试自动断点续传。
        </p>
      </div>
      <span class="badge badge-neutral">ModelScope · HF 镜像 · HF</span>
    </div>

    <div v-if="!props.isAdmin" class="alert-info">
      仅管理员可发起拉取或删除公共底座模型；当前账号可查看下方拉取进度并使用已就绪的公共模型。
    </div>

    <form v-else class="dl-form" @submit.prevent="handleSubmit">
      <div class="preset-row">
        <span class="preset-label">常用底座快捷填充：</span>
        <button
          v-for="item in PRESET_REPOS"
          :key="item.repoId"
          type="button"
          class="preset-chip mono"
          @click="applyPreset(item)"
        >
          {{ item.label }}
        </button>
      </div>

      <div class="form-grid">
        <div>
          <label class="field-label" for="dl-repo">模型仓库 ID（org/model）</label>
          <input
            id="dl-repo"
            v-model="form.repoId"
            class="input mono"
            placeholder="例如 Qwen/Qwen3-8B"
            :disabled="submitting"
          />
        </div>

        <div>
          <label class="field-label" for="dl-source">下载源</label>
          <select id="dl-source" v-model="form.source" class="select" :disabled="submitting">
            <option value="modelscope">魔搭社区 ModelScope（国内高速，推荐）</option>
            <option value="hf-mirror">HuggingFace 国内镜像（hf-mirror.com）</option>
            <option value="huggingface">HuggingFace 官方（huggingface.co）</option>
          </select>
        </div>

        <div>
          <label class="field-label" for="dl-name">本地目录名（选填）</label>
          <input
            id="dl-name"
            v-model="form.localName"
            class="input mono"
            placeholder="留空自动使用仓库名"
            :disabled="submitting"
          />
        </div>

        <div class="submit-col">
          <button
            type="submit"
            class="btn btn-primary submit-btn"
            :class="{ 'is-loading': submitting }"
            :disabled="submitting || hasActiveTask"
          >
            <span v-if="submitting" class="btn-spinner" aria-hidden="true" />
            {{ submitting ? '正在启动…' : hasActiveTask ? '已有任务拉取中' : '开始后台拉取' }}
          </button>
        </div>
      </div>

      <div class="adv-row">
        <button type="button" class="toggle-adv" @click="showAdvanced = !showAdvanced">
          {{ showAdvanced ? '收起高级选项' : '展开高级选项（分支 Revision / 访问令牌 Token）' }}
        </button>
      </div>

      <div v-if="showAdvanced" class="adv-grid">
        <div>
          <label class="field-label" for="dl-rev">分支 / 标签（Revision，选填）</label>
          <input
            id="dl-rev"
            v-model="form.revision"
            class="input mono"
            placeholder="留空默认主分支"
          />
        </div>
        <div>
          <label class="field-label" for="dl-token">访问令牌（Token，选填，不落盘）</label>
          <input
            id="dl-token"
            v-model="form.token"
            class="input mono"
            type="password"
            autocomplete="off"
            placeholder="下载私有或受限模型时填写"
          />
        </div>
      </div>

      <div v-if="errorMsg" class="alert-err">{{ errorMsg }}</div>
    </form>

    <div v-if="tasks.length > 0" class="task-section">
      <div class="task-head">
        <h3>近期拉取任务</h3>
        <span class="muted">点击任务可展开或收起实时下载日志</span>
      </div>

      <div class="task-list">
        <div v-for="task in tasks" :key="task.id" class="task-item">
          <div class="task-main">
            <div class="task-title-row">
              <strong class="mono">{{ task.repoId }}</strong>
              <span class="badge" :class="statusClass(task.status)">{{ statusLabel(task.status) }}</span>
              <span class="badge badge-neutral">{{ SOURCE_LABELS[task.source] || task.source }}</span>
              <span class="mono muted">→ {{ task.targetPath }}</span>
            </div>
            <div class="task-meta mono">
              <span>已落盘：{{ formatBytes(task.downloadedBytes) }}</span>
              <span v-if="task.progress > 0">进度：{{ task.progress.toFixed(1) }}%</span>
              <span>创建：{{ formatTime(task.createdAt) }}</span>
            </div>
            <div v-if="task.status === 'downloading'" class="bar-track">
              <div
                class="bar-fill"
                :class="{ indeterminate: task.progress <= 0 }"
                :style="task.progress > 0 ? { width: `${Math.min(99, task.progress)}%` } : undefined"
              />
            </div>
            <div v-if="task.errorMessage" class="task-err">{{ task.errorMessage }}</div>
          </div>

          <div class="task-actions">
            <button type="button" class="btn btn-sm" @click="selectWatchTask(task.id)">
              {{ watchedTaskId === task.id ? '收起日志' : '查看日志' }}
            </button>
            <button
              v-if="props.isAdmin && (task.status === 'downloading' || task.status === 'queued')"
              type="button"
              class="btn btn-danger btn-sm"
              :class="{ 'is-loading': cancellingId === task.id }"
              :disabled="cancellingId === task.id"
              @click="handleCancel(task)"
            >
              <span v-if="cancellingId === task.id" class="btn-spinner" aria-hidden="true" />
              {{ cancellingId === task.id ? '取消中…' : '取消' }}
            </button>
          </div>
        </div>
      </div>

      <div v-if="watchedTask" class="log-box">
        <div class="log-bar mono">
          <span>下载日志 · {{ watchedTask.repoId }}（{{ statusLabel(watchedTask.status) }}）</span>
          <span>{{ formatBytes(watchedTask.downloadedBytes) }}</span>
        </div>
        <pre ref="logPre" class="console-log mono">{{ logText || '等待下载进程输出日志…' }}</pre>
      </div>
    </div>
  </section>
</template>

<style scoped>
.download-card {
  padding: 20px;
}

.card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}

.card-head h2 {
  margin: 0;
  font-size: 16px;
}

.desc {
  margin: 4px 0 0;
  font-size: 13px;
  color: var(--ink-secondary);
}

.dl-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.preset-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.preset-label {
  font-size: 12.5px;
  color: var(--ink-muted);
}

.preset-chip {
  height: 26px;
  padding: 0 10px;
  border-radius: 999px;
  border: 1px solid var(--line-strong);
  background: var(--bg-subtle);
  color: var(--ink-secondary);
  font-size: 12px;
  cursor: pointer;
  transition: border-color 0.15s ease, color 0.15s ease, background-color 0.15s ease;
}

.preset-chip:hover {
  border-color: var(--accent);
  color: var(--accent);
  background: var(--accent-soft);
}

.form-grid {
  display: grid;
  grid-template-columns: 1.5fr 1.2fr 1fr auto;
  gap: 10px;
  align-items: end;
}

.submit-col {
  display: flex;
}

.submit-btn {
  white-space: nowrap;
}

.adv-row {
  margin-top: -2px;
}

.toggle-adv {
  border: none;
  background: none;
  padding: 0;
  color: var(--ink-secondary);
  font-size: 12.5px;
  cursor: pointer;
}

.toggle-adv:hover {
  color: var(--accent);
}

.adv-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
  padding: 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-recessed);
}

.task-section {
  margin-top: 18px;
  padding-top: 16px;
  border-top: 1px solid var(--line-subtle);
}

.task-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 10px;
}

.task-head h3 {
  margin: 0;
  font-size: 14px;
}

.muted {
  color: var(--ink-muted);
  font-size: 12.5px;
}

.task-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.task-item {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 14px;
  padding: 12px 14px;
  border: 1px solid var(--line-subtle);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
}

.task-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.task-title-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.task-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 14px;
  font-size: 12px;
  color: var(--ink-secondary);
}

.bar-track {
  position: relative;
  height: 5px;
  border-radius: 999px;
  background: var(--bg-recessed);
  overflow: hidden;
  max-width: 440px;
}

.bar-fill {
  height: 100%;
  background: var(--accent);
  transition: width 0.3s ease;
}

.bar-fill.indeterminate {
  width: 38%;
  animation: slide-bar 1.3s ease-in-out infinite;
}

@keyframes slide-bar {
  0% {
    transform: translateX(-100%);
  }
  100% {
    transform: translateX(300%);
  }
}

.task-err {
  font-size: 12.5px;
  color: var(--signal-err);
  word-break: break-word;
}

.task-actions {
  display: flex;
  gap: 8px;
  flex-shrink: 0;
}

.log-box {
  margin-top: 12px;
  border-radius: var(--radius-sm);
  overflow: hidden;
  border: 1px solid var(--line-subtle);
}

.log-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 7px 12px;
  background: #1e293b;
  color: #cbd5e1;
  font-size: 12px;
}

.console-log {
  margin: 0;
  max-height: 260px;
  padding: 12px 14px;
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12px;
  line-height: 1.5;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}

@media (max-width: 980px) {
  .form-grid {
    grid-template-columns: 1fr 1fr;
  }
}

@media (max-width: 640px) {
  .form-grid,
  .adv-grid {
    grid-template-columns: 1fr;
  }

  .task-item {
    flex-direction: column;
  }
}
</style>
