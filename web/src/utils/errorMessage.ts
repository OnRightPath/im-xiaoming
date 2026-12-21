export function extractErrorMessage(err: unknown, fallback = ''): string {
  if (err instanceof Error) {
    return err.message.trim() ? err.message : fallback
  }
  if (typeof err === 'string') {
    const trimmed = err.trim()
    return trimmed || fallback
  }
  if (err && typeof err === 'object' && 'message' in err) {
    const msg = (err as { message?: unknown }).message
    if (typeof msg === 'string' && msg.trim()) {
      return msg
    }
  }
  return fallback
}
