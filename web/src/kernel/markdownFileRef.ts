import { marked } from 'marked'
import { t as tr } from '@/i18n'

export function escapeHtmlText(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
}

export function escapeHtmlAttr(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/"/g, '&quot;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
}

const KNOWN_FILE_EXT_RE =
  /\.(?:go|ts|tsx|mts|cts|js|jsx|mjs|cjs|vue|svelte|css|scss|less|html|htm|json|jsonc|yaml|yml|toml|md|markdown|txt|py|rb|rs|java|kt|c|h|cc|cpp|hpp|cs|php|swift|sh|bash|zsh|fish|sql|xml|svg|png|jpg|jpeg|gif|webp|bmp|ico|avif|pdf|docx|doc|odt|rtf|wps|xlsx|xls|ods|pptx|ppt|odp|csv|tsv|zip|tar|gz|tgz|env|ini|conf|cfg|service|socket|timer|mod|sum|lock|log|proto|graphql|gql|tf|dockerfile|makefile)$/i

const MIME_PREFIX_RE = /^(?:text|image|audio|video|font|application|multipart)\//i

export interface ParsedFileRef {
  path: string
  line?: number
}

/**
 * Parses a link href or inline-code token into a local file path + optional 1-based line number.
 * Returns null if the input is an external URL, unsafe scheme, or non-path token.
 */
export function parseFileRef(raw: string, strictInline = false): ParsedFileRef | null {
  const trimmed = (raw || '').trim()
  if (!trimmed || trimmed.length > 512) return null
  if (/^(?:https?:|mailto:|tel:|javascript:|data:|vbscript:|blob:|#)/i.test(trimmed)) return null

  let candidate = trimmed
  let line: number | undefined

  const isFileScheme = /^file:\/\//i.test(candidate)
  if (isFileScheme) {
    candidate = candidate.replace(/^file:\/\//i, '')
    // Strip optional localhost host in file://localhost/path
    if (/^localhost\//i.test(candidate)) {
      candidate = candidate.slice('localhost'.length)
    }
  }

  // Extract #L123 or #L123-L145 fragment
  const hashIdx = candidate.indexOf('#')
  if (hashIdx >= 0) {
    const frag = candidate.slice(hashIdx + 1)
    candidate = candidate.slice(0, hashIdx)
    const m = /^L?(\d+)(?:-L?\d+)?$/i.exec(frag)
    if (m) line = Number(m[1])
  }

  // Extract trailing :123 or :123:45 or :123-145
  const colonMatch = /:(\d+)(?::\d+|-\d+)?$/.exec(candidate)
  if (colonMatch) {
    if (line == null) line = Number(colonMatch[1])
    candidate = candidate.slice(0, colonMatch.index)
  }

  // Decode URI-encoded paths (e.g. spaces or Chinese filenames in file:// links)
  if (candidate.includes('%')) {
    try {
      candidate = decodeURIComponent(candidate)
    } catch {
      // keep raw
    }
  }

  candidate = candidate.trim()
  if (!candidate) return null

  // Reject any other unknown URL scheme like ftp:// or conversation://
  if (!isFileScheme && /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(candidate)) {
    return null
  }

  if (strictInline) {
    if (/\s/.test(candidate)) return null
    if (MIME_PREFIX_RE.test(candidate)) return null
    const looksAbsolute = candidate.startsWith('/') || candidate.startsWith('~/')
    const looksRelative = candidate.startsWith('./') || candidate.startsWith('../')
    const hasSlash = candidate.includes('/')
    const hasKnownExt = KNOWN_FILE_EXT_RE.test(candidate)
    if (looksAbsolute) {
      // Require at least /dir/file or known extension so single `/help` slash commands aren't linked.
      const parts = candidate.replace(/^~?\//, '').split('/').filter(Boolean)
      if (parts.length < 2 && !hasKnownExt) return null
    } else if (looksRelative) {
      if (!hasKnownExt && candidate.replace(/^\.+\//, '').length < 2) return null
    } else if (hasSlash) {
      if (!hasKnownExt && line == null) return null
    } else {
      // Bare filename like `ComposerBar.vue` or `main.go:42`
      if (!hasKnownExt) return null
    }
  }

  return { path: candidate, line }
}

export function createMarkdownRenderer() {
  const renderer = new marked.Renderer()

  renderer.link = function ({ href, title, tokens }) {
    const label = this.parser.parseInline(tokens)
    const rawHref = (href || '').trim()
    const titleAttr = title ? ` title="${escapeHtmlAttr(title)}"` : ''

    if (/^(?:https?:|mailto:)/i.test(rawHref)) {
      return `<a href="${escapeHtmlAttr(rawHref)}" target="_blank" rel="noopener noreferrer"${titleAttr}>${label}</a>`
    }

    const ref = parseFileRef(rawHref, false)
    if (ref) {
      const lineAttr = ref.line ? ` data-file-line="${ref.line}"` : ''
      const tip = title || (ref.line ? `${ref.path}:${ref.line}` : ref.path)
      return `<a href="#" class="file-ref-link" data-file-path="${escapeHtmlAttr(ref.path)}"${lineAttr} title="${escapeHtmlAttr(tip)}">${label}</a>`
    }

    if (rawHref.startsWith('#')) {
      return `<a href="${escapeHtmlAttr(rawHref)}"${titleAttr}>${label}</a>`
    }

    return label
  }

  renderer.codespan = function ({ text }) {
    const escaped = escapeHtmlText(text)
    const ref = parseFileRef(text, true)
    if (ref) {
      const lineAttr = ref.line ? ` data-file-line="${ref.line}"` : ''
      const tip = ref.line ? tr('打开 {0} 第 {1} 行', [ref.path, ref.line]) : tr('打开 {0}', [ref.path])
      return `<code class="file-ref-code" role="button" tabindex="0" data-file-path="${escapeHtmlAttr(ref.path)}"${lineAttr} title="${escapeHtmlAttr(tip)}">${escaped}</code>`
    }
    return `<code>${escaped}</code>`
  }

  return renderer
}
