<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { ingestApi } from '@/api/endpoints'
import { formatBytes, formatTime } from '@/api/http'
import {
  shouldUseChunkedUpload,
  uploadFilesInChunks,
  type ChunkUploadProgress,
} from '@/utils/chunkUploader'
import type {
  GitCollectMode,
  IngestAnalysis,
  IngestSourceType,
  IngestStageMode,
  IngestTask,
} from '@/types/api'

const emit = defineEmits<{
  imported: []
}>()

const sourceType = ref<IngestSourceType>('files')
const gitAuthMode = ref<'none' | 'password' | 'token'>('none')
const form = reactive({
  name: '',
  instruction: '',
  gitUrl: '',
  gitBranch: '',
  gitUsername: '',
  gitPassword: '',
  gitToken: '',
  gitMode: 'both' as GitCollectMode,
  gitCommitStart: 1,
  gitCommitEnd: 200,
  webUrls: '',
})
const selectedFiles = ref<File[]>([])

const analyzing = ref(false)
const previewing = ref(false)
const converting = ref(false)
const errorMsg = ref('')
const uploadProgress = ref<ChunkUploadProgress | null>(null)
const analyzeStageText = ref('')
let uploadAbortController: AbortController | null = null

const selectedTotalBytes = computed(() =>
  selectedFiles.value.reduce((acc, f) => acc + f.size, 0),
)
const willUseChunkedUpload = computed(
  () => sourceType.value === 'files' && shouldUseChunkedUpload(selectedFiles.value),
)

// 当前 AI 分析与试转预览结果（支持用户手动纠正）
const analysis = ref<IngestAnalysis | null>(null)
const editStage = ref<IngestStageMode>('both')
const editUseAi = ref(true)
const editSkipDuplicates = ref(true)
const editName = ref('')
const editInstruction = ref('')
const editSystemPrompt = ref('')
// 可选切片上限：both/sft 模式下控制 SFT 精选切片数（留空或 0 表示处理全部）
const editMaxChunks = ref<string>('')

const parsedMaxChunks = computed(() => {
  const n = Number(editMaxChunks.value)
  if (!Number.isFinite(n) || n <= 0) return 0
  return Math.floor(n)
})

const ptPoolCount = computed(() => {
  if (!analysis.value) return 0
  return analysis.value.ptChunkCount ?? analysis.value.totalChunks
})

const sftPoolCount = computed(() => {
  if (!analysis.value) return 0
  return analysis.value.sftChunkCount ?? analysis.value.totalChunks
})

const duplicatePtCount = computed(() => analysis.value?.duplicatePtChunks ?? 0)
const duplicateSftCount = computed(() => analysis.value?.duplicateSftChunks ?? 0)

const activePtPoolCount = computed(() =>
  Math.max(0, ptPoolCount.value - (editSkipDuplicates.value ? duplicatePtCount.value : 0)),
)

const activeSftPoolCount = computed(() =>
  Math.max(0, sftPoolCount.value - (editSkipDuplicates.value ? duplicateSftCount.value : 0)),
)

const effectiveChunkCount = computed(() => {
  if (!analysis.value) return 0
  const baseTotal = editStage.value === 'pt' ? activePtPoolCount.value : activeSftPoolCount.value
  if (parsedMaxChunks.value > 0 && parsedMaxChunks.value < baseTotal) {
    return parsedMaxChunks.value
  }
  return baseTotal
})

const hasRelevantDuplicates = computed(() => {
  if (editStage.value === 'pt') return duplicatePtCount.value > 0
  if (editStage.value === 'sft') return duplicateSftCount.value > 0
  return duplicatePtCount.value > 0 || duplicateSftCount.value > 0
})

const hasRemainingChunks = computed(() => {
  if (!analysis.value) return false
  if (editStage.value === 'both') {
    return activePtPoolCount.value > 0 || effectiveChunkCount.value > 0
  }
  return effectiveChunkCount.value > 0
})

const effectiveAiCalls = computed(() => {
  if (!analysis.value || editStage.value === 'pt') return 0
  if (analysis.value.supportsDirectSft && !editUseAi.value) return 0
  const allSftSkippedOnServer =
    duplicateSftCount.value > 0 && sftPoolCount.value <= duplicateSftCount.value
  if (allSftSkippedOnServer && !editSkipDuplicates.value && editUseAi.value) {
    return effectiveChunkCount.value
  }
  if ((analysis.value.estimatedAiCalls ?? 0) <= 0 && (analysis.value.defaultSftMaxChunks ?? 0) <= 0 && !analysis.value.aiUsed) {
    // 现成标准 SFT JSONL 或未配置 AI 时免调用 AI
    return 0
  }
  if ((analysis.value.estimatedAiCalls ?? 0) <= 0) return 0
  return effectiveChunkCount.value
})

const effectiveAiSeconds = computed(() =>
  effectiveAiCalls.value > 0 ? Math.ceil(effectiveAiCalls.value * 1.8) : 0,
)

const effectiveEstimatedSamples = computed(() => {
  if (!analysis.value) return 0
  if (editStage.value === 'pt') {
    return effectiveChunkCount.value
  }
  if (effectiveAiCalls.value > 0) {
    return effectiveChunkCount.value * 2
  }
  if (analysis.value.supportsDirectSft) {
    return Math.min(analysis.value.commitCount, effectiveChunkCount.value)
  }
  return analysis.value.estimatedSamples
})

function formatDurationHint(seconds: number): string {
  if (seconds <= 0) return '秒级完成'
  if (seconds < 60) return `约 ${seconds} 秒`
  const mins = Math.ceil(seconds / 60)
  if (mins < 60) return `约 ${mins} 分钟`
  const hours = (seconds / 3600).toFixed(1)
  return `约 ${hours} 小时`
}

