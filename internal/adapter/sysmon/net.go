package sysmon

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type netRaw struct {
	name     string
	rxBytes  uint64
	txBytes  uint64
	physical bool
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
