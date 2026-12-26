package sysmon

import (
	"context"
	"sync"
	"time"
)

// HostMetrics is a single point-in-time snapshot of Linux host telemetry.
type HostMetrics struct {
	Timestamp    time.Time      `json:"timestamp"`
	Hostname     string         `json:"hostname"`
	OS           string         `json:"os"`
	Kernel       string         `json:"kernel"`
	Arch         string         `json:"arch"`
	UptimeSec    float64        `json:"uptimeSec"`
	NumCPU       int            `json:"numCpu"`
	CPUModel     string         `json:"cpuModel"`
	Load1        float64        `json:"load1"`
	Load5        float64        `json:"load5"`
	Load15       float64        `json:"load15"`
	ProcsRunning int            `json:"procsRunning"`
	ProcsTotal   int            `json:"procsTotal"`
	CPU          CPUMetrics     `json:"cpu"`
	Memory       MemoryMetrics  `json:"memory"`
	Network      NetworkMetrics `json:"network"`
	Disk         DiskMetrics    `json:"disk"`
	Thermal      ThermalMetrics `json:"thermal"`
	Process      ProcessMetrics `json:"process"`
}

type CPUMetrics struct {
	TotalPct  float64   `json:"totalPct"`
	UserPct   float64   `json:"userPct"`
	SystemPct float64   `json:"systemPct"`
	IOWaitPct float64   `json:"iowaitPct"`
	Cores     []float64 `json:"cores"`
}

type MemoryMetrics struct {
	TotalBytes            uint64  `json:"totalBytes"`
	UsedBytes             uint64  `json:"usedBytes"`
	AvailableBytes        uint64  `json:"availableBytes"`
	FreeBytes             uint64  `json:"freeBytes"`
	CachedBytes           uint64  `json:"cachedBytes"`
	BuffersBytes          uint64  `json:"buffersBytes"`
	CacheReclaimableBytes uint64  `json:"cacheReclaimableBytes"`
	UsedPct               float64 `json:"usedPct"`
	SwapTotalBytes        uint64  `json:"swapTotalBytes"`
	SwapUsedBytes         uint64  `json:"swapUsedBytes"`
	SwapUsedPct           float64 `json:"swapUsedPct"`
}

type NetIfaceMetric struct {
	Name          string  `json:"name"`
	RxBytesPerSec float64 `json:"rxBytesPerSec"`
	TxBytesPerSec float64 `json:"txBytesPerSec"`
	TotalRxBytes  uint64  `json:"totalRxBytes"`
	TotalTxBytes  uint64  `json:"totalTxBytes"`
	Physical      bool    `json:"physical"`
}

type NetworkMetrics struct {
	RxBytesPerSec float64          `json:"rxBytesPerSec"`
	TxBytesPerSec float64          `json:"txBytesPerSec"`
	TotalRxBytes  uint64           `json:"totalRxBytes"`
	TotalTxBytes  uint64           `json:"totalTxBytes"`
	Interfaces    []NetIfaceMetric `json:"interfaces"`
}

type DiskMountMetric struct {
	Mount      string  `json:"mount"`
	Device     string  `json:"device"`
	FSType     string  `json:"fsType"`
	TotalBytes uint64  `json:"totalBytes"`
	UsedBytes  uint64  `json:"usedBytes"`
	FreeBytes  uint64  `json:"freeBytes"`
	UsedPct    float64 `json:"usedPct"`
}

type DiskMetrics struct {
	ReadBytesPerSec  float64           `json:"readBytesPerSec"`
	WriteBytesPerSec float64           `json:"writeBytesPerSec"`
	TotalBytes       uint64            `json:"totalBytes"`
	UsedBytes        uint64            `json:"usedBytes"`
	UsedPct          float64           `json:"usedPct"`
	Mounts           []DiskMountMetric `json:"mounts"`
}

type ProcessMetrics struct {
	GoRoutines    int    `json:"goRoutines"`
	MemAllocBytes uint64 `json:"memAllocBytes"`
	MemSysBytes   uint64 `json:"memSysBytes"`
}