function stageBadgeLabel(stage: IngestStageMode): string {
  if (stage === 'both') return '双数据集（PT + SFT 自动拆分）'
  if (stage === 'pt') return 'PT（增量预训练）'
  return 'SFT（指令对话微调）'
}

// 后台转换任务列表
const tasks = ref<IngestTask[]>([])
const expandedLogTaskId = ref('')
const activeIdsBefore = new Set<string>()
let pollTimer: number | null = null

const hasRunningTask = computed(() =>
  tasks.value.some((t) => t.status === 'running' || t.status === 'queued'),
)

function onFilesChange(event: Event) {
  const input = event.target as HTMLInputElement
  selectedFiles.value = input.files ? Array.from(input.files) : []
  if (selectedFiles.value.length > 0 && !form.name) {
    form.name = selectedFiles.value[0].name.replace(/\.(zip|docx|xlsx|xlsm|pptx|jsonl|json|md|txt|csv)$/i, '')
  }
}

async function handleAnalyze() {
  errorMsg.value = ''
  if (sourceType.value === 'files' && selectedFiles.value.length === 0) {
    errorMsg.value = '请先选择源码文件、文档或 .zip 压缩包'
    return
  }
  if (sourceType.value === 'git' && !form.gitUrl.trim()) {
    errorMsg.value = '请填写 Git 仓库的 http:// 或 https:// 链接'
    return
  }
  if (sourceType.value === 'git' && gitAuthMode.value === 'password') {
    if (!form.gitUsername.trim() || !form.gitPassword.trim()) {
      errorMsg.value = '使用账号密码认证时，请同时填写 Git 账号与密码'
      return
    }
  }
  if (sourceType.value === 'git' && gitAuthMode.value === 'token' && !form.gitToken.trim()) {
    errorMsg.value = '使用令牌认证时，请填写私有仓库访问令牌'
    return
  }
  if (sourceType.value === 'git' && form.gitMode !== 'snapshot') {
    const startVal = Number(form.gitCommitStart)
    const endVal = Number(form.gitCommitEnd)
    if (!Number.isFinite(startVal) || startVal < 1) {
      errorMsg.value = '提交范围的起始序号必须为不小于 1 的整数'
      return
    }
    if (!Number.isFinite(endVal) || endVal < 1) {
      errorMsg.value = '提交范围的结束序号必须为不小于 1 的整数'
      return
    }
    const cleanStart = Math.floor(startVal)
    const cleanEnd = Math.floor(endVal)
    if (cleanStart > cleanEnd) {
      errorMsg.value = `提交范围无效：起始序号（${cleanStart}）不能大于结束序号（${cleanEnd}）`
      return
    }
    form.gitCommitStart = cleanStart
    form.gitCommitEnd = cleanEnd
  }
  if (sourceType.value === 'urls' && !form.webUrls.trim()) {
    errorMsg.value = '请至少填写一个网页链接'
    return
  }

  analyzing.value = true
  uploadProgress.value = null
  analyzeStageText.value = ''
  uploadAbortController = new AbortController()
  const signal = uploadAbortController.signal
  try {
    let directFiles: File[] | undefined
    let uploadIds: string[] | undefined

    if (sourceType.value === 'files') {
      const staged = await uploadFilesInChunks(
        selectedFiles.value,
        (progress) => {
          uploadProgress.value = progress
        },
        signal,
      )
      if (staged.uploadIds.length > 0) {
        uploadIds = staged.uploadIds
        analyzeStageText.value = '分片上传完成，正在解压扫描并由 AI 试转预览…'
      } else {
        directFiles = staged.directFiles
      }
    }

    const res = await ingestApi.analyze(
      {
        name: form.name.trim(),
        sourceType: sourceType.value,
        instruction: form.instruction.trim(),
        gitUrl: form.gitUrl.trim(),
        gitBranch: form.gitBranch.trim(),
        gitUsername: gitAuthMode.value === 'password' ? form.gitUsername.trim() : '',
        gitPassword: gitAuthMode.value === 'password' ? form.gitPassword.trim() : '',
        gitToken: gitAuthMode.value === 'token' ? form.gitToken.trim() : '',
        gitMode: sourceType.value === 'git' ? form.gitMode : undefined,
        gitCommitStart:
          sourceType.value === 'git' && form.gitMode !== 'snapshot'
            ? form.gitCommitStart
            : undefined,
        gitCommitEnd:
          sourceType.value === 'git' && form.gitMode !== 'snapshot'
            ? form.gitCommitEnd
            : undefined,
        webUrls: form.webUrls.trim(),
        files: directFiles,
        uploadIds,
      },
      signal,
    )
    applyAnalysis(res.analysis, true)
  } catch (err) {
    if (err instanceof DOMException && err.name === 'AbortError') {
      errorMsg.value = '已取消文件上传'
    } else {
      errorMsg.value = err instanceof Error ? err.message : '采集与智能分析失败'
    }
  } finally {
    analyzing.value = false
    uploadProgress.value = null
    analyzeStageText.value = ''
    uploadAbortController = null
  }
}

function handleAbortUpload() {
  uploadAbortController?.abort()
}

function applyAnalysis(data: IngestAnalysis, resetLimit = false) {
  analysis.value = data
  editStage.value = data.recommendedStage || 'sft'
  editUseAi.value = data.useAi
  editSkipDuplicates.value = data.skipDuplicates ?? true
  editName.value = data.name
  editInstruction.value = data.instruction
  editSystemPrompt.value = data.systemPrompt
  if (resetLimit) {
    editMaxChunks.value =
      data.defaultSftMaxChunks && data.defaultSftMaxChunks > 0
        ? String(data.defaultSftMaxChunks)
        : ''
  }
}

