import { readonly, ref } from 'vue'

export type UiScalePreset = 'standard' | 'comfortable' | 'large'

export const UI_SCALE_STORAGE_KEY = 'imx_ui_scale'

export const UI_SCALE_PRESETS: readonly UiScalePreset[] = ['standard', 'comfortable', 'large']

export function resolveUiScale(raw: string | null | undefined): UiScalePreset {
  if (raw === 'standard' || raw === 'comfortable' || raw === 'large') return raw
  return 'standard'
}

function readUiScale(): UiScalePreset {
  try {
    return resolveUiScale(localStorage.getItem(UI_SCALE_STORAGE_KEY))
  } catch {
    return 'standard'
  }
}

const uiScale = ref<UiScalePreset>(readUiScale())

function applyDocumentUiScale() {
  if (typeof document === 'undefined') return
  document.documentElement.setAttribute('data-ui-scale', uiScale.value)
}

export function setUiScale(next: UiScalePreset) {
  const resolved = resolveUiScale(next)
  uiScale.value = resolved
  try {
    localStorage.setItem(UI_SCALE_STORAGE_KEY, resolved)
  } catch {
    /* Storage may be disabled in a WebView. */
  }
  applyDocumentUiScale()
}

applyDocumentUiScale()

if (typeof window !== 'undefined') {
  window.addEventListener('storage', (event) => {
    if (event.key !== UI_SCALE_STORAGE_KEY && event.key !== null) return
    uiScale.value = readUiScale()
    applyDocumentUiScale()
  })
}

export function useUiScale() {
  return {
    uiScale: readonly(uiScale),
    setUiScale,
  }
}
