<script setup lang="ts">
import { ref } from 'vue'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const mode = ref<'login' | 'register'>('login')
const username = ref('')
const password = ref('')
const displayName = ref('')
const submitting = ref(false)
const errorMsg = ref('')

async function onSubmit() {
  errorMsg.value = ''
  submitting.value = true
  try {
    if (mode.value === 'login') {
      await auth.login(username.value, password.value)
    } else {
      await auth.register(username.value, password.value, displayName.value)
    }
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '操作失败'
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <main class="auth-shell">
    <section class="auth-card panel">
      <div class="auth-brand">
        <div class="brand-mark">TD</div>
        <div>
          <h1>TuneDeck</h1>
          <p class="subtitle">通用大模型微调控制台 · 按账号隔离数据集与训练产物</p>
        </div>
      </div>

      <div v-if="auth.allowRegister" class="mode-tabs" role="tablist">
        <button
          type="button"
          class="mode-tab"
          :class="{ active: mode === 'login' }"
          @click="mode = 'login'; errorMsg = ''"
        >
          登录账号
        </button>
        <button
          type="button"
          class="mode-tab"
          :class="{ active: mode === 'register' }"
          @click="mode = 'register'; errorMsg = ''"
        >
          注册新用户
        </button>
      </div>

      <form class="auth-form" @submit.prevent="onSubmit">
        <div>
          <label class="field-label" for="auth-username">用户名</label>
          <input
            id="auth-username"
            v-model="username"
            class="input"
            type="text"
            autocomplete="username"
            placeholder="字母、数字、下划线（3-32 位）"
            required
          />
        </div>

        <div v-if="mode === 'register'">
          <label class="field-label" for="auth-display">显示名称（可选）</label>
          <input
            id="auth-display"
            v-model="displayName"
            class="input"
            type="text"
            placeholder="例如：研究员 A"
          />
        </div>

        <div>
          <label class="field-label" for="auth-password">密码</label>
          <input
            id="auth-password"
            v-model="password"
            class="input"
            type="password"
            :autocomplete="mode === 'login' ? 'current-password' : 'new-password'"
            placeholder="至少 6 位"
            required
          />
        </div>

        <div v-if="errorMsg" class="alert-err">{{ errorMsg }}</div>

        <button class="btn btn-primary submit-btn" type="submit" :disabled="submitting">
          {{ submitting ? '处理中…' : mode === 'login' ? '进入工作台' : '创建账号并登录' }}
        </button>

        <p v-if="mode === 'register'" class="hint">
          系统首个注册的账号将自动设为管理员；每位用户拥有独立的数据集、训练任务和权重输出目录。
        </p>
      </form>
    </section>
  </main>
</template>

<style scoped>
.auth-shell {
  min-height: 100vh;
  display: grid;
  place-items: center;
  padding: 24px;
  background:
    radial-gradient(circle at 18% 12%, rgba(37, 99, 235, 0.08), transparent 45%),
    var(--bg-canvas);
}

.auth-card {
  width: 100%;
  max-width: 420px;
  padding: 28px;
}

.auth-brand {
  display: flex;
  align-items: center;
  gap: 14px;
  margin-bottom: 22px;
}

.brand-mark {
  width: 42px;
  height: 42px;
  border-radius: 8px;
  background: var(--accent);
  color: #fff;
  font-family: var(--font-mono);
  font-weight: 700;
  font-size: 16px;
  display: grid;
  place-items: center;
  flex-shrink: 0;
}

.auth-brand h1 {
  margin: 0;
  font-size: 20px;
  font-weight: 700;
  letter-spacing: -0.02em;
}

.subtitle {
  margin: 2px 0 0;
  font-size: 12.5px;
  color: var(--ink-secondary);
}

.mode-tabs {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 4px;
  padding: 4px;
  background: var(--bg-recessed);
  border-radius: var(--radius-sm);
  margin-bottom: 18px;
}

.mode-tab {
  height: 32px;
  border: none;
  border-radius: 3px;
  background: transparent;
  color: var(--ink-secondary);
  font-weight: 500;
  cursor: pointer;
}

.mode-tab.active {
  background: var(--bg-surface);
  color: var(--ink-primary);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.06);
}

.auth-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.submit-btn {
  width: 100%;
  height: 38px;
  margin-top: 4px;
}

.hint {
  margin: 0;
  font-size: 12px;
  color: var(--ink-muted);
}
</style>
