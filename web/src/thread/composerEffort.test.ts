import { afterEach, describe, expect, it } from 'vitest'
import { setLocale } from '@/i18n'
import { buildEffortChoices, formatEffortLabel } from './composerEffort'

afterEach(() => setLocale('zh-CN'))

describe('provider reasoning levels', () => {
  it('keeps native names, values, order and descriptions in every UI language', () => {
    const options = [
      { value: 'xhigh', name: 'Extra High', description: 'Extended reasoning' },
      { value: 'very_high', name: 'Very High' },
      { value: 'max', name: 'Maximum' },
      { value: 'future-level', name: 'Future Level' },
    ]
    for (const locale of ['zh-CN', 'en-US'] as const) {
      setLocale(locale)
      expect(buildEffortChoices(options)).toEqual([
        { value: 'xhigh', label: 'Extra High', title: 'Extended reasoning' },
        { value: 'very_high', label: 'Very High', title: 'Very High' },
        { value: 'max', label: 'Maximum', title: 'Maximum' },
        { value: 'future-level', label: 'Future Level', title: 'Future Level' },
      ])
    }
  })

  it('uses the raw value when no name is provided and invents no levels', () => {
    expect(formatEffortLabel('max')).toBe('max')
    expect(formatEffortLabel('xhigh', '')).toBe('xhigh')
    expect(buildEffortChoices()).toEqual([])
    expect(buildEffortChoices([])).toEqual([])
  })
})