type rawSample struct {
	at       time.Time
	cpuTotal cpuTick
	cpuCores []cpuTick
	net      map[string]netRaw
	diskIO   diskIORaw
}

type collectCall struct {
	done chan struct{}
	res  *HostMetrics
}

// Collector samples Linux /proc & statfs telemetry with mutex-protected delta state.
type Collector struct {
	mu          sync.Mutex
	info        staticHostInfo
	prev        *rawSample
	lastMetrics *HostMetrics
	lastAt      time.Time
	inflight    *collectCall
	cacheTTL    time.Duration
	coldWait    time.Duration
}

// NewCollector creates a host telemetry collector.
func NewCollector() *Collector {
	return &Collector{
		info:     readStaticHostInfo(),
		cacheTTL: 450 * time.Millisecond,
		coldWait: 120 * time.Millisecond,
	}
}

// Collect returns current host performance metrics. Concurrent/rapid polls
// within cacheTTL share the freshest snapshot without redundant /proc scans
// or holding c.mu across blocking sleeps / Statfs calls.
func (c *Collector) Collect(ctx context.Context) (*HostMetrics, error) {
	c.mu.Lock()
	if c.lastMetrics != nil && time.Since(c.lastAt) < c.cacheTTL {
		cp := cloneMetrics(c.lastMetrics)
		c.mu.Unlock()
		return cp, nil
	}
	if call := c.inflight; call != nil {
		c.mu.Unlock()
		select {
		case <-call.done:
			return cloneMetrics(call.res), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	call := &collectCall{done: make(chan struct{})}
	c.inflight = call
	prev := c.prev
	coldWait := c.coldWait
	info := c.info
	c.mu.Unlock()

	go func() {
		if prev == nil {
			first := c.sampleRaw()
			prev = &first
			if coldWait > 0 {
				time.Sleep(coldWait)
			}
		}

		curr := c.sampleRaw()
		dt := curr.at.Sub(prev.at).Seconds()
		if dt < 0.001 {
			dt = 0.001
		}

		m := &HostMetrics{
			Timestamp: curr.at.UTC(),
			Hostname:  info.hostname,
			OS:        info.osName,
			Kernel:    info.kernel,
			Arch:      info.arch,
			NumCPU:    info.numCPU,
			CPUModel:  info.cpuModel,
			CPU:       computeCPUDeltas(*prev, curr),
			Memory:    readMemoryMetrics(),
			Network:   computeNetworkDeltas(*prev, curr, dt),
			Disk:      computeDiskMetrics(*prev, curr, dt),
			Thermal:   readThermalMetrics(),
			Process:   readProcessMetrics(),
		}
		m.UptimeSec = readUptimeSec()
		m.Load1, m.Load5, m.Load15, m.ProcsRunning, m.ProcsTotal = readLoadAvg()

		c.mu.Lock()
		c.prev = &curr
		c.lastMetrics = m
		c.lastAt = curr.at
		call.res = m
		if c.inflight == call {
			c.inflight = nil
		}
		close(call.done)
		c.mu.Unlock()
	}()

	select {
	case <-call.done:
		return cloneMetrics(call.res), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func cloneMetrics(m *HostMetrics) *HostMetrics {
	cp := *m
	cp.CPU.Cores = append([]float64(nil), m.CPU.Cores...)
	cp.Network.Interfaces = append([]NetIfaceMetric(nil), m.Network.Interfaces...)
	cp.Disk.Mounts = append([]DiskMountMetric(nil), m.Disk.Mounts...)
	cp.Thermal = cloneThermalMetrics(m.Thermal)
	return &cp
}

func (c *Collector) sampleRaw() rawSample {
	total, cores := readProcStat()
	netMap := readProcNetDev()
	diskIO := readProcDiskStats()
	return rawSample{
		at:       time.Now(),
		cpuTotal: total,
		cpuCores: cores,
		net:      netMap,
		diskIO:   diskIO,
	}
}

func subUint64(a, b uint64) uint64 {
	if a >= b {
		return a - b
	}
	return 0
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return float64(int(v*10+0.5)) / 10
}
