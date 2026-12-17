<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { aiApi } from '@/api/endpoints'
import type { AIProviderView } from '@/types/api'

const props = defineProps<{
  isAdmin: boolean
}>()

const emit = defineEmits<{
  updated: [cfg: AIProviderView]
}>()

const config = ref<AIProviderView | null>(null)
const expanded = ref(false)
const saving = ref(false)
const testing = ref(false)
const infoMsg = ref('')
const errorMsg = ref('')

const form = reactive({
  baseUrl: '',
  apiKey: '',
  model: '',
})

async function loadConfig() {
  try {
    const res = await aiApi.getConfig()
    config.value = res.config
    form.baseUrl = res.config.baseUrl || ''
    form.model = res.config.model || ''
    form.apiKey = ''
    emit('updated', res.config)
  } catch {
    // 忽略初始化拉取错误
  }
}

async function handleTest() {
  errorMsg.value = ''
  infoMsg.value = ''
  testing.value = true
  try {
    const res = await aiApi.testConfig({
      baseUrl: form.baseUrl.trim(),
      apiKey: form.apiKey.trim(),
      model: form.model.trim(),
    })
    infoMsg.value = `连接成功！模型响应：${res.reply || 'OK'}`
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '连接测试失败'
  } finally {
    testing.value = false
  }
}

async function handleSave() {
  errorMsg.value = ''
  infoMsg.value = ''
  if (!form.baseUrl.trim() || !form.model.trim()) {
    errorMsg.value = '请填写 Base URL 和模型名称'
    return
  }
  saving.value = true
  try {
    const res = await aiApi.saveConfig({
      baseUrl: form.baseUrl.trim(),
      apiKey: form.apiKey.trim(),
      model: form.model.trim(),
    })
    config.value = res.config
    form.apiKey = ''
    infoMsg.value = 'OpenAI 兼容接口配置已保存并立即生效。'
    emit('updated', res.config)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '保存配置失败'
  } finally {
    saving.value = false
  }
}

onMounted(() => {
  void loadConfig()
})
</script>

<template>
  <section class="panel ai-bar">
    <div class="bar-head">
      <div class="bar-title-group">
        <strong>AI 数据整理接口（OpenAI 兼容）</strong>
        <span class="badge" :class="config?.configured ? 'badge-succeeded' : 'badge-neutral'">
          {{ config?.configured ? `已配置 · ${config.model}` : '未配置（仅可零成本 PT 切片）' }}
        </span>
        <span v-if="config?.configured" class="muted mono">
          {{ config.baseUrl }}
          <template v-if="config.hasApiKey"> · Key: {{ config.maskedKey }}</template>
        </span>
      </div>
      <button type="button" class="btn btn-sm" @click="expanded = !expanded">
        {{ expanded ? '收起设置' : props.isAdmin ? '配置接口' : '查看配置' }}
      </button>
    </div>

    <div v-if="expanded" class="bar-body">
      <div v-if="!props.isAdmin" class="alert-info">
        仅管理员可修改全局 OpenAI 兼容接口配置；配置完成后所有用户均可使用 AI 自动识别与格式化资料。
      </div>

      <form v-else class="cfg-form" @submit.prevent="handleSave">
        <div class="cfg-grid">
          <div>
            <label class="field-label" for="ai-base-url">Base URL（支持任意 OpenAI 兼容网关 / Ollama）</label>
            <input
              id="ai-base-url"
              v-model="form.baseUrl"
              class="input mono"
              placeholder="例如 https://api.deepseek.com/v1 或 http://192.168.1.10:11434/v1"
            />
          </div>
          <div>
            <label class="field-label" for="ai-model">模型名称（Model）</label>
            <input
              id="ai-model"
              v-model="form.model"
              class="input mono"
              placeholder="例如 deepseek-chat / qwen-plus / qwen3:8b"
            />
          </div>
          <div>
            <label class="field-label" for="ai-key">
              API Key{{ config?.hasApiKey ? '（留空沿用已保存密钥）' : '（本地 Ollama 可留空）' }}
            </label>
            <input
              id="ai-key"
              v-model="form.apiKey"
              class="input mono"
              type="password"
              autocomplete="off"
              :placeholder="config?.hasApiKey ? `已配置 ${config.maskedKey}` : 'sk-...'"
            />
          </div>
        </div>

        <div class="cfg-actions">
          <button
            type="button"
            class="btn btn-sm"
            :class="{ 'is-loading': testing }"
            :disabled="testing || saving"
            @click="handleTest"
          >
            <span v-if="testing" class="btn-spinner" aria-hidden="true" />
            {{ testing ? '测试中…' : '测试连接' }}
          </button>
          <button
            type="submit"
            class="btn btn-primary btn-sm"
            :class="{ 'is-loading': saving }"
            :disabled="saving || testing"
          >
            <span v-if="saving" class="btn-spinner" aria-hidden="true" />
            {{ saving ? '保存中…' : '保存配置' }}
          </button>
        </div>

        <div v-if="errorMsg" class="alert-err">{{ errorMsg }}</div>
        <div v-if="infoMsg" class="alert-info">{{ infoMsg }}</div>
      </form>
    </div>
  </section>
</template>

<style scoped>
.ai-bar {
  padding: 14px 18px;
}

.bar-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.bar-title-group {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}

.muted {
  color: var(--ink-muted);
  font-size: 12.5px;
}

.bar-body {
  margin-top: 14px;
  padding-top: 14px;
  border-top: 1px solid var(--line-subtle);
}

.cfg-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.cfg-grid {
  display: grid;
  grid-template-columns: 1.5fr 1fr 1fr;
  gap: 10px;
}

.cfg-actions {
  display: flex;
  gap: 8px;
}

@media (max-width: 860px) {
  .cfg-grid {
    grid-template-columns: 1fr;
  }
}
</style>
