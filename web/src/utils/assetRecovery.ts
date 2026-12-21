import { ref } from 'vue'

export interface PendingReloadTarget {
  userId: number
  workspaceId?: string
  path?: string
  line?: number
  spoke?: 'schedule' | 'whiteboard' | 'scratch'
  at: number
}

const RELOAD_STAMP_KEY = 'imx_asset_reload_at'
const RELOAD_TARGET_KEY = 'imx_asset_reload_target'
const RELOAD_COOLDOWN_MS = 15_000
const RELOAD_TARGET_TTL_MS = 30_000
const BUILD_CHECK_TIMEOUT_MS = 4_000

const ASSET_LOAD_ERROR_RE =
  /not a valid JavaScript MIME type|failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|unable to preload CSS|loading (?:css )?chunk/i
const ENTRY_SCRIPT_RE = /\/assets\/index-[A-Za-z0-9_.-]+\.js/

const dirtyGuards = new Set<() => boolean>()
const beforeReloadHooks = new Set<() => void>()

export const staleAssetsDetected = ref(false)

let installed = false
let inflightRecovery: Promise<'ignored' | 'not-stale' | 'reloaded' | 'prompt'> | null = null
let reloadImpl: () => void = () => {
  window.location.reload()
}

export function isAssetLoadError(err: unknown): boolean {
  const message = err instanceof Error ? err.message : String(err ?? '')
  return ASSET_LOAD_ERROR_RE.test(message)
}

export function registerDirtyGuard(guard: () => boolean): () => void {
  dirtyGuards.add(guard)
  return () => {
    dirtyGuards.delete(guard)
  }
}

export function hasUnsavedChanges(): boolean {
  for (const guard of dirtyGuards) {
    try {
      if (guard()) return true
    } catch {
      return true
    }
  }
  return false
}

export function registerBeforeAssetReload(hook: () => void): () => void {
  beforeReloadHooks.add(hook)
  return () => {
    beforeReloadHooks.delete(hook)
  }
}

function runBeforeReloadHooks() {
  for (const hook of beforeReloadHooks) {
    try {
      hook()
    } catch {
      // Never block recovery reload because of a persistence hook error.
    }
  }
}

export function currentEntryScriptSrc(doc: Document | undefined = typeof document !== 'undefined' ? document : undefined): string {
  if (!doc) return ''
  const scripts = doc.querySelectorAll('script[type="module"][src]')
  for (const el of scripts) {
    const raw = el.getAttribute('src') || ''
    const match = raw.match(ENTRY_SCRIPT_RE)
    if (match) return match[0]
  }
  return ''
}

export function extractEntryScriptSrc(html: string): string {
  const match = html.match(ENTRY_SCRIPT_RE)
  return match ? match[0] : ''
}

export async function hasNewerFrontendBuild(): Promise<boolean> {
  const current = currentEntryScriptSrc()
  if (!current || typeof fetch !== 'function') return false
  const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
  const timer = ctrl ? setTimeout(() => ctrl.abort(), BUILD_CHECK_TIMEOUT_MS) : null
  try {
    const res = await fetch('/', {
      cache: 'no-store',
      credentials: 'same-origin',
      headers: { Accept: 'text/html' },
      signal: ctrl?.signal,
    })
    if (!res.ok) return false
    const next = extractEntryScriptSrc(await res.text())
    return Boolean(next && next !== current)
  } catch {
    return false
  } finally {
    if (timer) clearTimeout(timer)
  }
}

function canAutoReload(now = Date.now()): boolean {
  try {
    const raw = sessionStorage.getItem(RELOAD_STAMP_KEY)
    if (!raw) return true
    const last = Number(raw)
    return !Number.isFinite(last) || now - last >= RELOAD_COOLDOWN_MS
  } catch {
    // Fail closed when sessionStorage is unavailable so we never enter a reload loop.
    return false
  }
}

function markAutoReload(now = Date.now()): boolean {
  try {
    sessionStorage.setItem(RELOAD_STAMP_KEY, String(now))
    return true
  } catch {
    return false
  }
}

export function savePendingReloadTarget(target: Omit<PendingReloadTarget, 'at'>): void {
  if (!Number.isFinite(target.userId)) return
  try {
    const payload: PendingReloadTarget = { ...target, at: Date.now() }
    sessionStorage.setItem(RELOAD_TARGET_KEY, JSON.stringify(payload))
  } catch {
    // Ignore storage failures.
  }
}

export function consumePendingReloadTarget(userId: number | undefined): Omit<PendingReloadTarget, 'userId' | 'at'> | null {
  if (userId === undefined) return null
  try {
    const raw = sessionStorage.getItem(RELOAD_TARGET_KEY)
    if (!raw) return null
    sessionStorage.removeItem(RELOAD_TARGET_KEY)
    const parsed = JSON.parse(raw) as Partial<PendingReloadTarget>
    if (
      parsed.userId !== userId ||
      typeof parsed.at !== 'number' ||
      !Number.isFinite(parsed.at) ||
      Date.now() - parsed.at > RELOAD_TARGET_TTL_MS
    ) {
      return null
    }
    const workspaceId = typeof parsed.workspaceId === 'string' && parsed.workspaceId ? parsed.workspaceId : undefined
    const path = typeof parsed.path === 'string' && parsed.path ? parsed.path : undefined
    const line = typeof parsed.line === 'number' && Number.isFinite(parsed.line) && parsed.line > 0 ? parsed.line : undefined
    const spoke = parsed.spoke === 'schedule' || parsed.spoke === 'whiteboard' || parsed.spoke === 'scratch'
      ? parsed.spoke
      : undefined
    if (!path && !spoke) return null
    return { workspaceId, path, line, spoke }
  } catch {
    return null
  }
}

export function reloadForAssetUpdate(): void {
  staleAssetsDetected.value = false
  runBeforeReloadHooks()
  reloadImpl()
}

export function dismissStaleAssetsNotice(): void {
  staleAssetsDetected.value = false
}

export function recoverFromAssetLoadError(err: unknown): Promise<'ignored' | 'not-stale' | 'reloaded' | 'prompt'> {
  if (!isAssetLoadError(err)) return Promise.resolve('ignored')
  if (inflightRecovery) return inflightRecovery
  inflightRecovery = (async () => {
    const newer = await hasNewerFrontendBuild()
    if (!newer) return 'not-stale'
    if (!hasUnsavedChanges() && canAutoReload() && markAutoReload()) {
      reloadForAssetUpdate()
      return 'reloaded'
    }
    staleAssetsDetected.value = true
    return 'prompt'
  })().finally(() => {
    inflightRecovery = null
  })
  return inflightRecovery
}

export function installAssetRecovery(): void {
  if (installed || typeof window === 'undefined') return
  installed = true
  window.addEventListener('vite:preloadError', (ev) => {
    const payload = (ev as Event & { payload?: unknown }).payload ?? ev
    void recoverFromAssetLoadError(payload)
  })
}

export function __setAssetRecoveryReloadForTest(fn: (() => void) | null): void {
  reloadImpl = fn ?? (() => window.location.reload())
}

export function __resetAssetRecoveryForTest(): void {
  dirtyGuards.clear()
  beforeReloadHooks.clear()
  staleAssetsDetected.value = false
  inflightRecovery = null
  reloadImpl = () => window.location.reload()
}
