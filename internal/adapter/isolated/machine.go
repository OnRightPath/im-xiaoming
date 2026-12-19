package isolated

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"im-xiaoming/internal/pkg/runner"
)

type Project struct {
	ID    string `json:"id"`
	Root  string `json:"root"`
	Trees string `json:"trees,omitempty"`
}

type Machine struct {
	MemoryMiB int       `json:"memoryMiB"`
	Projects  []Project `json:"projects"`
}

func (p Profile) validateMachine() error {
	if p.SSH == "" || !imageID.MatchString(p.Image) || !runner.ValidMemory(p.KVM.MemoryMiB) ||
		(p.Credential != "" || p.SOCKS != "") && !p.modelGateway() {
		return errors.New("KVM requires a fixed SSH target, immutable image, valid memory limit and host-managed credentials")
	}
	seen := make(map[string]bool)
	var roots []string
	for _, project := range p.KVM.Projects {
		if !runner.ValidShare(project.ID) || strings.HasSuffix(project.ID, "-trees") || seen[project.ID] || project.Root == "" {
			return errors.New("invalid or duplicate KVM share")
		}
		seen[project.ID] = true
		for _, root := range []string{project.Root, project.Trees} {
			if root == "" {
				continue
			}
			if !filepath.IsAbs(root) || root == "/" || filepath.Clean(root) != root || strings.ContainsAny(root, "\x00\n\r") {
				return errors.New("invalid KVM project root")
			}
			for _, other := range roots {
				if strings.HasPrefix(other+"/", root+"/") || strings.HasPrefix(root+"/", other+"/") {
					return errors.New("KVM share roots must be disjoint")
				}
			}
			roots = append(roots, root)
		}
	}
	return nil
}

func (p Profile) machineCommand(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "ssh", "-F", "/etc/im-xiaoming/ssh_config", "-T", "-a", "-x", "-oBatchMode=yes",
		"-oStrictHostKeyChecking=yes", "-oClearAllForwardings=yes", "-oControlMaster=no", "-oControlPath=none",
		"-oConnectTimeout=60", "-oServerAliveInterval=10", "-oServerAliveCountMax=2", "--", p.SSH, "im-launch")
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME")}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func (p Profile) ConfirmStopped(ctx context.Context, id string) error {
	if p.KVM == nil || !runner.ValidID(id) || p.validate() != nil {
		return errors.New("invalid cleanup target")
	}
	cmd := p.machineCommand(ctx)
	cmd.Args[len(cmd.Args)-1] = "im-stop"
	var request bytes.Buffer
	if err := runner.Send(&request, id); err != nil {
		return err
	}
	cmd.Stdin = &request
	return cmd.Run()
}

type Invocation struct {
	OnLaunch func(string)
	runner.Launch
	Check     func(context.Context) error
	ReadFiles func(context.Context) (map[string]runner.File, error)
}

func (p Profile) OpenGuest(ctx context.Context, invocation Invocation, secret string, stderr io.Writer) (*Session, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	if p.KVM == nil || invocation.Check == nil || invocation.MemoryMiB > p.KVM.MemoryMiB ||
		(invocation.Access == runner.Copy) != (invocation.ReadFiles != nil) {
		return nil, errors.New("invalid KVM invocation")
	}
	if invocation.ID == "" && invocation.Access != runner.Shared {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, err
		}
		invocation.ID = fmt.Sprintf("%x", nonce)
	}
	invocation.Version = runner.GuestVersion
	invocation.Release = runner.Release(p.Image, p.Command)
	manifest := runner.Manifest{Image: p.Image, Command: p.Command, Shares: map[string]bool{}}
	for _, project := range p.KVM.Projects {
		manifest.Shares[project.ID] = project.Trees != ""
	}
	if err := manifest.Validate(invocation.Launch); err != nil {
		return nil, err
	}
	start, gateway, err := startRequest(p, nil, secret)
	if err != nil {
		return nil, err
	}
	start.Access, start.Version, start.Gateway = invocation.Access, runner.GuestVersion, gateway != nil
	return p.connect(ctx, start, gateway, stderr, &invocation)
}

func (invocation Invocation) handshake(ctx context.Context, pipes io.ReadWriter, start *runner.Start, cancel context.CancelFunc) error {
	timer := time.AfterFunc(90*time.Second, cancel)
	defer timer.Stop()
	if err := runner.Send(pipes, invocation.Launch); err != nil {
		return err
	}
	var ready runner.Launch
	if err := runner.Receive(pipes, &ready, 2048); err != nil {
		return fmt.Errorf("guest preflight: %w", err)
	}
	if ready != invocation.Launch {
		return errors.New("KVM release or mount mismatch")
	}
	if err := invocation.Check(ctx); err != nil {
		return err
	}
	if invocation.OnLaunch != nil {
		invocation.OnLaunch(ready.ID)
	}
	if err := runner.Send(pipes, ready.ID); err != nil {
		return err
	}
	var started string
	if err := runner.Receive(pipes, &started, 128); err != nil {
		return fmt.Errorf("guest startup: %w", err)
	}
	if started != ready.ID {
		return errors.New("KVM startup identity mismatch")
	}
	if invocation.ReadFiles != nil {
		files, err := invocation.ReadFiles(ctx)
		if err != nil {
			return err
		}
		start.Files = files
	}
	if err := start.Validate(); err != nil {
		return err
	}
	if err := invocation.Check(ctx); err != nil {
		return err
	}
	return ctx.Err()
}
