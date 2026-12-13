// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import SpreadsheetSurface from './SpreadsheetSurface.vue'

describe('SpreadsheetSurface column calculation', () => {
  it('scans all rows beyond 500 so wide trailing rows never lose extra columns', async () => {
    const lines: string[] = []
    for (let i = 1; i <= 510; i++) {
      if (i === 505) {
        lines.push('r505c1,r505c2,r505c3,r505c4,r505c5')
      } else {
        lines.push(`r${i}c1,r${i}c2`)
      }
    }

    const wrapper = mount(SpreadsheetSurface, {
      props: {
        filePath: 'wide.csv',
        format: 'csv',
        rawUrl: '/api/query/file/raw?path=wide.csv',
        content: lines.join('\n'),
        allowSourceToggle: true,
      },
      global: { stubs: { PdfSurface: true } },
    })
    await flushPromises()

    // Header must have 5 columns (A..E), not 2 (A..B).
    const headers = wrapper.findAll('th.col-hdr').map((th) => th.text())
    expect(headers).toEqual(['A', 'B', 'C', 'D', 'E'])
    expect(wrapper.find('.sheet-meta').text()).toContain('510')
    expect(wrapper.find('.sheet-meta').text()).toContain('5')

    // Load more rows and confirm row 505 renders its 5th cell intact.
    await wrapper.find('.load-more-bar button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('r505c5')
    wrapper.unmount()
  })
})
