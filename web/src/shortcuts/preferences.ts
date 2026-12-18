import { computed, shallowRef, watch, type Ref } from 'vue'
import { t } from '@/i18n'
import { loadUserPrefs, saveUserPrefs } from '@/utils/userPrefs'
import { bindings, currentPlatform, defaultKey, formatKey, globalIds, ids, scopes, type CommandId, type Overrides, type Platform } from './bindings'

export interface ShortcutPreferences {
  username: string
  platform: Platform
  overrides: Overrides
  revision: number
}

export const shortcutPreferences = shallowRef<ShortcutPreferences>({
  username: 'default', platform: currentPlatform(), overrides: {}, revision: 0,
})

export function keyFor(id: CommandId, state = shortcutPreferences.value) {
  return Object.hasOwn(state.overrides, id) ? state.overrides[id] || '' : defaultKey(id, state.platform)
}

export function keyLabel(id: CommandId, state = shortcutPreferences.value) {
  const key = keyFor(id, state)
  if (!key) return ''
  if (state.platform !== 'other' || !key.startsWith('Mod+')) return formatKey(key, state.platform)
  return 'Ctrl+' + formatKey(key.slice(4), state.platform)
}

export function shortcutTitle(id: CommandId, title: string) {
  const label = keyLabel(id)
  return label ? `${title} (${label})` : title
}

export function setKey(id: CommandId, chord: string) {
  const current = shortcutPreferences.value
  const overrides = { ...current.overrides }
  if (chord === defaultKey(id, current.platform)) delete overrides[id]
  else overrides[id] = chord
  const next = { ...current, overrides, revision: current.revision + 1 }
  shortcutPreferences.value = next
  saveUserPrefs(current.username, { shortcuts: overrides as Record<string, string> })
}

export function resetKeys() {
  const current = shortcutPreferences.value
  const next = { ...current, overrides: {}, revision: current.revision + 1 }
  shortcutPreferences.value = next
  saveUserPrefs(current.username, { shortcuts: {} })
}

export function useShortcutPreferences(username: () => string | undefined) {
  const stop = watch(username, value => {
    const user = value || 'default'
    const saved = loadUserPrefs(user).shortcuts || {}
    const platform = currentPlatform()
    // Ignore old or malformed assignments from settings synced by previous versions.
    const overrides: Overrides = {}
    for (const id of ids) {
      const chord = saved[id]
      if (typeof chord === 'string' && (chord === '' || /^[A-Za-z0-9]+(?:\+[A-Za-z0-9]+)*$/.test(chord))) overrides[id] = chord
    }
    shortcutPreferences.value = { username: user, platform, overrides, revision: shortcutPreferences.value.revision + 1 }
  }, { immediate: true })
  return stop
}

export const shortcutRows = computed(() => {
  shortcutPreferences.value.revision
  return ids.map(id => ({
    id,
    scope: t(scopes[bindings[id][0]]),
    title: t(bindings[id][1]),
    global: globalIds.includes(id),
    chord: keyFor(id),
    label: keyLabel(id),
  }))
})
