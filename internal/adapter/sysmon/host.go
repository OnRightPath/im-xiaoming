package sysmon

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

type staticHostInfo struct {
	hostname string
	osName   string
	kernel   string
	arch     string
	numCPU   int
	cpuModel string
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

func readProcessMetrics() ProcessMetrics {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ProcessMetrics{
		GoRoutines:    runtime.NumGoroutine(),
		MemAllocBytes: ms.Alloc,
		MemSysBytes:   ms.Sys,
	}
}
