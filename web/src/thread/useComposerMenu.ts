import { ref, watch } from 'vue'
import type { ComposerOpenMenu } from './ComposerPopovers.vue'

export function useComposerMenu(restoreChatFocus: () => void) {
  const shellEl = ref<HTMLElement | null>(null)
  const composerWrapEl = ref<HTMLElement | null>(null)
  const modelTriggerEl = ref<HTMLElement | null>(null)
  const modelMenuStyle = ref<Record<string, string>>({})
  const usageTrigger = ref<HTMLButtonElement | null>(null)
  const mobilePlusTrigger = ref<HTMLButtonElement | null>(null)
  const openMenu = ref<ComposerOpenMenu>(null)
  let effortCloseTimer: ReturnType<typeof setTimeout> | undefined

  // Track the anchor only while open. The dialogue can resize independently of the window.
  watch(openMenu, (menu, _, onCleanup) => {
    const wrap = composerWrapEl.value
    const trigger = modelTriggerEl.value
    if (menu !== 'model' || !wrap || !trigger) return

    const sync = () => {
      const rect = wrap.getBoundingClientRect()
      modelMenuStyle.value = {
        '--model-anchor': `${trigger.getBoundingClientRect().left - rect.left}px`,
        // Leave the menu gap (8px) and a 16px viewport inset above the composer.
        '--model-space': `${Math.max(0, rect.top - 24)}px`,
      }
    }
    sync()
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(sync)
    observer?.observe(wrap)
    observer?.observe(trigger)
    window.addEventListener('resize', sync)
    onCleanup(() => {
      observer?.disconnect()
      window.removeEventListener('resize', sync)
    })
  })

  function toggleMenu(menu: Exclude<ComposerOpenMenu, null>) {
    openMenu.value = openMenu.value === menu ? null : menu
  }

  function onDocPointerDown(e: Event) {
    if (!openMenu.value) return
    const target = e.target as Element
    if ((openMenu.value === 'usage' || openMenu.value === 'quota') && !target.closest('.usage-menu,.usage-trigger,.account-quota-trigger')) {
      openMenu.value = null
    } else if (openMenu.value === 'mobile-tools' && !target.closest('.mobile-tools-menu,.mobile-plus-btn')) {
      openMenu.value = null
    } else if (target.closest('.nearby')) {
      return
    } else if (shellEl.value && !shellEl.value.contains(e.target as Node)) {
      openMenu.value = null
    }
  }

  function onDocKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape' && openMenu.value) {
      const menu = openMenu.value
      openMenu.value = null
      if (menu === 'usage') usageTrigger.value?.focus({ preventScroll: true })
      else if (menu === 'mobile-tools') mobilePlusTrigger.value?.focus({ preventScroll: true })
      else restoreChatFocus()
    }
  }

  watch(openMenu, (menu, _, onCleanup) => {
    if (!menu) return
    document.addEventListener('pointerdown', onDocPointerDown)
    document.addEventListener('keydown', onDocKeydown)
    onCleanup(() => {
      clearTimeout(effortCloseTimer)
      document.removeEventListener('pointerdown', onDocPointerDown)
      document.removeEventListener('keydown', onDocKeydown)
    })
  })

  function closeAgentMenu() {
    openMenu.value = null
    restoreChatFocus()
  }

  function scheduleMenuClose(enabled: boolean) {
    clearTimeout(effortCloseTimer)
    if (!enabled || openMenu.value !== 'model') return
    effortCloseTimer = setTimeout(() => {
      if (openMenu.value !== 'model') return
      const active = document.activeElement
      const shouldRestore = !active || active === document.body || composerWrapEl.value?.contains(active)
      openMenu.value = null
      if (shouldRestore) restoreChatFocus()
    }, 460)
  }

  return {
    shellEl, composerWrapEl, modelTriggerEl, modelMenuStyle, usageTrigger, mobilePlusTrigger,
    openMenu, toggleMenu, closeAgentMenu, scheduleMenuClose,
  }
}
