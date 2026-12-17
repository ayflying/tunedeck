<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { datasetApi, jobApi, systemApi } from '@/api/endpoints'
import ArtifactListPanel from '@/components/ArtifactListPanel.vue'
import AuthGate from '@/components/AuthGate.vue'
import BrandLogo from '@/components/BrandLogo.vue'
import ComparePanel from '@/components/ComparePanel.vue'
import DashboardPanel from '@/components/DashboardPanel.vue'
import DatasetPanel from '@/components/DatasetPanel.vue'
import GpuStatusBar from '@/components/GpuStatusBar.vue'
import JobFormView from '@/components/JobFormView.vue'
import JobListPanel from '@/components/JobListPanel.vue'
import ModelListPanel from '@/components/ModelListPanel.vue'
import { useRouteNav, type TabKey } from '@/composables/useRouteNav'
import { useAuthStore } from '@/stores/auth'
import type { BaseModel, Dataset, TrainHyperparams, TrainerHealth, TrainJob } from '@/types/api'

const auth = useAuthStore()
const {
  activeTab,
  queryModel,
  queryJob,
  queryAction,
  queryEdit,
  queryInspect,
  queryFrom,
  navigate,
  syncForAuth,
  tabToPath,
} = useRouteNav()

const trainerHealth = ref<TrainerHealth | null>(null)
const defaultHyperparams = ref<TrainHyperparams | null>(null)
const models = ref<BaseModel[]>([])
const datasets = ref<Dataset[]>([])
const jobs = ref<TrainJob[]>([])
const loadingStatus = ref(false)
const loadingJobs = ref(false)
const loadingModels = ref(false)
const loggingOut = ref(false)
const preselectedModel = ref('')
const preselectedCompareJob = ref('')
const preselectedExportJob = ref('')

let statusTimer: number | null = null

async function loadStatus() {
  loadingStatus.value = true
  try {
    const res = await systemApi.status()
    trainerHealth.value = res.trainer
    defaultHyperparams.value = res.defaultHyperparams
  } catch {
    trainerHealth.value = {
      online: false,
      activeJobId: '',
      gpus: [],
      llamaFactoryReady: false,
      error: '无法连接后端状态接口',
    }
  } finally {
    loadingStatus.value = false
  }
}

async function loadModels() {
  loadingModels.value = true
  try {
    const res = await systemApi.models()
    models.value = res.models
  } catch {
    models.value = []
  } finally {
    loadingModels.value = false
  }
}

async function loadDatasets() {
  try {
    const res = await datasetApi.list()
    datasets.value = res.datasets
  } catch {
    datasets.value = []
  }
}

async function loadJobs() {
  loadingJobs.value = true
  try {
    const res = await jobApi.list()
    jobs.value = res.jobs
  } catch {
    jobs.value = []
  } finally {
    loadingJobs.value = false
  }
}

async function handleLogout() {
  loggingOut.value = true
  try {
    await auth.logout()
  } finally {
    loggingOut.value = false
  }
}

async function loadAll() {
  await Promise.all([loadStatus(), loadModels(), loadDatasets(), loadJobs()])
}

const editingJob = computed(() => {
  if (!queryEdit.value) return null
  return jobs.value.find((j) => j.id === queryEdit.value && j.status === 'queued') ?? null
})

const showJobForm = computed(
  () => activeTab.value === 'jobs' && (queryAction.value === 'new' || Boolean(editingJob.value)),
)

function openCreateJob(modelName = '') {
  preselectedModel.value = modelName
  const query: Record<string, string> = { action: 'new' }
  if (modelName) query.model = modelName
  navigate('jobs', { query })
  void loadDatasets()
  void loadModels()
}

function openEditJob(job: TrainJob) {
  if (job.status !== 'queued') return
  navigate('jobs', { query: { edit: job.id } })
  void loadDatasets()
  void loadModels()
}

function openJobLogs(jobId?: string) {
  if (jobId) {
    navigate('jobs', { query: { inspect: jobId } })
  } else {
    navigate('jobs')
  }
  void loadJobs()
}

function returnToJobList() {
  preselectedModel.value = ''
  navigate('jobs')
}

async function handleJobFormSaved() {
  preselectedModel.value = ''
  navigate('jobs')
  await Promise.all([loadJobs(), loadStatus()])
}

function handleSelectModelForTrain(model: BaseModel) {
  openCreateJob(model.name)
}

function handleCompareJob(jobId: string, from: 'jobs' | 'exports' = 'jobs') {
  preselectedCompareJob.value = jobId
  navigate('compare', { query: { job: jobId, from } })
}

