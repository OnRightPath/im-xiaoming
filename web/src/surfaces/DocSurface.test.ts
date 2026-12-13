// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import DocSurface from './DocSurface.vue'

it('preserves newer keystrokes through save and refresh, resetting only on file switch', async () => {
  const wrapper = mount(DocSurface, { props: {
    filePath: 'a.md', content: 'zero', anchors: [], beforeContent: null, showInlineDiff: false,
  } })
  await wrapper.findAll('button').find(b => b.text() === '编辑')!.trigger('click')
  const area = wrapper.get('textarea')
  await area.setValue('one')
  await area.trigger('keydown', { ctrlKey: true, key: 's' })
  await wrapper.setProps({ saving: true })
  await area.setValue('two')
  await area.trigger('keydown', { ctrlKey: true, key: 's' })
  await wrapper.setProps({ content: 'one', saving: false })
  expect(wrapper.emitted('directEdit')).toEqual([['one']])
  expect(area.element.value).toBe('two')
  await wrapper.setProps({ content: 'from server' })
  expect(area.element.value).toBe('two')
  await wrapper.setProps({ filePath: 'b.md', content: 'new file' })
  expect(wrapper.find('textarea').exists()).toBe(false)
  wrapper.unmount()
})
