package main

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"im-xiaoming/internal/pkg/runner"
)

func guestReady() error {
	id := os.Getenv("IM_GUEST_ID")
	if !runner.ValidID(id) {
		return errors.New("invalid task ID")
	}
	mib, err := strconv.Atoi(os.Getenv("IM_GUEST_MIB"))
	if err != nil || !runner.ValidMemory(mib) || os.Geteuid() != 1000 {
		return errors.New("invalid guest limits or user")
	}
	for name, want := range map[string]string{"memory.max": strconv.Itoa(mib << 20), "memory.swap.max": "0"} {
		raw, err := os.ReadFile("/sys/fs/cgroup/" + name)
		if err != nil || strings.TrimSpace(string(raw)) != want {
			return errors.New("guest memory limit not applied")
		}
	}
	table, err := runner.MountTable()
	if err != nil {
		return err
	}
	switch runner.Access(os.Getenv("IM_GUEST_MODE")) {
	case runner.Shared:
		tag := os.Getenv("IM_GUEST_TAG")
		if !runner.ValidShare(strings.TrimSuffix(tag, "-trees")) {
			return errors.New("invalid guest share")
		}
		if err := runner.CheckMount(table, runner.Workdir, "virtiofs", tag, "rw"); err != nil {
			return err
		}
		if err := runner.CheckMount(table, runner.Workdir+"/.git", "", "", "ro"); err != nil {
			return err
		}
		if err := runner.CheckGitMask(runner.Workdir+"/.git", !strings.HasSuffix(tag, "-trees")); err != nil {
			return err
		}
	case runner.Empty, runner.Copy:
		if err := runner.CheckMount(table, runner.Workdir, "tmpfs", "", "rw"); err != nil {
			return err
		}
	default:
		return errors.New("missing guest mode")
	}
	return runner.Send(os.Stdout, id)
}
