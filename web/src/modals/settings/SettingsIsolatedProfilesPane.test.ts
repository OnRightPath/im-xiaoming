// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it } from 'vitest'
import { setLocale } from '@/i18n'
import type { IsolatedProfile } from '@/kernel/types'
import SettingsIsolatedProfilesPane from './SettingsIsolatedProfilesPane.vue'

const profile: IsolatedProfile = {
  id: 'isolated-claude', name: 'Claude', image: 'local/claude:1', command: ['claude-agent-acp'],
  ssh: '', socks: '127.0.0.1:9050', hosts: ['api.anthropic.com'], credential: 'ANTHROPIC_API_KEY',
}
const other: IsolatedProfile = {
  id: 'isolated-test', name: 'Test', image: 'local/test:1', command: ['agent', 'a b', 'line\nbreak', ''],
  ssh: 'private-vm', socks: '[::1]:1083', hosts: ['custom.example.com'], credential: 'MY_AI_TOKEN',
}

function editor(profiles: IsolatedProfile[] = [profile]) {
  return mount(SettingsIsolatedProfilesPane, { props: { profiles } })
}
const save = 'button[type="submit"]'
const advanced = 'button[aria-expanded]'
const network = '[role="switch"]'

describe('SettingsIsolatedProfilesPane', () => {
  afterEach(() => setLocale('zh-CN'))

  it('needs no text entry and only enables explicitly checked destinations', async () => {
    const w = editor()
    expect(w.find('input:not([type=checkbox]), textarea').exists()).toBe(false)
    expect(w.get(advanced).attributes('aria-expanded')).toBe('false')
    expect(w.findAll('input:checked').map(el => el.attributes('value'))).toEqual(profile.hosts)
    expect(w.get(save).attributes('disabled')).toBeDefined()
    await w.get('form').trigger('submit')
    expect(w.emitted('save')).toBeUndefined()

    await w.get('[value="claude.ai"]').setValue(true)
    await w.get('form').trigger('submit')
    expect(w.emitted('save')?.[0][0]).toEqual({ ...profile, hosts: ['api.anthropic.com', 'claude.ai'] })
    expect(profile.hosts).toEqual(['api.anthropic.com'])
    await w.get('.service-heading button').trigger('click')
    expect(w.get(save).attributes('disabled')).toBeDefined()
    w.unmount()
  })

  it('turns off active options together and can restore them after a server reload', async () => {
    const w = editor([other])
    await w.get('select[name="ssh"]').setValue('')
    await w.get('select[name="credential"]').setValue('')
    await w.get(network).trigger('click')
    expect(w.find('[name="hosts"]').exists()).toBe(false)
    await w.get('form').trigger('submit')
    const offline = { ...other, ssh: '', credential: '', hosts: [], socks: '' }
    expect(w.emitted('save')?.[0][0]).toEqual(offline)

    const { ssh, socks, credential, hosts } = other
    await w.setProps({ profiles: [{ ...offline, paused: { ssh, credential, socks, hosts } }] })
    expect(w.get(save).attributes('disabled')).toBeDefined()
    await w.get(network).trigger('click')
    await w.get('select[name="ssh"]').setValue(ssh!)
    await w.get('select[name="credential"]').setValue(credential!)
    expect(w.findAll('input:checked').map(el => el.attributes('value'))).toEqual(hosts)
    expect(w.find('input:not([type=checkbox]), textarea').exists()).toBe(false)
    await w.get('form').trigger('submit')
    expect(w.emitted('save')?.[1][0]).toEqual(other)
    w.unmount()
  })

  it('edits launch arguments individually and preserves spaces, empty and multiline arguments', async () => {
    const w = editor([other, profile])
    await w.get(advanced).trigger('click')
    await w.get('[name="image"]').setValue('local/test:2')
    await w.get('[name="command"]').setValue('agent-new')
    await w.get('.advanced .link').trigger('click')
    await w.findAll('[name="arg"]')[3].setValue('--title=A B')
    await w.get('[name="socks"]').setValue(profile.socks!)
    await w.get('[name="domain"]').setValue('Packages.Example.com')
    await w.get('[name="domain"]').trigger('keydown.enter')
    await w.get('form').trigger('submit')
    expect(w.emitted('save')?.[0][0]).toEqual({
      ...other, image: 'local/test:2', command: ['agent-new', 'a b', 'line\nbreak', '', '--title=A B'],
      socks: profile.socks, hosts: ['custom.example.com', 'packages.example.com'],
    })
    expect(other.command[0]).toBe('agent')
    w.unmount()
  })

  it('uses registered aliases only on explicit selection and discards edits without a save', async () => {
    const w = editor([profile, other])
    await w.get('select[name="ssh"]').setValue(other.ssh!)
    expect(w.text()).toContain('远程主机会收到获准文件')
    await w.get('.actions .btn-ghost').trigger('click')
    expect(w.get(save).attributes('disabled')).toBeDefined()
    await w.get('[name="profile"]').setValue(other.id)
    expect(w.find('[value="claude.ai"]').exists()).toBe(false)
    expect(w.find('input:checked').attributes('value')).toBe('custom.example.com')
    await w.get(network).trigger('click')
    await w.setProps({ busyId: other.id })
    expect(w.get('fieldset').attributes('disabled')).toBeDefined()
    await w.get('form').trigger('submit')
    expect(w.emitted('save')).toBeUndefined()
    w.unmount()
  })

  it('does not guess a proxy, widen an empty allowlist or accept a wildcard', async () => {
    const w = editor([{ ...profile, socks: undefined, hosts: undefined }])
    await w.get(network).trigger('click')
    await w.get('form').trigger('submit')
    expect(w.get('[role="alert"]').text()).toContain('代理')
    await w.get('[name="custom-proxy"]').setValue('0.0.0.0:1080')
    await w.get('form').trigger('submit')
    expect(w.get('[role="alert"]').text()).toContain('代理')
    await w.get('[name="custom-proxy"]').setValue('9051')
    await w.get('form').trigger('submit')
    expect(w.get('[role="alert"]').text()).toContain('服务')
    await w.get(advanced).trigger('click')
    await w.get('[name="domain"]').setValue('*.example.com')
    await w.get('[name="domain"]').trigger('keydown.enter')
    expect(w.get('[role="alert"]').text()).toContain('域名')
    expect(w.emitted('save')).toBeUndefined()
    await w.get('[name="domain"]').setValue('')
    await w.get('.service-heading button').trigger('click')
    await w.get('form').trigger('submit')
    expect(w.emitted('save')?.[0][0]).toEqual({ ...profile, socks: '127.0.0.1:9051' })
    w.unmount()
  })

  it('rejects an empty launch program and translates the editor in place', async () => {
    const w = editor()
    await w.get(advanced).trigger('click')
    await w.get('[name="command"]').setValue(' ')
    await w.get('form').trigger('submit')
    expect(w.get('[role="alert"]').text()).toContain('启动程序')
    expect(w.emitted('save')).toBeUndefined()
    setLocale('en-US')
    await w.vm.$nextTick()
    expect(w.text()).toContain('Advanced settings')
    expect(w.text()).toContain('Select API only')
    expect(w.text()).not.toContain('JSON')
    w.unmount()
  })
})
