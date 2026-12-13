package sysmon

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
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

type netRaw struct {
	name     string
	rxBytes  uint64
	txBytes  uint64
	physical bool
}

type diskIORaw struct {
	readSectors  uint64
	writeSectors uint64
}

type rawSample struct {
	at       time.Time
	cpuTotal cpuTick
	cpuCores []cpuTick
	net      map[string]netRaw
	diskIO   diskIORaw
}

type staticHostInfo struct {
	hostname string
	osName   string
	kernel   string
	arch     string
	numCPU   int
	cpuModel string
}

// Collector samples Linux /proc & statfs telemetry with mutex-protected delta state.
type Collector struct {
	mu          sync.Mutex
	info        staticHostInfo
	prev        *rawSample
	lastMetrics *HostMetrics
	lastAt      time.Time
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
// within cacheTTL share the freshest snapshot without redundant /proc scans.
func (c *Collector) Collect(ctx context.Context) (*HostMetrics, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.lastMetrics != nil && time.Since(c.lastAt) < c.cacheTTL {
		cp := cloneMetrics(c.lastMetrics)
		return cp, nil
	}

	if c.prev == nil {
		first := c.sampleRaw()
		c.prev = &first
		if c.coldWait > 0 {
			timer := time.NewTimer(c.coldWait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}

	curr := c.sampleRaw()
	dt := curr.at.Sub(c.prev.at).Seconds()
	if dt < 0.001 {
		dt = 0.001
	}

	m := &HostMetrics{
		Timestamp: curr.at.UTC(),
		Hostname:  c.info.hostname,
		OS:        c.info.osName,
		Kernel:    c.info.kernel,
		Arch:      c.info.arch,
		NumCPU:    c.info.numCPU,
		CPUModel:  c.info.cpuModel,
		CPU:       computeCPUDeltas(*c.prev, curr),
		Memory:    readMemoryMetrics(),
		Network:   computeNetworkDeltas(*c.prev, curr, dt),
		Disk:      computeDiskMetrics(*c.prev, curr, dt),
		Process:   readProcessMetrics(),
	}
	m.UptimeSec = readUptimeSec()
	m.Load1, m.Load5, m.Load15, m.ProcsRunning, m.ProcsTotal = readLoadAvg()

	c.prev = &curr
	c.lastMetrics = m
	c.lastAt = curr.at
	return cloneMetrics(m), nil
}

func cloneMetrics(m *HostMetrics) *HostMetrics {
	cp := *m
	cp.CPU.Cores = append([]float64(nil), m.CPU.Cores...)
	cp.Network.Interfaces = append([]NetIfaceMetric(nil), m.Network.Interfaces...)
	cp.Disk.Mounts = append([]DiskMountMetric(nil), m.Disk.Mounts...)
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

func readStaticHostInfo() staticHostInfo {
	host, _ := os.Hostname()
	if host == "" {
		host = "localhost"
	}
	kernel := ""
	var uts syscall.Utsname
	if err := syscall.Uname(&uts); err == nil {
		kernel = int8SliceToString(uts.Release[:])
	}
	osName := readOSPrettyName()
	if osName == "" {
		osName = runtime.GOOS
	}
	return staticHostInfo{
		hostname: host,
		osName:   osName,
		kernel:   kernel,
		arch:     runtime.GOARCH,
		numCPU:   runtime.NumCPU(),
		cpuModel: readCPUModel(),
	}
}

func int8SliceToString(arr []int8) string {
	buf := make([]byte, 0, len(arr))
	for _, b := range arr {
		if b == 0 {
			break
		}
		buf = append(buf, byte(b))
	}
	return strings.TrimSpace(string(buf))
}

func readOSPrettyName() string {
	raw, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			val := strings.TrimPrefix(line, "PRETTY_NAME=")
			return strings.Trim(val, `"'`)
		}
	}
	return ""
}

func readCPUModel() string {
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "model name") || strings.HasPrefix(line, "Hardware") {
			if idx := strings.IndexByte(line, ':'); idx >= 0 {
				return strings.TrimSpace(line[idx+1:])
			}
		}
	}
	return ""
}

func readUptimeSec() float64 {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(fields[0], 64)
	return v
}

func readLoadAvg() (l1, l5, l15 float64, running, total int) {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0, 0, 0
	}
	return parseLoadAvg(string(raw))
}

func parseLoadAvg(raw string) (l1, l5, l15 float64, running, total int) {
	fields := strings.Fields(raw)
	if len(fields) >= 3 {
		l1, _ = strconv.ParseFloat(fields[0], 64)
		l5, _ = strconv.ParseFloat(fields[1], 64)
		l15, _ = strconv.ParseFloat(fields[2], 64)
	}
	if len(fields) >= 4 {
		parts := strings.SplitN(fields[3], "/", 2)
		if len(parts) == 2 {
			running, _ = strconv.Atoi(parts[0])
			total, _ = strconv.Atoi(parts[1])
		}
	}
	return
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
	n := len(curr.cpuCores)
	if len(prev.cpuCores) < n {
		n = len(prev.cpuCores)
	}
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

func readProcNetDev() map[string]netRaw {
	raw, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return map[string]netRaw{}
	}
	return parseProcNetDev(string(raw), isPhysicalNetIface)
}

