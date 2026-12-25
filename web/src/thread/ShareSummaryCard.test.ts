// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useStudioStore } from '@/stores/studio'
import ShareSummaryCard from './ShareSummaryCard.vue'

const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({}),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn(),
}))

describe('ShareSummaryCard', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    dispatchCommandMock.mockReset()
  })

  it('renders generating shimmer, ready highlights, and allows recipient dismiss/reopen', async () => {
    const wrapper = mount(ShareSummaryCard, {
      props: {
        targetType: 'thread',
        targetId: 'th-1',
        ownerUserId: 1,
        ownerName: 'Alice',
        summary: { status: 'generating', summary: '', highlights: [] },
      },
    })
    try {
      expect(wrapper.find('.summary-skeleton').exists()).toBe(true)

      await wrapper.setProps({
        summary: {
          status: 'ready',
          summary: '已敲定周六出发。',
          highlights: ['上午 9 点集合', '自驾 2 小时'],
          updatedAt: '2026-01-02T10:00:00Z',
        },
      })
      expect(wrapper.text()).toContain('已敲定周六出发。')
      expect(wrapper.text()).toContain('上午 9 点集合')

      await wrapper.get('button[aria-label="隐藏速览"]').trigger('click')
      expect(wrapper.find('.summary-reopen-pill').exists()).toBe(true)

      await wrapper.get('.summary-reopen-pill').trigger('click')
      expect(wrapper.find('.share-summary-card').exists()).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })

  it('allows owner to edit and regenerate share summary', async () => {
    dispatchCommandMock
      .mockResolvedValueOnce({
        ok: true,
        summary: { status: 'ready', summary: '手动修订后的摘要', highlights: ['要点 1'], editedByUser: true },
      })
      .mockResolvedValueOnce({
        ok: true,
        summary: { status: 'generating', summary: '', highlights: [] },
      })

    const studio = useStudioStore()
    studio.ownShares.workspaces['ws-1'] = {
      isShared: true,
      canShare: true,
      sharedWith: [],
      summary: { status: 'ready', summary: '原始项目概览', highlights: ['README'] },
    }

    const wrapper = mount(ShareSummaryCard, {
      props: {
        targetType: 'workspace',
        targetId: 'ws-1',
        isOwner: true,
      },
    })
    try {
      await wrapper.get('button[aria-label="编辑摘要"]').trigger('click')
      const textareas = wrapper.findAll('textarea')
      // Empty summary must keep Save disabled even if highlights is non-empty (matches backend requirement)
      await textareas[0].setValue('   ')
      await textareas[1].setValue('仅要点')
      expect((wrapper.get('.btn-primary').element as HTMLButtonElement).disabled).toBe(true)

      await textareas[0].setValue('手动修订后的摘要')
      await textareas[1].setValue('要点 1')
      expect((wrapper.get('.btn-primary').element as HTMLButtonElement).disabled).toBe(false)
      await wrapper.get('.btn-primary').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('share.summary.update', {
        targetType: 'workspace',
        targetId: 'ws-1',
        summary: '手动修订后的摘要',
        highlights: ['要点 1'],
      })

      await wrapper.get('button[aria-label="重新生成摘要"]').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenLastCalledWith('share.summary.regenerate', {
        targetType: 'workspace',
        targetId: 'ws-1',
      })
    } finally {
      wrapper.unmount()
    }
  })
})
