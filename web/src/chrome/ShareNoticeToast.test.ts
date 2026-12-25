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

  it('renders interactive contact_request toast with inline accept and reject actions', async () => {
    const studio = useStudioStore()
    const acceptSpy = vi.spyOn(studio, 'acceptContact').mockResolvedValue({ ok: true })
    const rejectSpy = vi.spyOn(studio, 'rejectContact').mockResolvedValue({ ok: true })

    studio.shareNotices.push({
      id: 'cr-1',
      kind: 'contact_request',
      targetType: 'contact',
      targetId: '2',
      ownerUserId: 2,
      ownerName: 'Bob',
      title: 'bob',
      request: {
        userId: 2,
        username: 'bob',
        displayName: 'Bob',
        note: '我是同事 Bob',
        createdAt: '2026-01-02T00:00:00Z',
      },
      createdAt: Date.now(),
    })

    const wrapper = mount(ShareNoticeToast)
    try {
      expect(wrapper.text()).toContain('Bob 申请成为协作联系人')
      expect(wrapper.text()).toContain('我是同事 Bob')
      expect(wrapper.find('.sn-view-btn').exists()).toBe(false)

      await wrapper.get('.sn-accept-btn').trigger('click')
      await flushPromises()
      expect(acceptSpy).toHaveBeenCalledWith(2)
      expect(studio.shareNotices).toHaveLength(0)

      studio.shareNotices.push({
        id: 'cr-2',
        kind: 'contact_request',
        targetType: 'contact',
        targetId: '3',
        ownerUserId: 3,
        ownerName: 'Carol',
        title: 'carol',
        request: {
          userId: 3,
          username: 'carol',
          displayName: 'Carol',
          note: '',
          createdAt: '2026-01-02T00:01:00Z',
        },
        createdAt: Date.now(),
      })
      await flushPromises()
      await wrapper.get('.sn-reject-btn').trigger('click')
      await flushPromises()
      expect(rejectSpy).toHaveBeenCalledWith(3)
      expect(studio.shareNotices).toHaveLength(0)
    } finally {
      wrapper.unmount()
    }
  })

  it('renders calm contact_accepted and contact_removed notices without view CTA', async () => {
    const studio = useStudioStore()
    studio.shareNotices.push({
      id: 'ca-1',
      kind: 'contact_accepted',
      targetType: 'contact',
      targetId: '2',
      ownerUserId: 2,
      ownerName: 'Bob',
      title: 'bob',
      createdAt: Date.now(),
    })

    const wrapper = mount(ShareNoticeToast)
    try {
      expect(wrapper.text()).toContain('Bob 已同意你的联系人申请')
      expect(wrapper.find('.sn-view-btn').exists()).toBe(false)

      studio.dismissShareNotice('ca-1')
      studio.shareNotices.push({
        id: 'crm-1',
        kind: 'contact_removed',
        targetType: 'contact',
        targetId: '2',
        ownerUserId: 2,
        ownerName: 'Bob',
        title: 'bob',
        createdAt: Date.now(),
      })
      await flushPromises()
      expect(wrapper.text()).toContain('Bob 已解除协作联系人关系')
      expect(wrapper.find('.sn-view-btn').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })
})
