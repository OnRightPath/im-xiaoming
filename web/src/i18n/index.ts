import { computed, readonly, ref } from 'vue'
import english from './en-US.json'

export type Locale = 'zh-CN' | 'en-US'
export type LocalePreference = Locale | 'system'
export const LOCALE_STORAGE_KEY = 'imx_locale'
const messages: Record<string, string> = english

export function resolveLocale(preference: string | null, languages: readonly string[]): Locale {
  if (preference === 'zh-CN' || preference === 'en-US') return preference
  for (const language of languages) {
    if (/^zh(?:-|$)/i.test(language)) return 'zh-CN'
    if (/^en(?:-|$)/i.test(language)) return 'en-US'
  }
  return 'zh-CN'
}

function readPreference(): LocalePreference {
  try {
    const saved = localStorage.getItem(LOCALE_STORAGE_KEY)
    if (saved === 'zh-CN' || saved === 'en-US' || saved === 'system') return saved
  } catch { /* Storage may be disabled in a WebView. */ }
  return 'zh-CN'
}

const preference = ref<LocalePreference>(readPreference())
const browserLanguages = ref<readonly string[]>(typeof navigator === 'undefined' ? [] : navigator.languages)
const locale = computed(() => resolveLocale(preference.value, browserLanguages.value))

function applyDocumentLanguage() {
  if (typeof document !== 'undefined') document.documentElement.lang = locale.value
}

export function setLocale(next: LocalePreference) {
  if (!['system', 'zh-CN', 'en-US'].includes(next)) return
  preference.value = next
  try { localStorage.setItem(LOCALE_STORAGE_KEY, next) } catch { /* Keep switching in memory. */ }
  applyDocumentLanguage()
}

/** Translate application copy only. Provider labels and user content bypass this function. */
export function t(message: string, values: readonly unknown[] = []): string {
  const template = locale.value === 'en-US' && Object.hasOwn(messages, message) ? messages[message] : message
  return template.replace(/\{(\d+)\}/g, (token, index) =>
    Number(index) < values.length ? String(values[Number(index)] ?? '') : token,
  )
}

export function useI18n() {
  return { t, locale, localePreference: readonly(preference), setLocale }
}

if (typeof window !== 'undefined') {
  window.addEventListener('languagechange', () => {
    browserLanguages.value = navigator.languages
    applyDocumentLanguage()
  })
  window.addEventListener('storage', (event) => {
    if (event.key !== LOCALE_STORAGE_KEY && event.key !== null) return
    preference.value = readPreference()
    applyDocumentLanguage()
  })
}
applyDocumentLanguage()
