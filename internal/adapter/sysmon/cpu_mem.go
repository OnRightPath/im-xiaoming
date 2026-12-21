package sysmon

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
)

type cpuTick struct {
	user    uint64
	nice    uint64
	system  uint64
	idle    uint64
	iowait  uint64
	irq     uint64
	softirq uint64
	steal   uint64
}

func (c cpuTick) total() uint64 {
	return c.user + c.nice + c.system + c.idle + c.iowait + c.irq + c.softirq + c.steal
}

func (c cpuTick) idleAll() uint64 {
	return c.idle + c.iowait
}

func readProcStat() (cpuTick, []cpuTick) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return cpuTick{}, nil
	}
	return parseProcStat(string(raw))
}

func parseProcStat(raw string) (cpuTick, []cpuTick) {
	var total cpuTick
	cores := make([]cpuTick, 0, runtime.NumCPU())
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		tick := parseCPUTickFields(fields[1:])
		if fields[0] == "cpu" {
			total = tick
		} else if len(fields[0]) > 3 && fields[0][3] >= '0' && fields[0][3] <= '9' {
			cores = append(cores, tick)
		}
	}
	return total, cores
}

func parseCPUTickFields(fields []string) cpuTick {
	get := func(i int) uint64 {
		if i >= len(fields) {
			return 0
		}
		v, _ := strconv.ParseUint(fields[i], 10, 64)
		return v
	}
	return cpuTick{
		user:    get(0),
		nice:    get(1),
		system:  get(2),
		idle:    get(3),
		iowait:  get(4),
		irq:     get(5),
		softirq: get(6),
		steal:   get(7),
	}
}

func computeCPUDeltas(prev, curr rawSample) CPUMetrics {
	out := CPUMetrics{
		Cores: make([]float64, 0, len(curr.cpuCores)),
	}
	dTotal := subUint64(curr.cpuTotal.total(), prev.cpuTotal.total())
	if dTotal > 0 {
		dIdle := subUint64(curr.cpuTotal.idleAll(), prev.cpuTotal.idleAll())
		dUser := subUint64(curr.cpuTotal.user, prev.cpuTotal.user) + subUint64(curr.cpuTotal.nice, prev.cpuTotal.nice)
		dSys := subUint64(curr.cpuTotal.system, prev.cpuTotal.system) +
			subUint64(curr.cpuTotal.irq, prev.cpuTotal.irq) +
			subUint64(curr.cpuTotal.softirq, prev.cpuTotal.softirq) +
			subUint64(curr.cpuTotal.steal, prev.cpuTotal.steal)
		dIOWait := subUint64(curr.cpuTotal.iowait, prev.cpuTotal.iowait)
		ft := float64(dTotal)
		out.TotalPct = clampPct(float64(subUint64(dTotal, dIdle)) * 100 / ft)
		out.UserPct = clampPct(float64(dUser) * 100 / ft)
		out.SystemPct = clampPct(float64(dSys) * 100 / ft)
		out.IOWaitPct = clampPct(float64(dIOWait) * 100 / ft)
	}
	n := min(len(curr.cpuCores), len(prev.cpuCores))
	for i := 0; i < n; i++ {
		ct := subUint64(curr.cpuCores[i].total(), prev.cpuCores[i].total())
		if ct == 0 {
			out.Cores = append(out.Cores, 0)
			continue
		}
		ci := subUint64(curr.cpuCores[i].idleAll(), prev.cpuCores[i].idleAll())
		out.Cores = append(out.Cores, clampPct(float64(subUint64(ct, ci))*100/float64(ct)))
	}
	return out
}

func readMemoryMetrics() MemoryMetrics {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return MemoryMetrics{}
	}
	return parseMemInfo(string(raw))
}

func parseMemInfo(raw string) MemoryMetrics {
	vals := make(map[string]uint64, 16)
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := sc.Text()
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		fields := strings.Fields(line[colon+1:])
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		// /proc/meminfo values are in KiB when unit is "kB".
		if len(fields) >= 2 && strings.EqualFold(fields[1], "kB") {
			v *= 1024
		}
		vals[key] = v
	}

	total := vals["MemTotal"]
	free := vals["MemFree"]
	buffers := vals["Buffers"]
	cached := vals["Cached"] + vals["SReclaimable"]
	avail, hasAvail := vals["MemAvailable"]
	if !hasAvail {
		avail = free + buffers + cached
		if avail > total {
			avail = total
		}
	}
	used := subUint64(total, avail)
	cacheReclaim := subUint64(avail, free)

	var usedPct float64
	if total > 0 {
		usedPct = clampPct(float64(used) * 100 / float64(total))
	}

	swapTotal := vals["SwapTotal"]
	swapFree := vals["SwapFree"]
	swapUsed := subUint64(swapTotal, swapFree)
	var swapPct float64
	if swapTotal > 0 {
		swapPct = clampPct(float64(swapUsed) * 100 / float64(swapTotal))
	}

	return MemoryMetrics{
		TotalBytes:            total,
		UsedBytes:             used,
		AvailableBytes:        avail,
		FreeBytes:             free,
		CachedBytes:           cached,
		BuffersBytes:          buffers,
		CacheReclaimableBytes: cacheReclaim,
		UsedPct:               usedPct,
		SwapTotalBytes:        swapTotal,
		SwapUsedBytes:         swapUsed,
		SwapUsedPct:           swapPct,
	}
}
