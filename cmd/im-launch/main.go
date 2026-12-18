package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"im-xiaoming/internal/pkg/runner"
)

const configDir = "/etc/im-xiaoming"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	preflight := time.AfterFunc(90*time.Second, func() { os.Exit(124) })
	defer preflight.Stop()
	switch os.Getenv("SSH_ORIGINAL_COMMAND") {
	case "im-stop":
		var id string
		if err := runner.Receive(os.Stdin, &id, 128); err != nil || !runner.ValidID(id) {
			return errors.New("missing task ID")
		}
		return stop("/run/im-xiaoming", id, removeContainer)
	case "im-launch":
	default:
		return errors.New("unsupported guest request")
	}
	var manifest runner.Manifest
	data, err := os.ReadFile(configDir + "/guest.json")
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid guest manifest")
	}
	var launch runner.Launch
	if err := runner.Receive(os.Stdin, &launch, 2048); err != nil {
		return err
	}
	if err := manifest.Validate(launch); err != nil {
		return err
	}
	flags, err := mounts(launch)
	if err != nil {
		return err
	}
	if err := runner.Send(os.Stdout, launch); err != nil {
		return err
	}
	var confirmed string
	if runner.Receive(os.Stdin, &confirmed, 128) != nil || confirmed != launch.ID {
		return errors.New("unconfirmed launch")
	}
	if !preflight.Stop() {
		return errors.New("guest preflight timed out")
	}
	lease, err := lockTask("/run/im-xiaoming", launch.ID, true)
	if err != nil {
		return err
	}
	defer lease.Close()
	defer os.Remove(lease.Name())
	flags = append(flags, "--name=im-"+launch.ID, "--env=IM_GUEST_MODE="+string(launch.Access), "--env=IM_GUEST_ID="+launch.ID, "--env=IM_GUEST_MIB="+strconv.Itoa(launch.MemoryMiB))
	args := runner.DockerArgs(manifest.Image, manifest.Command, launch.MemoryMiB, flags)
	ctx, cancel := context.WithTimeout(context.Background(), runner.Lifetime)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/docker", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if err != nil {
		if cleanupErr := removeContainer(launch.ID); cleanupErr != nil {
			return cleanupErr
		}
	}
	return err
}

func mounts(launch runner.Launch) ([]string, error) {
	resource := launch.Resource
	if resource.Access != runner.Shared {
		return []string{"--tmpfs=" + runner.Workdir + ":rw,nosuid,nodev,size=512m,uid=1000,gid=1000,mode=0700"}, nil
	}
	tag := resource.Share
	if resource.Tree != "" {
		tag += "-trees"
	}
	root := "/srv/im/" + tag
	table, err := runner.MountTable()
	if err != nil {
		return nil, err
	}
	if err := runner.CheckMount(table, root, "virtiofs", tag, "rw"); err != nil {
		return nil, err
	}
	proofRoot := filepath.Join(root, ".git")
	if resource.Tree != "" {
		proofRoot = root
		root = filepath.Join(root, resource.Tree)
	}
	if proof, err := os.Lstat(filepath.Join(proofRoot, "im-ready-"+launch.ID)); err != nil || !proof.Mode().IsRegular() || proof.Size() != 0 {
		return nil, errors.New("guest share does not match authorized host directory")
	}
	if real, err := filepath.EvalSymlinks(root); err != nil || real != root {
		return nil, errors.New("invalid project mount")
	}
	info, err := os.Lstat(filepath.Join(root, ".git"))
	if err != nil {
		return nil, err
	}
	mask := configDir + "/mask/directory"
	if resource.Tree != "" {
		mask = configDir + "/mask/file"
	}
	if resource.Tree == "" && !info.IsDir() || resource.Tree != "" && !info.Mode().IsRegular() {
		return nil, errors.New("unexpected Git metadata type")
	}
	if err := runner.CheckGitMask(mask, resource.Tree == ""); err != nil {
		return nil, err
	}
	return []string{"--mount=type=bind,src=" + root + ",dst=" + runner.Workdir + ",bind-recursive=disabled",
		"--mount=type=bind,src=" + mask + ",dst=" + runner.Workdir + "/.git,readonly",
		"--env=IM_GUEST_TAG=" + tag}, nil
}

func lockTask(dir, id string, starting bool) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(dir, id), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, err
	}
	if info, err := file.Stat(); err != nil || starting && info.Size() != 0 {
		file.Close()
		return nil, errors.New("task already closed")
	}
	return file, nil
}

func removeContainer(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := "im-" + id
	query := func() ([]byte, error) {
		return exec.CommandContext(ctx, "/usr/bin/docker", "ps", "-aq", "--filter", "name=^/"+name+"$").Output()
	}
	data, err := query()
	if err != nil || len(data) == 0 {
		return err
	}
	if err := exec.CommandContext(ctx, "/usr/bin/docker", "rm", "-f", name).Run(); err != nil {
		return err
	}
	data, err = query()
	if err != nil || len(data) != 0 {
		return errors.New("container still active")
	}
	return nil
}

func stop(dir, id string, remove func(string) error) error {
	lease, err := lockTask(dir, id, false)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		if err := remove(id); err != nil {
			return err
		}
		lease, err = lockTask(dir, id, false)
	}
	if err != nil {
		return err
	}
	defer lease.Close()
	if err := remove(id); err != nil {
		return err
	}
	_, err = lease.WriteString("closed")
	return err
}