async function handleRePreview(targetStage?: IngestStageMode, targetUseAi?: boolean) {
  if (!analysis.value) return
  const stageChanged = Boolean(targetStage && targetStage !== editStage.value)
  if (targetStage) {
    editStage.value = targetStage
  }
  if (typeof targetUseAi === 'boolean') {
    editUseAi.value = targetUseAi
  }
  errorMsg.value = ''
  previewing.value = true
  try {
    const res = await ingestApi.rePreview(analysis.value.sessionId, {
      stage: editStage.value,
      instruction: editInstruction.value.trim(),
      systemPrompt: editSystemPrompt.value.trim(),
      useAi: editUseAi.value,
      skipDuplicates: editSkipDuplicates.value,
    })
    applyAnalysis(res.analysis, stageChanged)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '重新试转预览失败'
  } finally {
    previewing.value = false
  }
}

async function handleStartConvert() {
  if (!analysis.value) return
  errorMsg.value = ''
  converting.value = true
  try {
    const res = await ingestApi.startConvert(analysis.value.sessionId, {
      name: editName.value.trim() || analysis.value.name,
      stage: editStage.value,
      instruction: editInstruction.value.trim(),
      systemPrompt: editSystemPrompt.value.trim(),
      useAi: editUseAi.value,
      maxChunks: parsedMaxChunks.value > 0 ? parsedMaxChunks.value : undefined,
      skipDuplicates: editSkipDuplicates.value,
    })
    const createdList = res.tasks && res.tasks.length > 0 ? res.tasks : [res.task]
    for (const item of createdList) {
      activeIdsBefore.add(item.id)
    }
    expandedLogTaskId.value = createdList[createdList.length - 1]?.id || res.task.id
    analysis.value = null
    form.gitPassword = ''
    form.gitToken = ''
    await fetchTasks()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '启动全量转换失败'
  } finally {
    converting.value = false
  }
}

// 记录单个队列任务的进行中动作（格式：`cancel:${id}` / `resume:${id}` / `delete:${id}`），用于按钮加载态与防重复点击。
const busyTaskAction = ref('')

async function handleCancelTask(taskId: string) {
  errorMsg.value = ''
  busyTaskAction.value = `cancel:${taskId}`
  try {
    await ingestApi.cancelTask(taskId)
    await fetchTasks()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '取消任务失败'
  } finally {
    busyTaskAction.value = ''
  }
}

async function handleResumeTask(taskId: string) {
  errorMsg.value = ''
  busyTaskAction.value = `resume:${taskId}`
  try {
    await ingestApi.resumeTask(taskId)
    activeIdsBefore.add(taskId)
    await fetchTasks()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '断点续跑失败'
  } finally {
    busyTaskAction.value = ''
  }
}

async function handleDeleteTask(task: IngestTask) {
  if (!window.confirm(`确认删除转换任务「${task.name}」及其切片断点缓存吗？`)) return
  errorMsg.value = ''
  busyTaskAction.value = `delete:${task.id}`
  try {
    await ingestApi.deleteTask(task.id)
    // 手动删除排队任务不属于“入库完成”，从活跃追踪集合移出避免误触发刷新。
    activeIdsBefore.delete(task.id)
    if (expandedLogTaskId.value === task.id) expandedLogTaskId.value = ''
    await fetchTasks()
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '删除任务失败'
  } finally {
    busyTaskAction.value = ''
  }
}

async function fetchTasks() {
  try {
    const res = await ingestApi.listTasks()
    const list = res.tasks || []
    const currentIds = new Set(list.map((t) => t.id))
    let newlySucceeded = false
    for (const id of activeIdsBefore) {
      // 后端在任务入库完成后会自动从队列删除该记录，因此原活跃任务消失即代表已入库完成。
      if (!currentIds.has(id)) {
        newlySucceeded = true
        break
      }
    }
    if (!newlySucceeded) {
      for (const t of list) {
        if (t.status === 'succeeded' && activeIdsBefore.has(t.id)) {
          newlySucceeded = true
          break
        }
      }
    }
    activeIdsBefore.clear()
    for (const t of list) {
      if (t.status === 'running' || t.status === 'queued') {
        activeIdsBefore.add(t.id)
      }
    }
    if (expandedLogTaskId.value && !currentIds.has(expandedLogTaskId.value)) {
      expandedLogTaskId.value = ''
    }
    tasks.value = list
    if (newlySucceeded) {
      emit('imported')
    }
    syncPolling()
  } catch {
    // 忽略单次轮询波动
  }
}

function syncPolling() {
  if (hasRunningTask.value && pollTimer === null) {
    pollTimer = window.setInterval(() => {
      void fetchTasks()
    }, 2000)
  } else if (!hasRunningTask.value && pollTimer !== null) {
    window.clearInterval(pollTimer)
    pollTimer = null
  }
}

