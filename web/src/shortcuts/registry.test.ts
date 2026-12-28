// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { currentPlatform } from './bindings'
import { executeCommand, onGlobalKeydown, registerCommand, runLocalShortcut } from './registry'
import { shortcutPreferences } from './preferences'

describe('shortcut dispatch', () => {
  beforeEach(() => {
    shortcutPreferences.value = {
      username: 'default', platform: currentPlatform(), overrides: {},
      revision: shortcutPreferences.value.revision + 1,
    }
    document.body.innerHTML = ''
  })

  it('runs a local action only inside its registered surface and leaves IME input alone', () => {
    const surface = document.createElement('section')
    surface.className = 'doc-surface'
    const input = document.createElement('textarea')
    surface.append(input)
    document.body.append(surface)
    const run = vi.fn()
    const unregister = registerCommand('file.save', run, surface)
    try {
      const save = new KeyboardEvent('keydown', { key: 's', code: 'KeyS', ctrlKey: true, bubbles: true, cancelable: true })
      input.dispatchEvent(save)
      expect(runLocalShortcut(save, 'file')).toBe(true)
      expect(save.defaultPrevented).toBe(true)
      expect(run).toHaveBeenCalledOnce()

      const composing = new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', ctrlKey: true, isComposing: true })
      expect(runLocalShortcut(composing, 'file')).toBe(false)
      expect(run).toHaveBeenCalledOnce()
    } finally {
      unregister()
      surface.remove()
    }
  })

  it('dispatches global shortcuts in text fields, blocks IME commits, and delegates Escape once', () => {
    const input = document.createElement('input')
    document.body.append(input)
    const run = vi.fn()
    const closeTopOverlay = vi.fn(() => true)
    const unregister = registerCommand('search.toggle', run)
    const dispatch = (event: KeyboardEvent) => onGlobalKeydown(event, () => run(), closeTopOverlay)
    try {
      const search = new KeyboardEvent('keydown', { key: 'k', code: 'KeyK', ctrlKey: true, bubbles: true, cancelable: true })
      input.dispatchEvent(search)
      expect(dispatch(search)).toBe(true)
      expect(run).toHaveBeenCalledOnce()

      const composing = new KeyboardEvent('keydown', { key: 'k', code: 'KeyK', ctrlKey: true, isComposing: true })
      expect(dispatch(composing)).toBe(false)
      expect(run).toHaveBeenCalledOnce()

      const escape = new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', cancelable: true })
      expect(dispatch(escape)).toBe(true)
      expect(closeTopOverlay).toHaveBeenCalledOnce()
      expect(escape.defaultPrevented).toBe(true)
    } finally {
      unregister()
      input.remove()
    }
  })

  it('swallows async promise rejections from registered command handlers', async () => {
    const run = vi.fn().mockRejectedValue(new Error('async boom'))
    const unregister = registerCommand('search.toggle', run)
    try {
      expect(executeCommand('search.toggle')).toBe(true)
      expect(run).toHaveBeenCalledOnce()
      await Promise.resolve()
    } finally {
      unregister()
    }
  })

  it('bails out of plain typing keydowns in text inputs without scanning the document', () => {
    const shell = document.createElement('div')
    shell.className = 'composer-shell'
    const input = document.createElement('textarea')
    shell.append(input)
    document.body.append(shell)
    const run = vi.fn()
    const closeTopOverlay = vi.fn(() => false)
    const querySpy = vi.spyOn(document, 'querySelector')
    try {
      const plain = new KeyboardEvent('keydown', { key: 'a', code: 'KeyA', bubbles: true, cancelable: true })
      input.dispatchEvent(plain)
      expect(onGlobalKeydown(plain, run, closeTopOverlay)).toBe(false)
      expect(runLocalShortcut(plain, 'composer')).toBe(false)
      expect(querySpy).not.toHaveBeenCalled()
      expect(run).not.toHaveBeenCalled()
    } finally {
      querySpy.mockRestore()
      shell.remove()
    }
  })
})
