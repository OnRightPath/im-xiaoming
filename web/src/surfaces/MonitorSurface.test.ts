// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { HostMetrics, HostTempSensorMetric } from '@/kernel/types'
import {
  formatTemp,
  hostMetricsCache,
  selectPopoverThermalChips,
  selectSummaryThermalSensors,
  tempLevelClass,
  thermalBarPct,
} from '@/utils/hostMetrics'
import MonitorPopover from '@/components/MonitorPopover.vue'
import MonitorSurface from './MonitorSurface.vue'

const apiGetMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: unknown[]) => apiGetMock(...args),
}))

function buildHostMetrics(overrides?: Partial<HostMetrics>): HostMetrics {
  const sensors: HostTempSensorMetric[] = [
    { id: 'hwmon5:temp1', name: 'Tctl', chip: 'k10temp', category: 'cpu', tempC: 91.5 },
    { id: 'hwmon3:temp1', name: 'EC CPU', chip: 'minisforum_ec', category: 'cpu', tempC: 84.0 },
    { id: 'hwmon2:temp1', name: 'edge', chip: 'amdgpu', category: 'gpu', tempC: 52.0 },
    {
      id: 'hwmon1:temp1',
      name: 'Composite',
      chip: 'nvme',
      category: 'disk',
      tempC: 46.8,
      highC: 82.9,
      critC: 84.9,
    },
    {
      id: 'hwmon6:temp1',
      name: 'DIMM #1',
      chip: 'spd5118',
      category: 'memory',
      tempC: 40.0,
      highC: 55.0,
      critC: 85.0,
    },
    {
      id: 'hwmon7:temp1',
      name: 'DIMM #2',
      chip: 'spd5118',
      category: 'memory',
      tempC: 36.0,
      highC: 55.0,
      critC: 85.0,
    },
    { id: 'hwmon3:temp2', name: 'EC System', chip: 'minisforum_ec', category: 'system', tempC: 37.5 },
    { id: 'hwmon0:temp1', name: 'ACPI', chip: 'acpitz', category: 'system', tempC: 20.0 },
    { id: 'hwmon8:temp1', name: 'Wi-Fi', chip: 'iwlwifi_1', category: 'network', tempC: 49.0 },
  ]
  return {
    timestamp: '2026-12-26T16:46:38Z',
    hostname: 'fedora-box',
    os: 'Fedora Linux',
    kernel: '6.14.0',
    arch: 'amd64',
    uptimeSec: 7200,
    numCpu: 16,
    cpuModel: 'AMD Ryzen 9 7940HS',
    load1: 1.25,
    load5: 0.98,
    load15: 0.72,
    procsRunning: 2,
    procsTotal: 310,
    cpu: { totalPct: 24.5, userPct: 18.0, systemPct: 5.5, iowaitPct: 1.0, cores: [20, 30] },
    memory: {
      totalBytes: 32 * 1024 ** 3,
      usedBytes: 12 * 1024 ** 3,
      availableBytes: 20 * 1024 ** 3,
      freeBytes: 14 * 1024 ** 3,
      cachedBytes: 5 * 1024 ** 3,
      buffersBytes: 1 * 1024 ** 3,
      cacheReclaimableBytes: 6 * 1024 ** 3,
      usedPct: 37.5,
      swapTotalBytes: 8 * 1024 ** 3,
      swapUsedBytes: 0,
      swapUsedPct: 0,
    },
    network: {
      rxBytesPerSec: 120_000,
      txBytesPerSec: 40_000,
      totalRxBytes: 5_000_000,
      totalTxBytes: 2_000_000,
      interfaces: [],
    },
    disk: {
      readBytesPerSec: 1024,
      writeBytesPerSec: 2048,
      totalBytes: 1000 * 1024 ** 3,
      usedBytes: 400 * 1024 ** 3,
      usedPct: 40.0,
      mounts: [
        {
          mount: '/',
          device: '/dev/nvme0n1p3',
          fsType: 'btrfs',
          totalBytes: 1000 * 1024 ** 3,
          usedBytes: 400 * 1024 ** 3,
          freeBytes: 600 * 1024 ** 3,
          usedPct: 40.0,
        },
      ],
    },
    thermal: {
      available: true,
      primaryC: 91.5,
      primary: 'Tctl',
      cpuC: 91.5,
      maxC: 91.5,
      maxSensor: 'Tctl',
      sensors,
    },
    process: { goRoutines: 42, memAllocBytes: 64 * 1024 ** 2, memSysBytes: 128 * 1024 ** 2 },
    ...overrides,
  }
}

