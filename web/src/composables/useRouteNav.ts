import { onMounted, onUnmounted, ref } from 'vue'

export type TabKey = 'dashboard' | 'jobs' | 'compare' | 'exports' | 'datasets' | 'models'

interface RouteDef {
  path: string
  title: string
}

const ROUTES: Record<TabKey, RouteDef> = {
  dashboard: { path: '/dashboard', title: '仪表盘 · TuneDeck' },
  jobs: { path: '/jobs', title: '训练任务 · TuneDeck' },
  compare: { path: '/compare', title: '效果对比 · TuneDeck' },
  exports: { path: '/exports', title: '产物列表 · TuneDeck' },
  datasets: { path: '/datasets', title: '我的数据集 · TuneDeck' },
  models: { path: '/models', title: '底座模型 · TuneDeck' },
}

const PATH_TO_TAB: Record<string, TabKey> = {
  '/': 'dashboard',
  '/dashboard': 'dashboard',
  '/workbench': 'jobs',
  '/jobs': 'jobs',
  '/compare': 'compare',
  '/exports': 'exports',
  '/artifacts': 'exports',
  '/datasets': 'datasets',
  '/models': 'models',
}

function extractKnownQuery(params: URLSearchParams, pathname = ''): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  const model = params.get('model') || ''
  const job = params.get('job') || ''
  const action = params.get('action') || (pathname.replace(/\/+$/, '') === '/workbench' ? 'new' : '')
  const edit = params.get('edit') || ''
  const inspect = params.get('inspect') || ''
  const from = params.get('from') || ''
  if (model) out.model = model
  if (job) out.job = job
  if (action) out.action = action
  if (edit) out.edit = edit
  if (inspect) out.inspect = inspect
  if (from) out.from = from
  return Object.keys(out).length > 0 ? out : undefined
}

/**
 * 解析当前浏览器路径对应的页面 Tab；未知路径回退至仪表盘。
 */
export function resolveTabFromPath(pathname: string): TabKey | 'login' {
  const normalized = pathname.replace(/\/+$/, '') || '/'
  if (normalized === '/login') {
    return 'login'
  }
  return PATH_TO_TAB[normalized] ?? 'dashboard'
}

export function tabToPath(tab: TabKey): string {
  return ROUTES[tab].path
}

/**
 * 统一管理浏览器地址栏（HTML5 History API）与前端视图双向同步：
 * - 点击导航同步更新地址栏和网页标题
 * - 刷新页面停留在当前路由，不再丢失位置
 * - 完整支持浏览器前进/后退与未登录跳转回跳（/login?redirect=...）
 */
export function useRouteNav() {
  const initial = resolveTabFromPath(window.location.pathname)
  const initialParams = new URLSearchParams(window.location.search)
  const activeTab = ref<TabKey>(initial === 'login' ? 'dashboard' : initial)
  const queryModel = ref(initialParams.get('model') || '')
  const queryJob = ref(initialParams.get('job') || '')
  const queryAction = ref(
    initialParams.get('action') || (window.location.pathname.replace(/\/+$/, '') === '/workbench' ? 'new' : ''),
  )
  const queryEdit = ref(initialParams.get('edit') || '')
  const queryInspect = ref(initialParams.get('inspect') || '')
  const queryFrom = ref(initialParams.get('from') || '')
  const pendingRedirect = ref('')

  function applyTitle(tab: TabKey | 'login') {
    document.title = tab === 'login' ? '登录 · TuneDeck' : ROUTES[tab].title
  }

  function navigate(tab: TabKey, options: { replace?: boolean; query?: Record<string, string> } = {}) {
    activeTab.value = tab
    let url = ROUTES[tab].path
    if (options.query) {
      const qs = new URLSearchParams()
      for (const [k, v] of Object.entries(options.query)) {
        if (v) qs.set(k, v)
      }
      const str = qs.toString()
      if (str) url += `?${str}`
    }
    const currentFull = `${window.location.pathname}${window.location.search}`
    if (currentFull !== url) {
      if (options.replace) {
        window.history.replaceState({ tab }, '', url)
      } else {
        window.history.pushState({ tab }, '', url)
      }
    }
    queryModel.value = options.query?.model || ''
    queryJob.value = options.query?.job || ''
    queryAction.value = options.query?.action || ''
    queryEdit.value = options.query?.edit || ''
    queryInspect.value = options.query?.inspect || ''
    queryFrom.value = options.query?.from || ''
    applyTitle(tab)
  }

  function syncForAuth(isAuthenticated: boolean) {
    const resolved = resolveTabFromPath(window.location.pathname)
    const params = new URLSearchParams(window.location.search)

    if (!isAuthenticated) {
      // 记住未登录前想访问的页面，登录完成后自动跳回
      if (resolved !== 'login') {
        const target = `${ROUTES[resolved].path}${window.location.search}`
        pendingRedirect.value = target
        const nextUrl = target === '/dashboard' ? '/login' : `/login?redirect=${encodeURIComponent(target)}`
        if (`${window.location.pathname}${window.location.search}` !== nextUrl) {
          window.history.replaceState({ login: true }, '', nextUrl)
        }
      } else {
        pendingRedirect.value = params.get('redirect') || ''
      }
      applyTitle('login')
      return
    }

    // 已登录：若当前停在 /login 或根路径 /，则还原目标页或规范到 /dashboard
    if (resolved === 'login') {
      const rawRedirect = pendingRedirect.value || params.get('redirect') || '/dashboard'
      pendingRedirect.value = ''
      const parsed = new URL(rawRedirect, window.location.origin)
      const destTab = resolveTabFromPath(parsed.pathname)
      const safeTab: TabKey = destTab === 'login' ? 'dashboard' : destTab
      navigate(safeTab, { replace: true, query: extractKnownQuery(parsed.searchParams, parsed.pathname) })
      return
    }

    navigate(resolved, { replace: true, query: extractKnownQuery(params, window.location.pathname) })
  }

  function onPopState() {
    const resolved = resolveTabFromPath(window.location.pathname)
    if (resolved !== 'login') {
      const params = new URLSearchParams(window.location.search)
      activeTab.value = resolved
      queryModel.value = params.get('model') || ''
      queryJob.value = params.get('job') || ''
      queryAction.value =
        params.get('action') || (window.location.pathname.replace(/\/+$/, '') === '/workbench' ? 'new' : '')
      queryEdit.value = params.get('edit') || ''
      queryInspect.value = params.get('inspect') || ''
      queryFrom.value = params.get('from') || ''
      applyTitle(resolved)
    }
  }

  onMounted(() => {
    window.addEventListener('popstate', onPopState)
  })

  onUnmounted(() => {
    window.removeEventListener('popstate', onPopState)
  })

  return {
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
  }
}