function handleCompareBack() {
  if (queryFrom.value === 'exports') {
    navigate('exports')
    void loadJobs()
    return
  }
  navigate('jobs')
  void loadJobs()
}

function handleExportJob(jobId: string) {
  preselectedExportJob.value = jobId
  navigate('exports', { query: { job: jobId } })
  void loadJobs()
}

function handleCompareJobSelect(jobId: string) {
  preselectedCompareJob.value = jobId
  const query: Record<string, string> = { job: jobId }
  if (queryFrom.value) query.from = queryFrom.value
  navigate('compare', { replace: true, query })
}

function onNavClick(event: MouseEvent, tab: TabKey) {
  // 允许用户按住 Ctrl/Meta/Shift 或中键在新标签页打开对应路由
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) {
    return
  }
  event.preventDefault()
  navigate(tab)
  if (tab === 'dashboard') void loadAll()
  else if (tab === 'jobs' || tab === 'compare' || tab === 'exports') void loadJobs()
  else if (tab === 'datasets') void loadDatasets()
  else if (tab === 'models') void loadModels()
}

watch(
  () => queryModel.value,
  (val) => {
    if (val) preselectedModel.value = val
  },
  { immediate: true },
)

watch(
  () => queryJob.value,
  (val) => {
    if (val) {
      preselectedCompareJob.value = val
      preselectedExportJob.value = val
    }
  },
  { immediate: true },
)

watch(
  () => [auth.initialized, auth.isAuthenticated] as const,
  ([ready, loggedIn]) => {
    if (ready) {
      syncForAuth(loggedIn)
    }
    if (statusTimer !== null) {
      window.clearInterval(statusTimer)
      statusTimer = null
    }
    if (loggedIn) {
      void loadAll()
      statusTimer = window.setInterval(() => {
        void loadStatus()
      }, 6000)
    } else {
      models.value = []
      datasets.value = []
      jobs.value = []
      trainerHealth.value = null
    }
  },
)

onMounted(() => {
  void auth.hydrate()
})

onUnmounted(() => {
  if (statusTimer !== null) {
    window.clearInterval(statusTimer)
  }
})
</script>

