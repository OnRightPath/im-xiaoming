import { computed, shallowRef } from 'vue'
import { bindings, chordFor, currentPlatform, defaultKey, ids, type CommandId } from './bindings'
import { keyFor, shortcutPreferences } from './preferences'
import { isImeComposingEvent } from '@/utils/imeGuard'

interface Handler {
  run: () => unknown
  element?: HTMLElement | null
  scope: string
}

const handlers = new Map<CommandId, Set<Handler>>()
const registryRevision = shallowRef(0)

export function registerCommand(id: CommandId, run: () => unknown, element?: HTMLElement | null) {
  const entry = { run, element, scope: bindings[id][0] }
  const entries = handlers.get(id) || new Set<Handler>()
  entries.add(entry)
  handlers.set(id, entries)
  registryRevision.value++
  return () => {
    entries.delete(entry)
    if (!entries.size) handlers.delete(id)
    registryRevision.value++
  }
}

export function commandAvailable(id: CommandId) {
  registryRevision.value
  return Boolean(handlers.get(id)?.size)
}

function entryFor(id: CommandId, target: Element | null, scopeOnly = false) {
  const entries = handlers.get(id)
  if (!entries?.size) return null
  for (const entry of entries) {
    if (!entry.element || (target && (entry.element === target || entry.element.contains(target)))) return entry
  }
  if (scopeOnly && bindings[id][0] === 'selection') {
    return [...entries].find(entry => entry.element?.isConnected) || null
  }
  if (scopeOnly) return null
  return entries.values().next().value || null
}

export function executeCommand(id: CommandId, target: Element | null = document.activeElement) {
  const entry = entryFor(id, target)
  if (!entry) return false
  void entry.run()
  return true
}

export function scopeOf(event?: KeyboardEvent) {
  const target = event?.target instanceof Element ? event.target : document.activeElement instanceof Element ? document.activeElement : null
  if (target?.closest('.sym-bar')) return 'note'
  if ((target?.closest('.anchor-pop, [data-shortcut-selection="true"]')
    || document.querySelector('.anchor-pop, [data-shortcut-selection="true"]'))
    && !target?.closest('input, textarea, select, [contenteditable="true"]')) return 'selection'
  if (target?.closest('.scratch-edit, .scratch-stage .sc-composer-card')) return 'scratch'
  if (target?.closest('.composer-shell')) return 'composer'
  if (target?.closest('.doc-surface, .docx-surface, .full-file-page')) return 'file'
  if (target?.closest('.wb-card, .whiteboard-page')) return 'board'
  if (target?.closest('.focus-stage')) return 'dialogue'
  if (target?.closest('.live-canvas')) return 'canvas'
  return 'global'
}

export function runLocalShortcut(event: KeyboardEvent, expectedScope?: string) {
  if (event.defaultPrevented || isImeComposingEvent(event)) return false
  const chord = chordFor(event, currentPlatform())
  if (!chord) return false
  const target = event.target instanceof Element ? event.target : null
  const activeScope = scopeOf(event)
  if (expectedScope && activeScope !== expectedScope) return false
  const scopes = new Set([expectedScope || activeScope])
  if (!expectedScope && activeScope === 'file' && target?.closest('.surface-host')) scopes.add('canvas')
  for (const id of ids) {
    const [idScope] = bindings[id]
    if (idScope === 'global' || !scopes.has(idScope) || keyFor(id) !== chord) continue
    if (isTextTarget(event) && !event.metaKey && !event.ctrlKey && !event.altKey
      && id !== 'composer.send' && id !== 'note.add') continue
    const entry = entryFor(id, target, true)
    if (!entry) continue
    event.preventDefault()
    event.stopPropagation()
    void entry.run()
    return true
  }
  return false
}

function isTextTarget(event: KeyboardEvent) {
  const target = event.target instanceof Element ? event.target : document.activeElement instanceof Element ? document.activeElement : null
  return Boolean(target?.closest('input, textarea, select, [contenteditable="true"], [role="textbox"], .xterm-helper-textarea'))
}

export const registeredCommands = computed(() => {
  registryRevision.value
  shortcutPreferences.value.revision
  return ids.filter(id => handlers.has(id)).map(id => ({
    id,
    title: bindings[id][1],
    scope: bindings[id][0],
    chord: keyFor(id),
  }))
})

export function onGlobalKeydown(event: KeyboardEvent, run: (id: CommandId) => unknown, closeTopOverlay: () => boolean) {
  if (event.defaultPrevented || isImeComposingEvent(event)) return false
  if (event.key === 'Escape') {
    if (closeTopOverlay()) {
      event.preventDefault()
      event.stopImmediatePropagation()
      return true
    }
    return false
  }
  if (event.target instanceof Element && (event.target.closest('iframe, .xterm-helper-textarea'))) return false
  const chord = chordFor(event, currentPlatform())
  if (!chord) return false
  const active = scopeOf(event)
  for (const id of ids) {
    const idScope = bindings[id][0]
    if (idScope !== 'global' && !(active === 'selection' && idScope === 'selection')) continue
    if (!keyFor(id) || keyFor(id) !== chord) continue
    if (isTextTarget(event) && !event.metaKey && !event.ctrlKey && !event.altKey && !/^F\d+$/.test(event.key)) continue
    // Alt+ArrowUp/Down changes text position in some editors, so keep it local
    // to the reading surface where these two commands are intended to navigate.
    if (isTextTarget(event) && (id === 'thread.previous' || id === 'thread.next')) continue
    if (active !== 'global' && idScope === 'global' && event.key.length === 1 && !event.metaKey && !event.ctrlKey && !event.altKey) continue
    event.preventDefault()
    event.stopPropagation()
    run(id)
    return true
  }
  return false
}

export function defaultFor(id: CommandId) {
  return defaultKey(id, shortcutPreferences.value.platform)
}
