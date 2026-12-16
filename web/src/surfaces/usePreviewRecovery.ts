import { computed, onErrorCaptured, type Ref } from 'vue'
import { t as tr } from '@/i18n'

export function isPreviewLoadError(message: string) {
  return /not a valid JavaScript MIME type|failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|unable to preload CSS/i.test(message)
}

export function usePreviewRecovery(error: Ref<string>) {
  const message = tr('预览资源加载失败，请保存未提交的修改后刷新页面。')
  onErrorCaptured((err) => {
    if (!isPreviewLoadError(err instanceof Error ? err.message : String(err))) return
    error.value = message
    return false
  })
  return {
    canReload: computed(() => error.value === message),
    reloadPage: () => window.location.reload(),
  }
}
