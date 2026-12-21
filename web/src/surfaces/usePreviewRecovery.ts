import { computed, onErrorCaptured, type Ref } from 'vue'
import { t as tr } from '@/i18n'
import {
  isAssetLoadError,
  recoverFromAssetLoadError,
  reloadForAssetUpdate,
} from '@/utils/assetRecovery'

export function isPreviewLoadError(message: string) {
  return isAssetLoadError(message)
}

export function usePreviewRecovery(error: Ref<string>) {
  const message = tr('预览资源加载失败，请保存未提交的修改后刷新页面。')
  onErrorCaptured((err) => {
    if (!isAssetLoadError(err)) return
    error.value = message
    void recoverFromAssetLoadError(err)
    return false
  })
  return {
    canReload: computed(() => error.value === message),
    reloadPage: () => reloadForAssetUpdate(),
  }
}
