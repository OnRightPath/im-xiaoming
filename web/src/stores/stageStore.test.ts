import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useStageStore } from './stageStore'

describe('stageStore (Hub-and-Spokes + 1.B Auto-Slide Approval)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('reveals mobile drafts over pinned chat without resolving pending approvals', () => {
    const stage = useStageStore()
    stage.openCanvas('files')
    stage.toggleCompanion()
    stage.syncBlockingApprovals(1)
    expect(stage.companionOpen).toBe(true)
    stage.openScratch(true)
    stage.openScratch(true)
    expect(stage.activeSpoke).toBe('scratch')
    expect(stage.companionOpen).toBe(false)
    expect(stage.pendingApprovalCount).toBe(1)
    stage.syncBlockingApprovals(0)
    stage.syncBlockingApprovals(1)
    expect(stage.companionOpen).toBe(true)
  })

  it('starts in Dialogue Hero mode and opens Canvas spoke with companion collapsed', () => {
    const stage = useStageStore()
    expect(stage.activeSpoke).toBe('none')
    expect(stage.spokeOpen).toBe(false)
    expect(stage.companionOpen).toBe(false)

    stage.openCanvas('files')
    expect(stage.activeSpoke).toBe('canvas')
    expect(stage.spokeOpen).toBe(true)
    expect(stage.companionOpen).toBe(false)
  })

  it('automatically slides Dialogue companion open on blocking approval and retracts when resolved (1.B)', () => {
    const stage = useStageStore()
    stage.openCanvas('files')
    expect(stage.companionOpen).toBe(false)

    stage.syncBlockingApprovals(1)
    expect(stage.autoSlideApproval).toBe(true)
    expect(stage.companionOpen).toBe(true)

    stage.syncBlockingApprovals(0)
    expect(stage.autoSlideApproval).toBe(false)
    expect(stage.companionOpen).toBe(false)
  })

  it('keeps Dialogue companion open if user manually pinned it before approval resolved', () => {
    const stage = useStageStore()
    stage.openWhiteboard({ quote: 'test' })
    stage.toggleCompanion()
    expect(stage.dialoguePinned).toBe(true)

    stage.syncBlockingApprovals(1)
    stage.syncBlockingApprovals(0)
    expect(stage.companionOpen).toBe(true)
  })

  it('closes only the scratch spoke via closeScratch and leaves canvas/whiteboard open', () => {
    const stage = useStageStore()

    stage.openScratch()
    expect(stage.activeSpoke).toBe('scratch')
    stage.closeScratch()
    expect(stage.activeSpoke).toBe('none')

    stage.openCanvas('files')
    stage.closeScratch()
    expect(stage.activeSpoke).toBe('canvas')

    stage.openWhiteboard({ quote: 'keep open' })
    stage.closeScratch()
    expect(stage.activeSpoke).toBe('whiteboard')
  })

  it('closes only the whiteboard spoke via closeWhiteboard and leaves canvas/scratch open', () => {
    const stage = useStageStore()

    stage.openWhiteboard({ quote: 'close me' })
    expect(stage.activeSpoke).toBe('whiteboard')
    stage.closeWhiteboard()
    expect(stage.activeSpoke).toBe('none')

    stage.openCanvas('files')
    stage.closeWhiteboard()
    expect(stage.activeSpoke).toBe('canvas')

    stage.openScratch()
    stage.closeWhiteboard()
    expect(stage.activeSpoke).toBe('scratch')
  })

  it('collapses pinned companion overlay when opening schedule on compact desktop viewports (<= 960px)', () => {
    const origWidth = window.innerWidth
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 900 })
    try {
      const stage = useStageStore()
      stage.openCanvas('files')
      stage.toggleCompanion()
      expect(stage.dialoguePinned).toBe(true)
      expect(stage.companionOpen).toBe(true)

      stage.openSchedule(undefined, false)
      expect(stage.activeSpoke).toBe('schedule')
      expect(stage.dialoguePinned).toBe(false)
      expect(stage.companionOpen).toBe(false)
    } finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: origWidth })
    }
  })
})
