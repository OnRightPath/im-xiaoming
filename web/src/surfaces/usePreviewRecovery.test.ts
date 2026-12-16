// @vitest-environment jsdom
import { expect, it } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { usePreviewRecovery, isPreviewLoadError } from './usePreviewRecovery'

it('offers manual recovery for a stale spreadsheet chunk and clears it on reopen', () => {
  const error = ref('')
  const broken = defineComponent({
    setup() {
      throw new TypeError("'text/html' is not a valid JavaScript MIME type for module script 'https://example.org/assets/SpreadsheetSurface-old.js'")
    },
    render: () => null,
  })
  const wrapper = mount(defineComponent({
    setup() {
      const { canReload } = usePreviewRecovery(error)
      return { canReload }
    },
    render: () => h(broken),
  }))
  expect(wrapper.vm.canReload).toBe(true)
  error.value = ''
  expect(wrapper.vm.canReload).toBe(false)
  expect(isPreviewLoadError('Invalid spreadsheet format')).toBe(false)
  wrapper.unmount()
})
