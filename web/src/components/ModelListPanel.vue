<script setup lang="ts">
import { formatBytes } from '@/api/http'
import type { BaseModel } from '@/types/api'

defineProps<{
  models: BaseModel[]
  loading: boolean
}>()

defineEmits<{
  refresh: []
  selectForTrain: [model: BaseModel]
}>()
</script>

<template>
  <section class="panel section-box">
    <div class="section-head">
      <div>
        <h2>公共底座模型</h2>
        <p class="desc">自动扫描挂载目录 <code>/models</code> 下的底座权重，所有用户只读共享。</p>
      </div>
      <button type="button" class="btn btn-sm" :disabled="loading" @click="$emit('refresh')">
        重新扫描
      </button>
    </div>

    <div v-if="models.length === 0" class="empty-box">
      <p>暂未扫描到可用模型。</p>
      <p class="muted">请将 HuggingFace 权重文件夹挂载到宿主机 <code>MODELS_DIR</code>（包含 <code>config.json</code>），然后点击重新扫描。</p>
    </div>

    <div v-else class="table-wrap">
      <table class="data-table">
        <thead>
          <tr>
            <th>模型目录</th>
            <th>容器路径</th>
            <th>推荐模板</th>
            <th>占用空间</th>
            <th>状态</th>
            <th style="width: 130px">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="m in models" :key="m.name">
            <td><strong>{{ m.name }}</strong></td>
            <td class="mono">{{ m.path }}</td>
            <td><span class="badge badge-neutral mono">{{ m.recommendedTemplate }}</span></td>
            <td class="mono">{{ formatBytes(m.sizeBytes) }}</td>
            <td>
              <span class="badge" :class="m.ready ? 'badge-succeeded' : 'badge-failed'">
                {{ m.ready ? '就绪' : '缺少 config.json' }}
              </span>
            </td>
            <td>
              <button
                type="button"
                class="btn btn-primary btn-sm"
                :disabled="!m.ready"
                @click="$emit('selectForTrain', m)"
              >
                用此模型训练
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

<style scoped>
.section-box {
  padding: 20px;
}

.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 16px;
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

.empty-box {
  padding: 28px 16px;
  text-align: center;
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
}

.muted {
  color: var(--ink-muted);
  font-size: 13px;
}
</style>
