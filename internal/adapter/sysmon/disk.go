package sysmon

import (
	"bufio"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

type diskIORaw struct {
	readSectors  uint64
	writeSectors uint64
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
