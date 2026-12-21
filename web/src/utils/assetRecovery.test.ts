// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  __resetAssetRecoveryForTest,
  __setAssetRecoveryReloadForTest,
  consumePendingReloadTarget,
  isAssetLoadError,
  recoverFromAssetLoadError,
  registerBeforeAssetReload,
  registerDirtyGuard,
  savePendingReloadTarget,
  staleAssetsDetected,
} from './assetRecovery'

function setCurrentEntryScript(src: string) {
  document.head.querySelectorAll('script[data-test-entry]').forEach((el) => el.remove())
  const script = document.createElement('script')
  script.type = 'module'
  script.src = src
  script.setAttribute('data-test-entry', '1')
  document.head.appendChild(script)
}

describe('assetRecovery', () => {
  beforeEach(() => {
    __resetAssetRecoveryForTest()
    sessionStorage.clear()
    setCurrentEntryScript('/assets/index-OLD12345.js')
  })

  afterEach(() => {
    vi.restoreAllMocks()
    document.head.querySelectorAll('script[data-test-entry]').forEach((el) => el.remove())
    sessionStorage.clear()
    __resetAssetRecoveryForTest()
  })

  it('matches browser and vite dynamic chunk load errors without matching app errors', () => {
    expect(isAssetLoadError(new TypeError('Importing a module script failed.'))).toBe(true)
    expect(isAssetLoadError(new Error('Unable to preload CSS for /assets/ArchiveSurface-abc.css'))).toBe(true)
    expect(isAssetLoadError(new Error('Failed to fetch dynamically imported module'))).toBe(true)
    expect(isAssetLoadError(new Error('Invalid zip header'))).toBe(false)
  })

  it('auto-reloads once with saved context when server has a newer build and no unsaved edits', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      text: () => Promise.resolve('<script type="module" crossorigin src="/assets/index-NEW67890.js"></script>'),
    }))
    const reloaded = vi.fn()
    __setAssetRecoveryReloadForTest(reloaded)
    const beforeHook = vi.fn(() => {
      savePendingReloadTarget({ userId: 7, workspaceId: 'ws-1', path: 'lifeworld_weights_v2.zip' })
    })
    const unregisterBefore = registerBeforeAssetReload(beforeHook)

    const result = await recoverFromAssetLoadError(new TypeError('Importing a module script failed.'))
    expect(result).toBe('reloaded')
    expect(beforeHook).toHaveBeenCalledTimes(1)
    expect(reloaded).toHaveBeenCalledTimes(1)
    expect(staleAssetsDetected.value).toBe(false)

    // Second failure within cooldown prompts instead of looping.
    const second = await recoverFromAssetLoadError(new TypeError('Importing a module script failed.'))
    expect(second).toBe('prompt')
    expect(reloaded).toHaveBeenCalledTimes(1)
    expect(staleAssetsDetected.value).toBe(true)

    // Pending target is scoped by userId and consumed once.
    expect(consumePendingReloadTarget(99)).toBeNull()
    savePendingReloadTarget({ userId: 7, workspaceId: 'ws-1', path: 'lifeworld_weights_v2.zip' })
    expect(consumePendingReloadTarget(7)).toEqual({
      workspaceId: 'ws-1',
      path: 'lifeworld_weights_v2.zip',
      line: undefined,
      spoke: undefined,
    })
    expect(consumePendingReloadTarget(7)).toBeNull()
    unregisterBefore()
  })

  it('defers reload and prompts when unsaved edits exist', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      text: () => Promise.resolve('<script type="module" crossorigin src="/assets/index-NEW67890.js"></script>'),
    }))
    const reloaded = vi.fn()
    __setAssetRecoveryReloadForTest(reloaded)
    const unregister = registerDirtyGuard(() => true)

    const result = await recoverFromAssetLoadError(new Error('Unable to preload CSS for /assets/ScheduleStage-old.css'))
    expect(result).toBe('prompt')
    expect(reloaded).not.toHaveBeenCalled()
    expect(staleAssetsDetected.value).toBe(true)
    unregister()
  })

  it('does not reload when offline or when server serves the same frontend entry script', async () => {
    const reloaded = vi.fn()
    __setAssetRecoveryReloadForTest(reloaded)

    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Load failed')))
    expect(await recoverFromAssetLoadError(new TypeError('Importing a module script failed.'))).toBe('not-stale')
    expect(reloaded).not.toHaveBeenCalled()
    expect(staleAssetsDetected.value).toBe(false)

    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      text: () => Promise.resolve('<script type="module" crossorigin src="/assets/index-OLD12345.js"></script>'),
    }))
    expect(await recoverFromAssetLoadError(new TypeError('Importing a module script failed.'))).toBe('not-stale')
    expect(reloaded).not.toHaveBeenCalled()
    expect(staleAssetsDetected.value).toBe(false)
  })
})
