import { describe, expect, it } from 'vitest'
import {
  OUTPOST_CHIMNEY_PUFFS,
  createAzimuthScanPulse,
  createDistantFlock,
  createDomeDustDrift,
  createRidgeMoonMist,
  createRidgeSunSweep,
  createSnowFlurry,
  nextLoginSurpriseDelayMs,
  pickNextDaySurprise,
  pickNextNightSurprise,
} from './loginDirector'

describe('loginDirector', () => {
  it('never repeats the same day or night surprise back-to-back', () => {
    const dayKinds = ['snow-flurry', 'distant-flock', 'ridge-sun-sweep'] as const
    for (const prev of dayKinds) {
      for (let i = 0; i < 12; i++) {
        expect(pickNextDaySurprise(prev, () => i / 12)).not.toBe(prev)
      }
    }

    const nightKinds = ['azimuth-scan', 'dome-dust', 'ridge-moon-mist'] as const
    for (const prev of nightKinds) {
      for (let i = 0; i < 12; i++) {
        expect(pickNextNightSurprise(prev, () => i / 12)).not.toBe(prev)
      }
    }
  })

  it('produces calm non-overlapping surprise intervals and valid geometries', () => {
    let id = 1
    const nextUid = () => id++

    expect(nextLoginSurpriseDelayMs(() => 0)).toBeGreaterThanOrEqual(6000)
    expect(nextLoginSurpriseDelayMs(() => 0.99)).toBeLessThanOrEqual(9700)
    expect(OUTPOST_CHIMNEY_PUFFS.length).toBeGreaterThanOrEqual(3)

    const flurry = createSnowFlurry(nextUid, () => 0.5)
    expect(flurry.particles.length).toBe(9)
    expect(flurry.particles.some((p) => p.gold)).toBe(true)
    expect(flurry.totalMs).toBeGreaterThan(4000)

    const flock = createDistantFlock(nextUid, () => 0.4)
    expect(flock.birds.length).toBe(3)
    expect(flock.durationMs).toBeGreaterThan(6000)

    const sweep = createRidgeSunSweep(nextUid)
    expect(sweep.durationMs).toBeGreaterThan(4000)

    const scan = createAzimuthScanPulse(nextUid, () => 0.5)
    expect(scan.width).toBeGreaterThanOrEqual(140)

    const dust = createDomeDustDrift(nextUid, () => 0.5)
    expect(dust.motes.length).toBe(7)
    expect(dust.motes.some((m) => m.warm)).toBe(true)

    const mist = createRidgeMoonMist(nextUid)
    expect(mist.durationMs).toBeGreaterThan(5000)
  })
})
