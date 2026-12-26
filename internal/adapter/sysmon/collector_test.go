package sysmon

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestComputeCPUDeltas(t *testing.T) {
	raw1 := `cpu  1000 100 500 8000 400 0 0 0 0 0
cpu0 500 50 250 4000 200 0 0 0 0 0
cpu1 500 50 250 4000 200 0 0 0 0 0
intr 12345
`
	raw2 := `cpu  1250 150 600 8450 450 50 50 0 0 0
cpu0 700 50 300 4200 250 0 0 0 0 0
cpu1 550 100 300 4250 200 50 50 0 0 0
`
	t1, c1 := parseProcStat(raw1)
	t2, c2 := parseProcStat(raw2)

	res := computeCPUDeltas(
		rawSample{cpuTotal: t1, cpuCores: c1},
		rawSample{cpuTotal: t2, cpuCores: c2},
	)
	// Total delta: user+250, nice+50, sys+100, idle+450, iowait+50, irq+50, softirq+50 = 1000
	// Active = 1000 - (450+50) = 500 => 50.0%
	// User = (250+50)/1000 = 30.0%
	// System = (100+50+50)/1000 = 20.0%
	// IOWait = 50/1000 = 5.0%
	if res.TotalPct != 50.0 {
		t.Fatalf("expected TotalPct=50.0, got %.1f", res.TotalPct)
	}
	if res.UserPct != 30.0 {
		t.Fatalf("expected UserPct=30.0, got %.1f", res.UserPct)
	}
	if res.SystemPct != 20.0 {
		t.Fatalf("expected SystemPct=20.0, got %.1f", res.SystemPct)
	}
	if res.IOWaitPct != 5.0 {
		t.Fatalf("expected IOWaitPct=5.0, got %.1f", res.IOWaitPct)
	}
	if len(res.Cores) != 2 {
		t.Fatalf("expected 2 cores, got %d", len(res.Cores))
	}
	// cpu0: total delta = 200+0+50+200+50 = 500, idle+iowait = 250 => 50%
	if res.Cores[0] != 50.0 || res.Cores[1] != 50.0 {
		t.Fatalf("unexpected core pcts: %+v", res.Cores)
	}
}

func TestParseMemInfo(t *testing.T) {
	raw := `MemTotal:        8000000 kB
MemFree:         2000000 kB
MemAvailable:    4000000 kB
Buffers:          500000 kB
Cached:          1200000 kB
SReclaimable:     300000 kB
SwapTotal:       4000000 kB
SwapFree:        3000000 kB
`
	m := parseMemInfo(raw)
	if m.TotalBytes != 8000000*1024 {
		t.Fatalf("unexpected total: %d", m.TotalBytes)
	}
	if m.UsedBytes != 4000000*1024 || m.UsedPct != 50.0 {
		t.Fatalf("expected 50%% used, got used=%d pct=%.1f", m.UsedBytes, m.UsedPct)
	}
	if m.UsedBytes+m.CacheReclaimableBytes+m.FreeBytes != m.TotalBytes {
		t.Fatalf("stacked memory segments do not sum to total: %d + %d + %d != %d",
			m.UsedBytes, m.CacheReclaimableBytes, m.FreeBytes, m.TotalBytes)
	}
	if m.SwapUsedPct != 25.0 {
		t.Fatalf("expected swap 25%%, got %.1f", m.SwapUsedPct)
	}
}

func TestComputeNetworkDeltas_AvoidsDoubleCount(t *testing.T) {
	raw1 := `Inter-| Receive | Transmit
 face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed
    lo: 1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0
wlp2s0: 10000 10 0 0 0 0 0 0 20000 10 0 0 0 0 0 0
  tun0: 10000 10 0 0 0 0 0 0 20000 10 0 0 0 0 0 0
docker0: 500 5 0 0 0 0 0 0 500 5 0 0 0 0 0 0
`
	raw2 := `Inter-| Receive | Transmit
 face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed
    lo: 99999 10 0 0 0 0 0 0 99999 10 0 0 0 0 0 0
wlp2s0: 12000 12 0 0 0 0 0 0 24000 12 0 0 0 0 0 0
  tun0: 12000 12 0 0 0 0 0 0 24000 12 0 0 0 0 0 0
docker0: 700 7 0 0 0 0 0 0 900 7 0 0 0 0 0 0
`
	n1 := parseProcNetDev(raw1, isPhysicalNetNameHeuristic)
	n2 := parseProcNetDev(raw2, isPhysicalNetNameHeuristic)

	res := computeNetworkDeltas(rawSample{net: n1}, rawSample{net: n2}, 2.0)
	// Only wlp2s0 is physical -> rx delta 2000 / 2s = 1000 B/s, tx delta 4000 / 2s = 2000 B/s
	if res.RxBytesPerSec != 1000 || res.TxBytesPerSec != 2000 {
		t.Fatalf("expected rx=1000 tx=2000, got rx=%.1f tx=%.1f", res.RxBytesPerSec, res.TxBytesPerSec)
	}
	// Interfaces should list wlp2s0 first (physical), then tun0, docker0 (lo excluded).
	if len(res.Interfaces) != 3 || res.Interfaces[0].Name != "wlp2s0" || !res.Interfaces[0].Physical {
		t.Fatalf("unexpected interfaces order: %+v", res.Interfaces)
	}
}

