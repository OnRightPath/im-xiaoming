import { t as tr } from '@/i18n'
import { uploadError } from './upload'
import type { JournalEvent } from './types'

async function parseResponse<T>(res: Response): Promise<T> {
  if (!res.ok) {
    const data: unknown = await res.json().catch(() => ({}))
    const errorMsg =
      data && typeof data === 'object' && 'error' in data && typeof (data as { error?: unknown }).error === 'string'
        ? (data as { error: string }).error
        : ''
    throw Object.assign(new Error(errorMsg || `HTTP ${res.status}`), { status: res.status })
  }
  if (res.status === 204) {
    return {} as T
  }
  try {
    return (await res.json()) as T
  } catch (err) {
    if (isAbortError(err)) throw err
    throw new Error(tr("响应数据不完整，请重试"))
  }
}

export async function apiPost<T = unknown>(path: string, body: unknown, signal?: AbortSignal): Promise<T> {
  const res = await fetch(path, {
    method: 'POST',
    signal,
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  return parseResponse<T>(res)
}

export interface UploadProgress {
  loaded: number
  total: number
  percent: number
  speedBps: number
  phase: 'uploading' | 'processing'
}

export interface UploadOptions {
  onProgress?: (progress: UploadProgress) => void
  signal?: AbortSignal
  totalBytesHint?: number
}

function makeAbortError(message = tr("上传已取消")): Error {
  const err = new Error(message)
  err.name = 'AbortError'
  return err
}

export function isAbortError(err: unknown): boolean {
  return Boolean(err && typeof err === 'object' && (err as { name?: string }).name === 'AbortError')
}

export async function apiPostForm<T = unknown>(
  path: string,
  form: FormData,
  opts: UploadOptions = {},
): Promise<T> {
  const { onProgress, signal, totalBytesHint = 0 } = opts
  if (signal?.aborted) {
    throw makeAbortError()
  }

  // Fallback for non-browser environments without XMLHttpRequest.
  if (typeof XMLHttpRequest === 'undefined') {
    onProgress?.({
      loaded: 0,
      total: totalBytesHint,
      percent: 0,
      speedBps: 0,
      phase: 'uploading',
    })
    if (signal?.aborted) throw makeAbortError()
    const res = await fetch(path, {
      method: 'POST',
      credentials: 'include',
      body: form,
      signal,
    })
    onProgress?.({
      loaded: totalBytesHint,
      total: totalBytesHint,
      percent: 100,
      speedBps: 0,
      phase: 'processing',
    })
    if (!res.ok) throw uploadError(res.status, await res.json().catch(() => ({})))
    return parseResponse<T>(res)
  }

  return new Promise<T>((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    let settled = false
    let lastTime = Date.now()
    let lastLoaded = 0
    let smoothedSpeed = 0

    const cleanup = () => {
      if (signal) {
        signal.removeEventListener('abort', onAbort)
      }
    }

    const doneResolve = (val: T) => {
      if (settled) return
      settled = true
      cleanup()
      resolve(val)
    }

    const doneReject = (err: Error) => {
      if (settled) return
      settled = true
      cleanup()
      reject(err)
    }

    const onAbort = () => {
      xhr.abort()
      doneReject(makeAbortError())
    }

    xhr.open('POST', path, true)
    xhr.withCredentials = true

    onProgress?.({
      loaded: 0,
      total: totalBytesHint,
      percent: 0,
      speedBps: 0,
      phase: 'uploading',
    })

    if (signal?.aborted) {
      doneReject(makeAbortError())
      return
    }
    signal?.addEventListener('abort', onAbort, { once: true })

    xhr.upload.onprogress = (ev: ProgressEvent) => {
      if (!onProgress) return
      const now = Date.now()
      const total = ev.lengthComputable && ev.total > 0 ? ev.total : totalBytesHint
      const loaded = total > 0 ? Math.min(ev.loaded, total) : ev.loaded
      const dtSec = (now - lastTime) / 1000
      if (dtSec >= 0.15) {
        const deltaBytes = Math.max(0, loaded - lastLoaded)
        const instant = deltaBytes / dtSec
        smoothedSpeed = smoothedSpeed > 0 ? smoothedSpeed * 0.65 + instant * 0.35 : instant
        lastTime = now
        lastLoaded = loaded
      }
      const rawPct = total > 0 ? Math.round((loaded / total) * 100) : 0
      const finishedTransfer = total > 0 && loaded >= total
      onProgress({
        loaded,
        total,
        percent: finishedTransfer ? 100 : Math.min(99, Math.max(0, rawPct)),
        speedBps: smoothedSpeed,
        phase: finishedTransfer ? 'processing' : 'uploading',
      })
    }

    xhr.upload.onload = () => {
      if (!onProgress) return
      const finalTotal = Math.max(totalBytesHint, lastLoaded)
      onProgress({
        loaded: finalTotal,
        total: finalTotal,
        percent: 100,
        speedBps: smoothedSpeed,
        phase: 'processing',
      })
    }

    xhr.onload = () => {
      let data: unknown = {}
      try {
        data = xhr.status === 204 ? {} : JSON.parse(xhr.responseText)
      } catch {
        if (xhr.status >= 200 && xhr.status < 300) {
          doneReject(new Error(tr("响应数据不完整，请重试")))
          return
        }
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        doneResolve(data as T)
      } else {
        doneReject(uploadError(xhr.status, data))
      }
    }

    xhr.onerror = () => {
      doneReject(new Error(tr("网络连接中断，上传失败")))
    }

    xhr.onabort = () => {
      doneReject(makeAbortError())
    }

    try {
      xhr.send(form)
    } catch (err) {
      doneReject(err instanceof Error ? err : new Error(String(err)))
    }
  })
}

export async function apiGet<T = unknown>(path: string, opts?: { signal?: AbortSignal }): Promise<T> {
  const res = await fetch(path, { credentials: 'include', signal: opts?.signal })
  return parseResponse<T>(res)
}

// Single typed Command Bus client.
export function dispatchCommand<T = any>(type: string, payload: Record<string, unknown> = {}): Promise<T> {
  if (type === 'workspace.file.write' && payload.version && typeof payload.content === 'string') {
    const query = new URLSearchParams({
      workspaceId: String(payload.workspaceId), path: String(payload.path), version: String(payload.version),
    })
    if (payload.ownerUserId) query.set('ownerUserId', String(payload.ownerUserId))
    return fetch('/api/workspace/text?' + query, {
      method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/octet-stream' },
      body: new TextEncoder().encode(payload.content),
    }).then(parseResponse<T>)
  }
  return apiPost<T>('/api/cmd', { type, payload })
}

// Monotonic seq WebSocket stream with zero-drop cursor catch-up and exponential backoff.
export class SeqEventStream {
  private ws: WebSocket | null = null
  private timer: ReturnType<typeof setTimeout> | null = null
  private closed = false
  private generation = 0
  private retryAttempt = 0
  private listenersBound = false
  private static readonly BASE_RETRY_MS = 1500
  private static readonly MAX_RETRY_MS = 15000

  private readonly onResume = () => {
    if (this.closed) return
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
    if (!this.ws && this.timer) {
      this.retryAttempt = 0
      this.open()
    }
  }

  private bindResumeListeners() {
    if (this.listenersBound || typeof window === 'undefined') return
    this.listenersBound = true
    window.addEventListener('online', this.onResume)
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', this.onResume)
    }
  }

  private unbindResumeListeners() {
    if (!this.listenersBound || typeof window === 'undefined') return
    this.listenersBound = false
    window.removeEventListener('online', this.onResume)
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', this.onResume)
    }
  }

  constructor(
    private getSeq: () => number,
    private onEvent: (ev: JournalEvent) => void,
    private onStatus: (connected: boolean) => void,
  ) {}

  async catchUpTo(seq: number): Promise<boolean> {
    if (this.closed) return false
    const generation = this.generation
    const afterSeq = this.getSeq()
    if (afterSeq >= seq) return true
    const limit = seq - afterSeq
    if (limit > 100) return false

    const { events } = await apiGet<{ events: JournalEvent[] | null }>(
      `/api/query/events?afterSeq=${afterSeq}&limit=${limit}`,
    )
    if (this.closed || this.generation !== generation) return false
    for (const event of events || []) {
      if (this.generation !== generation) return false
      if (event.seq > seq) break
      event.payload ??= {}
      this.onEvent(event)
    }
    return this.getSeq() >= seq
  }

  connect() {
    this.generation++
    this.clearReconnectTimer()
    if (this.ws) {
      const prev = this.ws
      this.ws = null
      prev.onopen = null
      prev.onmessage = null
      prev.onclose = null
      prev.onerror = null
      try {
        prev.close()
      } catch {
        // ignore
      }
    }
    this.closed = false
    this.retryAttempt = 0
    this.bindResumeListeners()
    this.open()
  }

  disconnect() {
    this.generation++
    this.closed = true
    this.clearReconnectTimer()
    this.unbindResumeListeners()
    if (this.ws) {
      const prev = this.ws
      this.ws = null
      prev.onopen = null
      prev.onmessage = null
      prev.onclose = null
      prev.onerror = null
      try {
        prev.close()
      } catch {
        // ignore
      }
    }
    this.onStatus(false)
  }

  private clearReconnectTimer() {
    if (this.timer) {
      clearTimeout(this.timer)
      this.timer = null
    }
  }

  private nextRetryDelayMs(): number {
    const exp = Math.min(
      SeqEventStream.MAX_RETRY_MS,
      SeqEventStream.BASE_RETRY_MS * Math.pow(2, Math.min(this.retryAttempt, 4)),
    )
    this.retryAttempt++
    const jitter = Math.round(exp * 0.2 * Math.random())
    return exp + jitter
  }

  private open() {
    if (this.closed) return
    this.clearReconnectTimer()
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    const url = `${proto}//${window.location.host}/api/stream?afterSeq=${this.getSeq()}`
    let ws: WebSocket
    try {
      ws = new WebSocket(url)
    } catch {
      this.ws = null
      this.onStatus(false)
      if (!this.closed) {
        this.timer = setTimeout(() => this.open(), this.nextRetryDelayMs())
      }
      return
    }
    this.ws = ws

    ws.onopen = () => {
      if (this.ws !== ws) return
      this.retryAttempt = 0
      this.onStatus(true)
    }

    ws.onmessage = (e) => {
      if (this.ws !== ws) return
      let ev: JournalEvent
      try {
        ev = JSON.parse(e.data)
      } catch {
        ws.close()
        return
      }
      // Control frames (resync and cross-tenant share/contact notifications) may carry cursor zero.
      const isControlFrame =
        ev?.kind === '__resync__' ||
        ev?.kind === '__shared_resync__' ||
        (typeof ev?.kind === 'string' && (ev.kind.startsWith('share.') || ev.kind.startsWith('contact.')))
      if (!ev?.kind || (!isControlFrame && (!Number.isSafeInteger(ev.seq) || ev.seq < 1))) {
        ws.close()
        return
      }
      ev.payload ??= {}
      this.onEvent(ev)
    }

    ws.onclose = () => {
      if (this.ws !== ws) return
      this.ws = null
      this.onStatus(false)
      if (!this.closed) {
        this.timer = setTimeout(() => this.open(), this.nextRetryDelayMs())
      }
    }

    ws.onerror = () => {
      if (this.ws !== ws) return
      try {
        ws.close()
      } catch {
        // ignore
      }
    }
  }
}
