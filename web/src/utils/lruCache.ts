export interface LruCacheOptions<K, V> {
  maxEntries: number
  maxBytes?: number
  sizeOf?: (key: K, value: V) => number
}

interface CacheEntry<V> {
  value: V
  bytes: number
}

/**
 * Bounded LRU cache backed by Map insertion order, with optional byte-budget eviction.
 */
export class LruCache<K, V> {
  private readonly map = new Map<K, CacheEntry<V>>()
  private readonly maxEntries: number
  private readonly maxBytes: number | undefined
  private readonly sizeOf: ((key: K, value: V) => number) | undefined
  private totalBytes = 0

  constructor(options: LruCacheOptions<K, V>) {
    this.maxEntries = Math.max(0, options.maxEntries)
    this.maxBytes = options.maxBytes
    this.sizeOf = options.sizeOf
  }

  get size(): number {
    return this.map.size
  }

  get bytes(): number {
    return this.totalBytes
  }

  has(key: K): boolean {
    return this.map.has(key)
  }

  get(key: K): V | undefined {
    const entry = this.map.get(key)
    if (!entry) return undefined
    this.map.delete(key)
    this.map.set(key, entry)
    return entry.value
  }

  set(key: K, value: V): void {
    if (this.maxEntries <= 0) return
    const existing = this.map.get(key)
    if (existing) {
      this.totalBytes = Math.max(0, this.totalBytes - existing.bytes)
      this.map.delete(key)
    }

    const entryBytes = this.sizeOf ? Math.max(0, this.sizeOf(key, value)) : 0
    while (
      this.map.size > 0 &&
      (this.map.size >= this.maxEntries ||
        (this.maxBytes !== undefined && this.totalBytes + entryBytes > this.maxBytes))
    ) {
      const oldest = this.map.entries().next().value as [K, CacheEntry<V>] | undefined
      if (!oldest) break
      this.map.delete(oldest[0])
      this.totalBytes = Math.max(0, this.totalBytes - oldest[1].bytes)
    }

    this.map.set(key, { value, bytes: entryBytes })
    this.totalBytes += entryBytes
  }

  delete(key: K): boolean {
    const existing = this.map.get(key)
    if (!existing) return false
    this.totalBytes = Math.max(0, this.totalBytes - existing.bytes)
    return this.map.delete(key)
  }

  clear(): void {
    this.map.clear()
    this.totalBytes = 0
  }
}
