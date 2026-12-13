import type { AnchorView } from '@/kernel/types'

const SKIP_ANCESTOR_SELECTOR = 'mark.v4-mark, [data-selection-ignore="true"], script, style, svg, math, .katex'

function shouldSkipTextNode(node: Text): boolean {
  const parent = node.parentElement
  if (!parent) return false
  return Boolean(parent.closest(SKIP_ANCESTOR_SELECTOR))
}

function buildMarkElement(anchor: AnchorView, index: number, matchedText: string): HTMLElement {
  const cls =
    anchor.status === 'resolved'
      ? 'v4-mark resolved'
      : anchor.intent === 'delete'
        ? 'v4-mark delete'
        : 'v4-mark open'
  const badge = anchor.status === 'resolved' ? `✓${index + 1}` : `${index + 1}`

  const mark = document.createElement('mark')
  mark.className = cls
  mark.setAttribute('data-anchor-id', anchor.id)
  mark.setAttribute('title', anchor.note || '')
  mark.textContent = matchedText

  const sup = document.createElement('sup')
  sup.className = 'v4-sup'
  sup.setAttribute('data-selection-ignore', 'true')
  sup.textContent = badge
  mark.appendChild(sup)
  return mark
}

/**
 * Safely wraps the first text-node occurrence of each anchor quote inside rendered
 * Markdown HTML with a `<mark class="v4-mark">` badge, strictly walking DOM text nodes
 * in a single TreeWalker pass so quotes matching HTML tag names or attributes
 * (e.g. "class", "href", "div") can never corrupt markup or inject raw HTML.
 */
export function highlightHtmlAnchors(html: string, anchors: AnchorView[]): string {
  if (!html || !anchors.length || typeof document === 'undefined') {
    return html
  }

  const normalized: { anchor: AnchorView; index: number; quote: string }[] = []
  for (let i = 0; i < anchors.length; i++) {
    const anchor = anchors[i]
    const quote = anchor.quote?.trim()
    if (!quote || quote.length < 2 || quote.length > 180) continue
    normalized.push({ anchor, index: i, quote })
  }
  if (!normalized.length) return html

  const tpl = document.createElement('template')
  tpl.innerHTML = html

  // Single TreeWalker pass across the parsed fragment; replace/splice matched text nodes
  // in-place inside `textNodes` so later anchors still match remaining before/after text
  // without ever touching text inside already-created `<mark class="v4-mark">` elements.
  const walker = document.createTreeWalker(tpl.content, NodeFilter.SHOW_TEXT)
  const textNodes: Text[] = []
  let current: Node | null
  while ((current = walker.nextNode())) {
    const textNode = current as Text
    if (!textNode.nodeValue || shouldSkipTextNode(textNode)) continue
    textNodes.push(textNode)
  }
  if (!textNodes.length) return html

  let mutated = false
  for (const { anchor, index, quote } of normalized) {
    for (let i = 0; i < textNodes.length; i++) {
      const node = textNodes[i]
      const text = node.nodeValue || ''
      const hitIdx = text.indexOf(quote)
      if (hitIdx < 0) continue

      const before = text.slice(0, hitIdx)
      const matched = text.slice(hitIdx, hitIdx + quote.length)
      const after = text.slice(hitIdx + quote.length)

      const frag = document.createDocumentFragment()
      const replacements: Text[] = []
      if (before) {
        const beforeNode = document.createTextNode(before)
        frag.appendChild(beforeNode)
        replacements.push(beforeNode)
      }
      frag.appendChild(buildMarkElement(anchor, index, matched))
      if (after) {
        const afterNode = document.createTextNode(after)
        frag.appendChild(afterNode)
        replacements.push(afterNode)
      }
      node.parentNode?.replaceChild(frag, node)
      textNodes.splice(i, 1, ...replacements)
      mutated = true
      break
    }
  }

  return mutated ? tpl.innerHTML : html
}
