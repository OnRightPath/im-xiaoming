// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import PairDevice from './PairDevice.vue'

it('offers portable downloads and keeps pairing in the client terminal', async () => {
  const page = mount(PairDevice)
  try {
    expect(page.find('input').exists()).toBe(false)
    expect(page.find('textarea').exists()).toBe(false)
    expect(page.text()).toContain('配对码 10 分钟内有效且只能使用一次')
    const windows = page.findAll('.platform-tabs button').find(button => button.text() === 'Windows')
    await windows?.trigger('click')
    const arm = page.findAll('.arch-tabs button').find(button => button.text() === 'ARM64')
    await arm?.trigger('click')
    expect(page.get('.download-button').attributes('href')).toBe('/dl/im-node-windows-arm64.exe')
    expect(page.get('pre').text()).toContain('.\\im-node-windows-arm64.exe')
    expect(page.get('pre').text()).toContain(`--server "${location.origin}" --approve-all`)
    expect(page.text()).toContain('默认命令会预先授权本次会话的全部运维请求')
  } finally {
    page.unmount()
  }
})
