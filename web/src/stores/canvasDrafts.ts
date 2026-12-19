import { defineStore } from 'pinia'
import { shallowReactive, watch } from 'vue'
import { useStudioStore } from './studio'

interface Draft {
  text: string
  version?: string
}

// Keep unsaved edits in this login session, including while the canvas is closed.
export const useCanvasDrafts = defineStore('canvasDrafts', () => {
  const studio = useStudioStore()
  const drafts = shallowReactive(new Map<string, Draft>())
  const pendingWrites = shallowReactive(new Set<string>())
  watch(() => studio.sessionEpoch, () => {
    drafts.clear()
    pendingWrites.clear()
  }, { flush: 'sync' })

  function edit(key: string, text: string, disk: string, version?: string) {
    const current = drafts.get(key)
    // Undoing back to the old disk contents during a save is a new edit.
    if (text === disk && !pendingWrites.has(key)) drafts.delete(key)
    else drafts.set(key, { text, version: current ? current.version : version })
  }

  function saved(key: string, submitted: string, previous: string | undefined, version: string) {
    const current = drafts.get(key)
    if (!current || current.version !== previous) return
    // A save can finish after another keystroke or after opening another file.
    if (current.text === submitted) drafts.delete(key)
    else drafts.set(key, { text: current.text, version })
  }

  return { drafts, pendingWrites, edit, saved }
})
