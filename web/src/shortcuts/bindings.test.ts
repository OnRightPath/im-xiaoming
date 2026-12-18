// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from 'vitest'
import { bindings, chordFor, currentPlatform, formatKey, keyProblem } from './bindings'
import { keyFor, shortcutPreferences, useShortcutPreferences } from './preferences'
import { saveUserPrefs } from '@/utils/userPrefs'

describe('shortcut bindings', () => {
  beforeEach(() => {
    shortcutPreferences.value = {
      username: 'default', platform: currentPlatform(), overrides: {},
      revision: shortcutPreferences.value.revision + 1,
    }
  })

  it('normalizes physical keys and ignores modifier-only and IME keys', () => {
    expect(chordFor(new KeyboardEvent('keydown', { key: 'K', code: 'KeyK', ctrlKey: true }), 'other')).toBe('Mod+K')
    expect(chordFor(new KeyboardEvent('keydown', { key: 'Shift', code: 'ShiftLeft', shiftKey: true }), 'other')).toBe('')
    expect(chordFor(new KeyboardEvent('keydown', { key: 'Process', code: 'Enter' }), 'other')).toBe('')
  })

  it('formats platform-specific labels and protects browser-reserved keys', () => {
    expect(formatKey('Mod+Shift+ArrowLeft', 'mac')).toBe('⌘⇧←')
    expect(formatKey('Mod+Shift+ArrowLeft', 'other')).toBe('Ctrl+Shift+←')
    expect(keyProblem('thread.rename', 'F2', 'other', keyFor)).toBe('')
    expect(keyProblem('thread.rename', 'Mod+Shift+S', 'other', keyFor)).toBeTruthy()
  })

  it('rejects duplicate assignments that can run in overlapping scopes', () => {
    const keyOf = (id: keyof typeof bindings) => id === 'thread.new' ? 'Mod+K' : keyFor(id)
    expect(keyProblem('thread.new', 'Mod+K', 'other', keyOf)).toBeTruthy()
  })

  it('loads saved multi-key overrides for the current user', () => {
    const username = 'shortcut-load-test'
    saveUserPrefs(username, { shortcuts: { 'search.toggle': 'Mod+Shift+K', 'thread.rename': 'F2' } })
    const stop = useShortcutPreferences(() => username)
    try {
      expect(keyFor('search.toggle')).toBe('Mod+Shift+K')
      expect(keyFor('thread.rename')).toBe('F2')
    } finally {
      stop()
    }
  })
})
