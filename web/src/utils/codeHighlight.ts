import type { HLJSApi, LanguageFn } from 'highlight.js'
import { detectHighlightLang } from './fileRenderers'

const LANG_LOADERS: Record<string, () => Promise<{ default: LanguageFn }>> = {
  bash: () => import('highlight.js/lib/languages/bash'),
  c: () => import('highlight.js/lib/languages/c'),
  cpp: () => import('highlight.js/lib/languages/cpp'),
  css: () => import('highlight.js/lib/languages/css'),
  diff: () => import('highlight.js/lib/languages/diff'),
  dockerfile: () => import('highlight.js/lib/languages/dockerfile'),
  go: () => import('highlight.js/lib/languages/go'),
  ini: () => import('highlight.js/lib/languages/ini'),
  java: () => import('highlight.js/lib/languages/java'),
  javascript: () => import('highlight.js/lib/languages/javascript'),
  json: () => import('highlight.js/lib/languages/json'),
  kotlin: () => import('highlight.js/lib/languages/kotlin'),
  markdown: () => import('highlight.js/lib/languages/markdown'),
  php: () => import('highlight.js/lib/languages/php'),
  python: () => import('highlight.js/lib/languages/python'),
  rust: () => import('highlight.js/lib/languages/rust'),
  scss: () => import('highlight.js/lib/languages/scss'),
  sql: () => import('highlight.js/lib/languages/sql'),
  swift: () => import('highlight.js/lib/languages/swift'),
  typescript: () => import('highlight.js/lib/languages/typescript'),
  xml: () => import('highlight.js/lib/languages/xml'),
  yaml: () => import('highlight.js/lib/languages/yaml'),
}

const LANG_ALIASES: Record<string, string> = {
  sh: 'bash',
  zsh: 'bash',
  toml: 'ini',
  js: 'javascript',
  py: 'python',
  ts: 'typescript',
  html: 'xml',
  svg: 'xml',
  vue: 'xml',
  yml: 'yaml',
}

let hljsPromise: Promise<HLJSApi> | null = null
const loadedLangs = new Map<string, Promise<boolean>>()

function ensureHljs(): Promise<HLJSApi> {
  if (!hljsPromise) {
    hljsPromise = Promise.all([
      import('highlight.js/lib/core'),
      import('@/styles/hljs.css'),
    ])
      .then(([mod]) => mod.default)
      .catch((err) => {
        hljsPromise = null
        throw err
      })
  }
  return hljsPromise
}

async function ensureLanguage(rawLang: string): Promise<{ hljs: HLJSApi; lang: string } | null> {
  const canonical = LANG_ALIASES[rawLang] || rawLang
  const loader = LANG_LOADERS[canonical]
  if (!loader) return null
  let hljs: HLJSApi
  try {
    hljs = await ensureHljs()
  } catch {
    return null
  }
  if (!hljs.getLanguage(canonical)) {
    let pending = loadedLangs.get(canonical)
    if (!pending) {
      pending = loader()
        .then((mod) => {
          hljs.registerLanguage(canonical, mod.default)
          return true
        })
        .catch(() => {
          loadedLangs.delete(canonical)
          return false
        })
      loadedLangs.set(canonical, pending)
    }
    const ok = await pending
    if (!ok) return null
  }
  return { hljs, lang: canonical }
}

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
}

const MAX_HIGHLIGHT_CHARS = 350_000
const MAX_HL_CACHE_ENTRIES = 16
const MAX_HL_CACHE_BYTES = 4 * 1024 * 1024
const SPAN_TAG_RE = /<(\/?)span([^>]*)>/g

interface HighlightCacheEntry {
  lines: string[]
  bytes: number
}

const highlightCache = new Map<string, HighlightCacheEntry>()
let highlightCacheBytes = 0

function hashContentKey(lang: string, content: string): string {
  // Dual 32-bit FNV-1a / djb2 hash over full content avoids retaining raw source strings in cache keys.
  let h1 = 0x811c9dc5
  let h2 = 5381
  for (let i = 0; i < content.length; i++) {
    const c = content.charCodeAt(i)
    h1 ^= c
    h1 = Math.imul(h1, 0x01000193)
    h2 = ((h2 << 5) + h2) ^ c
  }
  return `${lang}:${content.length}:${(h1 >>> 0).toString(36)}:${(h2 >>> 0).toString(36)}`
}

function getCachedHighlight(key: string): string[] | undefined {
  const hit = highlightCache.get(key)
  if (!hit) return undefined
  highlightCache.delete(key)
  highlightCache.set(key, hit)
  return hit.lines
}

function putCachedHighlight(key: string, lines: string[], htmlLen: number) {
  const existing = highlightCache.get(key)
  if (existing) {
    highlightCacheBytes = Math.max(0, highlightCacheBytes - existing.bytes)
    highlightCache.delete(key)
  }
  const bytes = Math.max(64, htmlLen * 2 + lines.length * 16)
  while (
    highlightCache.size > 0 &&
    (highlightCache.size >= MAX_HL_CACHE_ENTRIES || highlightCacheBytes + bytes > MAX_HL_CACHE_BYTES)
  ) {
    const oldest = highlightCache.entries().next().value as [string, HighlightCacheEntry] | undefined
    if (!oldest) break
    highlightCache.delete(oldest[0])
    highlightCacheBytes = Math.max(0, highlightCacheBytes - oldest[1].bytes)
  }
  highlightCache.set(key, { lines, bytes })
  highlightCacheBytes += bytes
}

/**
 * Lazily loads highlight.js core + only the required language grammar,
 * highlights source code, and splits it into per-line HTML fragments while
 * properly reopening/closing multi-line spans across line breaks.
 */
export async function highlightCodeToLinesAsync(
  content: string,
  filePath: string,
): Promise<string[] | null> {
  if (!content || content.length > MAX_HIGHLIGHT_CHARS) return null
  const detected = detectHighlightLang(filePath)
  if (!detected) return null
  const canonical = LANG_ALIASES[detected] || detected
  if (!LANG_LOADERS[canonical]) return null

  const cacheKey = hashContentKey(canonical, content)
  const cached = getCachedHighlight(cacheKey)
  if (cached) return cached

  try {
    const ready = await ensureLanguage(canonical)
    if (!ready) return null
    const html = ready.hljs.highlight(content, { language: ready.lang, ignoreIllegals: true }).value
    const rawLines = html.split('\n')
    const out = new Array<string>(rawLines.length)
    const openTags: string[] = []

    for (let i = 0; i < rawLines.length; i++) {
      const rawLine = rawLines[i]
      if (openTags.length === 0 && !rawLine.includes('<')) {
        out[i] = rawLine || ' '
        continue
      }
      const prefix = openTags.length ? openTags.join('') : ''
      if (rawLine.includes('<')) {
        SPAN_TAG_RE.lastIndex = 0
        let m: RegExpExecArray | null
        while ((m = SPAN_TAG_RE.exec(rawLine)) !== null) {
          if (m[1] === '/') {
            openTags.pop()
          } else {
            openTags.push(`<span${m[2]}>`)
          }
        }
      }
      const suffix = openTags.length ? '</span>'.repeat(openTags.length) : ''
      out[i] = prefix + (rawLine || ' ') + suffix
    }
    putCachedHighlight(cacheKey, out, html.length)
    return out
  } catch {
    return content.split('\n').map((l) => escapeHtml(l) || ' ')
  }
}
