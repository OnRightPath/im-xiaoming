import { findProtectedCodeRanges } from './protectedCode'
import type { AskCardItem, AskOption, ToolView, TurnView } from './types'

const NON_ASK_TOOL_KINDS = new Set([
  'execute',
  'bash',
  'read',
  'edit',
  'write',
  'search',
  'fetch',
  'delete',
  'move',
  'think',
])

const ASK_FOLDED_NAMES = new Set([
  'askquestion',
  'runaskquestion',
  'askuserquestion',
  'runaskuserquestion',
  'requestuserinput',
  'runrequestuserinput',
])

const ASK_PREFIXES = [
  'run ask_question',
  'ask_question',
  'askuserquestion',
  'ask_user_question',
  'request_user_input',
]

const QUESTION_ARRAY_KEYS = ['questions', 'items', 'parameters']
const WRAPPER_KEYS = ['params', 'parameters', 'data', 'input', 'args']
const QUESTION_KEYS = ['question', 'message', 'title', 'text', 'prompt']
const OPTION_KEYS = ['options', 'choices', 'answers', 'values']
const LABEL_KEYS = ['label', 'value', 'text', 'title']
const DESC_KEYS = ['description', 'desc', 'detail']
const MULTI_KEYS = ['multiselect', 'ismultiselect', 'multiple', 'multi']

