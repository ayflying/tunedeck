<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { systemApi } from '@/api/endpoints'
import { formatTime } from '@/api/http'
import LossChartCard from '@/components/LossChartCard.vue'
import ResourceChartCard from '@/components/ResourceChartCard.vue'
import RingGauge from '@/components/RingGauge.vue'
import { jobStatusClass, jobStatusLabel } from '@/utils/jobStatus'
import type { DashboardData, TrainJob } from '@/types/api'

defineProps<{
  jobs: TrainJob[]
}>()

defineEmits<{
  goWorkbench: []
  goDatasets: []
  goJobs: []
}>()

const data = ref<DashboardData | null>(null)
const selectedJobId = ref('')
const loading = ref(false)
let refreshTimer: number | null = null

async function fetchDashboard() {
  loading.value = true
  try {
    data.value = await systemApi.dashboard(selectedJobId.value)
  } catch {
    // 忽略单次轮询网络抖动
  } finally {
    loading.value = false
  }
}

function onSelectJob(id: string) {
  selectedJobId.value = id
  void fetchDashboard()
}

const primaryGpu = computed(() => data.value?.resources.gpus[0] || null)
const vramPercent = computed(() => {
  const g = primaryGpu.value
  if (!g || g.memoryTotalMb <= 0) return 0
  return (g.memoryUsedMb / g.memoryTotalMb) * 100
})

const featured = computed(() => data.value?.featuredJob || null)
const progressColor = computed(() => {
  const st = featured.value?.status
  if (st === 'failed') return '#dc2626'
  if (st === 'succeeded') return '#059669'
  if (st === 'running' || st === 'queued') return '#2563eb'
  return '#64748b'
})

