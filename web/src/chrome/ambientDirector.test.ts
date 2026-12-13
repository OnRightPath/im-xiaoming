// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest'
import {
  DAY_BL_MELT_DROPS,
  DAY_BR_CASCADE_DROPS,
  DAY_BR_RIVER_SPARKLES,
  DEFAULT_SWITCH_ORIGIN,
  NEUTRAL_THREAD_SCENE_POSE,
  ORBIT_CX,
  ORBIT_CY,
  ORBIT_INNER_R,
  ORBIT_TICK_R,
  THREAD_SCENE_VARIANT_COUNT,
  buildAstrolabeTicks,
  buildConstellations,
  buildOrbitArcPath,
  computeSwitchWaveTimings,
  createDayRiverVisitor,
  createDaySkySeagulls,
  createDayVisitor,
  createMeteorBurst,
  createNightSatellite,
  deriveThreadScenePose,
  pickDistinctIndex,
  polarPoint,
  rampPlaybackRate,
  resolveThreadSwitchDirection,
} from './ambientDirector'

describe('ambientDirector', () => {
  it('defines bottom-left massif snowmelt rivulets, bottom-right cascades, and river sparkles', () => {
    expect(DAY_BL_MELT_DROPS.length).toBeGreaterThanOrEqual(4)
    expect(DAY_BR_CASCADE_DROPS.length).toBeGreaterThanOrEqual(4)
    expect(DAY_BR_RIVER_SPARKLES.length).toBeGreaterThanOrEqual(8)

    for (const drop of [...DAY_BL_MELT_DROPS, ...DAY_BR_CASCADE_DROPS]) {
      expect(drop.length).toBeGreaterThan(10)
      expect(drop.durationSec).toBeGreaterThan(0.8)
    }
    for (const sp of DAY_BR_RIVER_SPARKLES) {
      expect(sp.width).toBeGreaterThanOrEqual(18)
      expect(sp.durationSec).toBeGreaterThan(1.5)
    }
  })

  it('builds 36 full-circle astrolabe ticks anchored at exact orbit radius', () => {
    const ticks = buildAstrolabeTicks(ORBIT_CX, ORBIT_CY, ORBIT_TICK_R, 36)
    expect(ticks).toHaveLength(36)
    expect(ticks.filter((t) => t.major)).toHaveLength(12)

    for (const tk of ticks) {
      const r1 = Math.hypot(Number(tk.x1) - ORBIT_CX, Number(tk.y1) - ORBIT_CY)
      const r2 = Math.hypot(Number(tk.x2) - ORBIT_CX, Number(tk.y2) - ORBIT_CY)
      expect(r1).toBeCloseTo(ORBIT_TICK_R, 0)
      expect(r2 - r1).toBeCloseTo(tk.major ? 12 : 6, 0)
    }
  })

  it('builds valid SVG orbit arcs matching polar endpoints', () => {
    const p1 = polarPoint(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R, 74)
    const p2 = polarPoint(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R, 140)
    const d = buildOrbitArcPath(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R, 74, 140)
    expect(d).toBe(`M ${p1.x.toFixed(1)} ${p1.y.toFixed(1)} A ${ORBIT_INNER_R} ${ORBIT_INNER_R} 0 0 1 ${p2.x.toFixed(1)} ${p2.y.toFixed(1)}`)
  })

  it('precomputes 3 constellations with sequential GPU-transform edge beams', () => {
    const patterns = buildConstellations(320)
    expect(patterns).toHaveLength(3)

    for (const pat of patterns) {
      expect(pat.stars.length).toBeGreaterThanOrEqual(5)
      expect(pat.edges.length).toBeGreaterThanOrEqual(4)
      for (let i = 0; i < pat.edges.length; i++) {
        const edge = pat.edges[i]
        expect(edge.length).toBeGreaterThan(20)
        expect(Number.isFinite(edge.angleDeg)).toBe(true)
        if (i > 0) {
          expect(edge.delayMs).toBeGreaterThan(pat.edges[i - 1].delayMs)
        }
      }
    }
  })

  it('never picks the same consecutive index when pool size >= 2', () => {
    for (let prev = 0; prev < 4; prev++) {
      for (const sample of [0, 0.25, 0.5, 0.75, 0.99]) {
        const next = pickDistinctIndex(4, prev, () => sample)
        expect(next).not.toBe(prev)
        expect(next).toBeGreaterThanOrEqual(0)
        expect(next).toBeLessThan(4)
      }
    }
  })

  it('spawns single or twin meteors without repeating previous preset', () => {
    let id = 1
    const single = createMeteorBurst(() => id++, 0, () => 0.6)
    expect(single.presetIndex).not.toBe(0)
    expect(single.meteors).toHaveLength(1)

    const twin = createMeteorBurst(() => id++, 1, () => 0.1)
    expect(twin.presetIndex).not.toBe(1)
    expect(twin.meteors).toHaveLength(2)
    expect(twin.meteors[1].delayMs).toBeGreaterThan(0)
    expect(twin.meteors[1].scale).toBeLessThan(1)
  })

  it('schedules independent sky seagulls and alternating river travelers', () => {
    let id = 1
    const gulls = createDaySkySeagulls(() => id++, () => 0.5)
    expect(gulls.kind).toBe('seagulls')
    expect(gulls.durationMs).toBeGreaterThan(6000)

    const r1 = createDayRiverVisitor(() => id++, null, () => 0.1)
    expect(r1.kind).toBe('paper-boat')
    const r2 = createDayRiverVisitor(() => id++, 'paper-boat')
    expect(r2.kind).toBe('ice-floe')
    const r3 = createDayRiverVisitor(() => id++, 'ice-floe')
    expect(r3.kind).toBe('paper-boat')

    const v1 = createDayVisitor(() => id++, 'seagulls', () => 0.05)
    expect(v1.kind).not.toBe('seagulls')
  })

  it('builds a night polar satellite with angle aligned to travel vector', () => {
    const sat = createNightSatellite(() => 42, () => 0.2)
    const expectedAngle = Number(((Math.atan2(sat.dy, sat.dx) * 180) / Math.PI).toFixed(1))
    expect(sat.uid).toBe(42)
    expect(sat.angleDeg).toBe(expectedAngle)
    expect(sat.durationMs).toBeGreaterThan(4000)
  })

  it('updates playbackRate immediately when durationMs is 0 and skips on reducedMotion', () => {
    const updatePlaybackRate = vi.fn()
    const fakeEl = {
      getAnimations: () => [{ playbackRate: 0.14, updatePlaybackRate }],
    } as unknown as Element

    rampPlaybackRate([fakeEl], 1, 0, true)
    expect(updatePlaybackRate).not.toHaveBeenCalled()

    rampPlaybackRate([fakeEl], 1, 0, false)
    expect(updatePlaybackRate).toHaveBeenCalledWith(1)
  })

  it('derives deterministic, margin-safe scene poses per conversation key', () => {
    expect(deriveThreadScenePose('')).toEqual(NEUTRAL_THREAD_SCENE_POSE)
    expect(deriveThreadScenePose('   ')).toEqual(NEUTRAL_THREAD_SCENE_POSE)
    expect(deriveThreadScenePose(null)).toEqual(NEUTRAL_THREAD_SCENE_POSE)

    const pA1 = deriveThreadScenePose('thread-1')
    const pA2 = deriveThreadScenePose('thread-1')
    const pB = deriveThreadScenePose('thread-2')
    const pC = deriveThreadScenePose('thread-3')

    expect(pA1).toEqual(pA2)
    expect(pA1).not.toEqual(pB)
    expect(pB).not.toEqual(pC)

    const seenVariants = new Set<number>()
    for (let i = 1; i <= 40; i++) {
      const pose = deriveThreadScenePose(`conv-${i}`)
      seenVariants.add(pose.variant)
      expect(pose.variant).toBeGreaterThanOrEqual(0)
      expect(pose.variant).toBeLessThan(THREAD_SCENE_VARIANT_COUNT)
      expect(pose.daySunShiftX).toBe(0)
      expect(pose.daySunShiftY).toBe(0)
      expect(pose.dayMountainX).toBeGreaterThanOrEqual(-18)
      expect(pose.dayMountainX).toBeLessThanOrEqual(18)
      expect(pose.nightDialAngleDeg).toBeGreaterThanOrEqual(-58)
      expect(pose.nightDialAngleDeg).toBeLessThanOrEqual(58)
      expect(pose.nightAuroraX).toBeGreaterThanOrEqual(-16)
      expect(pose.nightAuroraX).toBeLessThanOrEqual(14)
      expect(pose.nightAuroraY).toBeGreaterThanOrEqual(-10)
      expect(pose.nightAuroraY).toBeLessThanOrEqual(14)
    }
    expect(seenVariants.size).toBe(THREAD_SCENE_VARIANT_COUNT)
  })

  it('resolves thread switch direction from visual sidebar order with graceful fallback', () => {
    const order = ['t-top', 't-mid', 't-bot']
    expect(resolveThreadSwitchDirection('t-top', 't-bot', order)).toBe(1)
    expect(resolveThreadSwitchDirection('t-bot', 't-top', order)).toBe(-1)
    expect(resolveThreadSwitchDirection('t-mid', 't-mid', order, -1)).toBe(-1)
    expect(resolveThreadSwitchDirection('t-top', 't-archived', order, -1)).toBe(-1)
    expect(resolveThreadSwitchDirection('', 't-mid', order, 1)).toBe(1)
  })

  it('computes distance-accurate radial arrival delays for secondary celestial resonance', () => {
    const fallbackWave = computeSwitchWaveTimings(null, 1440, 900)
    expect(fallbackWave.originX).toBeCloseTo(DEFAULT_SWITCH_ORIGIN.x, 3)
    expect(fallbackWave.originY).toBeCloseTo(DEFAULT_SWITCH_ORIGIN.y, 3)

    // Clicking top-left in sidebar: top-left cloud & mountain resonate before far top-right sun & bottom-right pool,
    // and top-right sun is closer than bottom-right river pool.
    const topClick = computeSwitchWaveTimings({ x: 0.09, y: 0.16 }, 1440, 900)
    expect(topClick.cloudTlDelayMs).toBeLessThan(topClick.mountainDelayMs)
    expect(topClick.mountainDelayMs).toBeLessThan(topClick.sunDelayMs)
    expect(topClick.sunDelayMs).toBeLessThan(topClick.riverPoolDelayMs)
    expect(topClick.auroraDelayMs).toBeLessThan(topClick.astrolabeDelayMs)
    expect(topClick.totalDurationMs).toBeGreaterThanOrEqual(topClick.riverPoolDelayMs + 800)

    // Clicking bottom-left in sidebar: bottom-left mountain/aurora resonate right away,
    // and bottom-right river pool is reached earlier than top-right sun.
    const bottomClick = computeSwitchWaveTimings({ x: 0.09, y: 0.78 }, 1440, 900)
    expect(bottomClick.mountainDelayMs).toBeLessThan(topClick.mountainDelayMs)
    expect(bottomClick.auroraDelayMs).toBeLessThan(topClick.auroraDelayMs)
    expect(bottomClick.riverPoolDelayMs).toBeLessThan(bottomClick.sunDelayMs)

    // Clicking near the left sidebar edge or top header stays locked to the exact cursor pixel
    const edgeClick = computeSwitchWaveTimings({ x: 12 / 1440, y: 20 / 900 }, 1440, 900)
    expect(edgeClick.originPxX).toBe(12)
    expect(edgeClick.originPxY).toBe(20)
  })
})
