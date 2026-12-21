import { getCurrentScope, onScopeDispose, ref } from 'vue'

function fallbackExecCopy(text: string): boolean {
  if (typeof document === 'undefined' || !document.body) return false
  const ta = document.createElement('textarea')
  ta.value = text
  ta.setAttribute('readonly', '')
  ta.style.position = 'fixed'
  ta.style.top = '-9999px'
  ta.style.left = '-9999px'
  ta.style.opacity = '0'
  document.body.appendChild(ta)
  try {
    ta.focus()
    ta.select()
    return typeof document.execCommand === 'function' && document.execCommand('copy')
  } catch {
    return false
  } finally {
    ta.remove()
  }
}

/**
 * Clipboard copy composable with legacy `execCommand('copy')` fallback
 * and automatic `onScopeDispose` timer cleanup.
 */
export function useCopyFeedback(durationMs = 1500) {
  const copied = ref(false)
  const copiedKey = ref('')
  let timer: ReturnType<typeof setTimeout> | null = null

  function clearFeedbackTimer() {
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
  }

  async function copy(text: string, key = 'default'): Promise<boolean> {
    let ok = false
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(text)
        ok = true
      } catch {
        ok = fallbackExecCopy(text)
      }
    } else {
      ok = fallbackExecCopy(text)
    }
    if (!ok) return false

    clearFeedbackTimer()
    copied.value = true
    copiedKey.value = key
    timer = setTimeout(() => {
      copied.value = false
      copiedKey.value = ''
      timer = null
    }, durationMs)
    return true
  }

  if (getCurrentScope()) {
    onScopeDispose(clearFeedbackTimer)
  }

  return {
    copied,
    copiedKey,
    copy,
  }
}