function taskStatusLabel(status: IngestTask['status']): string {
  switch (status) {
    case 'queued':
      return '排队中'
    case 'running':
      return '转换中'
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

function taskStatusClass(status: IngestTask['status']): string {
  switch (status) {
    case 'queued':
    case 'running':
      return 'badge-running'
    case 'succeeded':
      return 'badge-succeeded'
    case 'failed':
      return 'badge-failed'
    default:
      return 'badge-neutral'
  }
}

onMounted(() => {
  void fetchTasks()
})

onUnmounted(() => {
  uploadAbortController?.abort()
  if (pollTimer !== null) {
    window.clearInterval(pollTimer)
    pollTimer = null
  }
})
</script>

<template>
  <section class="panel smart-box">
    <div class="section-head">
      <div>
        <h2>AI 智能资料导入与格式化</h2>
        <p class="desc">
          直接上传源码、办公文档（Word <code>.docx</code> / Excel <code>.xlsx</code> / PPT <code>.pptx</code>）或 ZIP，或粘贴 Git 仓库、网页链接，再说一句你的训练目标：AI 自动识别分类为
          <code>SFT（指令对话）</code> 或 <code>PT（增量预训练）</code> 并先试转 3 条供你核对或纠正。
        </p>
      </div>
      <div class="source-tabs">
        <button
          type="button"
          class="tab-btn"
          :class="{ active: sourceType === 'files' }"
          @click="sourceType = 'files'; errorMsg = ''"
        >
          文件 / 代码 ZIP
        </button>
        <button
          type="button"
          class="tab-btn"
          :class="{ active: sourceType === 'git' }"
          @click="sourceType = 'git'; errorMsg = ''"
        >
          Git 仓库链接
        </button>
        <button
          type="button"
          class="tab-btn"
          :class="{ active: sourceType === 'urls' }"
          @click="sourceType = 'urls'; errorMsg = ''"
        >
          网页内容链接
        </button>
      </div>
    </div>

    <form class="ingest-form" @submit.prevent="handleAnalyze">
      <div v-if="sourceType === 'files'" class="grid-2">
        <div>
          <label class="field-label" for="ing-files">
            选择源码、办公文档（.docx/.xlsx/.pptx）或 .zip 压缩包（多选，大文件自动 5MB 分片上传，单文件最高 2GB）
          </label>
          <input
            id="ing-files"
            class="input file-input"
            type="file"
            multiple
            accept=".docx,.xlsx,.xlsm,.pptx,.zip,.go,.py,.ts,.tsx,.js,.jsx,.vue,.java,.rs,.c,.cpp,.h,.cs,.php,.rb,.sql,.sh,.md,.txt,.csv,.json,.jsonl,.yaml,.yml,.html"
            @change="onFilesChange"
          />
          <div v-if="selectedFiles.length > 0" class="hint mono">
            已选 {{ selectedFiles.length }} 个文件（共 {{ formatBytes(selectedTotalBytes) }}）：{{
              selectedFiles.slice(0, 3).map((f) => f.name).join('、')
            }}{{ selectedFiles.length > 3 ? '…' : '' }}
            <span v-if="willUseChunkedUpload"> · 将自动启用 5MB 分片上传</span>
          </div>
        </div>
        <div>
          <label class="field-label" for="ing-name-files">数据集名称（选填）</label>
          <input
            id="ing-name-files"
            v-model="form.name"
            class="input"
            placeholder="留空自动按文件名命名"
          />
        </div>
      </div>

      <div v-else-if="sourceType === 'git'" class="git-box">
        <div class="grid-3">
          <div>
            <label class="field-label" for="ing-git-url">Git 仓库地址（http / https）</label>
            <input
              id="ing-git-url"
              v-model="form.gitUrl"
              class="input mono"
              placeholder="例如 https://github.com/org/repo.git"
            />
          </div>
          <div>
            <label class="field-label" for="ing-git-branch">分支（选填）</label>
            <input
              id="ing-git-branch"
              v-model="form.gitBranch"
              class="input mono"
              placeholder="留空拉取默认分支"
            />
          </div>
          <div>
            <label class="field-label" for="ing-git-auth-mode">认证方式（凭据仅用于本次克隆，不落盘）</label>
            <select id="ing-git-auth-mode" v-model="gitAuthMode" class="select">
              <option value="none">公开仓库（免认证）</option>
              <option value="password">账号密码（Username + Password）</option>
              <option value="token">访问令牌 / 密钥（Token）</option>
            </select>
          </div>
        </div>

        <div v-if="gitAuthMode === 'password'" class="grid-2" style="margin-top: 12px">
          <div>
            <label class="field-label" for="ing-git-user">Git 账号（Username / 邮箱）</label>
            <input
              id="ing-git-user"
              v-model="form.gitUsername"
              class="input mono"
              autocomplete="off"
              placeholder="例如 username 或 user@example.com"
            />
          </div>
          <div>
            <label class="field-label" for="ing-git-pass">Git 密码（Password，不落盘）</label>
            <input
              id="ing-git-pass"
              v-model="form.gitPassword"
              class="input mono"
              type="password"
              autocomplete="new-password"
              placeholder="输入登录密码或个人访问密码"
            />
          </div>
        </div>

        <div v-else-if="gitAuthMode === 'token'" style="margin-top: 12px">
          <label class="field-label" for="ing-git-token">私有仓库令牌 / 密钥（Token，不落盘）</label>
          <input
            id="ing-git-token"
            v-model="form.gitToken"
            class="input mono"
            type="password"
            autocomplete="off"
            placeholder="填写私有仓库个人访问令牌（Personal Access Token）"
          />
        </div>

        <div class="grid-2" style="margin-top: 12px">
          <div>
            <label class="field-label" for="ing-git-mode">采集内容模式</label>
            <select id="ing-git-mode" v-model="form.gitMode" class="select">
              <option value="both">源码快照 + 最近提交历史（推荐：自动拆分 PT + SFT 双数据集）</option>
              <option value="commits">仅挖掘 Git 提交历史（Commit + Diff → SFT）</option>
              <option value="snapshot">仅抓取当前源码快照（适合 PT 增量预训练或按模块生成问答）</option>
            </select>
          </div>
          <div v-if="form.gitMode !== 'snapshot'">
            <label class="field-label" for="ing-git-start">
              挖掘提交范围（最新倒序，跳过合并与锁文件；超出仓库总数自动按最高为准）
            </label>
            <div class="commit-range-row">
              <input
                id="ing-git-start"
                v-model.number="form.gitCommitStart"
                type="number"
                min="1"
                step="1"
                class="input mono"
                placeholder="起始（如 1 或 600）"
                aria-label="提交范围起始序号"
              />
              <span class="range-sep">~</span>
              <input
                id="ing-git-end"
                v-model.number="form.gitCommitEnd"
                type="number"
                min="1"
                step="1"
                class="input mono"
                placeholder="结束（如 200 或 1500）"
                aria-label="提交范围结束序号"
              />
            </div>
          </div>
          <div v-else>
            <label class="field-label" for="ing-git-name">数据集名称（选填）</label>
            <input id="ing-git-name" v-model="form.name" class="input" placeholder="留空自动使用仓库名" />
          </div>
        </div>
      </div>

      <div v-else class="grid-url">
        <div>
          <label class="field-label" for="ing-urls">网页链接（每行一个，最多 30 个，支持技术文档/博客/纯文本）</label>
          <textarea
            id="ing-urls"
            v-model="form.webUrls"
            class="textarea mono"
            rows="3"
            placeholder="https://example.com/docs/intro&#10;https://example.com/docs/api"
          />
        </div>
        <div>
          <label class="field-label" for="ing-name-url">数据集名称（选填）</label>
          <input
            id="ing-name-url"
            v-model="form.name"
            class="input"
            placeholder="例如：内部接口文档集"
          />
        </div>
      </div>

      <div>
        <label class="field-label" for="ing-inst">
          告诉 AI 你想怎么处理这些资料（选填，支持自然语言）
        </label>
        <textarea
          id="ing-inst"
          v-model="form.instruction"
          class="textarea"
          rows="2"
          placeholder="例如：这是我们团队的 GoFrame 后端源码，想让模型学会按这套目录分层和错误处理规范写新接口；或者：直接原样切块做代码增量预训练。"
        />
      </div>

      <div class="form-footer">
        <span class="hint">
          自动过滤 <code>node_modules</code> / <code>.git</code> / 锁文件 / 二进制文件；大体积 ZIP 自动分片上传并流式解压；先预览 3 条再全量转换。
        </span>
        <div class="footer-actions">
          <button
            v-if="analyzing && uploadProgress"
            type="button"
            class="btn btn-danger btn-sm"
            @click="handleAbortUpload"
          >
            取消上传
          </button>
          <button
            type="submit"
            class="btn btn-primary"
            :class="{ 'is-loading': analyzing }"
            :disabled="analyzing"
          >
            <span v-if="analyzing" class="btn-spinner" aria-hidden="true" />
            {{
              analyzing
                ? analyzeStageText
                  ? '正在解压并由 AI 分析…'
                  : uploadProgress
                    ? `分片上传中 ${uploadProgress.percent}%…`
                    : '正在采集并由 AI 分析…'
                : '采集并由 AI 智能分析'
            }}
          </button>
        </div>
      </div>

      <div v-if="analyzing && (uploadProgress || analyzeStageText)" class="upload-progress-box">
        <div class="upload-progress-head mono">
          <span v-if="analyzeStageText">{{ analyzeStageText }}</span>
          <span v-else-if="uploadProgress">
            正在分片上传（{{ uploadProgress.fileIndex }}/{{ uploadProgress.fileCount }}）：{{
              uploadProgress.fileName
            }}
            · 第 {{ uploadProgress.uploadedChunks }}/{{ uploadProgress.totalChunks }} 片
          </span>
          <span v-if="uploadProgress">
            {{ formatBytes(uploadProgress.uploadedBytes) }} / {{ formatBytes(uploadProgress.totalBytes) }}（{{
              uploadProgress.percent
            }}%）
          </span>
        </div>
        <div class="progress-track upload-track">
          <div
            class="progress-fill"
            :style="{ width: `${Math.max(3, uploadProgress ? uploadProgress.percent : 100)}%` }"
          />
        </div>
      </div>
    </form>

    <div v-if="errorMsg" class="alert-err" style="margin-top: 12px">{{ errorMsg }}</div>

    <!-- AI 分类推荐 + 手动纠正 + 试转预览确认区 -->
    <div v-if="analysis" class="review-box">
      <div class="review-head">
        <div>
          <h3>AI 分析结果与人工核对</h3>
          <div class="stats-row mono">
            <span>来源：{{ analysis.sourceLabel }}</span>
            <span>有效文件：{{ analysis.totalFiles }}（已过滤噪音 {{ analysis.skippedFiles }}）</span>
            <span>总字符：{{ analysis.totalChars.toLocaleString() }}</span>
            <span>PT 块数：{{ activePtPoolCount }}<template v-if="duplicatePtCount > 0">（原 {{ ptPoolCount }}）</template></span>
            <span v-if="editStage !== 'pt'">SFT 切片：{{ effectiveChunkCount }} / {{ sftPoolCount }}</span>
            <span>
              预计调 AI：{{
                effectiveAiCalls > 0
                  ? `约 ${effectiveAiCalls} 次（${formatDurationHint(effectiveAiSeconds)}）`
                  : '0 次（零 Token · 秒完）'
              }}
            </span>
          </div>
        </div>
        <button type="button" class="btn btn-sm" @click="analysis = null">关闭预览</button>
      </div>

      <div v-if="hasRelevantDuplicates" class="dedup-bar">
        <div class="dedup-text">
          <strong>指纹查重提示：</strong>
          <template v-if="editStage === 'pt'">
            命中 {{ duplicatePtCount }}/{{ ptPoolCount }} 块历史已采集 PT 切片
          </template>
          <template v-else-if="editStage === 'sft'">
            命中 {{ duplicateSftCount }}/{{ sftPoolCount }} 块历史已采集 SFT 切片
          </template>
          <template v-else>
            命中 PT 重复 {{ duplicatePtCount }}/{{ ptPoolCount }} 块、SFT 重复 {{ duplicateSftCount }}/{{ sftPoolCount }} 块
          </template>
          <span v-if="editSkipDuplicates">，已自动过滤避免重复消耗 AI Token</span>
          <span v-else>，当前将强制重新生成全部切片</span>
        </div>
        <label class="dedup-check">
          <input v-model="editSkipDuplicates" type="checkbox" />
          <span>跳过已采集过的重复切片（省 AI Token）</span>
        </label>
      </div>

      <div v-if="analysis.truncationNotice" class="alert-warn">
        {{ analysis.truncationNotice }}
      </div>

      <div v-if="effectiveAiCalls > 2000" class="alert-warn">
        提示：当前 SFT 预计调用 AI <strong>{{ effectiveAiCalls }}</strong> 次（预计耗时
        <strong>{{ formatDurationHint(effectiveAiSeconds) }}</strong>），队列支持断点续跑与重启不丢进度；如需控制单次耗时，可在下方按需填写切片上限。
      </div>

      <div class="reason-banner">
        <span
          class="badge"
          :class="analysis.recommendedStage === 'pt' ? 'badge-running' : 'badge-succeeded'"
        >
          {{ analysis.aiUsed ? 'AI 推荐' : '智能推荐' }}：{{ stageBadgeLabel(analysis.recommendedStage) }}
        </span>
        <span class="reason-text">{{ analysis.reason }}</span>
      </div>

      <div class="mode-switch" :class="{ 'mode-switch-3': analysis.supportsBoth }">
        <button
          v-if="analysis.supportsBoth"
          type="button"
          class="mode-card"
          :class="{ selected: editStage === 'both' }"
          :disabled="previewing"
          @click="handleRePreview('both')"
        >
          <div class="mode-title">双数据集 · PT + SFT 自动拆分（推荐）</div>
          <div class="mode-desc">
            一次自动生成 2 份数据集：全量源码做 PT（零 Token 秒完）+ 精选核心片段/提交历史做 SFT
          </div>
        </button>
        <button
          type="button"
          class="mode-card"
          :class="{ selected: editStage === 'sft' }"
          :disabled="previewing"
          @click="handleRePreview('sft')"
        >
          <div class="mode-title">仅 SFT · 指令对话微调（messages）</div>
          <div class="mode-desc">仅生成问答/写代码任务对，适合直接训练模型听懂需求按规范输出</div>
        </button>
        <button
          type="button"
          class="mode-card"
          :class="{ selected: editStage === 'pt' }"
          :disabled="previewing"
          @click="handleRePreview('pt')"
        >
          <div class="mode-title">仅 PT · 源码/纯文本增量预训练（text）</div>
          <div class="mode-desc">零 Token 成本、秒级原样切块保留文件路径，适合大代码库先灌知识</div>
        </button>
      </div>

      <div v-if="editStage === 'both'" class="dual-plan-box">
        <div class="dual-plan-item">
          <span class="badge badge-running">数据集 1 · PT</span>
          <strong class="mono">{{ (editName || analysis.name) + '-PT' }}</strong>
          <span class="hint" style="margin: 0">
            <template v-if="activePtPoolCount > 0">
              待处理 {{ activePtPoolCount }} 条原始源码/文档片段 · <code>text</code> · 0 Token 秒级入库
            </template>
            <template v-else>
              全部 {{ ptPoolCount }} 块均已存在，自动跳过（本次仅生成 SFT）
            </template>
          </span>
        </div>
        <div class="dual-plan-item">
          <span class="badge badge-succeeded">数据集 2 · SFT</span>
          <strong class="mono">{{ (editName || analysis.name) + '-SFT' }}</strong>
          <span class="hint" style="margin: 0">
            <template v-if="effectiveChunkCount > 0">
              {{
                analysis.supportsDirectSft
                  ? `基于 ${effectiveChunkCount} 条 Git 提交历史`
                  : `待处理 ${effectiveChunkCount}/${activeSftPoolCount} 块`
              }}
              · 预计约 {{ effectiveEstimatedSamples }} 条 <code>messages</code> ·
              {{
                effectiveAiCalls > 0
                  ? `调 AI ${effectiveAiCalls} 次（${formatDurationHint(effectiveAiSeconds)}）`
                  : '0 Token 秒级入库'
              }}
            </template>
            <template v-else>
              全部 {{ sftPoolCount }} 块均已存在，自动跳过（0 Token，本次仅生成 PT）
            </template>
          </span>
        </div>
      </div>

      <div class="edit-grid" :class="{ 'edit-grid-3': editStage !== 'pt' }">
        <div>
          <label class="field-label" for="rev-name">
            {{ editStage === 'both' ? '数据集名称前缀（自动加 -PT / -SFT）' : '入库数据集名称' }}
          </label>
          <input id="rev-name" v-model="editName" class="input" />
        </div>
        <div>
          <label class="field-label" for="rev-max-chunks">
            {{
              editStage === 'pt'
                ? `最大处理切片数（留空或 0 表示全量 ${ptPoolCount} 块）`
                : `SFT 最大处理切片数（留空或 0 表示全部 ${sftPoolCount} 块，默认不限制）`
            }}
          </label>
          <input
            id="rev-max-chunks"
            v-model="editMaxChunks"
            type="number"
            min="0"
            class="input mono"
            placeholder="留空 = 不限制（提取全部切片）"
          />
        </div>
        <div v-if="editStage !== 'pt'">
          <label class="field-label" for="rev-sys">系统角色提示词（System Prompt，可修改）</label>
          <input id="rev-sys" v-model="editSystemPrompt" class="input" />
        </div>
      </div>

      <div v-if="editStage !== 'pt' && analysis.supportsDirectSft" class="commit-mode-bar">
        <span class="hint" style="margin: 0">检测到 {{ analysis.commitCount }} 条 Git 提交记录，SFT 生成方式：</span>
        <div class="source-tabs">
          <button
            type="button"
            class="tab-btn"
            :class="{ active: editUseAi }"
            :disabled="previewing"
            @click="handleRePreview(editStage, true)"
          >
            AI 润色升级（扩写需求与思路，效果最好）
          </button>
          <button
            type="button"
            class="tab-btn"
            :class="{ active: !editUseAi }"
            :disabled="previewing"
            @click="handleRePreview(editStage, false)"
          >
            免 AI 零成本直出（直接用 Commit + Diff，秒级入库）
          </button>
        </div>
      </div>

      <div v-if="editStage !== 'pt'" class="repreview-row">
        <input
          v-model="editInstruction"
          class="input"
          placeholder="想调整生成风格？改一句说明再点重新试转预览"
        />
        <button
          type="button"
          class="btn btn-sm"
          :class="{ 'is-loading': previewing }"
          :disabled="previewing"
          @click="handleRePreview()"
        >
          <span v-if="previewing" class="btn-spinner" aria-hidden="true" />
          {{ previewing ? '试转中…' : '重新试转 3 条预览' }}
        </button>
      </div>

      <div v-if="analysis.previewWarning" class="alert-err">{{ analysis.previewWarning }}</div>

      <div v-if="editStage === 'both' && analysis.ptPreviewSamples && analysis.ptPreviewSamples.length > 0" class="preview-wrap">
        <div class="preview-title">
          PT 预览样本（前 {{ analysis.ptPreviewSamples.length }} 条 · 目标格式 <code>text</code>）
        </div>
        <pre class="preview-code mono">{{ JSON.stringify(analysis.ptPreviewSamples, null, 2) }}</pre>
      </div>

      <div class="preview-wrap">
        <div class="preview-title">
          {{ editStage === 'both' ? 'SFT 试转样本预览' : '试转样本预览' }}（前 {{ analysis.previewSamples.length }} 条 · 目标格式
          <code>{{ editStage === 'pt' ? 'text' : 'messages' }}</code>）
        </div>
        <pre class="preview-code mono">{{
          analysis.previewSamples.length > 0
            ? JSON.stringify(analysis.previewSamples, null, 2)
            : '暂无预览样本'
        }}</pre>
      </div>

      <div class="confirm-bar">
        <span class="hint">
          <template v-if="!hasRemainingChunks">
            当前所选模式下全部切片均已存在于历史数据集中，无需重复生成；如需强制重采请取消勾选上方「跳过已采集过的重复切片」。
          </template>
          <template v-else>
            确认模式和预览样本符合预期后点击生成；后台异步处理期间可继续浏览其他页面。
          </template>
        </span>
        <button
          type="button"
          class="btn btn-primary"
          :class="{ 'is-loading': converting }"
          :disabled="converting || previewing || !hasRemainingChunks"
          @click="handleStartConvert"
        >
          <span v-if="converting" class="btn-spinner" aria-hidden="true" />
          {{
            converting
              ? '正在启动…'
              : !hasRemainingChunks
                ? '全部切片均已采集过（无需重复生成）'
                : editStage === 'both'
                  ? activePtPoolCount > 0 && effectiveChunkCount > 0
                    ? `一键拆分生成 PT（${activePtPoolCount} 块）+ SFT（${effectiveChunkCount} 块）`
                    : activePtPoolCount > 0
                      ? `仅生成增量 PT（${activePtPoolCount} 块，SFT 已全部跳过）`
                      : `仅生成增量 SFT（${effectiveChunkCount} 块，PT 已全部跳过）`
                  : effectiveChunkCount < (editStage === 'pt' ? activePtPoolCount : activeSftPoolCount)
                    ? `确认采用 ${editStage.toUpperCase()} 模式，处理精选 ${effectiveChunkCount}/${
                        editStage === 'pt' ? activePtPoolCount : activeSftPoolCount
                      } 块`
                    : `确认采用 ${editStage.toUpperCase()} 模式，生成 ${effectiveChunkCount} 块`
          }}
        </button>
      </div>
    </div>

    <!-- 后台转换任务进度 -->
    <div v-if="tasks.length > 0" class="tasks-box">
      <div class="tasks-head">
        <h3>智能转换队列</h3>
        <span class="hint">支持多任务排队与防重启自动断点续跑，入库完成后自动移出队列并刷新下方「我的数据集」</span>
      </div>
      <div class="task-list">
        <div v-for="t in tasks" :key="t.id" class="task-item">
          <div class="task-main">
            <div class="task-top">
              <strong>{{ t.name }}</strong>
              <span class="badge" :class="taskStatusClass(t.status)">{{ taskStatusLabel(t.status) }}</span>
              <span class="badge badge-neutral mono">{{ t.stage.toUpperCase() }} · {{ t.format }}</span>
              <span class="hint mono">
                切片 {{ t.processedChunks }}/{{ t.totalChunks }} · 已生成 {{ t.generatedSamples }} 条 ·
                {{ formatTime(t.createdAt) }}
              </span>
            </div>
            <div v-if="t.status === 'running'" class="progress-track">
              <div class="progress-fill" :style="{ width: `${Math.max(4, Math.min(100, t.progress))}%` }" />
            </div>
            <div v-if="t.errorMessage" class="task-err">{{ t.errorMessage }}</div>
            <pre v-if="expandedLogTaskId === t.id && t.logs.length > 0" class="task-log mono">{{
              t.logs.join('\n')
            }}</pre>
          </div>
          <div class="task-actions">
            <button
              type="button"
              class="btn btn-sm"
              @click="expandedLogTaskId = expandedLogTaskId === t.id ? '' : t.id"
            >
              {{ expandedLogTaskId === t.id ? '收起日志' : '日志' }}
            </button>
            <button
              v-if="t.status === 'failed' || t.status === 'cancelled'"
              type="button"
              class="btn btn-primary btn-sm"
              :class="{ 'is-loading': busyTaskAction === `resume:${t.id}` }"
              :disabled="busyTaskAction === `resume:${t.id}`"
              @click="handleResumeTask(t.id)"
            >
              <span v-if="busyTaskAction === `resume:${t.id}`" class="btn-spinner" aria-hidden="true" />
              {{ busyTaskAction === `resume:${t.id}` ? '续跑中…' : '断点续跑' }}
            </button>
            <button
              v-if="t.status === 'running' || t.status === 'queued'"
              type="button"
              class="btn btn-danger btn-sm"
              :class="{ 'is-loading': busyTaskAction === `cancel:${t.id}` }"
              :disabled="busyTaskAction === `cancel:${t.id}`"
              @click="handleCancelTask(t.id)"
            >
              <span v-if="busyTaskAction === `cancel:${t.id}`" class="btn-spinner" aria-hidden="true" />
              {{
                busyTaskAction === `cancel:${t.id}`
                  ? '处理中…'
                  : t.status === 'queued'
                    ? '取消排队'
                    : '取消'
              }}
            </button>
            <button
              v-if="t.status !== 'running'"
              type="button"
              class="btn btn-danger btn-sm"
              :class="{ 'is-loading': busyTaskAction === `delete:${t.id}` }"
              :disabled="busyTaskAction === `delete:${t.id}`"
              @click="handleDeleteTask(t)"
            >
              <span v-if="busyTaskAction === `delete:${t.id}`" class="btn-spinner" aria-hidden="true" />
              {{ busyTaskAction === `delete:${t.id}` ? '删除中…' : '删除' }}
            </button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.smart-box {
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

.source-tabs {
  display: inline-flex;
  padding: 3px;
  border-radius: var(--radius-sm);
  background: var(--bg-recessed);
  gap: 3px;
}

.tab-btn {
  border: none;
  background: transparent;
  padding: 6px 12px;
  border-radius: 5px;
  font-size: 13px;
  color: var(--ink-secondary);
  cursor: pointer;
}

.tab-btn.active {
  background: var(--bg-surface);
  color: var(--accent);
  font-weight: 600;
  box-shadow: var(--shadow-sm);
}

.commit-range-row {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  align-items: center;
  gap: 8px;
}

.range-sep {
  color: var(--ink-muted);
  font-weight: 600;
  text-align: center;
  user-select: none;
}

.ingest-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.grid-2 {
  display: grid;
  grid-template-columns: 1.4fr 1fr;
  gap: 12px;
}

.grid-3 {
  display: grid;
  grid-template-columns: 1.6fr 0.8fr 1fr;
  gap: 10px;
}

.grid-url {
  display: grid;
  grid-template-columns: 1.8fr 1fr;
  gap: 12px;
}

.file-input {
  padding-top: 6px;
}

.textarea {
  width: 100%;
  padding: 8px 10px;
  border: 1px solid var(--line-strong);
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  resize: vertical;
  outline: none;
}

.textarea:focus {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.form-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.hint {
  font-size: 12.5px;
  color: var(--ink-muted);
  margin-top: 4px;
}

.review-box {
  margin-top: 18px;
  padding: 16px;
  border: 1px solid var(--accent-border);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.review-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.review-head h3 {
  margin: 0;
  font-size: 15px;
}

.stats-row {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  margin-top: 4px;
  font-size: 12px;
  color: var(--ink-secondary);
}

.reason-banner {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  border: 1px solid var(--line-subtle);
}

.reason-text {
  font-size: 13px;
  color: var(--ink-primary);
}

.mode-switch {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
}

.mode-switch-3 {
  grid-template-columns: repeat(3, 1fr);
}

.dual-plan-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  border: 1px dashed var(--accent-border);
  background: var(--bg-surface);
}

.dual-plan-item {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 12.5px;
}

.mode-card {
  text-align: left;
  padding: 12px 14px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--line-strong);
  background: var(--bg-surface);
  cursor: pointer;
  transition: border-color 0.15s ease, background-color 0.15s ease;
}

.mode-card.selected {
  border-color: var(--accent);
  background: var(--accent-soft);
}

.mode-title {
  font-weight: 600;
  font-size: 13.5px;
  margin-bottom: 4px;
}

.mode-desc {
  font-size: 12.5px;
  color: var(--ink-secondary);
}

.alert-warn {
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  border: 1px solid #f59e0b;
  background: rgba(245, 158, 11, 0.12);
  color: #b45309;
  font-size: 13px;
}

.edit-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
}

.edit-grid-3 {
  grid-template-columns: 1fr 1fr 1.4fr;
}

.repreview-row {
  display: flex;
  gap: 8px;
}

.commit-mode-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  border: 1px solid var(--line-subtle);
}

.preview-wrap {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.preview-title {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--ink-secondary);
}

.preview-code {
  margin: 0;
  max-height: 280px;
  overflow: auto;
  padding: 12px 14px;
  border-radius: var(--radius-sm);
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.confirm-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.tasks-box {
  margin-top: 18px;
  padding-top: 16px;
  border-top: 1px solid var(--line-subtle);
}

.tasks-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  margin-bottom: 10px;
}

.tasks-head h3 {
  margin: 0;
  font-size: 14px;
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
  gap: 12px;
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

.task-top {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.progress-track {
  height: 5px;
  max-width: 420px;
  border-radius: 999px;
  background: var(--bg-recessed);
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  background: var(--accent);
  transition: width 0.3s ease;
}

.task-err {
  font-size: 12.5px;
  color: var(--signal-err);
}

.task-log {
  margin: 4px 0 0;
  max-height: 180px;
  overflow: auto;
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 11.5px;
  line-height: 1.45;
  white-space: pre-wrap;
}

.task-actions {
  display: flex;
  gap: 8px;
  flex-shrink: 0;
}

.footer-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.upload-progress-box {
  padding: 10px 12px;
  border: 1px solid var(--accent-border);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.upload-progress-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--ink-secondary);
}

.upload-track {
  max-width: none;
  height: 6px;
}

.dedup-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--accent-border);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  font-size: 12.5px;
  color: var(--ink-secondary);
}

.dedup-text strong {
  color: var(--ink-primary);
}

.dedup-check {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-weight: 500;
  color: var(--ink-primary);
  cursor: pointer;
}

@media (max-width: 860px) {
  .grid-2,
  .grid-3,
  .grid-url,
  .mode-switch,
  .edit-grid,
  .edit-grid-3 {
    grid-template-columns: 1fr;
  }
}
</style>
