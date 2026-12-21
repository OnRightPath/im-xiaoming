import { getCurrentScope, onScopeDispose, ref } from 'vue'

/**
 * Two-step inline confirmation helper with automatic timeout reset and scope disposal cleanup.
 */
export function useConfirmAction(timeoutMs = 3200) {
  const armedId = ref('')
  let timer: ReturnType<typeof setTimeout> | null = null

  function reset() {
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
    armedId.value = ''
  }

  function isArmed(id: string): boolean {
    return armedId.value === id
  }

  function armOrConfirm(id: string, onConfirm?: () => unknown): boolean {
    if (armedId.value === id) {
      reset()
      onConfirm?.()
      return true
    }
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
    armedId.value = id
    timer = setTimeout(() => {
      if (armedId.value === id) armedId.value = ''
      timer = null
    }, timeoutMs)
    return false
  }

  if (getCurrentScope()) {
    onScopeDispose(reset)
  }

  return {
    armedId,
    isArmed,
    armOrConfirm,
    reset,
  }
}
