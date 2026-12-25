import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiGet, apiPostForm, isAbortError, SeqEventStream, type UploadProgress } from './protocol'

class FakeXHR {
  static instances: FakeXHR[] = []
  method = ''
  url = ''
  withCredentials = false
  status = 200
  responseText = ''
  aborted = false
  sentBody: any = null

  upload: {
    onprogress: ((e: ProgressEvent) => void) | null
    onload: (() => void) | null
  } = { onprogress: null, onload: null }

  onload: (() => void) | null = null
  onerror: (() => void) | null = null
  onabort: (() => void) | null = null

  constructor() {
    FakeXHR.instances.push(this)
  }

  open(method: string, url: string) {
    this.method = method
    this.url = url
  }

  send(body: any) {
    this.sentBody = body
  }

  abort() {
    this.aborted = true
    this.onabort?.()
  }

  emitProgress(loaded: number, total: number, lengthComputable = true) {
    this.upload.onprogress?.({ loaded, total, lengthComputable } as ProgressEvent)
  }

  emitUploadDone() {
    this.upload.onload?.()
  }

  finish(status: number, body: unknown) {
    this.status = status
    this.responseText = typeof body === 'string' ? body : JSON.stringify(body)
    this.onload?.()
  }
}

const origXHR = globalThis.XMLHttpRequest

afterEach(() => {
  FakeXHR.instances = []
  if (origXHR === undefined) {
    delete (globalThis as any).XMLHttpRequest
  } else {
    globalThis.XMLHttpRequest = origXHR
  }
})

it('replays through the acknowledged command when the live stream has not delivered it', async () => {
  let cursor = 9
  const received: number[] = []
  const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce({
    ok: true,
    status: 200,
    json: async () => ({ events: [{ seq: 10 }, { seq: 11 }, { seq: 12 }] }),
  } as Response)
  try {
    const stream = new SeqEventStream(
      () => cursor,
      (event) => {
        received.push(event.seq)
        cursor = event.seq
      },
      () => {},
    )
    expect(await stream.catchUpTo(11)).toBe(true)
    expect(received).toEqual([10, 11])
    expect(fetchSpy).toHaveBeenCalledWith('/api/query/events?afterSeq=9&limit=2', expect.anything())
    expect(await stream.catchUpTo(11)).toBe(true)
    expect(fetchSpy).toHaveBeenCalledTimes(1)
  } finally {
    fetchSpy.mockRestore()
  }
})

describe('apiPostForm upload progress & cancellation', () => {
  it('emits incremental upload progress, processing phase, and resolves response', async () => {
    ;(globalThis as any).XMLHttpRequest = FakeXHR
    const events: UploadProgress[] = []
    const form = new FormData()

    const promise = apiPostForm<{ ok: boolean; uploaded: { name: string }[] }>(
      '/api/workspace/upload',
      form,
      {
        totalBytesHint: 1000,
        onProgress: (p) => events.push({ ...p }),
      },
    )

    expect(FakeXHR.instances).toHaveLength(1)
    const xhr = FakeXHR.instances[0]
    expect(xhr.method).toBe('POST')
    expect(xhr.withCredentials).toBe(true)

    xhr.emitProgress(250, 1000)
    xhr.emitProgress(750, 1000)
    xhr.emitUploadDone()
    xhr.finish(200, { ok: true, uploaded: [{ name: 'demo.bin' }] })

    const res = await promise
    expect(res.ok).toBe(true)
    expect(res.uploaded[0].name).toBe('demo.bin')

    expect(events[0].percent).toBe(0)
    expect(events[0].phase).toBe('uploading')
    expect(events.some((e) => e.percent === 25 && e.phase === 'uploading')).toBe(true)
    expect(events.some((e) => e.percent === 75 && e.phase === 'uploading')).toBe(true)
    const last = events[events.length - 1]
    expect(last.percent).toBe(100)
    expect(last.phase).toBe('processing')
  })

  it('aborts in-flight XHR via AbortSignal and rejects with AbortError', async () => {
    ;(globalThis as any).XMLHttpRequest = FakeXHR
    const ctrl = new AbortController()
    const promise = apiPostForm('/api/workspace/upload', new FormData(), {
      signal: ctrl.signal,
    })

    const xhr = FakeXHR.instances[0]
    ctrl.abort()

    expect(xhr.aborted).toBe(true)
    await expect(promise).rejects.toSatisfy((err: unknown) => isAbortError(err))
  })

  it.each(['xhr', 'fetch'])('retains committed upload results on a %s error', async transport => {
    const saved = { name: 'one', path: 'uploads/one', size: 4, journalFailed: true }
    const body = { partial: true, error: 'journal failed', uploaded: [saved] }
    if (transport === 'fetch') {
      delete (globalThis as any).XMLHttpRequest
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ status: 500, ok: false, json: async () => body }))
    } else {
      ;(globalThis as any).XMLHttpRequest = FakeXHR
    }
    try {
      const pending = apiPostForm('/api/workspace/upload', new FormData())
      FakeXHR.instances[0]?.finish(500, body)
      await expect(pending).rejects.toMatchObject({ message: body.error, uploaded: [saved], journalFailed: true })
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('surfaces backend error JSON on non-2xx responses', async () => {
    ;(globalThis as any).XMLHttpRequest = FakeXHR
    const promise = apiPostForm('/api/workspace/upload', new FormData())
    FakeXHR.instances[0].finish(413, { error: '单个文件超过 1GB 限制' })

    await expect(promise).rejects.toThrow('单个文件超过 1GB 限制')
  })

  it('rejects instead of silently returning empty object when a 200 JSON body is truncated', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce({
      ok: true,
      status: 200,
      json: () => Promise.reject(new SyntaxError('Unexpected end of JSON input')),
    } as unknown as Response)
    try {
      await expect(apiGet('/api/query/thread?id=t1')).rejects.toThrow('响应数据不完整')
    } finally {
      fetchSpy.mockRestore()
    }
  })

  it('rejects a truncated XHR success body while allowing 204', async () => {
    ;(globalThis as any).XMLHttpRequest = FakeXHR
    const pending = apiPostForm('/upload', new FormData())
    FakeXHR.instances[0].finish(200, '{')
    await expect(pending).rejects.toThrow('响应数据不完整')
    const empty = apiPostForm('/upload', new FormData())
    FakeXHR.instances[1].finish(204, '')
    await expect(empty).resolves.toEqual({})
  })

  it('does not transmit when cancelled by the initial progress callback', async () => {
    ;(globalThis as any).XMLHttpRequest = FakeXHR
    const ctrl = new AbortController()
    const pending = apiPostForm('/upload', new FormData(), { signal: ctrl.signal, onProgress: () => ctrl.abort() })
    await expect(pending).rejects.toSatisfy(isAbortError)
    expect(FakeXHR.instances[0].sentBody).toBeNull()
  })
})

