import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { authApi } from '@/api/endpoints'
import { getSavedToken, saveToken, setUnauthorizedHandler } from '@/api/http'
import type { User } from '@/types/api'

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null)
  const initialized = ref(false)
  const allowRegister = ref(true)

  const isAuthenticated = computed(() => user.value !== null)

  setUnauthorizedHandler(() => {
    user.value = null
  })

  async function hydrate() {
    try {
      const cfg = await authApi.config()
      allowRegister.value = cfg.allowRegister
    } catch {
      // 忽略配置接口临时异常
    }
    try {
      if (getSavedToken() || document.cookie.includes('tunedeck_session')) {
        const res = await authApi.me()
        user.value = res.user
      } else {
        // 尝试用 HttpOnly Cookie 恢复会话
        const res = await authApi.me()
        user.value = res.user
      }
    } catch {
      user.value = null
    } finally {
      initialized.value = true
    }
  }

  async function login(username: string, password: string) {
    const res = await authApi.login(username, password)
    saveToken(res.token)
    user.value = res.user
  }

  async function register(username: string, password: string, displayName: string) {
    const res = await authApi.register(username, password, displayName)
    saveToken(res.token)
    user.value = res.user
  }

  async function logout() {
    try {
      await authApi.logout()
    } finally {
      saveToken('')
      user.value = null
    }
  }

  return {
    user,
    initialized,
    allowRegister,
    isAuthenticated,
    hydrate,
    login,
    register,
    logout,
  }
})
