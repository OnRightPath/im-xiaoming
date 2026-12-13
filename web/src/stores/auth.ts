import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { setWhiteboardOwner } from '@/utils/userPrefs'
import { apiGet, apiPost } from '@/kernel/protocol'
import { notifyNativeBridgeTheme } from '@/utils/nativeBridge'
import {
  getPendingThemeTarget,
  runThemeSweepTransition,
  type ThemeMode,
} from '@/utils/themeTransition'
import { useStudioStore } from './studio'
import { resetAccountQuotaStore } from '@/components/useAccountQuota'
import type { User } from '@/kernel/types'

export type VisualStyle = 'flow' | 'still'
export const VISUAL_STYLE_KEY = 'imx_visual_style'

function loadVisualStyle(): VisualStyle {
  try { return localStorage.getItem(VISUAL_STYLE_KEY) === 'still' ? 'still' : 'flow' }
  catch { return 'flow' }
}

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null)
  const ready = ref(false)
  let authSeq = 0
  watch(() => user.value?.id, setWhiteboardOwner, { immediate: true, flush: 'sync' })
  const version = ref('3.2.0')
  const theme = ref<ThemeMode>('light')
  try {
    if (localStorage.getItem('imx_theme') === 'dark') theme.value = 'dark'
  } catch {
    // Storage can be disabled in embedded or private browsers.
  }

  const visualStyle = ref<VisualStyle>(loadVisualStyle())

  function setVisualStyle(next: VisualStyle) {
    visualStyle.value = next
    try { localStorage.setItem(VISUAL_STYLE_KEY, next) } catch { /* in-memory preference */ }
  }

  function syncVisualStyle(event: StorageEvent) {
    if (event.key === VISUAL_STYLE_KEY || event.key === null) visualStyle.value = loadVisualStyle()
  }

  function applyTheme(next: ThemeMode) {
    theme.value = next
    try { localStorage.setItem('imx_theme', next) } catch { /* in-memory theme */ }
    document.documentElement.setAttribute('data-theme', next)
    document.documentElement.setAttribute('data-theme-base', next)
    notifyNativeBridgeTheme(next)
  }

  function setTheme(next: ThemeMode) {
    const activeTarget = getPendingThemeTarget() ?? theme.value
    if (activeTarget === next) return
    runThemeSweepTransition(next, applyTheme, null, visualStyle.value === 'still')
  }

  function toggleTheme(event?: MouseEvent) {
    const activeTarget = getPendingThemeTarget() ?? theme.value
    const next: ThemeMode = activeTarget === 'dark' ? 'light' : 'dark'
    runThemeSweepTransition(next, applyTheme, event?.currentTarget, visualStyle.value === 'still')
  }

  async function hydrate() {
    const seq = ++authSeq
    applyTheme(theme.value)
    const prev = user.value
    try {
      const res = await apiGet<{ user: User; version: string }>('/api/auth/me')
      if (seq !== authSeq) return
      if (prev && (prev.id !== res.user?.id || prev.role !== res.user?.role)) {
        useStudioStore().reset()
      }
      user.value = res.user
      version.value = res.version || '3.2.0'
    } catch {
      if (seq !== authSeq) return
      if (prev) useStudioStore().reset()
      else resetAccountQuotaStore()
      user.value = null
    } finally {
      if (seq === authSeq) ready.value = true
    }
  }

  async function login(username: string, password: string) {
    const seq = ++authSeq
    useStudioStore().reset()
    const res = await apiPost<{ user: User }>('/api/auth/login', { username, password })
    if (seq !== authSeq) return
    resetAccountQuotaStore()
    user.value = res.user
    ready.value = true
  }

  async function logout() {
    const seq = ++authSeq
    useStudioStore().reset()
    user.value = null
    ready.value = true
    await apiPost('/api/auth/logout', {}).catch(() => {})
    if (seq !== authSeq) return
    resetAccountQuotaStore()
  }

  return {
    user, ready, version, theme, applyTheme, setTheme, toggleTheme, hydrate, login, logout,
    visualStyle, setVisualStyle, syncVisualStyle,
  }
})
