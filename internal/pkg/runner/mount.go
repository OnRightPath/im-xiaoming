package runner

import (
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
)

func CheckGitMask(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if owner, ok := info.Sys().(*syscall.Stat_t); !ok || owner.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errors.New("untrusted Git mask")
	}
	if !directory && info.Mode().IsRegular() && info.Size() == 0 {
		return nil
	}
	if directory && info.IsDir() {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		if _, err := file.Readdirnames(1); err == io.EOF {
			return nil
		}
	}
	return errors.New("expected empty Git mask")
}

func CheckMount(table, target, fsType, source, access string) error {
	for _, line := range strings.Split(table, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		fields, device := strings.Fields(left), strings.Fields(right)
		if len(fields) < 6 || len(device) < 2 || fields[4] != target {
			continue
		}
		if (fsType == "" || device[0] == fsType) && (source == "" || device[1] == source) && strings.Contains(","+fields[5]+",", ","+access+",") {
			return nil
		}
	}
	return errors.New("required guest mount unavailable")
}

func MountTable() (string, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	return string(data), err
}
