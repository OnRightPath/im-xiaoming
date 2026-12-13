import { afterEach, describe, expect, it, vi } from 'vitest'
import english from './en-US.json'
import { LOCALE_STORAGE_KEY, resolveLocale, setLocale, t, useI18n } from './index'

afterEach(() => {
  vi.restoreAllMocks()
  setLocale('zh-CN')
})

describe('interface language', () => {
  it('resolves explicit choices and system languages with a Chinese fallback', () => {
    expect(resolveLocale('zh-CN', ['en-US'])).toBe('zh-CN')
    expect(resolveLocale('en-US', ['zh-CN'])).toBe('en-US')
    expect(resolveLocale('system', ['fr-FR', 'en-GB'])).toBe('en-US')
    expect(resolveLocale('system', ['zh-TW', 'en-US'])).toBe('zh-CN')
    expect(resolveLocale('unsupported', ['tr-TR'])).toBe('zh-CN')
  })

  it('persists the selection, restores it on reload and updates document language', async () => {
    setLocale('en-US')
    expect(localStorage.getItem(LOCALE_STORAGE_KEY)).toBe('en-US')
    expect(document.documentElement.lang).toBe('en-US')
    vi.resetModules()
    // Simulate a new document's module load without retaining a second set of listeners.
    const listeners = vi.spyOn(window, 'addEventListener').mockImplementation(() => {})
    const restored = await import('./index')
    listeners.mockRestore()
    expect(restored.useI18n().locale.value).toBe('en-US')
    restored.setLocale('zh-CN')
  })

  it('syncs across tabs and remains usable with storage disabled', () => {
    localStorage.setItem(LOCALE_STORAGE_KEY, 'en-US')
    window.dispatchEvent(new StorageEvent('storage', { key: LOCALE_STORAGE_KEY }))
    expect(t('账号与外观')).toBe('Account & appearance')
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('disabled') })
    expect(() => setLocale('zh-CN')).not.toThrow()
    expect(useI18n().locale.value).toBe('zh-CN')
  })

  it('responds to system language changes and preserves interpolation values literally', () => {
    const languages = vi.spyOn(navigator, 'languages', 'get').mockReturnValue(['en-GB'])
    window.dispatchEvent(new Event('languagechange'))
    setLocale('system')
    expect(t('已启用 {0} / {1} 个代理', [2, 5])).toBe('2 / 5 agents enabled')
    const name = '$& <script>中文</script> {0}'
    expect(t('已删除代理 {0}', [name])).toBe(`Deleted agent ${name}`)
    expect(t('constructor')).toBe('constructor')
    expect(t('Provider custom name')).toBe('Provider custom name')
    languages.mockReturnValue(['zh-CN'])
    window.dispatchEvent(new Event('languagechange'))
    expect(document.documentElement.lang).toBe('zh-CN')
  })

  it('preserves every placeholder in the English catalog', () => {
    for (const [source, translated] of Object.entries(english)) {
      expect(translated.match(/\{\d+\}/g)?.sort() || [], source)
        .toEqual(source.match(/\{\d+\}/g)?.sort() || [])
    }
  })
})
