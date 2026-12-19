package acp

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

type memorySample struct {
	available uint64
	pressure  float64
	swapped   uint64
}

func readGuestMemory() (memorySample, error) {
	var sample memorySample
	info, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return sample, err
	}
	for line := range strings.SplitSeq(string(info), "\n") {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			value, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(rest, " kB")), 10, 64)
			if err != nil {
				return sample, err
			}
			sample.available = value / 1024
			break
		}
	}
	if sample.available == 0 {
		return sample, errors.New("宿主可用内存不足")
	}
	if pressure, err := os.ReadFile("/proc/pressure/memory"); err == nil {
		for line := range strings.SplitSeq(string(pressure), "\n") {
			if rest, ok := strings.CutPrefix(line, "full avg10="); ok {
				value, _, _ := strings.Cut(rest, " ")
				sample.pressure, _ = strconv.ParseFloat(value, 64)
			}
		}
	}
	if stats, err := os.ReadFile("/proc/vmstat"); err == nil {
		for line := range strings.SplitSeq(string(stats), "\n") {
			if rest, ok := strings.CutPrefix(line, "pswpout "); ok {
				sample.swapped, _ = strconv.ParseUint(rest, 10, 64)
				break
			}
		}
	}
	return sample, nil
}

type memoryGate struct {
	paused  bool
	stable  time.Time
	swapped uint64
}

func (gate *memoryGate) ready(now time.Time, sample memorySample) bool {
	if sample.available < 1024 || sample.pressure >= 1 {
		gate.paused = true
	}
	if !gate.paused {
		return true
	}
	if sample.available < 1536 || sample.pressure >= 0.5 || gate.swapped != sample.swapped {
		gate.stable = time.Time{}
	} else if gate.stable.IsZero() {
		gate.stable = now
	} else if now.Sub(gate.stable) >= 30*time.Second {
		*gate = memoryGate{}
		return true
	}
	gate.swapped = sample.swapped
	return false
}

func (pool *guestPool) reserve(ctx context.Context, memory int, background bool, progress func(string)) (func(), error) {
	if memory != 0 {
		progress("等待隔离执行名额")
	}
	for {
		free, err := pool.acquire(ctx, memory, background)
		if err != nil || memory == 0 {
			return free, err
		}
		sample, err := readGuestMemory()
		if err != nil {
			free()
			return nil, err
		}
		pool.mu.Lock()
		ready := pool.pressure.ready(time.Now(), sample)
		pool.mu.Unlock()
		if ready {
			return free, nil
		}
		free()
		progress("等待宿主内存恢复")
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
