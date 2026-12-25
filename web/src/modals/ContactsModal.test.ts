// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import ContactsModal from './ContactsModal.vue'

const apiGetMock = vi.fn()
const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: any[]) => apiGetMock(...args),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn(),
}))

describe('ContactsModal', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    apiGetMock.mockReset().mockResolvedValue({})
    dispatchCommandMock.mockReset()
    const auth = useAuthStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice',
      skillsRoot: '/home/alice/.skills',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
  })

  it('shows calm empty state and submits contact request with privacy-preserving feedback', async () => {
    dispatchCommandMock.mockResolvedValueOnce({ ok: true, submitted: true })
    const wrapper = mount(ContactsModal)
    try {
      await flushPromises()
      expect(apiGetMock).toHaveBeenCalledWith('/api/family/members')
      expect(wrapper.text()).toContain('暂无联系人')

      await wrapper.get('.cm-username-input').setValue('  bob  ')
      await wrapper.get('.cm-note-input').setValue('一起协作项目')
      await wrapper.get('form').trigger('submit')
      await flushPromises()

      expect(dispatchCommandMock).toHaveBeenCalledWith('contact.request', {
        username: 'bob',
        note: '一起协作项目',
      })
      expect(wrapper.text()).toContain('申请已发送，对方同意后即可互相共享')
      expect((wrapper.get('.cm-username-input').element as HTMLInputElement).value).toBe('')
      expect((wrapper.get('.cm-note-input').element as HTMLInputElement).value).toBe('')
    } finally {
      wrapper.unmount()
    }
  })

  it('displays autoAccepted and alreadyContact feedback clearly', async () => {
    dispatchCommandMock
      .mockResolvedValueOnce({
        ok: true,
        autoAccepted: true,
        contact: { id: 2, username: 'bob', displayName: 'Bob', role: 'user' },
      })
      .mockResolvedValueOnce({
        ok: true,
        alreadyContact: true,
        contact: { id: 2, username: 'bob', displayName: 'Bob', role: 'user' },
      })

    const wrapper = mount(ContactsModal)
    try {
      await flushPromises()
      await wrapper.get('.cm-username-input').setValue('bob')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(wrapper.text()).toContain('对方也已向你发起申请，已自动成为联系人')
      expect(wrapper.text()).toContain('@bob')

      await wrapper.get('.cm-username-input').setValue('bob')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(wrapper.text()).toContain('你们已是协作联系人')
    } finally {
      wrapper.unmount()
    }
  })

  it('accepts and rejects incoming pending requests', async () => {
    const studio = useStudioStore()
    studio.incomingContactRequests = [
      { userId: 2, username: 'bob', displayName: 'Bob', note: '我是 Bob', createdAt: '2026-01-01T00:00:00Z' },
      { userId: 3, username: 'carol', displayName: 'Carol', note: '', createdAt: '2026-01-01T00:01:00Z' },
    ]
    dispatchCommandMock
      .mockResolvedValueOnce({
        ok: true,
        contact: { id: 2, username: 'bob', displayName: 'Bob', role: 'user' },
        contacts: [{ id: 2, username: 'bob', displayName: 'Bob', role: 'user' }],
        incomingRequests: [
          { userId: 3, username: 'carol', displayName: 'Carol', note: '', createdAt: '2026-01-01T00:01:00Z' },
        ],
      })
      .mockResolvedValueOnce({
        ok: true,
        incomingRequests: [],
      })

    const wrapper = mount(ContactsModal)
    try {
      await flushPromises()
      expect(wrapper.text()).toContain('待处理申请')
      expect(wrapper.text()).toContain('我是 Bob')

      await wrapper.findAll('.cm-accept-btn')[0].trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('contact.accept', { userId: 2 })
      expect(studio.familyMembers).toHaveLength(1)
      expect(studio.incomingContactRequests).toHaveLength(1)

      await wrapper.get('.cm-reject-btn').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('contact.reject', { userId: 3 })
      expect(studio.incomingContactRequests).toHaveLength(0)
    } finally {
      wrapper.unmount()
    }
  })

  it('requires two-step confirmation before removing a contact and closes on Escape', async () => {
    const studio = useStudioStore()
    studio.familyMembers = [
      { id: 2, username: 'bob', displayName: 'Bob', role: 'user' },
    ]
    dispatchCommandMock.mockResolvedValueOnce({ ok: true, contacts: [], revokedCount: 3 })

    const wrapper = mount(ContactsModal, { attachTo: document.body })
    try {
      await flushPromises()
      const removeBtn = wrapper.get('.cm-remove-btn')
      expect(removeBtn.text()).toContain('解除')

      // First click arms confirmation without calling backend
      await removeBtn.trigger('click')
      expect(dispatchCommandMock).not.toHaveBeenCalled()
      expect(wrapper.get('.cm-remove-btn').text()).toContain('确认解除（将收回共享）')

      // Second click executes contact.remove
      await wrapper.get('.cm-remove-btn').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('contact.remove', { userId: 2 })
      expect(studio.familyMembers).toHaveLength(0)
      expect(wrapper.text()).toContain('已解除联系人关系，并收回 3 项共享')

      // Escape closes modal cleanly
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      expect(wrapper.emitted('close')).toHaveLength(1)
    } finally {
      wrapper.unmount()
    }
  })

  it('prevents premature form submission on IME-composing Enter and submits cleanly on normal Enter', async () => {
    dispatchCommandMock.mockResolvedValue({ ok: true, submitted: true })
    const wrapper = mount(ContactsModal, { attachTo: document.body })
    try {
      await flushPromises()
      const userInput = wrapper.get('.cm-username-input')
      const noteInput = wrapper.get('.cm-note-input')
      await userInput.setValue('bob')
      await noteInput.setValue('一起整理周末出行')

      // 1. Active IME composition Enter must preventDefault (blocking native form submit) and not dispatch
      const imeEvent = new KeyboardEvent('keydown', {
        key: 'Enter',
        isComposing: true,
        bubbles: true,
        cancelable: true,
      })
      noteInput.element.dispatchEvent(imeEvent)
      await flushPromises()
      expect(imeEvent.defaultPrevented).toBe(true)
      expect(dispatchCommandMock).not.toHaveBeenCalled()

      // 2. Post-compositionend grace window Enter (WebKit/fcitx) must also preventDefault and not dispatch
      noteInput.element.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
      noteInput.element.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true }))
      const postEndEnter = new KeyboardEvent('keydown', {
        key: 'Enter',
        bubbles: true,
        cancelable: true,
      })
      noteInput.element.dispatchEvent(postEndEnter)
      await flushPromises()
      expect(postEndEnter.defaultPrevented).toBe(true)
      expect(dispatchCommandMock).not.toHaveBeenCalled()

      // 3. Normal non-IME Enter submits once with preventDefault
      const normalEnter = new KeyboardEvent('keydown', {
        key: 'Enter',
        bubbles: true,
        cancelable: true,
      })
      userInput.element.dispatchEvent(normalEnter)
      await flushPromises()
      expect(normalEnter.defaultPrevented).toBe(true)
      expect(dispatchCommandMock).toHaveBeenCalledTimes(1)
      expect(dispatchCommandMock).toHaveBeenCalledWith('contact.request', {
        username: 'bob',
        note: '一起整理周末出行',
      })
    } finally {
      wrapper.unmount()
    }
  })
})