function canonicalKey(k: string): string {
  return k
    .trim()
    .replace(/^['"]+|['"]+$/g, '')
    .toLowerCase()
    .replace(/[-_\s]+/g, '')
}

function isAskIdentifier(raw: string): boolean {
  const s = (raw || '').trim().toLowerCase()
  if (!s) return false
  if (ASK_FOLDED_NAMES.has(canonicalKey(s))) return true
  for (const prefix of ASK_PREFIXES) {
    if (s.startsWith(prefix)) {
      if (s.length === prefix.length) return true
      const next = s[prefix.length]
      if (next === ' ' || next === '\t' || next === ':' || next === '(' || next === '[' || next === '-') {
        return true
      }
    }
  }
  return false
}

export function isAskQuestionTool(tool: Pick<ToolView, 'title' | 'kind'> | null | undefined): boolean {
  if (!tool) return false
  const k = (tool.kind || '').trim().toLowerCase()
  if (NON_ASK_TOOL_KINDS.has(k)) return false
  if (isAskIdentifier(k)) return true
  return isAskIdentifier(tool.title || '')
}

function lookup(obj: Record<string, unknown>, canonicalName: string): [unknown, boolean] {
  let bestKey = ''
  let bestVal: unknown
  let found = false
  for (const [k, v] of Object.entries(obj)) {
    if (canonicalKey(k) !== canonicalName) continue
    if (!found) {
      bestKey = k
      bestVal = v
      found = true
      continue
    }
    const candExact = k === canonicalName
    const curExact = bestKey === canonicalName
    if ((candExact && !curExact) || (candExact === curExact && k < bestKey)) {
      bestKey = k
      bestVal = v
    }
  }
  return [bestVal, found]
}

function asArray(val: unknown): unknown[] | null {
  if (Array.isArray(val)) return val
  if (typeof val === 'string') {
    const trimmed = val.trim()
    if (trimmed.startsWith('[')) {
      try {
        const parsed = JSON.parse(trimmed)
        if (Array.isArray(parsed)) return parsed
      } catch {
        return null
      }
    }
  }
  return null
}

function firstString(obj: Record<string, unknown>, keys: string[]): string {
  for (const key of keys) {
    const [val, ok] = lookup(obj, key)
    if (ok && typeof val === 'string' && val.trim()) {
      return val.trim()
    }
  }
  return ''
}

function firstBool(obj: Record<string, unknown>, keys: string[]): boolean {
  for (const key of keys) {
    const [val, ok] = lookup(obj, key)
    if (!ok) continue
    if (typeof val === 'boolean') return val
    if (typeof val === 'string') return val.trim().toLowerCase() === 'true'
  }
  return false
}

function normalizeOptions(arr: unknown[]): AskOption[] {
  const opts: AskOption[] = []
  for (const el of arr) {
    if (typeof el === 'string') {
      const s = el.trim()
      if (s) opts.push({ label: s })
    } else if (el && typeof el === 'object' && !Array.isArray(el)) {
      const rec = el as Record<string, unknown>
      const label = firstString(rec, LABEL_KEYS)
      if (!label) continue
      const description = firstString(rec, DESC_KEYS)
      opts.push(description ? { label, description } : { label })
    }
  }
  return opts
}

function normalizeItem(obj: Record<string, unknown>): AskCardItem | null {
  const question = firstString(obj, QUESTION_KEYS)
  const header = firstString(obj, ['header'])
  const multiSelect = firstBool(obj, MULTI_KEYS)
  let options: AskOption[] = []
  for (const key of OPTION_KEYS) {
    const [val, ok] = lookup(obj, key)
    if (!ok) continue
    const arr = asArray(val)
    if (arr) {
      options = normalizeOptions(arr)
      break
    }
  }
  if (!question && options.length === 0) return null
  return { header, multiSelect, question, options }
}

function findQuestionArray(obj: Record<string, unknown>, depth: number): unknown[] | null {
  for (const key of QUESTION_ARRAY_KEYS) {
    const [val, ok] = lookup(obj, key)
    if (ok) {
      const arr = asArray(val)
      if (arr) return arr
    }
  }
  if (depth >= 2) return null
  for (const key of WRAPPER_KEYS) {
    const [val, ok] = lookup(obj, key)
    if (ok && val && typeof val === 'object' && !Array.isArray(val)) {
      const arr = findQuestionArray(val as Record<string, unknown>, depth + 1)
      if (arr) return arr
    }
  }
  return null
}

export function normalizeAskToolInput(raw: unknown): AskCardItem[] {
  if (!raw) return []
  let obj: unknown = raw
  if (typeof raw === 'string') {
    const trimmed = raw.trim()
    if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return []
    try {
      obj = JSON.parse(trimmed)
    } catch {
      return []
    }
  }
  if (Array.isArray(obj)) {
    return obj
      .filter((el): el is Record<string, unknown> => Boolean(el && typeof el === 'object' && !Array.isArray(el)))
      .map(normalizeItem)
      .filter((item): item is AskCardItem => item !== null)
  }
  if (!obj || typeof obj !== 'object') return []
  const rec = obj as Record<string, unknown>
  const arr = findQuestionArray(rec, 0)
  if (arr) {
    return arr
      .filter((el): el is Record<string, unknown> => Boolean(el && typeof el === 'object' && !Array.isArray(el)))
      .map(normalizeItem)
      .filter((item): item is AskCardItem => item !== null)
  }
  const single = normalizeItem(rec)
  return single ? [single] : []
}

const NUMBERED_OR_BULLET_OPTION_RE = /^(?:[-*•]\s*(?:\[\d+\]\s*|\[\s*\]\s*)?|\[\d+\]\s+)(.+)$/
const INVOKE_PREAMBLE_RE = /^let['’]s invoke\s+`?ask_question`?\s+now\.?$/i

// Mask code examples in both parsing and echo removal. Preserve inline
// Markdown in actual questions, including the provider's invocation preamble.
function maskQuestionExamples(raw: string, replace: (code: string) => string) {
  if (!raw.includes('`') && !raw.includes('~~~')) return raw
  let text = ''
  let cursor = 0
  for (const [start, end] of findProtectedCodeRanges(raw)) {
    const block = raw.slice(start, end)
    if (!/^\s*(?:`{3,}|~{3,})/.test(block) && !/<\/?(?:ask_question|im-xiaoming-ask-question)\b/i.test(block)) continue
    text += raw.slice(cursor, start) + replace(block)
    cursor = end
  }
  return text + raw.slice(cursor)
}

export function parsePlainTextAskBlocks(content: string): AskCardItem[] {
  if (!content) return []
  const text = maskQuestionExamples(content, () => '')
  const cards: AskCardItem[] = []
  for (const match of text.matchAll(/<ask_question\b[^>]*>([\s\S]*?)(?:<\/ask_question>|$)/gi)) {
    for (const card of parseQuestionBody(match[1])) cards.push(card)
  }
  return cards
}

function parseQuestionBody(body: string): AskCardItem[] {
  const rawLines = body.split(/\r?\n/)
  const cards: AskCardItem[] = []

  let currentQuestion = ''
  let currentOptions: AskOption[] = []
  let multiSelect = false

  const flush = () => {
    if (currentQuestion && currentOptions.length >= 2) {
      cards.push({
        header: '',
        question: currentQuestion,
        multiSelect,
        options: currentOptions,
      })
    }
    currentQuestion = ''
    currentOptions = []
    multiSelect = false
  }

  for (const rawLine of rawLines) {
    const line = rawLine.trim()
    if (!line) continue
    if (INVOKE_PREAMBLE_RE.test(line)) continue

    const optMatch = NUMBERED_OR_BULLET_OPTION_RE.exec(line)
    if (optMatch && currentQuestion) {
      if (/^[-*•]\s*\[\s*\]\s*/.test(line)) {
        multiSelect = true
      }
      const optText = optMatch[1].trim()
      if (optText) currentOptions.push({ label: optText })
      continue
    }

    // Starting a new question line after options were collected -> flush previous question.
    if (currentOptions.length > 0) {
      flush()
    }
    currentQuestion = line.replace(/^\*\*|\*\*$/g, '').trim()
  }
  flush()
  return cards
}

/**
 * Resolves the effective AskQuestion cards for a turn from:
 * 1) backend-projected `turn.askCards`,
 * 2) native ask-question tools in `turn.tools` (excluding resumed prior-turn IDs),
 * 3) plain-text `<ask_question>` fallback (non-streaming turns only).
 */
const EMPTY_ASK_CARDS: readonly AskCardItem[] = Object.freeze([])

interface ToolAskCacheEntry {
  askCardsRef: unknown
  askCardsLen: number
  askToolSnap: readonly unknown[]
  result: AskCardItem[]
}

interface ContentAskCacheEntry {
  content: string
  result: AskCardItem[]
}

const toolAskCache = new WeakMap<object, ToolAskCacheEntry>()
const contentAskCache = new WeakMap<object, ContentAskCacheEntry>()

function snapshotsEqual(a: readonly unknown[], b: readonly unknown[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false
  }
  return true
}

/**
 * Resolves structured AskQuestion cards from `turn.askCards` or `turn.tools` without
 * reading `turn.content`, memoizing the returned array reference for Vue prop stability.
 */
export function resolveToolAskCards(
  turn: Pick<TurnView, 'askCards' | 'tools'>,
  priorAskToolIds?: Set<string>,
): AskCardItem[] {
  const rawAskCards = turn.askCards
  const hasAskCards = Array.isArray(rawAskCards) && rawAskCards.length > 0
  const cached = toolAskCache.get(turn)

  if (hasAskCards) {
    if (cached && cached.askCardsRef === rawAskCards && cached.askCardsLen === rawAskCards.length) {
      return cached.result
    }
    const normalized = normalizeAskToolInput(rawAskCards)
    if (normalized.length > 0) {
      toolAskCache.set(turn, {
        askCardsRef: rawAskCards,
        askCardsLen: rawAskCards.length,
        askToolSnap: EMPTY_ASK_CARDS,
        result: normalized,
      })
      return normalized
    }
  }

  const tools = turn.tools
  if (!tools || tools.length === 0) return EMPTY_ASK_CARDS as AskCardItem[]

  let askToolSnap: unknown[] | null = null
  for (let i = 0; i < tools.length; i++) {
    const tool = tools[i]
    if (!isAskQuestionTool(tool)) continue
    if (tool.toolCallId && priorAskToolIds?.has(tool.toolCallId)) continue
    if (!askToolSnap) askToolSnap = []
    askToolSnap.push(tool.toolCallId, tool.rawInput)
  }

  if (!askToolSnap) return EMPTY_ASK_CARDS as AskCardItem[]

  if (cached && cached.askCardsRef === null && snapshotsEqual(cached.askToolSnap, askToolSnap)) {
    return cached.result
  }

  const fromTools: AskCardItem[] = []
  for (let i = 1; i < askToolSnap.length; i += 2) {
    const items = normalizeAskToolInput(askToolSnap[i])
    if (items.length > 0) fromTools.push(...items)
  }
  const result: AskCardItem[] = fromTools.length > 0 ? fromTools : (EMPTY_ASK_CARDS as AskCardItem[])
  toolAskCache.set(turn, {
    askCardsRef: null,
    askCardsLen: 0,
    askToolSnap,
    result,
  })
  return result
}

export function resolveTurnAskCards(turn: TurnView, priorAskToolIds?: Set<string>): AskCardItem[] {
  const structured = resolveToolAskCards(turn, priorAskToolIds)
  if (structured.length > 0) return structured

  // Skip plain-text <ask_question> fallback while streaming so 60Hz text deltas never
  // trigger full-content regex scans or unstable array invalidations.
  if (turn.status === 'streaming') return EMPTY_ASK_CARDS as AskCardItem[]

  const content = turn.content
  if (!content || turn.role === 'user') return EMPTY_ASK_CARDS as AskCardItem[]

  const cached = contentAskCache.get(turn)
  if (cached && cached.content === content) {
    return cached.result
  }

  let result: AskCardItem[] = EMPTY_ASK_CARDS as AskCardItem[]
  if (content.includes('<') && /<ask_question\b/i.test(content)) {
    const parsed = parsePlainTextAskBlocks(content)
    if (parsed.length > 0) result = parsed
  }
  contentAskCache.set(turn, { content, result })
  return result
}

function normCompare(s: string): string {
  return s
    .replace(/\*\*/g, '')
    .replace(/`/g, '')
    .replace(/\s+/g, ' ')
    .trim()
    .toLowerCase()
}

function stripOptionBulletPrefix(line: string): string | null {
  const m = NUMBERED_OR_BULLET_OPTION_RE.exec(line.trim())
  if (!m) return null
  return m[1].trim()
}

/**
 * Removes raw `<im-xiaoming-ask-question>`, `<ask_question>` wrappers, and
 * Antigravity's duplicated plain-text question/option echo when those questions
 * are already rendered by AskQuestionCard, preserving all real surrounding prose.
 */
export function stripAskQuestionEcho(raw: string, cards: readonly AskCardItem[]): string {
  if (!raw || cards.length === 0) return raw

  const placeholders: string[] = []
  let text = maskQuestionExamples(raw, (block) => {
    const token = `\u0000ASKCODE${placeholders.length}\u0000`
    placeholders.push(block)
    return token
  })

  // 1. Standard <im-xiaoming-ask-question>...</im-xiaoming-ask-question>
  text = text.replace(/<im-xiaoming-ask-question\b[^>]*>[\s\S]*?<\/im-xiaoming-ask-question>/gi, '')
  // 2. Closed <ask_question>...</ask_question>
  text = text.replace(/<ask_question\b[^>]*>([\s\S]*?)<\/ask_question>/gi, (_, body: string) => {
    const parsed = parseQuestionBody(body)
    const rendered = parsed.length > 0 && parsed.every(q =>
      cards.some(card => normCompare(card.question) === normCompare(q.question)))
    return rendered ? '' : body
  })
  // 3. Unclosed <ask_question> tag (plus optional "Let's invoke `ask_question` now." preamble line)
  text = text.replace(
    /^[ \t]*<ask_question\b[^>]*>[ \t]*(?:\r?\n[ \t]*let['’]s invoke\s+`?ask_question`?\s+now\.?[ \t]*)?/gim,
    '',
  )

  // 4. Strip echoed plain-text question + option lists matching rendered cards.
  const cardQuestionMap = new Map<string, Set<string>>()
  for (const c of cards) {
    const qKey = normCompare(c.question || '')
    if (!qKey) continue
    const optSet = cardQuestionMap.get(qKey) || new Set<string>()
    for (const o of c.options || []) {
      const lbl = normCompare(o.label || '')
      if (lbl) optSet.add(lbl)
      if (o.label && o.description) {
        optSet.add(normCompare(`${o.label} ${o.description}`))
        optSet.add(normCompare(`${o.label}：${o.description}`))
        optSet.add(normCompare(`${o.label}: ${o.description}`))
        optSet.add(normCompare(`${o.label} — ${o.description}`))
      }
    }
    cardQuestionMap.set(qKey, optSet)
  }

  if (cardQuestionMap.size > 0) {
    const lines = text.split(/\r?\n/)
    const kept: string[] = []
    let i = 0
    while (i < lines.length) {
      const trimmed = lines[i].trim()
      if (INVOKE_PREAMBLE_RE.test(trimmed)) {
        i++
        continue
      }
      const qKey = normCompare(trimmed)
      const expectedOpts = qKey ? cardQuestionMap.get(qKey) : undefined
      if (expectedOpts) {
        // Look ahead past optional blank lines for matching option lines.
        let j = i + 1
        while (j < lines.length && lines[j].trim() === '') j++
        let matchedOpts = 0
        while (j < lines.length) {
          const optText = stripOptionBulletPrefix(lines[j])
          if (!optText) break
          const optNorm = normCompare(optText)
          const matchesKnown =
            expectedOpts.has(optNorm) ||
            Array.from(expectedOpts).some((e) => optNorm.startsWith(e) || e.startsWith(optNorm))
          if (!matchesKnown) break
          matchedOpts++
          j++
        }
        if (matchedOpts >= 1) {
          i = j
          continue
        }
      }
      kept.push(lines[i])
      i++
    }
    text = kept.join('\n')
  }

  // Restore fenced code blocks and normalize blank lines.
  text = text.replace(/\n{3,}/g, '\n\n').trim()
  return text.replace(/\u0000ASKCODE(\d+)\u0000/g, (match, idx) => placeholders[Number(idx)] ?? match)
}

export interface FormattedAskOption {
  label: string
  description: string
  recommended: boolean
  rawLabel: string
}

const LEAD_REC_RE = /^(?:\(Recommended\)|\[Recommended\]|（推荐）|\(推荐\))\s*/i
const TRAIL_REC_RE = /\s*(?:\(Recommended\)|\[Recommended\]|（推荐）|\(推荐\))$/i

export function formatAskOption(opt: AskOption): FormattedAskOption {
  const rawLabel = (opt.label || '').trim()
  let label = rawLabel
  let description = (opt.description || '').trim()
  let recommended = false

  if (LEAD_REC_RE.test(label)) {
    recommended = true
    label = label.replace(LEAD_REC_RE, '').trim()
  } else if (TRAIL_REC_RE.test(label)) {
    recommended = true
    label = label.replace(TRAIL_REC_RE, '').trim()
  }

  if (!description) {
    // Split compact "标题：详细说明" or "Title — description" into title + subtitle for readability.
    const sepPatterns: RegExp[] = [/：/, /\s+—\s+/, /:\s+/]
    for (const sep of sepPatterns) {
      const m = sep.exec(label)
      if (!m || m.index <= 0) continue
      const head = label.slice(0, m.index).trim()
      const tail = label.slice(m.index + m[0].length).trim()
      if (head && tail && head.length <= 64) {
        label = head
        description = tail
        break
      }
    }
  }

  return { label: label || rawLabel, description, recommended, rawLabel }
}