func parseProcNetDev(raw string, physicalCheck func(string) bool) map[string]netRaw {
	out := make(map[string]netRaw)
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:colon])
		if name == "" || name == "lo" {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) < 10 {
			continue
		}
		rx, _ := strconv.ParseUint(fields[0], 10, 64)
		tx, _ := strconv.ParseUint(fields[8], 10, 64)
		out[name] = netRaw{
			name:     name,
			rxBytes:  rx,
			txBytes:  tx,
			physical: physicalCheck(name),
		}
	}
	return out
}

func isVirtualNetName(name string) bool {
	lower := strings.ToLower(name)
	for _, p := range []string{
		"lo", "docker", "veth", "br-", "virbr", "cni", "flannel", "podman",
		"cali", "weave", "tun", "tap", "wg", "tailscale", "zt", "proxy-",
		"utun", "dummy", "sit", "ip6tnl", "kube-", "cilium",
	} {
		if lower == p || strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

func isPhysicalNetIface(name string) bool {
	if isVirtualNetName(name) {
		return false
	}
	if _, err := os.Stat(filepath.Join("/sys/class/net", name, "device")); err == nil {
		return true
	}
	return isPhysicalNetNameHeuristic(name)
}

func isPhysicalNetNameHeuristic(name string) bool {
	if isVirtualNetName(name) {
		return false
	}
	lower := strings.ToLower(name)
	for _, p := range []string{"eth", "en", "wl", "ww", "bond", "team", "em"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

func computeNetworkDeltas(prev, curr rawSample, dt float64) NetworkMetrics {
	out := NetworkMetrics{
		Interfaces: make([]NetIfaceMetric, 0, len(curr.net)),
	}
	hasPhysical := false
	for _, cur := range curr.net {
		if cur.physical {
			hasPhysical = true
			break
		}
	}

	for name, cur := range curr.net {
		var rxBps, txBps float64
		if old, ok := prev.net[name]; ok {
			rxBps = float64(subUint64(cur.rxBytes, old.rxBytes)) / dt
			txBps = float64(subUint64(cur.txBytes, old.txBytes)) / dt
		}
		item := NetIfaceMetric{
			Name:          name,
			RxBytesPerSec: rxBps,
			TxBytesPerSec: txBps,
			TotalRxBytes:  cur.rxBytes,
			TotalTxBytes:  cur.txBytes,
			Physical:      cur.physical,
		}
		if cur.physical || cur.rxBytes+cur.txBytes > 0 {
			out.Interfaces = append(out.Interfaces, item)
		}
		includeInTotal := cur.physical
		if !hasPhysical {
			includeInTotal = !isVirtualNetName(name)
		}
		if includeInTotal {
			out.RxBytesPerSec += rxBps
			out.TxBytesPerSec += txBps
			out.TotalRxBytes += cur.rxBytes
			out.TotalTxBytes += cur.txBytes
		}
	}

	sort.Slice(out.Interfaces, func(i, j int) bool {
		a, b := out.Interfaces[i], out.Interfaces[j]
		if a.Physical != b.Physical {
			return a.Physical
		}
		ta, tb := a.TotalRxBytes+a.TotalTxBytes, b.TotalRxBytes+b.TotalTxBytes
		if ta != tb {
			return ta > tb
		}
		return a.Name < b.Name
	})

	return out
}

var wholeDiskPattern = regexp.MustCompile(`^(nvme\d+n\d+|(sd|vd|xvd|hd)[a-z]+|mmcblk\d+|md\d+)$`)

func isWholeDiskName(name string) bool {
	return wholeDiskPattern.MatchString(name)
}

func readProcDiskStats() diskIORaw {
	raw, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return diskIORaw{}
	}
	return parseProcDiskStats(string(raw))
}

func parseProcDiskStats(raw string) diskIORaw {
	var total diskIORaw
	var dmFallback diskIORaw
	foundWhole := false

	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 {
			continue
		}
		name := fields[2]
		readSectors, _ := strconv.ParseUint(fields[5], 10, 64)
		writeSectors, _ := strconv.ParseUint(fields[9], 10, 64)
		if isWholeDiskName(name) {
			foundWhole = true
			total.readSectors += readSectors
			total.writeSectors += writeSectors
		} else if strings.HasPrefix(name, "dm-") {
			dmFallback.readSectors += readSectors
			dmFallback.writeSectors += writeSectors
		}
	}
	if !foundWhole {
		return dmFallback
	}
	return total
}

func computeDiskMetrics(prev, curr rawSample, dt float64) DiskMetrics {
	readBytes := float64(subUint64(curr.diskIO.readSectors, prev.diskIO.readSectors)) * 512.0
	writeBytes := float64(subUint64(curr.diskIO.writeSectors, prev.diskIO.writeSectors)) * 512.0
	mounts := readDiskMounts()

	var totalBytes, usedBytes uint64
	for _, m := range mounts {
		totalBytes += m.TotalBytes
		usedBytes += m.UsedBytes
	}
	var usedPct float64
	if totalBytes > 0 {
		usedPct = clampPct(float64(usedBytes) * 100 / float64(totalBytes))
	}
	return DiskMetrics{
		ReadBytesPerSec:  readBytes / dt,
		WriteBytesPerSec: writeBytes / dt,
		TotalBytes:       totalBytes,
		UsedBytes:        usedBytes,
		UsedPct:          usedPct,
		Mounts:           mounts,
	}
}

type mountEntry struct {
	device string
	mount  string
	fsType string
}

var skipFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "tmpfs": true, "devtmpfs": true, "devpts": true,
	"cgroup": true, "cgroup2": true, "overlay": true, "squashfs": true, "autofs": true,
	"efivarfs": true, "nsfs": true, "debugfs": true, "tracefs": true, "securityfs": true,
	"pstore": true, "bpf": true, "configfs": true, "mqueue": true, "hugetlbfs": true,
	"rpc_pipefs": true, "binfmt_misc": true, "fusectl": true, "selinuxfs": true,
}

var networkFSTypes = map[string]bool{
	"nfs": true, "nfs4": true, "cifs": true, "smb3": true, "glusterfs": true, "ceph": true,
}

func parseProcMounts(raw string) []mountEntry {
	byDevice := make(map[string]mountEntry)
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 {
			continue
		}
		dev := fields[0]
		mnt := unescapeMountPath(fields[1])
		fsType := fields[2]

		if skipFSTypes[fsType] || strings.HasPrefix(fsType, "fuse.") || fsType == "fuse" {
			continue
		}
		isBlock := strings.HasPrefix(dev, "/dev/")
		if !isBlock && !networkFSTypes[fsType] {
			continue
		}
		if strings.HasPrefix(dev, "/dev/loop") || strings.HasPrefix(dev, "/dev/ram") || strings.HasPrefix(dev, "/dev/zram") {
			continue
		}
		if strings.HasPrefix(mnt, "/var/lib/docker/") ||
			strings.HasPrefix(mnt, "/var/lib/containerd/") ||
			strings.HasPrefix(mnt, "/run/docker/") ||
			strings.HasPrefix(mnt, "/snap/") {
			continue
		}

		// Deduplicate Btrfs subvolumes or bind mounts sharing the exact same block device,
		// keeping the shortest (most canonical, e.g. "/" over "/home") mount path.
		if prev, exists := byDevice[dev]; exists {
			if mnt == "/" || (prev.mount != "/" && len(mnt) < len(prev.mount)) {
				byDevice[dev] = mountEntry{device: dev, mount: mnt, fsType: fsType}
			}
			continue
		}
		byDevice[dev] = mountEntry{device: dev, mount: mnt, fsType: fsType}
	}

	list := make([]mountEntry, 0, len(byDevice))
	for _, e := range byDevice {
		list = append(list, e)
	}
	return list
}