describe('thermal helpers', () => {
  it('formats temperatures and applies category and hardware threshold tones', () => {
    expect(formatTemp(91.5)).toBe('91.5°C')
    expect(formatTemp(undefined)).toBe('--')

    expect(tempLevelClass(65, 'cpu')).toBe('')
    expect(tempLevelClass(82, 'cpu')).toBe('warn')
    expect(tempLevelClass(91, 'cpu')).toBe('danger')

    // Hardware thresholds override defaults when present (e.g. DDR5 spd5118 high=55 crit=85)
    expect(tempLevelClass(54, 'memory', 55, 85)).toBe('')
    expect(tempLevelClass(56, 'memory', 55, 85)).toBe('warn')
    expect(tempLevelClass(86, 'memory', 55, 85)).toBe('danger')

    expect(thermalBarPct(50, 'cpu')).toBe(50)
    expect(thermalBarPct(42.5, 'memory', 55, 85)).toBe(50)
  })

  it('selects category summary sensors while preserving hot sensors and distinct popover chips', () => {
    const metrics = buildHostMetrics()
    const sensors = metrics.thermal!.sensors
    const summary = selectSummaryThermalSensors(sensors, 6)
    // 6 distinct categories + EC CPU (84°C warn) surfaced automatically -> 7 items
    expect(summary.map((s) => s.name)).toContain('Tctl')
    expect(summary.map((s) => s.name)).toContain('EC CPU')
    expect(summary.map((s) => s.name)).toContain('edge')
    expect(summary.map((s) => s.name)).toContain('Composite')
    expect(summary.map((s) => s.name)).not.toContain('ACPI')

    const chips = selectPopoverThermalChips(sensors, 'cpu', 3)
    expect(chips.map((c) => c.category)).toEqual(['gpu', 'disk', 'memory'])
  })
})

describe('MonitorSurface and MonitorPopover thermal rendering', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    apiGetMock.mockReset()
    hostMetricsCache.updatedAt = 0
    hostMetricsCache.metrics = null
    hostMetricsCache.temp = []
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('renders thermal hero, sensor tiles, and expands hidden sensors in MonitorSurface', async () => {
    apiGetMock.mockResolvedValue(buildHostMetrics())
    const wrapper = mount(MonitorSurface)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(wrapper.text()).toContain('硬件温度')
    expect(wrapper.text()).toContain('91.5')
    expect(wrapper.text()).toContain('Tctl')
    expect(wrapper.text()).toContain('Composite')
    expect(wrapper.findAll('.thermal-item').length).toBe(7)

    // Danger tone applied to 91.5°C CPU hero
    const thermalCard = wrapper.find('.mon-card-wide')
    expect(thermalCard.find('.card-hero').classes()).toContain('danger')

    // Expand all sensors reveals DIMM #2 and ACPI (9 total)
    const toggle = thermalCard.find('.iface-toggle')
    expect(toggle.exists()).toBe(true)
    await toggle.trigger('click')
    expect(wrapper.findAll('.thermal-item').length).toBe(9)
    expect(wrapper.text()).toContain('DIMM #2')
    expect(wrapper.text()).toContain('ACPI')

    wrapper.unmount()
  })

  it('shows graceful empty thermal message in MonitorSurface and hides strip in MonitorPopover when unavailable', async () => {
    apiGetMock.mockResolvedValue(buildHostMetrics({ thermal: { available: false, sensors: [] } }))

    const surface = mount(MonitorSurface)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(surface.text()).toContain('当前宿主机未提供可读温度传感器')
    surface.unmount()

    const pop = mount(MonitorPopover)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(pop.find('.mp-cell-wide').exists()).toBe(false)
    pop.unmount()
  })

  it('renders compact thermal cell with secondary category chips in MonitorPopover when available', async () => {
    apiGetMock.mockResolvedValue(buildHostMetrics())
    const pop = mount(MonitorPopover)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    const thermalCell = pop.find('.mp-cell-wide')
    expect(thermalCell.exists()).toBe(true)
    expect(thermalCell.text()).toContain('温度')
    expect(thermalCell.text()).toContain('91.5°C')
    expect(thermalCell.text()).toContain('GPU 52°C')
    expect(thermalCell.text()).toContain('硬盘 47°C')
    expect(thermalCell.text()).toContain('内存 40°C')
    expect(thermalCell.find('.mp-val').classes()).toContain('danger')

    pop.unmount()
  })
})
