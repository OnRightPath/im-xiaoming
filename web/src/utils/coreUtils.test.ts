// @vitest-environment jsdom
import { effectScope } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { extractErrorMessage } from './errorMessage'
import {
  compareIsoDesc,
  formatFileBytes,
  formatShortTime,
  formatTokens,
  formatUnitScale,
  formatUsd,
  parseTsMs,
} from './formatters'
import { LruCache } from './lruCache'
import { useConfirmAction } from './useConfirmAction'
import { useCopyFeedback } from './useCopyFeedback'

describe('core shared utilities', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('extractErrorMessage handles Error, message objects, strings, and fallbacks', () => {
    expect(extractErrorMessage(new Error('boom'), 'fallback')).toBe('boom')
    expect(extractErrorMessage(new Error('   '), 'fallback')).toBe('fallback')
    expect(extractErrorMessage({ message: 'api error' }, 'fallback')).toBe('api error')
    expect(extractErrorMessage('  raw error  ', 'fallback')).toBe('raw error')
    expect(extractErrorMessage('   ', 'fallback')).toBe('fallback')
    expect(extractErrorMessage(null, 'fallback')).toBe('fallback')
    expect(extractErrorMessage(42, 'fallback')).toBe('fallback')
  })

  it('LruCache enforces maxEntries, maxBytes, recency refresh, and preserves null entries via has()', () => {
    const cache = new LruCache<string, string | null>({ maxEntries: 2 })
    cache.set('a', '1')
    cache.set('b', null)
    expect(cache.has('b')).toBe(true)
    expect(cache.get('b')).toBeNull()
    // Refresh 'a' so 'b' becomes least recently used
    expect(cache.get('a')).toBe('1')
    cache.set('c', '3')
    expect(cache.has('b')).toBe(false)
    expect(cache.get('a')).toBe('1')
    expect(cache.get('c')).toBe('3')
    expect(cache.size).toBe(2)

    const byteCache = new LruCache<string, string>({
      maxEntries: 10,
      maxBytes: 10,
      sizeOf: (k, v) => k.length + v.length,
    })
    byteCache.set('a', '12345') // 6 bytes
    byteCache.set('b', '123') // 4 bytes -> total 10
    expect(byteCache.size).toBe(2)
    byteCache.set('c', '1234') // 5 bytes -> evicts 'a' (6), remaining 'b'(4)+'c'(5)=9
    expect(byteCache.has('a')).toBe(false)
    expect(byteCache.has('b')).toBe(true)
    expect(byteCache.has('c')).toBe(true)
    byteCache.clear()
    expect(byteCache.size).toBe(0)
  })

  it('formatters handle timestamps, tokens, USD, unit scales, and file bytes', () => {
    expect(compareIsoDesc('2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z')).toBe(1)
    expect(compareIsoDesc('2026-01-02T00:00:00Z', '2026-01-01T00:00:00Z')).toBe(-1)
    expect(compareIsoDesc('2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')).toBe(0)

    const ms = parseTsMs('2026-12-20T00:00:00Z')
    expect(ms).toBe(Date.parse('2026-12-20T00:00:00Z'))
    expect(parseTsMs('invalid')).toBe(0)
    expect(parseTsMs(undefined)).toBe(0)

    expect(formatShortTime(new Date().toISOString())).toBe('刚刚')
    expect(formatShortTime('')).toBe('')

    expect(formatTokens(500)).toBe('500')
    expect(formatTokens(1500)).toBe('1.5k')
    expect(formatTokens(2_500_000)).toBe('2.5M')

    expect(formatUsd(0)).toBe('$0')
    expect(formatUsd(0.0025)).toBe('$0.0025')
    expect(formatUsd(0.5)).toBe('$0.500')
    expect(formatUsd(12.345)).toBe('$12.35')
    expect(formatUsd(1.23456, 3)).toBe('$1.235')

    expect(formatUnitScale(0, ['B', 'KiB'])).toBe('0 B')
    expect(formatUnitScale(1536, ['B', 'KiB', 'MiB'], 1024)).toBe('1.50 KiB')
    expect(formatFileBytes(2048)).toBe('2.0 KB')
  })

  it('useConfirmAction arms, confirms on second click, resets after timeout, and cleans up on scope dispose', () => {
    vi.useFakeTimers()
    const onConfirm = vi.fn()
    const scope = effectScope()
    let confirm!: ReturnType<typeof useConfirmAction>
    scope.run(() => {
      confirm = useConfirmAction(1000)
    })

    expect(confirm.armOrConfirm('item-1', onConfirm)).toBe(false)
    expect(confirm.isArmed('item-1')).toBe(true)
    expect(onConfirm).not.toHaveBeenCalled()

    vi.advanceTimersByTime(1000)
    expect(confirm.isArmed('item-1')).toBe(false)

    expect(confirm.armOrConfirm('item-1', onConfirm)).toBe(false)
    expect(confirm.armOrConfirm('item-1', onConfirm)).toBe(true)
    expect(onConfirm).toHaveBeenCalledOnce()
    expect(confirm.armedId.value).toBe('')

    confirm.armOrConfirm('item-2')
    scope.stop()
    expect(confirm.armedId.value).toBe('')
  })

  it('useCopyFeedback copies via clipboard API, falls back to execCommand, and resets after duration', async () => {
    vi.useFakeTimers()
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    })

    const scope = effectScope()
    let fb!: ReturnType<typeof useCopyFeedback>
    scope.run(() => {
      fb = useCopyFeedback(500)
    })

    expect(await fb.copy('hello', 'btn-1')).toBe(true)
    expect(writeText).toHaveBeenCalledWith('hello')
    expect(fb.copied.value).toBe(true)
    expect(fb.copiedKey.value).toBe('btn-1')

    vi.advanceTimersByTime(500)
    expect(fb.copied.value).toBe(false)
    expect(fb.copiedKey.value).toBe('')

    writeText.mockRejectedValueOnce(new Error('denied'))
    const execSpy = vi.fn().mockReturnValue(true)
    ;(document as unknown as { execCommand: (cmd: string) => boolean }).execCommand = execSpy
    expect(await fb.copy('fallback text', 'btn-2')).toBe(true)
    expect(execSpy).toHaveBeenCalledWith('copy')
    expect(fb.copiedKey.value).toBe('btn-2')

    scope.stop()
  })
})
