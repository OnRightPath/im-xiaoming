// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import { resolveAgentIcon } from './agentIcons'

describe('agentIcons cached bitmap & theme-adaptive inline SVG contract', () => {
  it('provides module-cached SVG data URIs with normalized Retina pixel dimensions for colored brand icons', () => {
    for (const key of ['antigravity', 'claude', 'codex', 'copilot', 'deepseek', 'openclaw', 'codebuddy']) {
      const icon = resolveAgentIcon(key)
      expect(icon.mono).toBeFalsy()
      expect(icon.dataUri).toMatch(/^data:image\/svg\+xml;charset=utf-8,/)
      const decoded = decodeURIComponent(icon.dataUri!.split(',')[1])
      expect(decoded).not.toContain('width="1em"')
      expect(decoded).not.toContain('height="1em"')
    }
    // Cached identity: repeated lookups return the exact same object & dataUri
    expect(resolveAgentIcon('antigravity')).toBe(resolveAgentIcon('agy'))
  })

  it('keeps currentColor / mono icons as inline SVG specs without dataUri so theme tinting works', () => {
    for (const key of ['qoder', 'qodercn', 'kimi', 'opencode', 'pi', 'cursor', 'grok', 'unknown-acp']) {
      const icon = resolveAgentIcon(key)
      expect(icon.dataUri).toBeUndefined()
      expect(icon.inner.length).toBeGreaterThan(10)
    }
  })
})