func unescapeMountPath(s string) string {
	s = strings.ReplaceAll(s, `\040`, " ")
	s = strings.ReplaceAll(s, `\011`, "\t")
	return s
}

func readDiskMounts() []DiskMountMetric {
	raw, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return []DiskMountMetric{}
	}
	entries := parseProcMounts(string(raw))
	out := make([]DiskMountMetric, 0, len(entries))
	for _, e := range entries {
		var st syscall.Statfs_t
		if err := syscall.Statfs(e.mount, &st); err != nil {
			continue
		}
		bsize := uint64(st.Bsize)
		total := st.Blocks * bsize
		if total == 0 {
			continue
		}
		bfree := st.Bfree * bsize
		avail := st.Bavail * bsize
		used := subUint64(total, bfree)
		pct := clampPct(float64(used) * 100 / float64(total))
		out = append(out, DiskMountMetric{
			Mount:      e.mount,
			Device:     e.device,
			FSType:     e.fsType,
			TotalBytes: total,
			UsedBytes:  used,
			FreeBytes:  avail,
			UsedPct:    pct,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Mount == "/" {
			return true
		}
		if out[j].Mount == "/" {
			return false
		}
		if out[i].TotalBytes != out[j].TotalBytes {
			return out[i].TotalBytes > out[j].TotalBytes
		}
		return out[i].Mount < out[j].Mount
	})
	return out
}

func readProcessMetrics() ProcessMetrics {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ProcessMetrics{
		GoRoutines:    runtime.NumGoroutine(),
		MemAllocBytes: ms.Alloc,
		MemSysBytes:   ms.Sys,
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
