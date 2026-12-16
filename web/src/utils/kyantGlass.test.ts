// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'
import {
  circleMap,
  computeKyantDispersionFactor,
  computeKyantHighlightIntensity,
  computeKyantRefractionVector,
  gradSdRoundedRect,
  installKyantGlassEngine,
  KYANT_PRESETS,
  resolvePresetForElement,
  sdRoundedRect,
  teardownKyantGlassEngine,
} from './kyantGlass'

describe('Kyant Liquid Glass SDF optical math & engine', () => {
  afterEach(() => {
    teardownKyantGlassEngine()
    document.body.innerHTML = ''
  })

  it('computes exact rounded-rect SDF matching Kyant Shaders.kt', () => {
    // Center of 200x100 rect (hx=100, hy=50, r=20): sd = -50
    expect(sdRoundedRect(0, 0, 100, 50, 20)).toBeCloseTo(-50, 5)
    // On top/bottom straight border: sd = 0
    expect(sdRoundedRect(0, -50, 100, 50, 20)).toBeCloseTo(0, 5)
    // On right straight border: sd = 0
    expect(sdRoundedRect(100, 0, 100, 50, 20)).toBeCloseTo(0, 5)
    // Exact corner outside the rounded arc: distance = (sqrt(2) - 1) * r
    expect(sdRoundedRect(100, 50, 100, 50, 20)).toBeCloseTo((Math.SQRT2 - 1) * 20, 4)
  })

  it('computes quarter-circle meniscus profile circleMap(x) = 1 - sqrt(1 - x^2)', () => {
    expect(circleMap(0)).toBeCloseTo(0, 6)
    expect(circleMap(1)).toBeCloseTo(1, 6)
    expect(circleMap(0.6)).toBeCloseTo(0.2, 6)
  })

  it('keeps flat interior undistorted and pulls meniscus bezel inward along SDF normal', () => {
    // Deep inside (-sd = 50 >= refractionHeight = 16): zero refraction
    const [cx, cy] = computeKyantRefractionVector(0, 0, 100, 50, 20, 16, 0.2)
    expect(cx).toBe(0)
    expect(cy).toBe(0)

    // Near left rim (x = -96, sd = -4 < 16): outward normal is (-1, 0), so inward pull is +x
    const [lx, ly] = computeKyantRefractionVector(-96, 0, 100, 50, 20, 16, 0)
    expect(lx).toBeGreaterThan(0.1)
    expect(Math.abs(ly)).toBeLessThan(1e-4)

    // Near right rim (x = +96): symmetric inward pull is -x
    const [rx, ry] = computeKyantRefractionVector(96, 0, 100, 50, 20, 16, 0)
    expect(rx).toBeCloseTo(-lx, 4)
    expect(Math.abs(ry)).toBeLessThan(1e-4)
  })

  it('modulates chromatic dispersion strictly in the 4 curved quadrants (0 on axes)', () => {
    expect(computeKyantDispersionFactor(0, 40, 100, 50, 0.5)).toBe(0)
    expect(computeKyantDispersionFactor(80, 0, 100, 50, 0.5)).toBe(0)
    // Opposing diagonal corners share sign; adjacent corners invert sign
    const tl = computeKyantDispersionFactor(-90, -45, 100, 50, 0.5)
    const br = computeKyantDispersionFactor(90, 45, 100, 50, 0.5)
    const tr = computeKyantDispersionFactor(90, -45, 100, 50, 0.5)
    expect(tl).toBeGreaterThan(0)
    expect(br).toBeCloseTo(tl, 6)
    expect(tr).toBeCloseTo(-tl, 6)
  })

  it('computes Kyant 45° SDF highlight peaking at top-left & bottom-right corners and vanishing at orthogonal corners', () => {
    const gradTL = gradSdRoundedRect(-90, -40, 100, 50, 20)
    expect(gradTL[0]).toBeLessThan(0)
    expect(gradTL[1]).toBeLessThan(0)

    const tl = computeKyantHighlightIntensity(-95, -45, 100, 50, 20, 45, 1)
    const br = computeKyantHighlightIntensity(95, 45, 100, 50, 20, 45, 1)
    const tr = computeKyantHighlightIntensity(95, -45, 100, 50, 20, 45, 1)
    const bl = computeKyantHighlightIntensity(-95, 45, 100, 50, 20, 45, 1)

    expect(tl).toBeGreaterThan(0.9)
    expect(br).toBeGreaterThan(0.9)
    expect(tr).toBeLessThan(0.1)
    expect(bl).toBeLessThan(0.1)
  })

  it('resolves presets from explicit data attribute and standard im 小明 glass selectors', () => {
    const composer = document.createElement('div')
    composer.className = 'composer-card'
    expect(resolvePresetForElement(composer)).toBe('island')

    const thumb = document.createElement('span')
    thumb.className = 'glass-switch-thumb'
    expect(resolvePresetForElement(thumb)).toBe('thumb')

    const topIsland = document.createElement('div')
    topIsland.className = 'top-glass-island top-context-island'
    expect(resolvePresetForElement(topIsland)).toBe('topbar')

    const queueStrip = document.createElement('div')
    queueStrip.className = 'queue-strip'
    expect(resolvePresetForElement(queueStrip)).toBe('pill')

    const queuePanel = document.createElement('div')
    queuePanel.className = 'queue-panel'
    expect(resolvePresetForElement(queuePanel)).toBe('pill')

    // Small circular orbs & scrolling timeline bubbles stay off SVG displacement for 120Hz budget
    const topOrb = document.createElement('button')
    topOrb.className = 'bar-pill-icon top-glass-orb'
    expect(resolvePresetForElement(topOrb)).toBeNull()

    const userBubble = document.createElement('div')
    userBubble.className = 'msg-card user-bubble'
    expect(resolvePresetForElement(userBubble)).toBeNull()

    const loginCard = document.createElement('div')
    loginCard.className = 'login-card'
    expect(resolvePresetForElement(loginCard)).toBe('login')
    expect(KYANT_PRESETS.login.chromaticAberration).toBeGreaterThan(0)
    // Route A: 2 hero workspace lenses carry full 4-corner chromatic dispersion; popovers stay single-pass
    expect(KYANT_PRESETS.topbar.chromaticAberration).toBeGreaterThan(0)
    expect(KYANT_PRESETS.island.chromaticAberration).toBeGreaterThan(0)
    expect(KYANT_PRESETS.popover.chromaticAberration).toBe(0)

    const custom = document.createElement('div')
    custom.setAttribute('data-kyant-glass', 'pill')
    expect(resolvePresetForElement(custom)).toBe('pill')
    expect(KYANT_PRESETS.pill.vibrancy).toBeGreaterThanOrEqual(1.5)
    expect(KYANT_PRESETS.topbar.refractionHeight).toBeLessThanOrEqual(16)
  })

  it('gracefully installs in non-Blink/jsdom environments with CSS fallback mode', () => {
    installKyantGlassEngine()
    expect(document.documentElement.getAttribute('data-kyant-glass-engine')).toBe('active')
    expect(document.documentElement.getAttribute('data-kyant-refract')).toBe('css')
  })

  it('keeps CSS glass fallbacks and attaches the composer when a queue lens fails', () => {
    const origUa = Object.getOwnPropertyDescriptor(navigator, 'userAgent')
    const origCss = (globalThis as Record<string, unknown>).CSS
    const origGetCtx = HTMLCanvasElement.prototype.getContext
    const origToDataUrl = HTMLCanvasElement.prototype.toDataURL
    const origRaf = window.requestAnimationFrame
    const origCaf = window.cancelAnimationFrame
    const origObserver = globalThis.ResizeObserver
    let rafQueue: FrameRequestCallback[] = []
    let failNextMap = true

    try {
      Object.defineProperty(navigator, 'userAgent', {
        value: 'Mozilla/5.0 Chrome/135.0.0.0 Safari/537.36',
        configurable: true,
      })
      ;(globalThis as Record<string, unknown>).CSS = { supports: () => true }
      HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, kind: string) {
        if (kind !== '2d') return null
        return {
          createImageData: (w: number, h: number) => {
            if (failNextMap) {
              failNextMap = false
              throw new Error('map allocation failed')
            }
            return { width: w, height: h, data: new Uint8ClampedArray(w * h * 4) }
          },
          putImageData: () => {},
        } as unknown as CanvasRenderingContext2D
      } as typeof HTMLCanvasElement.prototype.getContext
      HTMLCanvasElement.prototype.toDataURL = () => 'data:image/png;base64,TEST'
      window.requestAnimationFrame = (cb) => {
        rafQueue.push(cb)
        return rafQueue.length
      }
      window.cancelAnimationFrame = () => {}
      globalThis.ResizeObserver = class {
        observe() {}
        unobserve() {}
        disconnect() {}
      }

      const queue = document.createElement('div')
      queue.className = 'queue-strip'
      queue.style.borderTopLeftRadius = '22px'
      Object.defineProperty(queue, 'offsetWidth', { value: 640, configurable: true })
      Object.defineProperty(queue, 'offsetHeight', { value: 44, configurable: true })
      document.body.appendChild(queue)

      const composer = document.createElement('div')
      composer.className = 'composer-card'
      composer.style.borderTopLeftRadius = '20px'
      Object.defineProperty(composer, 'offsetWidth', { value: 640, configurable: true })
      Object.defineProperty(composer, 'offsetHeight', { value: 96, configurable: true })
      document.body.appendChild(composer)

      installKyantGlassEngine()
      while (rafQueue.length) {
        const callbacks = rafQueue
        rafQueue = []
        callbacks.forEach((callback) => callback(0))
      }

      expect(queue.getAttribute('data-kyant-filter')).toBeNull()
      expect(queue.style.getPropertyValue('--kyant-lens-filter')).toBe('')
      expect(composer.getAttribute('data-kyant-filter')).toMatch(/^kyant-f-\d+$/)
      expect(composer.style.getPropertyValue('--kyant-lens-filter')).toContain('url(#kyant-f-')
    } finally {
      teardownKyantGlassEngine()
      if (origUa) Object.defineProperty(navigator, 'userAgent', origUa)
      ;(globalThis as Record<string, unknown>).CSS = origCss
      HTMLCanvasElement.prototype.getContext = origGetCtx
      HTMLCanvasElement.prototype.toDataURL = origToDataUrl
      window.requestAnimationFrame = origRaf
      window.cancelAnimationFrame = origCaf
      globalThis.ResizeObserver = origObserver
    }
  })

  it('bakes pixel-exact 4-way symmetric 3-channel SDF maps in Blink mode and skips unpressed switch thumbs', async () => {
    const origUa = Object.getOwnPropertyDescriptor(navigator, 'userAgent')
    const origVendor = Object.getOwnPropertyDescriptor(navigator, 'vendor')
    const origCss = (globalThis as Record<string, unknown>).CSS
    const origGetCtx = HTMLCanvasElement.prototype.getContext
    const origToDataUrl = HTMLCanvasElement.prototype.toDataURL
    const origRaf = window.requestAnimationFrame
    const origCaf = window.cancelAnimationFrame
    const origObserver = globalThis.ResizeObserver
    let reportSize!: ResizeObserverCallback

    const captured: Array<{ w: number; h: number; data: Uint8ClampedArray }> = []
    const ctxMap = new WeakMap<HTMLCanvasElement, { getLast: () => Uint8ClampedArray | null }>()
    let rafQueue: FrameRequestCallback[] = []

    try {
      Object.defineProperty(navigator, 'userAgent', {
        value: 'Mozilla/5.0 Chrome/135.0.0.0 Safari/537.36',
        configurable: true,
      })
      Object.defineProperty(navigator, 'vendor', {
        value: 'Google Inc.',
        configurable: true,
      })
      ;(globalThis as Record<string, unknown>).CSS = { supports: () => true }

      HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, kind: string) {
        if (kind !== '2d') return null
        let last: Uint8ClampedArray | null = null
        ctxMap.set(this, { getLast: () => last })
        return {
          createImageData: (w: number, h: number) => ({
            width: w,
            height: h,
            data: new Uint8ClampedArray(w * h * 4),
          }),
          putImageData: (img: ImageData) => {
            last = new Uint8ClampedArray(img.data)
          },
        } as unknown as CanvasRenderingContext2D
      } as typeof HTMLCanvasElement.prototype.getContext

      HTMLCanvasElement.prototype.toDataURL = function (this: HTMLCanvasElement) {
        const last = ctxMap.get(this)?.getLast()
        if (last) captured.push({ w: this.width, h: this.height, data: last })
        return `data:image/png;base64,TEST${captured.length}`
      }

      window.requestAnimationFrame = (cb) => {
        rafQueue.push(cb)
        return rafQueue.length
      }
      window.cancelAnimationFrame = () => {}

      const unobserved: Element[] = []
      globalThis.ResizeObserver = class {
        constructor(callback: ResizeObserverCallback) { reportSize = callback }
        observe() {}
        unobserve(target: Element) { unobserved.push(target) }
        disconnect() {}
      }

      // Unpressed switch thumb must NOT trigger filter creation
      const idleThumb = document.createElement('span')
      idleThumb.className = 'glass-switch-thumb'
      Object.defineProperty(idleThumb, 'offsetWidth', { value: 26, configurable: true })
      Object.defineProperty(idleThumb, 'offsetHeight', { value: 18, configurable: true })
      document.body.appendChild(idleThumb)

      // Composer island with odd height ratio (128x19 map) verifies exact 4-way symmetry
      const composer = document.createElement('div')
      composer.className = 'composer-card'
      composer.style.borderTopLeftRadius = '22px'
      Object.defineProperty(composer, 'offsetWidth', { value: 640, configurable: true })
      Object.defineProperty(composer, 'offsetHeight', { value: 96, configurable: true })
      document.body.appendChild(composer)

      installKyantGlassEngine()
      while (rafQueue.length) {
        const q = rafQueue
        rafQueue = []
        q.forEach((fn) => fn(0))
      }

      expect(document.documentElement.getAttribute('data-kyant-refract')).toBe('svg')
      expect(idleThumb.getAttribute('data-kyant-filter')).toBeNull()
      expect(composer.getAttribute('data-kyant-filter')).toMatch(/^kyant-f-\d+$/)
      expect(captured).toHaveLength(3) // G, R, B

      const filter = document.getElementById(composer.dataset.kyantFilter!)!
      reportSize([{
        target: composer, borderBoxSize: [{ inlineSize: 633, blockSize: 351 }],
      } as unknown as ResizeObserverEntry], {} as ResizeObserver)
      expect(filter.querySelectorAll('feImage')).toHaveLength(3)
      for (const el of [filter, ...filter.querySelectorAll('feImage')]) {
        expect(el.getAttribute('width')).toBe('633')
        expect(el.getAttribute('height')).toBe('351')
      }
      expect(captured).toHaveLength(3)

      // Explicit opt-in glass popover flushes synchronously on MutationObserver delivery,
      // while transient menus (.popover-menu / .ws-menu / .composer-frosted-pop) stay on
      // synchronous native GPU CSS backdrop-filter so opening never flashes while feImage decodes.
      const optInPopover = document.createElement('div')
      optInPopover.className = 'popover-menu'
      optInPopover.setAttribute('data-kyant-glass', 'popover')
      optInPopover.style.borderTopLeftRadius = '12px'
      Object.defineProperty(optInPopover, 'offsetWidth', { value: 244, configurable: true })
      Object.defineProperty(optInPopover, 'offsetHeight', { value: 360, configurable: true })
      document.body.appendChild(optInPopover)

      const workspaceMenu = document.createElement('div')
      workspaceMenu.className = 'popover-menu ws-menu'
      workspaceMenu.style.borderTopLeftRadius = '12px'
      Object.defineProperty(workspaceMenu, 'offsetWidth', { value: 244, configurable: true })
      Object.defineProperty(workspaceMenu, 'offsetHeight', { value: 360, configurable: true })
      document.body.appendChild(workspaceMenu)

      await Promise.resolve()
      expect(optInPopover.getAttribute('data-kyant-filter')).toMatch(/^kyant-f-\d+$/)
      expect(optInPopover.style.getPropertyValue('--kyant-lens-filter')).toContain('blur(15px)')
      expect(workspaceMenu.getAttribute('data-kyant-filter')).toBeNull()

      // Queue strip & expanded queue panel receive live single-pass meniscus refraction
      // and stretch their filter viewport cleanly while resizing without immediate rebakes.
      const queueStrip = document.createElement('div')
      queueStrip.className = 'queue-strip'
      queueStrip.style.borderTopLeftRadius = '999px'
      Object.defineProperty(queueStrip, 'offsetWidth', { value: 640, configurable: true })
      Object.defineProperty(queueStrip, 'offsetHeight', { value: 42, configurable: true })
      document.body.appendChild(queueStrip)

      const queuePanel = document.createElement('div')
      queuePanel.className = 'queue-panel'
      queuePanel.style.borderTopLeftRadius = '20px'
      Object.defineProperty(queuePanel, 'offsetWidth', { value: 640, configurable: true })
      Object.defineProperty(queuePanel, 'offsetHeight', { value: 120, configurable: true })
      document.body.appendChild(queuePanel)

      await Promise.resolve()
      expect(queueStrip.getAttribute('data-kyant-filter')).toMatch(/^kyant-f-\d+$/)
      expect(queuePanel.getAttribute('data-kyant-filter')).toMatch(/^kyant-f-\d+$/)
      const panelFilter = document.getElementById(queuePanel.dataset.kyantFilter!)!
      const bakedBeforeResize = captured.length
      reportSize([{
        target: queuePanel, borderBoxSize: [{ inlineSize: 640, blockSize: 184 }],
      } as unknown as ResizeObserverEntry], {} as ResizeObserver)
      expect(panelFilter.querySelectorAll('feImage')).toHaveLength(1)
      for (const el of [panelFilter, ...panelFilter.querySelectorAll('feImage')]) {
        expect(el.getAttribute('width')).toBe('640')
        expect(el.getAttribute('height')).toBe('184')
      }
      expect(captured).toHaveLength(bakedBeforeResize)

      // An unmeasured child has no data-kyant-filter yet. Removing its
      // parent must still release it and allow observation after remount.
      const parent = document.createElement('div')
      const hidden = document.createElement('div')
      hidden.className = 'composer-card'
      parent.appendChild(hidden)
      document.body.appendChild(parent)
      await Promise.resolve()
      parent.remove()
      await Promise.resolve()
      expect(unobserved.filter(el => el === hidden)).toHaveLength(1)

      const spec = KYANT_PRESETS.island
      const { w: mapW, h: mapH } = captured[0]
      const qW = 640
      const qH = 96
      const qR = 22
      const hx = qW / 2
      const hy = qH / 2
      const refrH = Math.min(spec.refractionHeight, Math.min(hx, hy) * 0.85)
      const clampByte = (v: number) => (v <= 0 ? 0 : v >= 255 ? 255 : Math.round(v))

      const signs = [0, 1, -1]
      for (let c = 0; c < 3; c++) {
        const sign = signs[c]
        const got = captured[c].data
        for (let py = 0; py < mapH; py++) {
          const cy = ((py + 0.5) / mapH) * qH - hy
          for (let px = 0; px < mapW; px++) {
            const cx = ((px + 0.5) / mapW) * qW - hx
            let [dx, dy] = computeKyantRefractionVector(cx, cy, hx, hy, qR, refrH, spec.depthEffect)
            if (sign !== 0 && spec.chromaticAberration > 0 && (dx !== 0 || dy !== 0)) {
              const factor = 1 + sign * computeKyantDispersionFactor(cx, cy, hx, hy, spec.chromaticAberration)
              dx *= factor
              dy *= factor
            }
            const i = (py * mapW + px) * 4
            expect(got[i]).toBe(clampByte(128 + dx * 126))
            expect(got[i + 1]).toBe(clampByte(128 + dy * 126))
            expect(got[i + 2]).toBe(128)
            expect(got[i + 3]).toBe(255)
          }
        }
      }
    } finally {
      teardownKyantGlassEngine()
      if (origUa) Object.defineProperty(navigator, 'userAgent', origUa)
      if (origVendor) Object.defineProperty(navigator, 'vendor', origVendor)
      ;(globalThis as Record<string, unknown>).CSS = origCss
      HTMLCanvasElement.prototype.getContext = origGetCtx
      HTMLCanvasElement.prototype.toDataURL = origToDataUrl
      window.requestAnimationFrame = origRaf
      window.cancelAnimationFrame = origCaf
      globalThis.ResizeObserver = origObserver
    }
  })

  it('wires ComposerQueueDock into the full Kyant liquid glass rim, bevel, and still-mode contract', async () => {
    const fsMod: any = await import(/* @vite-ignore */ `${'node:'}fs`)
    const urlMod: any = await import(/* @vite-ignore */ `${'node:'}url`)
    const pathMod: any = await import(/* @vite-ignore */ `${'node:'}path`)
    const srcDir = pathMod.resolve(pathMod.dirname(urlMod.fileURLToPath(import.meta.url)), '..')
    const read = (rel: string) => fsMod.readFileSync(pathMod.join(srcDir, rel), 'utf8') as string

    const baseCss = read('styles/base.css')
    const tokensCss = read('styles/tokens.css')
    const stillCss = read('styles/still.css')
    const queueVue = read('thread/ComposerQueueDock.vue')

    expect(baseCss).toContain('.queue-strip::before')
    expect(baseCss).toContain('.queue-panel::before')
    expect(stillCss).toContain('--glass-queue-shadow:')
    expect((tokensCss.match(/--glass-queue-shadow:\s*\n\s*var\(--kyant-inner-shadow-pill\)/g) || []).length).toBe(2)

    // Entrance keyframes must keep opacity at 1 so Chromium SVG & WebKit backdrop-filter stay active on frame 0
    const enterKeyframes = queueVue.match(/@keyframes queueStripEnter\s*\{[\s\S]*?\n\}/)?.[0] || ''
    expect(enterKeyframes).not.toBe('')
    expect(enterKeyframes).not.toContain('opacity:')
  })
})
