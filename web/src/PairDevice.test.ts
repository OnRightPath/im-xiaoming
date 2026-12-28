// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import PairDevice from './PairDevice.vue'

function clickButton(page: ReturnType<typeof mount>, selector: string, label: string) {
  const button = page.findAll(selector).find(item => item.text() === label)
  expect(button).toBeDefined()
  return button!.trigger('click')
}

it('offers portable Windows exe download and keeps pairing in the client terminal', async () => {
  const page = mount(PairDevice)
  try {
    expect(page.find('input').exists()).toBe(false)
    expect(page.find('textarea').exists()).toBe(false)
    expect(page.text()).toContain('配对码 10 分钟内有效且只能使用一次')
    await clickButton(page, '.platform-tabs button', 'Windows')
    await clickButton(page, '.arch-tabs button', 'ARM64')

    const download = page.get('.download-button')
    expect(download.attributes('href')).toBe('/dl/im-node-windows-arm64.exe')
    expect(download.attributes('download')).toBe('im-node-windows-arm64.exe')
    expect(page.get('.filename').text()).toBe('im-node-windows-arm64.exe')
    expect(page.get('.command-primary').text()).toBe(`.\\im-node-windows-arm64.exe --server "${location.origin}" --approve-all`)
    expect(page.find('.command-manual').exists()).toBe(false)
    expect(page.text()).toContain('默认命令会预先授权本次会话的全部运维请求')
  } finally {
    page.unmount()
  }
})

it('offers tar.gz download and curl one-liner for Linux', async () => {
  const page = mount(PairDevice)
  try {
    await clickButton(page, '.platform-tabs button', 'Linux')
    await clickButton(page, '.arch-tabs button', 'x64')

    const download = page.get('.download-button')
    expect(download.attributes('href')).toBe('/dl/im-node-linux-amd64.tar.gz')
    expect(download.attributes('download')).toBe('im-node-linux-amd64.tar.gz')
    expect(page.get('.filename').text()).toBe('im-node-linux-amd64.tar.gz')
    expect(page.get('.command-primary').text()).toBe(
      `curl -fsSL "${location.origin}/dl/im-node-linux-amd64.tar.gz" | tar -xz && ./im-node-linux-amd64 --server "${location.origin}" --approve-all`,
    )
    expect(page.get('.command-manual').text()).toBe(
      `tar -xzf im-node-linux-amd64.tar.gz && ./im-node-linux-amd64 --server "${location.origin}" --approve-all`,
    )
  } finally {
    page.unmount()
  }
})

it('offers tar.gz download, curl one-liner, arch switching, and copy button for macOS', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText },
  })
  const page = mount(PairDevice)
  try {
    await clickButton(page, '.platform-tabs button', 'macOS')
    await clickButton(page, '.arch-tabs button', 'ARM64')

    const download = page.get('.download-button')
    expect(download.attributes('href')).toBe('/dl/im-node-darwin-arm64.tar.gz')
    expect(download.attributes('download')).toBe('im-node-darwin-arm64.tar.gz')
    expect(page.get('.filename').text()).toBe('im-node-darwin-arm64.tar.gz')

    const armCmd = `curl -fsSL "${location.origin}/dl/im-node-darwin-arm64.tar.gz" | tar -xz && ./im-node-darwin-arm64 --server "${location.origin}" --approve-all`
    expect(page.get('.command-primary').text()).toBe(armCmd)
    expect(page.get('.command-manual').text()).toBe(
      `tar -xzf im-node-darwin-arm64.tar.gz && ./im-node-darwin-arm64 --server "${location.origin}" --approve-all`,
    )

    await page.get('.code-block .copy-button').trigger('click')
    expect(writeText).toHaveBeenCalledWith(armCmd)
    expect(page.get('.code-block .copy-button').text()).toBe('已复制')

    await clickButton(page, '.arch-tabs button', 'x64')
    expect(page.get('.download-button').attributes('href')).toBe('/dl/im-node-darwin-amd64.tar.gz')
    expect(page.get('.download-button').attributes('download')).toBe('im-node-darwin-amd64.tar.gz')
    expect(page.get('.filename').text()).toBe('im-node-darwin-amd64.tar.gz')
    expect(page.get('.command-primary').text()).toBe(
      `curl -fsSL "${location.origin}/dl/im-node-darwin-amd64.tar.gz" | tar -xz && ./im-node-darwin-amd64 --server "${location.origin}" --approve-all`,
    )
    expect(page.get('.code-block .copy-button').text()).toBe('复制命令')
  } finally {
    page.unmount()
  }
})
