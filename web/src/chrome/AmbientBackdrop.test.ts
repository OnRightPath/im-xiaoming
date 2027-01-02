// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import App from '@/App.vue'
import { useAuthStore, VISUAL_STYLE_KEY } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import AmbientBackdrop from './AmbientBackdrop.vue'
import { computeSwitchWaveTimings, deriveThreadScenePose } from './ambientDirector'

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({ seq: 1, turns: [] }),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: vi.fn().mockResolvedValue({}),
  SeqEventStream: vi.fn(),
}))

vi.mock('@/chrome/WorkspaceShell.vue', async () => ({
  default: (await import('./LeftRail.vue')).default,
}))
vi.mock('@/modals/LoginView.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/FileFullView.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/WhiteboardExplainView.vue', () => ({ default: { template: '<div />' } }))

function mockReducedMotion(matches: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    configurable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: query === '(prefers-reduced-motion: reduce)' ? matches : false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    })),
  })
}

describe('AmbientBackdrop radial conversation-switch wave & secondary resonance', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    mockReducedMotion(false)
    Object.defineProperty(window, 'innerWidth', { writable: true, configurable: true, value: 1440 })
    Object.defineProperty(window, 'innerHeight', { writable: true, configurable: true, value: 900 })
    document.documentElement.setAttribute('data-theme', 'light')
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('stays quiet on boot, then radiates from click origin and fires distance-delayed secondary ripples', async () => {
    const wrapper = mount(AmbientBackdrop, {
      props: { running: false, threadKey: '' },
    })

    // Initial boot hydration: '' -> 'th-1' settles quietly without a switch ripple
    await wrapper.setProps({ threadKey: 'th-1' })
    await nextTick()
    expect(wrapper.classes()).not.toContain('thread-switching')
    expect(wrapper.find('.day-radial-wave').exists()).toBe(false)
    expect(wrapper.attributes('data-thread-variant')).toBe(String(deriveThreadScenePose('th-1').variant))

    const origin = { x: 0.09, y: 0.2, at: 0 }
    const expectedWave = computeSwitchWaveTimings(origin, 1440, 900)

    // Switching 'th-1' -> 'th-2' radiates 360° from clicked coordinates and triggers delayed secondary resonances
    await wrapper.setProps({ threadKey: 'th-2', switchOrigin: origin })
    await nextTick()

    expect(wrapper.classes()).toContain('thread-switching')
    expect(wrapper.attributes('data-switch-origin')).toBe('0.09,0.20')
    const epicenterPoint = document.body.querySelector('.cb-epicenter-point') as HTMLElement | null
    expect(epicenterPoint).not.toBeNull()
    expect(epicenterPoint?.getAttribute('style')).toContain(`left: ${expectedWave.originPxX}px`)
    expect(epicenterPoint?.getAttribute('style')).toContain(`top: ${expectedWave.originPxY}px`)
    expect(wrapper.find('.day-radial-wave').exists()).toBe(true)
    expect(wrapper.find('.night-radial-wave').exists()).toBe(true)

    const sunPulse = wrapper.find('.switch-sun-core-pulse')
    const mtnSheen = wrapper.find('.switch-mtn-sheen')
    const nodeResonance = wrapper.find('.switch-node-resonance')
    expect(sunPulse.exists()).toBe(true)
    expect(mtnSheen.exists()).toBe(true)
    expect(nodeResonance.exists()).toBe(true)
    expect(wrapper.find('.switch-pool-ripple').exists()).toBe(true)
    expect(wrapper.find('.switch-reticle-lock').exists()).toBe(true)
    expect(wrapper.find('.switch-aurora-breath').exists()).toBe(true)

    // Secondary ripples stay delayed until the expanding ring reaches each landmark
    expect(sunPulse.attributes('style')).toContain(`animation-delay: ${expectedWave.sunDelayMs}ms`)
    expect(mtnSheen.attributes('style')).toContain(`animation-delay: ${expectedWave.mountainDelayMs}ms`)
    expect(nodeResonance.attributes('style')).toContain(`animation-delay: ${expectedWave.astrolabeDelayMs}ms`)
    expect(expectedWave.mountainDelayMs).toBeLessThan(expectedWave.sunDelayMs)

    // Cleans up cleanly after the last secondary resonance finishes
    vi.advanceTimersByTime(expectedWave.totalDurationMs + 20)
    await nextTick()
    expect(wrapper.classes()).not.toContain('thread-switching')
    expect(wrapper.find('.day-radial-wave').exists()).toBe(false)
    expect(document.body.querySelector('.cb-switch-epicenter-overlay')).toBeNull()

    wrapper.unmount()
  })

  it('re-centers the radial epicenter and resets timer cleanly on rapid consecutive clicks', async () => {
    const originA = { x: 0.09, y: 0.18, at: 0 }
    const originB = { x: 0.09, y: 0.78, at: 0 }
    const waveA = computeSwitchWaveTimings(originA, 1440, 900)
    const waveB = computeSwitchWaveTimings(originB, 1440, 900)

    const wrapper = mount(AmbientBackdrop, {
      props: { running: false, threadKey: 'th-a', switchOrigin: originA },
    })

    await wrapper.setProps({ threadKey: 'th-b', switchOrigin: originA })
    await nextTick()
    expect(wrapper.attributes('data-switch-origin')).toBe('0.09,0.18')

    // Click another conversation lower down mid-flight
    vi.advanceTimersByTime(Math.floor(waveA.totalDurationMs / 2))
    await wrapper.setProps({ threadKey: 'th-c', switchOrigin: originB })
    await nextTick()
    expect(wrapper.attributes('data-switch-origin')).toBe('0.09,0.78')
    const updatedEpicenter = document.body.querySelector('.cb-epicenter-point') as HTMLElement | null
    expect(updatedEpicenter?.getAttribute('style')).toContain(`top: ${waveB.originPxY}px`)

    // Expiry of first wave must NOT prematurely clear the newer wave
    vi.advanceTimersByTime(Math.floor(waveA.totalDurationMs / 2) + 50)
    await nextTick()
    expect(wrapper.classes()).toContain('thread-switching')

    vi.advanceTimersByTime(waveB.totalDurationMs)
    await nextTick()
    expect(wrapper.classes()).not.toContain('thread-switching')

    wrapper.unmount()
  })

  it('suppresses false finish/ignition ceremonies during thread switch while preserving same-thread ceremonies', async () => {
    const origin = { x: 0.09, y: 0.3, at: 0 }
    const expectedWave = computeSwitchWaveTimings(origin, 1440, 900)
    const wrapper = mount(AmbientBackdrop, {
      props: { running: true, threadKey: 'th-running', switchOrigin: origin },
    })

    // Switching from running -> idle triggers switch ripple, NOT finish glint
    await wrapper.setProps({ running: false, threadKey: 'th-idle', switchOrigin: origin })
    await nextTick()
    expect(wrapper.classes()).toContain('thread-switching')
    expect(wrapper.find('.finish-glint').exists()).toBe(false)

    vi.advanceTimersByTime(expectedWave.totalDurationMs + 20)
    await nextTick()

    // Switching from idle -> running triggers switch ripple, NOT ignition ring
    await wrapper.setProps({ running: true, threadKey: 'th-running-2', switchOrigin: origin })
    await nextTick()
    expect(wrapper.classes()).toContain('thread-switching')
    expect(wrapper.find('.ignition-ring').exists()).toBe(false)

    vi.advanceTimersByTime(expectedWave.totalDurationMs + 20)
    await nextTick()

    // Same-thread completion still plays finish glint
    await wrapper.setProps({ running: false, threadKey: 'th-running-2' })
    await nextTick()
    expect(wrapper.classes()).not.toContain('thread-switching')
    expect(wrapper.find('.finish-glint').exists()).toBe(true)

    // Same-thread start still plays ignition ring
    await wrapper.setProps({ running: true, threadKey: 'th-running-2' })
    await nextTick()
    expect(wrapper.find('.ignition-ring').exists()).toBe(true)

    wrapper.unmount()
  })

  it('respects prefers-reduced-motion by suppressing transient switch ripples', async () => {
    mockReducedMotion(true)
    const wrapper = mount(AmbientBackdrop, {
      props: { running: false, threadKey: 'th-1' },
    })

    await wrapper.setProps({ threadKey: 'th-2', switchOrigin: { x: 0.1, y: 0.25, at: 0 } })
    await nextTick()
    expect(wrapper.classes()).not.toContain('thread-switching')
    expect(wrapper.find('.day-radial-wave').exists()).toBe(false)

    wrapper.unmount()
  })

  it('mounts clean day and night scene layers without overlapping transition state', () => {
    const wrapper = mount(AmbientBackdrop, {
      props: { running: false, threadKey: 'th-1' },
    })

    expect(wrapper.find('.scene.scene-day').exists()).toBe(true)
    expect(wrapper.find('.scene.scene-night').exists()).toBe(true)

    wrapper.unmount()
  })

  it('skips ambient rendering and glass on a still boot and restores them on demand', async () => {
    localStorage.setItem(VISUAL_STYLE_KEY, 'still')
    const pinia = createPinia()
    const auth = useAuthStore(pinia)
    vi.spyOn(auth, 'hydrate').mockResolvedValue()
    const wrapper = mount(App, { global: { plugins: [pinia] } })
    await vi.dynamicImportSettled()
    const root = document.documentElement
    try {
      expect(root.dataset.visualStyle).toBe('still')
      expect(root.dataset.kyantGlassEngine).toBeUndefined()
      expect(wrapper.findComponent(AmbientBackdrop).exists()).toBe(false)
      auth.toggleTheme()
      expect(root.dataset.theme).toBe('dark')
      expect(document.querySelector('.cb-theme-cushion, .cb-theme-twilight')).toBeNull()

      auth.setVisualStyle('flow')
      await nextTick()
      expect(root.dataset.kyantGlassEngine).toBe('active')
      expect(wrapper.findComponent(AmbientBackdrop).exists()).toBe(true)

      localStorage.setItem(VISUAL_STYLE_KEY, 'still')
      window.dispatchEvent(new StorageEvent('storage', { key: VISUAL_STYLE_KEY }))
      await nextTick()
      expect(root.dataset.kyantGlassEngine).toBeUndefined()
      expect(wrapper.findComponent(AmbientBackdrop).exists()).toBe(false)
      expect(root.dataset.theme).toBe('dark')
    } finally {
      wrapper.unmount()
      localStorage.removeItem(VISUAL_STYLE_KEY)
      localStorage.removeItem('imx_theme')
      root.removeAttribute('data-theme-base')
    }
  })

  it('wires App.vue switchOrigin from LeftRail click coordinates so epicenter tracks mouse position', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)

    const auth = useAuthStore()
    vi.spyOn(auth, 'hydrate').mockImplementation(async () => {
      auth.user = {
        id: 1,
        username: 'alice',
        displayName: 'alice',
        role: 'admin',
        disabled: false,
        workspaceRoot: '/tmp',
        skillsRoot: '/tmp',
        allowedAgents: [],
        quotaLimit2h: 0,
        quotaLimitDay: 0,
      }
      auth.ready = true
    })

    const studio = useStudioStore()
    studio.projected.workspaces = [
      { id: 'ws-1', name: '临时', path: '/tmp', createdAt: '2026-12-11T00:00:00Z' },
    ]
    const makeThread = (id: string, title: string, updatedAt: string) => ({
      id,
      workspaceId: 'ws-1',
      kind: 'direct' as const,
      title,
      agentId: 'codex',
      model: '',
      thinkingEffort: 'medium',
      autoApprove: false,
      pinned: false,
      archived: false,
      running: false,
      queue: [],
      updatedAt,
      createdAt: '2026-12-11T08:00:00Z',
    })
    studio.projected.threads = [
      makeThread('th-1', '会话一', '2026-12-11T10:00:00Z'),
      makeThread('th-2', '会话二', '2026-12-11T09:30:00Z'),
      makeThread('th-3', '会话三', '2026-12-11T09:00:00Z'),
    ]
    studio.activeWorkspaceId = 'ws-1'
    studio.activeThreadId = 'th-1'

    const appWrapper = mount(App, {
      global: {
        plugins: [pinia],
      },
    })
    await nextTick()
    await vi.dynamicImportSettled()
    await nextTick()

    const rows = appWrapper.findAll('.session-row')
    expect(rows).toHaveLength(3)

    // Click row 2 near top-left edge (18px, 22px): must NOT fall back to DEFAULT_SWITCH_ORIGIN or clamp away
    await rows[1].trigger('click', { clientX: 18, clientY: 22 })
    await nextTick()

    const epicenter1 = document.body.querySelector('.cb-epicenter-point') as HTMLElement | null
    expect(epicenter1).not.toBeNull()
    expect(epicenter1?.getAttribute('style')).toContain('left: 18px')
    expect(epicenter1?.getAttribute('style')).toContain('top: 22px')
    const anchor1 = appWrapper.find('.switch-radial-anchor')
    expect(anchor1.attributes('style')).toContain('left: 18px')
    expect(anchor1.attributes('style')).toContain('top: 22px')

    // Click row 3 much lower down (144px, 720px): epicenter re-centers to exact mouse click point
    await rows[2].trigger('click', { clientX: 144, clientY: 720 })
    await nextTick()

    const epicenter2 = document.body.querySelector('.cb-epicenter-point') as HTMLElement | null
    expect(epicenter2?.getAttribute('style')).toContain('left: 144px')
    expect(epicenter2?.getAttribute('style')).toContain('top: 720px')
    const anchor2 = appWrapper.find('.switch-radial-anchor')
    expect(anchor2.attributes('style')).toContain('left: 144px')
    expect(anchor2.attributes('style')).toContain('top: 720px')

    appWrapper.unmount()
  })

  it('pauses background animations while typing in text inputs and resumes after idle or focusout', async () => {
    const wrapper = mount(AmbientBackdrop, {
      props: { running: false, threadKey: 'th-typing' },
    })
    const input = document.createElement('textarea')
    const outside = document.createElement('button')
    document.body.append(input, outside)
    try {
      expect(wrapper.classes()).not.toContain('typing-paused')

      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'a', bubbles: true }))
      await nextTick()
      expect(wrapper.classes()).toContain('typing-paused')

      vi.advanceTimersByTime(600)
      input.dispatchEvent(new Event('input', { bubbles: true }))
      await nextTick()
      expect(wrapper.classes()).toContain('typing-paused')

      vi.advanceTimersByTime(600)
      await nextTick()
      expect(wrapper.classes()).toContain('typing-paused')

      vi.advanceTimersByTime(450)
      await nextTick()
      expect(wrapper.classes()).not.toContain('typing-paused')

      input.dispatchEvent(new Event('compositionstart', { bubbles: true }))
      await nextTick()
      expect(wrapper.classes()).toContain('typing-paused')

      input.dispatchEvent(new FocusEvent('focusout', { relatedTarget: outside, bubbles: true }))
      await nextTick()
      expect(wrapper.classes()).not.toContain('typing-paused')
    } finally {
      wrapper.unmount()
      input.remove()
      outside.remove()
    }
  })

  it('keeps bottom-left night aurora bounded and static on mobile/touch to prevent GPU flicker', async () => {
    const fsMod: any = await import(/* @vite-ignore */ `${'node:'}fs`)
    const urlMod: any = await import(/* @vite-ignore */ `${'node:'}url`)
    const pathMod: any = await import(/* @vite-ignore */ `${'node:'}path`)
    const srcDir = pathMod.resolve(pathMod.dirname(urlMod.fileURLToPath(import.meta.url)), '..')
    const nightCss = fsMod.readFileSync(pathMod.join(srcDir, 'chrome/ambient/night.css'), 'utf8') as string
    const ambientCss = fsMod.readFileSync(pathMod.join(srcDir, 'styles/ambient.css'), 'utf8') as string

    expect(ambientCss).not.toMatch(/\.night-aurora-svg\s*\{[^}]*overflow:\s*visible/)
    expect(ambientCss).not.toMatch(/\.night-aurora-wave-a\s+\.(?:idle|run)-layer\s*\{[^}]*stroke:\s*url\(/)
    expect(nightCss).toMatch(/\.night-aurora-svg\s*\{[^}]*overflow:\s*hidden/)
    expect(nightCss).not.toMatch(/@keyframes\s+(?:auroraSway[AB]|switchAuroraBreath)\s*\{[^}]*scaleY\(/)
    expect(nightCss).toMatch(
      /@media\s*\(max-width:\s*768px\),\s*\(hover:\s*none\)\s*and\s*\(pointer:\s*coarse\)\s*\{[\s\S]*?\.night-aurora-wave-a[\s\S]*?\.night-aurora-wave-b[\s\S]*?animation:\s*none;/,
    )
  })
})