func TestParseProcDiskStats_WholeDisksOnly(t *testing.T) {
	raw := ` 259       0 nvme0n1 100 0 1000 0 50 0 2000 0 0 0 0
 259       1 nvme0n1p1 10 0 100 0 5 0 200 0 0 0 0
 259       3 nvme0n1p3 90 0 900 0 45 0 1800 0 0 0 0
   7       0 loop0 50 0 500 0 0 0 0 0 0 0 0
 253       0 dm-0 90 0 900 0 45 0 1800 0 0 0 0
`
	got := parseProcDiskStats(raw)
	if got.readSectors != 1000 || got.writeSectors != 2000 {
		t.Fatalf("expected read=1000 write=2000 (whole disk only), got %+v", got)
	}
}

func TestParseProcMounts_DeduplicatesBtrfsAndSkipsVirtual(t *testing.T) {
	raw := `/dev/nvme0n1p3 / btrfs rw,subvol=/root 0 0
/dev/nvme0n1p3 /home btrfs rw,subvol=/home 0 0
/dev/nvme0n1p2 /boot ext4 rw 0 0
tmpfs /tmp tmpfs rw 0 0
overlay /var/lib/docker/rootfs/overlayfs/abc overlay rw 0 0
sshfs /home/alice/mounts/remote fuse.sshfs rw 0 0
efivarfs /sys/firmware/efi/efivars efivarfs rw 0 0
`
	mounts := parseProcMounts(raw)
	if len(mounts) != 2 {
		t.Fatalf("expected 2 deduplicated real mounts, got %d: %+v", len(mounts), mounts)
	}
	foundRoot, foundBoot := false, false
	for _, m := range mounts {
		if m.mount == "/" && m.device == "/dev/nvme0n1p3" {
			foundRoot = true
		}
		if m.mount == "/boot" && m.device == "/dev/nvme0n1p2" {
			foundBoot = true
		}
	}
	if !foundRoot || !foundBoot {
		t.Fatalf("unexpected mounts: %+v", mounts)
	}
}

func TestCollectorLive_AndConcurrent(t *testing.T) {
	c := NewCollector()
	c.coldWait = 40 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	results := make([]*HostMetrics, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			m, err := c.Collect(ctx)
			if err != nil {
				t.Errorf("Collect failed: %v", err)
				return
			}
			results[idx] = m
		}(i)
	}
	wg.Wait()

	m := results[0]
	if m == nil {
		t.Fatal("nil metrics")
	}
	if m.NumCPU <= 0 || m.Memory.TotalBytes == 0 || m.Hostname == "" {
		t.Fatalf("incomplete live host metrics: %+v", m)
	}
	if len(m.CPU.Cores) == 0 {
		t.Fatalf("expected per-core stats on Linux")
	}
	if m.Thermal.Sensors == nil {
		t.Fatalf("expected non-nil thermal sensors slice")
	}
	if m.Thermal.Available {
		if m.Thermal.PrimaryC == nil || m.Thermal.MaxC == nil || len(m.Thermal.Sensors) == 0 {
			t.Fatalf("incomplete thermal snapshot when available: %+v", m.Thermal)
		}
		t.Logf("live thermal: primary=%s %.1fC max=%s %.1fC sensors=%d",
			m.Thermal.Primary, *m.Thermal.PrimaryC, m.Thermal.MaxSensor, *m.Thermal.MaxC, len(m.Thermal.Sensors))
		for _, s := range m.Thermal.Sensors {
			t.Logf("  sensor id=%s cat=%s name=%q chip=%q temp=%.1fC high=%v crit=%v",
				s.ID, s.Category, s.Name, s.Chip, s.TempC, s.HighC, s.CritC)
		}
	}
}
