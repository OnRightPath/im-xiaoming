import antigravityRaw from '@/assets/agent-icons/antigravity-color.svg?raw'
import claudeRaw from '@/assets/agent-icons/claude-color.svg?raw'
import codebuddyRaw from '@/assets/agent-icons/codebuddy-color.svg?raw'
import codexRaw from '@/assets/agent-icons/codex-color.svg?raw'
import copilotRaw from '@/assets/agent-icons/copilot-color.svg?raw'
import cursorRaw from '@/assets/agent-icons/cursor.svg?raw'
import deepseekRaw from '@/assets/agent-icons/deepseek-color.svg?raw'
import grokRaw from '@/assets/agent-icons/grok.svg?raw'
import kimiRaw from '@/assets/agent-icons/kimi.svg?raw'
import openclawRaw from '@/assets/agent-icons/openclaw-color.svg?raw'
import opencodeRaw from '@/assets/agent-icons/opencode.svg?raw'
import piRaw from '@/assets/agent-icons/pi.svg?raw'
import qoderRaw from '@/assets/agent-icons/qoder-color.svg?raw'

export interface AgentIconSpec {
  inner: string
  viewBox: string
  /** Cached data-URI for non-mono colored SVGs so the browser shares 1 rasterized GPU bitmap */
  dataUri?: string
  mono?: boolean
  tint?: string
}

function toSvgDataUri(raw: string): string {
  // Normalize `width="1em" height="1em"` to crisp 2x pixel intrinsics for Retina `<img>` rasterization
  const normalized = raw
    .trim()
    .replace(/\bwidth=["']1em["']/i, 'width="48"')
    .replace(/\bheight=["']1em["']/i, 'height="48"')
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(normalized)}`
}

function parseRawSvg(raw: string, cachedImg = false): AgentIconSpec {
  const vbMatch = raw.match(/viewBox=["']([^"']+)["']/i)
  const viewBox = vbMatch ? vbMatch[1] : '0 0 24 24'
  const inner = raw
    .replace(/^[\s\S]*?<svg[^>]*>/i, '')
    .replace(/<\/svg>[\s\S]*$/i, '')
    .trim()
  return cachedImg ? { inner, viewBox, dataUri: toSvgDataUri(raw) } : { inner, viewBox }
}

const CUSTOM_ACP_INNER =
  '<path d="M3.6 4.8h16.8a1.2 1.2 0 011.2 1.2v12a1.2 1.2 0 01-1.2 1.2H3.6a1.2 1.2 0 01-1.2-1.2V6a1.2 1.2 0 011.2-1.2zm0 1.8a.3.3 0 00-.3.3v9.4a.3.3 0 00.3.3h16.8a.3.3 0 00.3-.3V6.9a.3.3 0 00-.3-.3H3.6z" fill="currentColor"/><path d="M6.34 8.86a.9.9 0 011.27.06l2.2 2.42a.9.9 0 010 1.2l-2.2 2.42a.9.9 0 11-1.33-1.2l1.79-1.97-1.79-1.97a.9.9 0 01.06-1.27z" fill="currentColor"/><rect x="11.6" y="13.3" width="5" height="1.8" rx=".9" fill="currentColor"/>'

const MINIMAX_INNER =
  '<rect x="3" y="4" width="18" height="16" rx="4.5" fill="none" stroke="currentColor" stroke-width="1.8"/><path d="M6.8 15.6V8.4l3.3 4.2 1.9-2.4 1.9 2.4 3.3-4.2v7.2" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/>'

const ICON_MAP: Record<string, AgentIconSpec> = {
  antigravity: parseRawSvg(antigravityRaw, true),
  claude: parseRawSvg(claudeRaw, true),
  codex: parseRawSvg(codexRaw, true),
  copilot: parseRawSvg(copilotRaw, true),
  qoder: parseRawSvg(qoderRaw, false),
  qodercn: parseRawSvg(qoderRaw, false),
  deepseek: parseRawSvg(deepseekRaw, true),
  dsh: parseRawSvg(deepseekRaw, true),
  openclaw: parseRawSvg(openclawRaw, true),
  codebuddy: parseRawSvg(codebuddyRaw, true),

  kimi: { ...parseRawSvg(kimiRaw), mono: true, tint: 'var(--kimi-tint, #2563eb)' },
  minimax: { inner: MINIMAX_INNER, viewBox: '0 0 24 24', mono: true, tint: '#e84d6a' },
  opencode: { ...parseRawSvg(opencodeRaw), mono: true },
  pi: { ...parseRawSvg(piRaw), mono: true },
  cursor: { ...parseRawSvg(cursorRaw), mono: true },
  grok: { ...parseRawSvg(grokRaw), mono: true },

  acp: { inner: CUSTOM_ACP_INNER, viewBox: '0 0 24 24', mono: true },
}

export const AGENT_ICON_CHOICES = [
  'antigravity',
  'codex',
  'claude',
  'kimi',
  'minimax',
  'opencode',
  'pi',
  'copilot',
  'deepseek',
  'cursor',
  'grok',
  'qoder',
  'codebuddy',
  'openclaw',
  'acp',
] as const

export function resolveAgentIcon(backendOrId?: string, name?: string, explicitIcon?: string): AgentIconSpec {
  const iconKey = (explicitIcon || '').toLowerCase().trim()
  if (iconKey && ICON_MAP[iconKey]) {
    return ICON_MAP[iconKey]
  }
  const candidates = [backendOrId, name]
    .filter(Boolean)
    .map((s) => String(s).toLowerCase().trim())

  for (const raw of candidates) {
    if (ICON_MAP[raw]) return ICON_MAP[raw]
    if (raw.includes('antigravity') || raw.includes('agy') || raw.includes('gemini')) return ICON_MAP.antigravity
    if (raw.includes('claude')) return ICON_MAP.claude
    if (raw.includes('codex') || raw.includes('openai')) return ICON_MAP.codex
    if (raw.includes('kimi') || raw.includes('moonshot')) return ICON_MAP.kimi
    if (raw.includes('minimax') || raw.includes('mcode')) return ICON_MAP.minimax
    if (raw === 'pi' || raw.startsWith('pi ') || raw.startsWith('pi-') || raw.includes('pi-acp')) return ICON_MAP.pi
    if (raw.includes('opencode')) return ICON_MAP.opencode
    if (raw.includes('copilot')) return ICON_MAP.copilot
    if (raw.includes('qoder')) return ICON_MAP.qoder
    if (raw.includes('deepseek') || raw === 'dsh') return ICON_MAP.deepseek
    if (raw.includes('cursor')) return ICON_MAP.cursor
    if (raw.includes('openclaw')) return ICON_MAP.openclaw
    if (raw.includes('codebuddy')) return ICON_MAP.codebuddy
    if (raw.includes('grok')) return ICON_MAP.grok
  }
  return ICON_MAP.acp
}
