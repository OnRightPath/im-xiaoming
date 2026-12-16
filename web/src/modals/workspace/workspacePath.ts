import { t as tr } from '@/i18n'
import type { WorkspaceView } from '@/kernel/types'

export interface HostDirItem {
  name: string
  path: string
  isGit: boolean
}

export interface WorkspacePathInfo {
  id: string
  name: string
  archived: boolean
}

export interface WorkspaceToast {
  text: string
  tone: 'ok' | 'err'
  undoLabel?: string
  onUndo?: () => Promise<void> | void
  durationMs?: number
}

export function cleanPath(p?: string): string {
  if (!p) return ''
  const trimmed = p.trim()
  if (trimmed === '/') return '/'
  return trimmed.replace(/\/+$/, '')
}

export function baseNameOf(p: string): string {
  const cleaned = cleanPath(p)
  if (!cleaned || cleaned === '/') return cleaned
  const idx = cleaned.lastIndexOf('/')
  return idx >= 0 ? cleaned.slice(idx + 1) : cleaned
}

export function formatCompactPath(
  fullPath?: string,
  opts?: { personalWorkspaceRoot?: string; defaultProjectRoot?: string },
): string {
  const cleaned = cleanPath(fullPath)
  if (!cleaned) return ''
  const personal = cleanPath(opts?.personalWorkspaceRoot)
  if (personal) {
    if (cleaned === personal) return tr('个人工作区')
    if (cleaned.startsWith(personal + '/')) {
      return `~/${cleaned.slice(personal.length + 1)}`
    }
  }
  const defRoot = cleanPath(opts?.defaultProjectRoot)
  if (defRoot && cleaned.startsWith(defRoot + '/')) {
    const rootLabel = baseNameOf(defRoot)
    const rel = cleaned.slice(defRoot.length + 1)
    return rootLabel ? `${rootLabel}/${rel}` : rel
  }
  const homeMatch = cleaned.match(/^\/(?:home|Users)\/[^/]+(\/.*)?$/)
  if (homeMatch) {
    return `~${homeMatch[1] || ''}`
  }
  return cleaned
}

export function buildWorkspacePathMap(
  workspaces: WorkspaceView[],
): Map<string, WorkspacePathInfo> {
  const map = new Map<string, WorkspacePathInfo>()
  for (const w of workspaces) {
    const key = cleanPath(w.path)
    if (key) {
      map.set(key, { id: w.id, name: w.name, archived: Boolean(w.archived) })
    }
  }
  return map
}
