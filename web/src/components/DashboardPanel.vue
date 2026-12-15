<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { systemApi } from '@/api/endpoints'
import { formatTime } from '@/api/http'
import LossChartCard from '@/components/LossChartCard.vue'
import ResourceChartCard from '@/components/ResourceChartCard.vue'
import RingGauge from '@/components/RingGauge.vue'
import ThroughputChartCard from '@/components/ThroughputChartCard.vue'
import TrainStageStepper from '@/components/TrainStageStepper.vue'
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
const speed = computed(() => data.value?.speed || null)

const progressColor = computed(() => {
  const st = featured.value?.status
  if (st === 'failed') return '#dc2626'
  if (st === 'succeeded') return '#059669'
  if (st === 'running' || st === 'queued') return '#2563eb'
  return '#64748b'
})

const gradHealth = computed(() => {
  const g = speed.value?.currentGradNorm || 0
  if (!g) return { text: '—', cls: 'badge-neutral' }
  if (g > 15) return { text: `偏高 ${g.toFixed(2)}`, cls: 'badge-failed' }
  if (g > 6) return { text: `波动 ${g.toFixed(2)}`, cls: 'badge-running' }
  return { text: `平稳 ${g.toFixed(2)}`, cls: 'badge-succeeded' }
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

function formatNumber(n: number): string {
  if (!n || n <= 0) return '0'
  return Math.round(n).toLocaleString('en-US')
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
          实时呈现训练吞吐速度（Tokens/s & Samples/s）、训练阶段、Loss 衰减、学习率/梯度健康与 GPU 资源曲线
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

    <!-- 训练阶段实时流程条 -->
    <TrainStageStepper v-if="featured && speed" :job="featured" :speed="speed" />

    <!-- 顶部 4 枚高密度可视化 KPI 卡 -->
    <div class="kpi-grid">
      <!-- 1. 核心训练吞吐速度（Tokens/s 主指标） -->
      <article class="panel kpi-card kpi-column">
        <div class="kpi-title">
          训练吞吐速度
          <span v-if="speed?.tokensPerSec" class="badge badge-neutral mono">
            {{ speed.tokensExact ? '精确值' : `约 ${speed.avgTokensPerRow} tok/条` }}
          </span>
        </div>
        <div class="speed-hero">
          <div class="speed-val mono">
            <template v-if="speed?.tokensPerSec">
              {{ formatNumber(speed.tokensPerSec) }}
              <span class="unit">tokens/s</span>
            </template>
            <template v-else>—</template>
          </div>
        </div>
        <div class="speed-grid mono">
          <span>样本：<strong>{{ speed?.samplesPerSec ? speed.samplesPerSec.toFixed(2) : '—' }}</strong> /s</span>
          <span>步速：<strong>{{ speed?.secPerStep ? `${speed.secPerStep.toFixed(2)}s` : '—' }}</strong> /step</span>
          <span>剩余：<strong>{{ formatEta(speed?.etaSeconds || 0) }}</strong></span>
        </div>
      </article>

      <!-- 2. 训练进度环形仪 + Epoch/Loss -->
      <article class="panel kpi-card">
        <RingGauge
          :percent="featured?.progress || 0"
          :color="progressColor"
          :value-text="featured ? `${Math.round(featured.progress)}%` : '空闲'"
          sub-label="总进度"
        />
        <div class="kpi-body">
          <div class="kpi-title">
            当前训练进度
            <span v-if="featured" class="badge" :class="jobStatusClass(featured.status)">
              {{ jobStatusLabel(featured.status) }}
            </span>
          </div>
          <div class="kpi-main mono">
            {{ featured ? `${featured.currentStep} / ${featured.totalSteps || '—'} 步` : '暂无任务' }}
          </div>
          <div class="kpi-sub mono">
            <template v-if="featured">
              Epoch {{ speed?.currentEpoch ? speed.currentEpoch.toFixed(2) : '0.00' }} /
              {{ featured.hyperparams.numTrainEpochs }} · Loss
              {{ featured.currentLoss ? featured.currentLoss.toFixed(4) : '—' }}
            </template>
            <template v-else>点击右上角「发起新训练」开始微调</template>
          </div>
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
            sub-label="算力"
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
            <template v-if="primaryGpu">温度 {{ primaryGpu.temperatureC.toFixed(0) }} °C</template>
            <template v-else>{{ data?.resources.error || '等待训练器上报' }}</template>
          </div>
        </div>
      </article>

      <!-- 4. 优化器状态与账号资产 -->
      <article class="panel kpi-card kpi-column">
        <div class="kpi-title">
          梯度健康与账号资产
          <span class="badge mono" :class="gradHealth.cls">{{ gradHealth.text }}</span>
        </div>
        <div class="stat-triple">
          <div>
            <div class="stat-num mono">{{ data?.summary.totalJobs ?? 0 }}</div>
            <div class="stat-lbl">任务（{{ data?.summary.succeededJobs ?? 0 }} 成功）</div>
          </div>
          <div>
            <div class="stat-num mono">{{ data?.summary.totalDatasets ?? 0 }}</div>
            <div class="stat-lbl">数据集（{{ data?.summary.totalSamples ?? 0 }} 条）</div>
          </div>
          <div>
            <div class="stat-num mono">{{ data?.summary.readyModels ?? 0 }}</div>
            <div class="stat-lbl">可用模型</div>
          </div>
        </div>
        <div class="kpi-sub mono">
          当前学习率：{{ speed?.currentLr ? speed.currentLr.toExponential(2) : '—' }}
        </div>
      </article>
    </div>

    <!-- 中部第一排：Loss 收敛曲线 + 吞吐/学习率/梯度多视图曲线 -->
    <div class="charts-grid">
      <LossChartCard
        :points="data?.lossCurve || []"
        :jobs="jobs"
        :selected-job-id="selectedJobId"
        :featured-job="featured"
        @select-job="onSelectJob"
        @go-workbench="$emit('goWorkbench')"
      />
      <ThroughputChartCard :points="data?.lossCurve || []" />
    </div>

    <!-- 中部第二排：实时 GPU/主机资源曲线 + 实时训练日志摘要 -->
    <div class="charts-grid">
      <ResourceChartCard :resources="data?.resources || null" />

      <section class="panel feed-card">
        <div class="feed-head">
          <div>
            <h3>实时训练日志动态</h3>
            <p class="sub">展示当前聚焦任务最近 16 行输出，点击右上角进入完整日志监视台</p>
          </div>
          <button type="button" class="btn btn-sm" @click="$emit('goWorkbench')">打开完整终端</button>
        </div>
        <pre class="feed-pre mono">{{
          data?.logTail && data.logTail.length > 0
            ? data.logTail.join('\n')
            : '暂无日志输出。发起训练后，模型加载、步数耗时、Loss 和保存进度会在这里实时滚动。'
        }}</pre>
      </section>
    </div>

    <!-- 底部最近训练记录 -->
    <section class="panel recent-box">
      <div class="recent-head">
        <h3>最近训练任务（点击任意行可切换上方所有图表聚焦该任务）</h3>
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
              :class="{ 'row-selected': featured?.id === job.id }"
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
  gap: 8px;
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
  margin-top: 2px;
  font-size: 12px;
  color: var(--ink-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.speed-hero {
  display: flex;
  align-items: baseline;
  gap: 8px;
}

.speed-val {
  font-size: 26px;
  font-weight: 700;
  color: var(--accent);
  line-height: 1.15;
}

.speed-val .unit {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--ink-secondary);
  margin-left: 4px;
}

.speed-grid {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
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
  font-size: 20px;
  font-weight: 700;
  color: var(--ink-primary);
}

.stat-lbl {
  font-size: 11px;
  color: var(--ink-muted);
  margin-top: 1px;
}

.charts-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 16px;
}

.feed-card {
  padding: 18px 20px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.feed-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.feed-head h3 {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
}

.sub {
  margin: 3px 0 0;
  font-size: 12px;
  color: var(--ink-muted);
}

.feed-pre {
  margin: 0;
  flex: 1;
  min-height: 228px;
  max-height: 265px;
  padding: 12px 14px;
  border-radius: var(--radius-sm);
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12px;
  line-height: 1.5;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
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

.row-selected {
  background: var(--accent-soft) !important;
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
