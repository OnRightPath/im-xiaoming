// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useStudioStore } from '@/stores/studio'
import ShareNoticeToast from './ShareNoticeToast.vue'

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({ seq: 1, turns: [] }),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: vi.fn().mockResolvedValue({}),
  SeqEventStream: vi.fn(),
}))

describe('ShareNoticeToast', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('renders incoming share notice with summary snippet and navigates on click', async () => {
    const studio = useStudioStore()
    const jumpSpy = vi.spyOn(studio, 'jumpToThread').mockResolvedValue()
    studio.shareNotices.push({
      id: 'n1',
      kind: 'granted',
      targetType: 'thread',
      targetId: 'th-10',
      ownerUserId: 1,
      ownerName: 'Alice',
      title: '家庭账本',
      permission: 'collaborate',
      summary: { status: 'ready', summary: '本月家庭开支汇总。', highlights: [] },
      createdAt: Date.now(),
    })

    const wrapper = mount(ShareNoticeToast)
    try {
      expect(wrapper.text()).toContain('Alice 共享了「家庭账本」给你')
      expect(wrapper.text()).toContain('本月家庭开支汇总。')
      await wrapper.get('.sn-view-btn').trigger('click')
      await flushPromises()
      expect(jumpSpy).toHaveBeenCalledWith('th-10')
      expect(studio.shareNotices).toHaveLength(0)
    } finally {
      wrapper.unmount()
    }
  })

  it('renders calm revocation exit notice without view CTA', () => {
    const studio = useStudioStore()
    studio.shareNotices.push({
      id: 'n2',
      kind: 'revoked',
      targetType: 'workspace',
      targetId: 'ws-2',
      ownerUserId: 1,
      ownerName: 'Alice',
      title: '相册',
      createdAt: Date.now(),
    })
    const wrapper = mount(ShareNoticeToast)
    try {
      expect(wrapper.text()).toContain('Alice 已取消「相册」的共享')
      expect(wrapper.find('.sn-view-btn').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })
})
