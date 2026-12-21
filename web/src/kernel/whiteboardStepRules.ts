/**
 * Step/Say rule parser and static HTML class stamper for Whiteboard SVGs.
 */

export interface StepSegment {
  from: number
  to: number // Infinity for open-ended
}

export interface ParsedStepRule {
  segments: StepSegment[]
  /** True when every segment has a finite upper bound (element explicitly disappears after its window). */
  bounded: boolean
  /** Earliest step number in the rule. */
  minFrom: number
}

export interface StepElementEval {
  off: boolean
  said: boolean
  /** Active segment's start step (used to order earlier vs later layers during collision resolution). */
  appearStep: number | null
  hasStep: boolean
  hasSay: boolean
  isBounded: boolean
}

const MAX_RULE_CACHE_ENTRIES = 256
const stepRuleCache = new Map<string, ParsedStepRule | null>()

/**
 * Parses `data-step` / `data-say` values:
 * - `"2"` -> `[{ from: 2, to: Infinity }]` (bounded: false)
 * - `"2+"` / `"2-"` -> `[{ from: 2, to: Infinity }]` (bounded: false)
 * - `"2-2"` / `"2–3"` / `"2~3"` / `"2..3"` -> `[{ from: 2, to: 3 }]` (bounded: true)
 * - `"1, 3-4"` -> `[{ from: 1, to: 1 }, { from: 3, to: 4 }]` (bounded: true)
 */
export function parseStepRule(raw: string | null | undefined, allowZero = true): ParsedStepRule | null {
  if (!raw) return null
  const cacheKey = `${allowZero ? '1' : '0'}:${raw}`
  if (stepRuleCache.has(cacheKey)) {
    return stepRuleCache.get(cacheKey)!
  }

  const cacheAndReturn = (val: ParsedStepRule | null) => {
    if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
    stepRuleCache.set(cacheKey, val)
    return val
  }

  const normalized = raw
    .trim()
    .replace(/[–—―−~～至到]+/g, '-')
    .replace(/\.\./g, '-')
    .replace(/[，、;；]+/g, ',')

  if (!normalized) return cacheAndReturn(null)

  const parts = normalized
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean)
  if (!parts.length) return cacheAndReturn(null)

  const isMultiList = parts.length > 1
  const segments: StepSegment[] = []

  for (const part of parts) {
    // Explicit open-ended "2+" or "2-"
    const openMatch = /^(\d+)\s*(?:\+|-)$/.exec(part)
    if (openMatch) {
      const from = Number(openMatch[1])
      if (!Number.isFinite(from) || (!allowZero && from <= 0)) return cacheAndReturn(null)
      segments.push({ from, to: Infinity })
      continue
    }

    // Explicit range "2-3"
    const rangeMatch = /^(\d+)\s*-\s*(\d+)$/.exec(part)
    if (rangeMatch) {
      const a = Number(rangeMatch[1])
      const b = Number(rangeMatch[2])
      if (!Number.isFinite(a) || !Number.isFinite(b)) return cacheAndReturn(null)
      const from = Math.min(a, b)
      const to = Math.max(a, b)
      if (!allowZero && from <= 0) return cacheAndReturn(null)
      segments.push({ from, to })
      continue
    }

    // Single integer "2"
    const singleMatch = /^(\d+)$/.exec(part)
    if (singleMatch) {
      const n = Number(singleMatch[1])
      if (!Number.isFinite(n) || (!allowZero && n <= 0)) return cacheAndReturn(null)
      // In a comma-separated list like "1,3", bare items mean exact steps [1,1] and [3,3].
      // As a standalone value like data-step="2", it means from step 2 onwards [2, Infinity].
      segments.push({ from: n, to: isMultiList ? n : Infinity })
      continue
    }

    return cacheAndReturn(null)
  }

  if (!segments.length) return cacheAndReturn(null)
  segments.sort((a, b) => a.from - b.from || a.to - b.to)
  const bounded = segments.every((s) => Number.isFinite(s.to))
  const minFrom = segments[0].from
  return cacheAndReturn({ segments, bounded, minFrom })
}

function matchActiveSegment(rule: ParsedStepRule, step: number): StepSegment | null {
  let matched: StepSegment | null = null
  for (const seg of rule.segments) {
    if (step >= seg.from && step <= seg.to) {
      matched = seg
    }
  }
  return matched
}

