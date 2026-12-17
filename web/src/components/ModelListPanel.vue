<script setup lang="ts">
import { ref } from 'vue'
import { modelApi } from '@/api/endpoints'
import { formatBytes } from '@/api/http'
import ModelDownloadCard from '@/components/ModelDownloadCard.vue'
import type { BaseModel } from '@/types/api'

const props = defineProps<{
  models: BaseModel[]
  loading: boolean
  isAdmin: boolean
}>()

const emit = defineEmits<{
  refresh: []
  selectForTrain: [model: BaseModel]
}>()

const deletingName = ref('')
const deleteError = ref('')

async function handleDelete(model: BaseModel) {
  deleteError.value = ''
  const confirmed = window.confirm(
    `确认删除公共底座模型「${model.name}」吗？\n删除后将释放磁盘空间，后续需要重新拉取或手动放入 /models。`,
  )
  if (!confirmed) return

  deletingName.value = model.name
  try {
    await modelApi.remove(model.name)
    emit('refresh')
  } catch (err) {
    deleteError.value = err instanceof Error ? err.message : '删除底座模型失败'
  } finally {
    deletingName.value = ''
  }
}
</script>

<template>
  <div class="models-page">
    <ModelDownloadCard :is-admin="props.isAdmin" @completed="$emit('refresh')" />

    <section class="panel section-box">
      <div class="section-head">
        <div>
          <h2>公共底座模型</h2>
          <p class="desc">自动扫描挂载目录 <code>/models</code> 下的底座权重，所有用户只读共享。</p>
        </div>
        <button
          type="button"
          class="btn btn-sm"
          :class="{ 'is-loading': loading }"
          :disabled="loading"
          @click="$emit('refresh')"
        >
          <span v-if="loading" class="btn-spinner" aria-hidden="true" />
          {{ loading ? '扫描中…' : '重新扫描' }}
        </button>
      </div>

      <div v-if="deleteError" class="alert-err" style="margin-bottom: 12px">{{ deleteError }}</div>

      <div v-if="models.length === 0" class="empty-box">
        <p>暂未扫描到可用模型。</p>
        <p class="muted">
          可直接在上方通过 ModelScope / HF 镜像一键拉取，或将标准 HuggingFace 权重文件夹放入宿主机
          <code>./runtime/models</code>（包含 <code>config.json</code>），再点击重新扫描。
        </p>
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
              <th :style="{ width: props.isAdmin ? '210px' : '130px' }">操作</th>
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
                <div class="row-actions">
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    :disabled="!m.ready"
                    @click="$emit('selectForTrain', m)"
                  >
                    用此模型训练
                  </button>
                  <button
                    v-if="props.isAdmin"
                    type="button"
                    class="btn btn-danger btn-sm"
                    :class="{ 'is-loading': deletingName === m.name }"
                    :disabled="deletingName === m.name"
                    @click="handleDelete(m)"
                  >
                    <span v-if="deletingName === m.name" class="btn-spinner" aria-hidden="true" />
                    {{ deletingName === m.name ? '删除中…' : '删除' }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  </div>
</template>

<style scoped>
.models-page {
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

.row-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>
