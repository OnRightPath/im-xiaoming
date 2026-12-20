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

export function parsePointTarget(anchor: AnchorView): PointTarget | null {
  const raw = anchor.selector
  if (!raw || typeof raw !== 'object') return null
  const obj = raw as Record<string, unknown>
  if (obj.kind === 'text' || obj.kind === 'dom' || obj.kind === 'bbox') {
    return obj as unknown as PointTarget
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
  return '片段'
}