/**
 * Evaluates combined `data-step` and `data-say` rules for a single SVG element at `step`.
 * Guarantees `data-say` can never un-hide an element whose `data-step` range is inactive.
 */
export function evalStepElementState(
  stepAttr: string | null | undefined,
  sayAttr: string | null | undefined,
  step: number,
): StepElementEval {
  const stepRule = parseStepRule(stepAttr, true)
  const sayRule = parseStepRule(sayAttr, false)

  const hasStep = stepRule !== null
  const hasSay = sayRule !== null

  if (!hasStep && !hasSay) {
    return {
      off: false,
      said: false,
      appearStep: null,
      hasStep: false,
      hasSay: false,
      isBounded: false,
    }
  }

  const activeStepSeg = stepRule ? matchActiveSegment(stepRule, step) : null
  const activeSaySeg = sayRule ? matchActiveSegment(sayRule, step) : null

  const stepOff = hasStep && activeStepSeg === null
  const sayOff = hasSay && activeSaySeg === null
  const off = stepOff || sayOff

  // Dim past `data-say` ONLY when visible and the matched `data-say` segment is open-ended
  // (e.g. `data-say="2"` viewed at step 3+). Bounded ranges like `data-say="2-2"` hide on step 3.
  const said =
    !off &&
    hasSay &&
    activeSaySeg !== null &&
    !Number.isFinite(activeSaySeg.to) &&
    step > activeSaySeg.from

  let appearStep: number | null = null
  if (activeStepSeg && activeSaySeg) {
    appearStep = Math.max(activeStepSeg.from, activeSaySeg.from)
  } else if (activeStepSeg) {
    appearStep = activeStepSeg.from
  } else if (activeSaySeg) {
    appearStep = activeSaySeg.from
  }

  return {
    off,
    said,
    appearStep,
    hasStep,
    hasSay,
    isBounded: Boolean(stepRule?.bounded || sayRule?.bounded),
  }
}

/**
 * Stamps `.st-off` / `.st-said` classes directly onto sanitized SVG opening tags for the
 * active step BEFORE mounting via `v-html`, eliminating single-frame / streaming flashes.
 */
export function stampSvgStepClasses(svgHtml: string, step: number): string {
  if (!svgHtml || !/\bdata-(?:step|say)=/.test(svgHtml)) return svgHtml
  return svgHtml.replace(
    /<([a-zA-Z][a-zA-Z0-9:-]*)\b([^>]*?)(\s*\/?)>/g,
    (full, tag: string, attrs: string, selfClose: string) => {
      if (!/\bdata-(?:step|say)=/.test(attrs)) return full

      const stepMatch = /\bdata-step\s*=\s*(?:"([^"]*)"|'([^']*)')/.exec(attrs)
      const sayMatch = /\bdata-say\s*=\s*(?:"([^"]*)"|'([^']*)')/.exec(attrs)
      const stepRaw = stepMatch ? (stepMatch[1] ?? stepMatch[2] ?? '') : null
      const sayRaw = sayMatch ? (sayMatch[1] ?? sayMatch[2] ?? '') : null

      const state = evalStepElementState(stepRaw, sayRaw, step)

      const classRe = /\bclass\s*=\s*(?:"([^"]*)"|'([^']*)')/
      const existingClassMatch = classRe.exec(attrs)
      const tokens = (existingClassMatch ? (existingClassMatch[1] ?? existingClassMatch[2] ?? '') : '')
        .split(/\s+/)
        .filter((c) => c && c !== 'st-off' && c !== 'st-said')
      if (state.off) tokens.push('st-off')
      else if (state.said) tokens.push('st-said')

      let nextAttrs = attrs
      if (existingClassMatch) {
        nextAttrs = tokens.length
          ? attrs.replace(classRe, `class="${tokens.join(' ')}"`)
          : attrs.replace(/\s*\bclass\s*=\s*(?:"[^"]*"|'[^']*')/, '')
      } else if (tokens.length) {
        nextAttrs = `${attrs} class="${tokens.join(' ')}"`
      }
      return `<${tag}${nextAttrs}${selfClose}>`
    },
  )
}
