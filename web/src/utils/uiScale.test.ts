// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { resolveUiScale, setUiScale, UI_SCALE_STORAGE_KEY, useUiScale } from './uiScale'

const MENU_ACCESSIBILITY_FILES = [
  'styles/base.css',
  'chrome/TopBar.vue',
  'chrome/LeftRail.vue',
  'chrome/ChatSelectionBar.vue',
  'thread/ComposerBar.vue',
  'thread/ComposerPopovers.vue',
  'thread/UsageMenu.vue',
  'thread/DraftComposer.vue',
  'thread/ComposerSlashPalette.vue',
  'thread/ComposerMentionPalette.vue',
  'thread/ComposerQueueDock.vue',
  'components/MonitorPopover.vue',
  'components/SolarEffortSlider.vue',
  'components/AccountQuotaDetail.vue',
] as const

async function readSrcFile(rel: string): Promise<string> {
  const fsMod: any = await import(/* @vite-ignore */ `${'node:'}fs`)
  const urlMod: any = await import(/* @vite-ignore */ `${'node:'}url`)
  const pathMod: any = await import(/* @vite-ignore */ `${'node:'}path`)
  const dir = pathMod.dirname(urlMod.fileURLToPath(import.meta.url))
  return fsMod.readFileSync(pathMod.resolve(dir, '..', rel), 'utf8')
}

function extractStyleText(filePath: string, raw: string): string {
  if (filePath.endsWith('.css')) return raw
  const match = raw.match(/<style[^>]*>([\s\S]*?)<\/style>/i)
  return match ? match[1] : ''
}

afterEach(() => {
  vi.restoreAllMocks()
  setUiScale('standard')
})

describe('uiScale preference and accessibility floor', () => {
  it('resolves valid presets and falls back to standard', () => {
    expect(resolveUiScale('standard')).toBe('standard')
    expect(resolveUiScale('comfortable')).toBe('comfortable')
    expect(resolveUiScale('large')).toBe('large')
    expect(resolveUiScale('huge')).toBe('standard')
    expect(resolveUiScale(null)).toBe('standard')
  })

  it('persists preset, updates document attribute, restores on reload and syncs across tabs', async () => {
    setUiScale('large')
    expect(localStorage.getItem(UI_SCALE_STORAGE_KEY)).toBe('large')
    expect(document.documentElement.getAttribute('data-ui-scale')).toBe('large')

    vi.resetModules()
    const listeners = vi.spyOn(window, 'addEventListener').mockImplementation(() => {})
    const restored = await import('./uiScale')
    listeners.mockRestore()
    expect(restored.useUiScale().uiScale.value).toBe('large')

    localStorage.setItem(UI_SCALE_STORAGE_KEY, 'comfortable')
    window.dispatchEvent(new StorageEvent('storage', { key: UI_SCALE_STORAGE_KEY }))
    expect(useUiScale().uiScale.value).toBe('comfortable')
    expect(document.documentElement.getAttribute('data-ui-scale')).toBe('comfortable')

    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('disabled')
    })
    expect(() => setUiScale('standard')).not.toThrow()
    expect(useUiScale().uiScale.value).toBe('standard')
  })

  it('defines single-source accessible menu tokens and monotonic scale presets in tokens.css', async () => {
    const tokensCss = await readSrcFile('styles/tokens.css')
    expect(tokensCss.length).toBeGreaterThan(1000)

    const baseNum = (name: string) => {
      const m = tokensCss.match(new RegExp(`${name}:\\s*calc\\(([\\d.]+)px\\s*\\*\\s*var\\(--ui-scale\\)\\)`))
      expect(m, `${name} token must be scaled by --ui-scale`).toBeTruthy()
      return Number(m![1])
    }

    expect(baseNum('--ui-font-title')).toBeGreaterThanOrEqual(15)
    expect(baseNum('--ui-font-menu')).toBeGreaterThanOrEqual(14)
    expect(baseNum('--ui-font-control')).toBeGreaterThanOrEqual(14)
    expect(baseNum('--ui-font-sub')).toBeGreaterThanOrEqual(13)
    expect(baseNum('--ui-font-meta')).toBeGreaterThanOrEqual(12.5)
    expect(baseNum('--ui-control-h')).toBeGreaterThanOrEqual(36)

    const comfortableScale = tokensCss.match(/:root\[data-ui-scale='comfortable'\][\s\S]*?--ui-scale:\s*([\d.]+)/)
    const largeScale = tokensCss.match(/:root\[data-ui-scale='large'\][\s\S]*?--ui-scale:\s*([\d.]+)/)
    expect(Number(comfortableScale?.[1])).toBeGreaterThan(1)
    expect(Number(largeScale?.[1])).toBeGreaterThan(Number(comfortableScale?.[1]))
  })

  it('blocks regressions to sub-14px hardcoded font-size rules across menu bars and popovers', async () => {
    const violations: string[] = []
    for (const rel of MENU_ACCESSIBILITY_FILES) {
      const raw = await readSrcFile(rel)
      const css = extractStyleText(rel, raw)
      expect(css.length, `${rel} must contain CSS`).toBeGreaterThan(100)
      const lines = css.split('\n')
      lines.forEach((line, idx) => {
        const m = line.match(/font-size:\s*([\d.]+)px\b/)
        if (m && Number(m[1]) < 14) {
          violations.push(`${rel}:${idx + 1} -> ${line.trim()}`)
        }
      })
    }
    expect(violations).toEqual([])
  })
})