it('discards replay from an earlier connection and reconnects after an invalid frame', async () => {
  const close = vi.fn()
  let socket!: { onmessage: (event: { data: string }) => void }
  vi.stubGlobal('WebSocket', class {
    close = close
    onmessage = () => {}
    constructor() { socket = this }
  })
  const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce({
    ok: true, status: 200, json: async () => ({ events: [{ seq: 1 }] }),
  } as Response)
  const receive = vi.fn()
  const stream = new SeqEventStream(() => 0, receive, vi.fn())
  try {
    stream.connect()
    const oldReplay = stream.catchUpTo(1)
    stream.disconnect()
    stream.connect()
    expect(await oldReplay).toBe(false)
    expect(receive).not.toHaveBeenCalled()
    close.mockClear()
    socket.onmessage({ data: '{}' })
    expect(close).toHaveBeenCalledTimes(1)
    expect(receive).not.toHaveBeenCalled()
  } finally {
    stream.disconnect()
    fetchSpy.mockRestore()
    vi.unstubAllGlobals()
  }
})

it('catches synchronous WebSocket constructor throws and schedules reconnect', () => {
  vi.useFakeTimers()
  let attempts = 0
  vi.stubGlobal('WebSocket', class {
    close = vi.fn()
    constructor() {
      attempts++
      if (attempts === 1) throw new Error('blocked')
    }
  })
  const onStatus = vi.fn()
  const stream = new SeqEventStream(() => 0, vi.fn(), onStatus)
  try {
    expect(() => stream.connect()).not.toThrow()
    expect(attempts).toBe(1)
    expect(onStatus).toHaveBeenCalledWith(false)
    vi.advanceTimersByTime(3000)
    expect(attempts).toBe(2)
  } finally {
    stream.disconnect()
    vi.unstubAllGlobals()
    vi.useRealTimers()
  }
})

it('accepts seq: 0 contact.* and share.* control frames without closing WebSocket', () => {
  const close = vi.fn()
  let socket!: { onmessage: (event: { data: string }) => void }
  vi.stubGlobal('WebSocket', class {
    close = close
    onmessage = () => {}
    constructor() { socket = this }
  })
  const received: any[] = []
  const stream = new SeqEventStream(() => 5, (ev) => received.push(ev), vi.fn())
  try {
    stream.connect()
    for (const kind of ['contact.requested', 'contact.accepted', 'contact.rejected', 'contact.removed', 'share.granted']) {
      socket.onmessage({ data: JSON.stringify({ seq: 0, id: `c-${kind}`, kind, payload: { ok: true }, ts: '' }) })
    }
    expect(close).not.toHaveBeenCalled()
    expect(received.map((e) => e.kind)).toEqual([
      'contact.requested',
      'contact.accepted',
      'contact.rejected',
      'contact.removed',
      'share.granted',
    ])

    // Non-control frame with seq: 0 must still close the socket.
    socket.onmessage({ data: JSON.stringify({ seq: 0, id: 'bad', kind: 'thread.updated', payload: {}, ts: '' }) })
    expect(close).toHaveBeenCalledTimes(1)
  } finally {
    stream.disconnect()
    vi.unstubAllGlobals()
  }
})