function formatEta(seconds: number): string {
  if (!seconds || seconds <= 0) return '—'
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m ${s}s`
  return `${s}s`
}

onMounted(() => {
  void fetchDashboard()
  refreshTimer = window.setInterval(() => {
    void fetchDashboard()
  }, 3000)
})

onUnmounted(() => {
  if (refreshTimer !== null) {
    window.clearInterval(refreshTimer)
  }
})
</script>

<template>
  <div class="dash-stack">
    <div class="dash-header">
      <div>
        <h1>训练监控仪表盘</h1>
        <p class="lead">
          实时汇总训练速率、任务进度、Loss 衰减趋势与 GPU / 主机资源占用（每 3 秒自动刷新）
        </p>
      </div>
      <div class="header-actions">
        <button type="button" class="btn btn-sm" :disabled="loading" @click="fetchDashboard">
          立即刷新
        </button>
        <button type="button" class="btn btn-sm" @click="$emit('goDatasets')">上传数据集</button>
        <button type="button" class="btn btn-primary btn-sm" @click="$emit('goWorkbench')">
          发起新训练
        </button>
      </div>
    </div>

    <!-- 顶部 4 枚核心可视化 KPI 卡 -->
    <div class="kpi-grid">
      <!-- 1. 训练进度环形仪 -->
      <article class="panel kpi-card">
        <RingGauge
          :percent="featured?.progress || 0"
          :color="progressColor"
          :value-text="featured ? `${Math.round(featured.progress)}%` : '空闲'"
          sub-label="训练进度"
        />
        <div class="kpi-body">
          <div class="kpi-title">
            当前聚焦任务
            <span v-if="featured" class="badge" :class="jobStatusClass(featured.status)">
              {{ jobStatusLabel(featured.status) }}
            </span>
          </div>
          <div class="kpi-main mono">
            {{ featured ? `${featured.currentStep} / ${featured.totalSteps || '—'} 步` : '暂无任务' }}
          </div>
          <div class="kpi-sub">
            {{ featured ? `${featured.name} · ${featured.modelName}` : '可在训练工作台发起首次 LoRA 微调' }}
          </div>
        </div>
      </article>

      <!-- 2. 训练速度与 Loss -->
      <article class="panel kpi-card kpi-column">
        <div class="kpi-title">训练速度与实时 Loss</div>
        <div class="speed-row">
          <div class="speed-val mono">
            <template v-if="data?.speed.stepsPerSec">
              {{ data.speed.stepsPerSec.toFixed(2) }}
              <span class="unit">步/秒</span>
            </template>
            <template v-else>—</template>
          </div>
          <span v-if="data?.speed.secPerStep" class="badge badge-neutral mono">
            {{ data.speed.secPerStep.toFixed(2) }} s/step
          </span>
        </div>
        <div class="speed-meta mono">
          <span>预计剩余：<strong>{{ formatEta(data?.speed.etaSeconds || 0) }}</strong></span>
          <span>
            当前 Loss：<strong>{{ featured?.currentLoss ? featured.currentLoss.toFixed(4) : '—' }}</strong>
          </span>
        </div>
      </article>

      <!-- 3. GPU 算力与显存双环形仪 -->
      <article class="panel kpi-card">
        <div class="dual-rings">
          <RingGauge
            :size="74"
            :stroke-width="6"
            :percent="primaryGpu?.utilization || 0"
            color="#2563eb"
            sub-label="GPU"
          />
          <RingGauge
            :size="74"
            :stroke-width="6"
            :percent="vramPercent"
            color="#7c3aed"
            sub-label="显存"
          />
        </div>
        <div class="kpi-body">
          <div class="kpi-title">
            {{ primaryGpu ? primaryGpu.name : '显卡状态' }}
          </div>
          <div class="kpi-main mono">
            <template v-if="primaryGpu">
              {{ (primaryGpu.memoryUsedMb / 1024).toFixed(1) }} /
              {{ (primaryGpu.memoryTotalMb / 1024).toFixed(0) }} GB
            </template>
            <template v-else>未连接</template>
          </div>
          <div class="kpi-sub mono">
            <template v-if="primaryGpu">核心温度 {{ primaryGpu.temperatureC.toFixed(0) }} °C</template>
            <template v-else>{{ data?.resources.error || '等待训练器上报' }}</template>
          </div>
        </div>
      </article>

      <!-- 4. 个人资产总览 -->
      <article class="panel kpi-card kpi-column">
        <div class="kpi-title">当前账号资产总览</div>
        <div class="stat-triple">
          <div>
            <div class="stat-num mono">{{ data?.summary.totalJobs ?? 0 }}</div>
            <div class="stat-lbl">训练任务（{{ data?.summary.succeededJobs ?? 0 }} 成功）</div>
          </div>
          <div>
            <div class="stat-num mono">{{ data?.summary.totalDatasets ?? 0 }}</div>
            <div class="stat-lbl">数据集（{{ data?.summary.totalSamples ?? 0 }} 条）</div>
          </div>
          <div>
            <div class="stat-num mono">{{ data?.summary.readyModels ?? 0 }}</div>
            <div class="stat-lbl">可用底座模型</div>
          </div>
        </div>
      </article>
    </div>

    <!-- 中部双列可视化趋势图（全宽自适应） -->
    <div class="charts-grid">
      <LossChartCard
        :points="data?.lossCurve || []"
        :jobs="jobs"
        :selected-job-id="selectedJobId"
        :featured-job="featured"
        @select-job="onSelectJob"
        @go-workbench="$emit('goWorkbench')"
      />
      <ResourceChartCard :resources="data?.resources || null" />
    </div>

    <!-- 底部最近训练记录 -->
    <section class="panel recent-box">
      <div class="recent-head">
        <h3>最近训练任务</h3>
        <button type="button" class="btn btn-sm" @click="$emit('goJobs')">查看全部任务</button>
      </div>

      <div v-if="!data || data.recentJobs.length === 0" class="empty-recent">
        还没有训练记录。先在「我的数据集」上传数据或导入内置示例，再到「训练工作台」一键开始训练。
      </div>

      <div v-else class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>任务名称</th>
              <th>底座模型</th>
              <th>数据集</th>
              <th>状态</th>
              <th style="width: 220px">进度</th>
              <th>Loss</th>
              <th>创建时间</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="job in data.recentJobs"
              :key="job.id"
              class="clickable-row"
              @click="onSelectJob(job.id)"
            >
              <td><strong>{{ job.name }}</strong></td>
              <td class="mono">{{ job.modelName }}</td>
              <td>{{ job.datasetName }}</td>
              <td>
                <span class="badge" :class="jobStatusClass(job.status)">
                  {{ jobStatusLabel(job.status) }}
                </span>
              </td>
              <td>
                <div class="inline-prog">
                  <div class="inline-track">
                    <div
                      class="inline-fill"
                      :class="job.status"
                      :style="{ width: `${Math.min(100, Math.max(0, job.progress))}%` }"
                    />
                  </div>
                  <span class="mono prog-num">{{ job.progress.toFixed(0) }}%</span>
                </div>
              </td>
              <td class="mono">{{ job.currentLoss ? job.currentLoss.toFixed(4) : '—' }}</td>
              <td class="mono">{{ formatTime(job.createdAt) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  </div>
</template>

<style scoped>
.dash-stack {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.dash-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.dash-header h1 {
  margin: 0;
  font-size: 20px;
  font-weight: 700;
  letter-spacing: -0.02em;
}

.lead {
  margin: 3px 0 0;
  font-size: 13px;
  color: var(--ink-muted);
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.kpi-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
}

.kpi-card {
  padding: 16px 18px;
  display: flex;
  align-items: center;
  gap: 14px;
  min-width: 0;
}

.kpi-column {
  flex-direction: column;
  align-items: stretch;
  justify-content: space-between;
  gap: 10px;
}

.kpi-body {
  min-width: 0;
  flex: 1;
}

.kpi-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--ink-secondary);
}

.kpi-main {
  margin-top: 4px;
  font-size: 18px;
  font-weight: 700;
  color: var(--ink-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.kpi-sub {
  margin-top: 3px;
  font-size: 12px;
  color: var(--ink-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.speed-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
}

.speed-val {
  font-size: 24px;
  font-weight: 700;
  color: var(--accent);
}

.speed-val .unit {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--ink-secondary);
  margin-left: 4px;
}

.speed-meta {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 12px;
  color: var(--ink-secondary);
}

.dual-rings {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.stat-triple {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.stat-num {
  font-size: 22px;
  font-weight: 700;
  color: var(--ink-primary);
}

.stat-lbl {
  font-size: 11.5px;
  color: var(--ink-muted);
  margin-top: 2px;
}

.charts-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 16px;
}

.recent-box {
  padding: 18px 20px;
}

.recent-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 12px;
}

.recent-head h3 {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
}

.empty-recent {
  padding: 24px;
  text-align: center;
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
  color: var(--ink-muted);
  font-size: 13px;
}

.clickable-row {
  cursor: pointer;
}

.inline-prog {
  display: flex;
  align-items: center;
  gap: 8px;
}

.inline-track {
  flex: 1;
  height: 7px;
  border-radius: 99px;
  background: var(--bg-recessed);
  overflow: hidden;
}

.inline-fill {
  height: 100%;
  border-radius: 99px;
  background: var(--accent);
}

.inline-fill.succeeded {
  background: var(--signal-ok);
}

.inline-fill.failed {
  background: var(--signal-err);
}

.inline-fill.running,
.inline-fill.queued {
  background: var(--signal-run);
}

.prog-num {
  width: 38px;
  text-align: right;
  font-size: 12px;
  color: var(--ink-secondary);
}

@media (max-width: 1280px) {
  .kpi-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

@media (max-width: 960px) {
  .charts-grid {
    grid-template-columns: 1fr;
  }
}

@media (max-width: 640px) {
  .kpi-grid {
    grid-template-columns: 1fr;
  }
}
</style>