<template>
  <div v-if="!auth.initialized" class="boot-screen">正在加载 TuneDeck…</div>

  <AuthGate v-else-if="!auth.isAuthenticated" />

  <div v-else class="app-shell">
    <aside class="sidebar">
      <div class="side-brand">
        <BrandLogo :size="36" />
        <div>
          <div class="brand-title">TuneDeck</div>
          <div class="brand-sub">模型微调控制台</div>
        </div>
      </div>

      <nav class="nav-list">
        <a
          :href="tabToPath('dashboard')"
          class="nav-item"
          :class="{ active: activeTab === 'dashboard' }"
          @click="onNavClick($event, 'dashboard')"
        >
          仪表盘
        </a>
        <a
          :href="tabToPath('jobs')"
          class="nav-item"
          :class="{ active: activeTab === 'jobs' || (activeTab === 'compare' && queryFrom !== 'exports') }"
          @click="onNavClick($event, 'jobs')"
        >
          训练任务
          <span class="nav-count mono">{{ jobs.length }}</span>
        </a>
        <a
          :href="tabToPath('exports')"
          class="nav-item"
          :class="{ active: activeTab === 'exports' || (activeTab === 'compare' && queryFrom === 'exports') }"
          @click="onNavClick($event, 'exports')"
        >
          产物列表
        </a>
        <a
          :href="tabToPath('datasets')"
          class="nav-item"
          :class="{ active: activeTab === 'datasets' }"
          @click="onNavClick($event, 'datasets')"
        >
          我的数据集
          <span class="nav-count mono">{{ datasets.length }}</span>
        </a>
        <a
          :href="tabToPath('models')"
          class="nav-item"
          :class="{ active: activeTab === 'models' }"
          @click="onNavClick($event, 'models')"
        >
          底座模型
          <span class="nav-count mono">{{ models.length }}</span>
        </a>
      </nav>

      <div class="side-footer">
        <div class="user-card">
          <div class="user-name">{{ auth.user?.displayName || auth.user?.username }}</div>
          <div class="user-meta mono">@{{ auth.user?.username }} · {{ auth.user?.role }}</div>
        </div>
        <button
          type="button"
          class="btn btn-sm logout-btn"
          :class="{ 'is-loading': loggingOut }"
          :disabled="loggingOut"
          @click="handleLogout"
        >
          <span v-if="loggingOut" class="btn-spinner" aria-hidden="true" />
          {{ loggingOut ? '退出中…' : '退出登录' }}
        </button>
      </div>
    </aside>

    <div class="main-col">
      <GpuStatusBar :health="trainerHealth" :loading="loadingStatus" @refresh="loadStatus" />

      <main class="content-area">
        <DashboardPanel
          v-if="activeTab === 'dashboard'"
          @create-job="openCreateJob()"
          @open-logs="openJobLogs"
          @go-datasets="navigate('datasets'); loadDatasets()"
          @go-jobs="navigate('jobs'); loadJobs()"
        />
        <JobFormView
          v-else-if="showJobForm"
          :models="models"
          :datasets="datasets"
          :jobs="jobs"
          :edit-job="editingJob"
          :preselected-model="preselectedModel"
          :default-hyperparams="defaultHyperparams"
          @saved="handleJobFormSaved"
          @cancel="returnToJobList"
          @go-datasets="navigate('datasets'); loadDatasets()"
        />
        <JobListPanel
          v-else-if="activeTab === 'jobs'"
          :jobs="jobs"
          :loading="loadingJobs"
          :inspect-job-id="queryInspect"
          @changed="loadJobs(); loadStatus()"
          @create-job="openCreateJob()"
          @edit-job="openEditJob"
          @compare-job="handleCompareJob($event, 'jobs')"
          @export-job="handleExportJob"
          @clear-inspect="navigate('jobs', { replace: true })"
        />
        <ComparePanel
          v-else-if="activeTab === 'compare'"
          :jobs="jobs"
          :preselected-job-id="preselectedCompareJob"
          :trainer-health="trainerHealth"
          :back-label="queryFrom === 'exports' ? '返回产物列表' : '返回任务列表'"
          @go-workbench="openCreateJob()"
          @select-job="handleCompareJobSelect"
          @back="handleCompareBack"
        />
        <ArtifactListPanel
          v-else-if="activeTab === 'exports'"
          :jobs="jobs"
          :preselected-job-id="preselectedExportJob"
          @changed="loadJobs()"
          @compare-job="handleCompareJob($event, 'exports')"
          @create-job="openCreateJob()"
          @clear-preselect="preselectedExportJob = ''; navigate('exports', { replace: true })"
        />
        <DatasetPanel
          v-else-if="activeTab === 'datasets'"
          :datasets="datasets"
          :is-admin="auth.user?.role === 'admin'"
          @changed="loadDatasets"
        />
        <ModelListPanel
          v-else
          :models="models"
          :loading="loadingModels"
          :is-admin="auth.user?.role === 'admin'"
          @refresh="loadModels"
          @select-for-train="handleSelectModelForTrain"
        />
      </main>
    </div>
  </div>
</template>

<style scoped>
.boot-screen {
  min-height: 100vh;
  display: grid;
  place-items: center;
  color: var(--ink-secondary);
}

.app-shell {
  display: grid;
  grid-template-columns: 224px 1fr;
  min-height: 100vh;
}

.sidebar {
  display: flex;
  flex-direction: column;
  background: var(--bg-surface);
  border-right: 1px solid var(--line-subtle);
  padding: 18px 14px;
}

.side-brand {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 4px 6px 18px;
  border-bottom: 1px solid var(--line-subtle);
  margin-bottom: 14px;
}

.brand-title {
  font-weight: 700;
  font-size: 16px;
  letter-spacing: -0.02em;
}

.brand-sub {
  font-size: 11.5px;
  color: var(--ink-muted);
}

.nav-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  flex: 1;
}

.nav-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  height: 38px;
  padding: 0 12px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--ink-secondary);
  font-weight: 500;
  cursor: pointer;
  text-align: left;
  text-decoration: none;
}

.nav-item:hover {
  background: var(--bg-recessed);
  color: var(--ink-primary);
}

.nav-item.active {
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 600;
}

.nav-count {
  font-size: 12px;
  opacity: 0.75;
}

.side-footer {
  padding-top: 14px;
  border-top: 1px solid var(--line-subtle);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.user-card {
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  background: var(--bg-canvas);
}

.user-name {
  font-weight: 600;
  font-size: 13.5px;
}

.user-meta {
  font-size: 11.5px;
  color: var(--ink-muted);
}

.logout-btn {
  width: 100%;
}

.main-col {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.content-area {
  padding: 20px 24px;
  width: 100%;
  flex: 1;
}

@media (max-width: 820px) {
  .app-shell {
    grid-template-columns: 1fr;
  }

  .sidebar {
    border-right: none;
    border-bottom: 1px solid var(--line-subtle);
  }

  .nav-list {
    flex-direction: row;
    flex-wrap: wrap;
  }
}
</style>
