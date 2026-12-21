import { t as tr } from '@/i18n'
import type { AnchorView } from '@/kernel/types'

export type PointIntent = 'delete' | 'edit' | 'note'

export type SymbolGlyph =
  | 'cut'
  | 'zap-cut'
  | 'shrink'
  | 'expand'
  | 'pen'
  | 'whiteboard'
  | 'pin'
  | 'font-up'
  | 'spacing'
  | 'palette'
  | 'align'

export type PointTarget =
  | {
      kind: 'text'
      file: string
      line?: number
      quote: string
      prefix?: string
      suffix?: string
    }
  | {
      kind: 'dom'
      file: string
      css: string
      html: string
      text?: string
      styles?: Record<string, string>
    }
  | {
      kind: 'bbox'
      file: string
      x: number
      y: number
      w: number
      h: number
    }

export interface SymbolAction {
  id: string
  glyph: SymbolGlyph
  tooltip: string
  intent: PointIntent
  prompt: string
}

export interface PointPick {
  target: PointTarget
  rect: { x: number; y: number; bottom?: number }
  symbolActions?: SymbolAction[]
  canDirectDelete?: boolean
  surroundingContext?: string
}

function isStringRecord(val: unknown): val is Record<string, string> {
  if (!val || typeof val !== 'object' || Array.isArray(val)) return false
  for (const v of Object.values(val as Record<string, unknown>)) {
    if (typeof v !== 'string') return false
  }
  return true
}

export function parsePointTarget(anchor: AnchorView): PointTarget | null {
  const raw = anchor.selector
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const obj = raw as Record<string, unknown>
  if (typeof obj.file !== 'string') return null
  if (obj.kind === 'text') {
    if (typeof obj.quote !== 'string') return null
    return {
      kind: 'text',
      file: obj.file,
      quote: obj.quote,
      ...(typeof obj.line === 'number' && Number.isFinite(obj.line) ? { line: obj.line } : {}),
      ...(typeof obj.prefix === 'string' ? { prefix: obj.prefix } : {}),
      ...(typeof obj.suffix === 'string' ? { suffix: obj.suffix } : {}),
    }
  }
  if (obj.kind === 'dom') {
    if (typeof obj.css !== 'string' || typeof obj.html !== 'string') return null
    return {
      kind: 'dom',
      file: obj.file,
      css: obj.css,
      html: obj.html,
      ...(typeof obj.text === 'string' ? { text: obj.text } : {}),
      ...(isStringRecord(obj.styles) ? { styles: obj.styles } : {}),
    }
  }
  if (obj.kind === 'bbox') {
    if (
      typeof obj.x !== 'number' || !Number.isFinite(obj.x) ||
      typeof obj.y !== 'number' || !Number.isFinite(obj.y) ||
      typeof obj.w !== 'number' || !Number.isFinite(obj.w) ||
      typeof obj.h !== 'number' || !Number.isFinite(obj.h)
    ) {
      return null
    }
    return {
      kind: 'bbox',
      file: obj.file,
      x: obj.x,
      y: obj.y,
      w: obj.w,
      h: obj.h,
    }
  }
  return null
}

export function describeAnchorTarget(anchor: AnchorView): string {
  const sel = parsePointTarget(anchor)
  if (sel?.kind === 'dom') return sel.css || anchor.quote
  if (sel?.kind === 'bbox') {
    return `(${Math.round(sel.x * 100)}%, ${Math.round(sel.y * 100)}%)`
  }
  if (anchor.line && anchor.line > 0) return `L${anchor.line}`
  return tr('片段')
}
