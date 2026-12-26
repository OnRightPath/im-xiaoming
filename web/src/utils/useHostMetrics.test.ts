// @vitest-environment jsdom
import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useHostMetrics } from './useHostMetrics'

const apiGetMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: any[]) => apiGetMock(...args),
}))

function makeMetrics(pct: number, tempC?: number) {
  return {
    cpu: { totalPct: pct, perCore: [pct], model: 'Test CPU', cores: 1 },
    memory: { usedPct: 40, usedBytes: 1000, totalBytes: 2500 },
    network: { rxBps: 100, txBps: 50, interfaces: [] },
    disk: [],
    thermal:
      typeof tempC === 'number'
        ? {
            available: true,
            primaryC: tempC,
            primary: 'Tctl',
            cpuC: tempC,
            maxC: tempC,
            maxSensor: 'Tctl',
            sensors: [{ id: 'hwmon5:temp1', name: 'Tctl', chip: 'k10temp', category: 'cpu', tempC }],
          }
        : { available: false, sensors: [] },
    uptimeSec: 120,
  }
}

describe('useHostMetrics shared poller', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    apiGetMock.mockReset()
    apiGetMock.mockResolvedValue(makeMetrics(25))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('deduplicates 2s polling across simultaneous subscribers and stops cleanly when all unmount', async () => {
    const Comp = defineComponent({
      setup() {
        const state = useHostMetrics()
        return () => h('div', String(state.metrics.value?.cpu?.totalPct ?? 'none'))
      },
    })

    const w1 = mount(Comp)
    const w2 = mount(Comp)
    await flushPromises()

    // Initial mount fetches once (second subscriber hits inFlight guard or shares result)
    const callsAfterMount = apiGetMock.mock.calls.length
    expect(callsAfterMount).toBeLessThanOrEqual(2)

    apiGetMock.mockResolvedValue(makeMetrics(42, 76.5))
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    // Exactly ONE interval tick fires for BOTH mounted components
    expect(apiGetMock.mock.calls.length).toBe(callsAfterMount + 1)
    expect(w1.text()).toBe('42')
    expect(w2.text()).toBe('42')

    w1.unmount()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(apiGetMock.mock.calls.length).toBe(callsAfterMount + 2)

    // After last subscriber unmounts, timer stops completely
    w2.unmount()
    const callsAtStop = apiGetMock.mock.calls.length
    await vi.advanceTimersByTimeAsync(6000)
    expect(apiGetMock.mock.calls.length).toBe(callsAtStop)
  })
})
