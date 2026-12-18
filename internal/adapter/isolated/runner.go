// Package isolated starts a stateless ACP worker locally or in a trusted VM.
// Profiles come from the operator, never from prompts or the exported repository.
package isolated

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"

	"im-xiaoming/internal/pkg/runner"
)

type Profile struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Image      string        `json:"image"`
	Command    []string      `json:"command"`
	SSH        string        `json:"ssh,omitempty"`
	SOCKS      string        `json:"socks,omitempty"`
	Hosts      []string      `json:"hosts,omitempty"`
	Credential string        `json:"credential,omitempty"`
	Paused     PausedOptions `json:"paused,omitzero"`
}

// PausedOptions remembers the last configured values for the admin editor.
// Only the top-level fields grant the runner access. Credential is a name, never a secret.
type PausedOptions struct {
	SSH        string   `json:"ssh,omitempty"`
	SOCKS      string   `json:"socks,omitempty"`
	Hosts      []string `json:"hosts,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

func (p Profile) Clone() Profile {
	p.Command = slices.Clone(p.Command)
	p.Hosts = slices.Clone(p.Hosts)
	p.Paused.Hosts = slices.Clone(p.Paused.Hosts)
	return p
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,53}$`)
var imageName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/@:-]+$`)
var domain = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*\.)+[a-z]{2,}$`)
var credentialName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,62}_(API_KEY|AUTH_TOKEN|ACCESS_TOKEN|TOKEN|SECRET_KEY|PASSWORD)$`)

func (p Profile) validate() error {
	if !identifier.MatchString(p.ID) || !strings.HasPrefix(p.ID, "isolated-") || strings.TrimSpace(p.Name) == "" || len(p.Name) > 120 || !imageName.MatchString(p.Image) || len(p.Image) > 256 || len(p.Command) == 0 || len(p.Command) > 32 || strings.TrimSpace(p.Command[0]) == "" ||
		p.SSH != "" && !identifier.MatchString(p.SSH) {
		return errors.New("invalid isolated agent profile")
	}
	for _, arg := range p.Command {
		if len(arg) > 4096 || strings.ContainsRune(arg, 0) {
			return errors.New("invalid isolated agent command")
		}
	}
	if p.Paused.SSH != "" && (p.SSH != "" || !identifier.MatchString(p.Paused.SSH)) ||
		p.Paused.Credential != "" && p.Credential != "" || p.Paused.SOCKS != "" && p.SOCKS != "" {
		return errors.New("invalid paused isolated options")
	}
	for _, key := range []string{p.Credential, p.Paused.Credential} {
		if key != "" && !credentialName.MatchString(key) {
			return errors.New("invalid isolated credential field")
		}
	}
	if err := validateEgress(p.SOCKS, p.Hosts); err != nil {
		return err
	}
	return validateEgress(p.Paused.SOCKS, p.Paused.Hosts)
}

func validateEgress(socks string, hosts []string) error {
	if len(hosts) > 64 {
		return errors.New("too many isolated egress hosts")
	}
	if len(hosts) > 0 || socks != "" {
		addr, err := netip.ParseAddrPort(socks)
		if err != nil || addr.Port() == 0 || !addr.Addr().IsLoopback() || len(hosts) == 0 {
			return errors.New("a loopback SOCKS5 endpoint and exact hosts are required")
		}
		for _, h := range hosts {
			if !domain.MatchString(h) {
				return errors.New("invalid egress host")
			}
		}
	}
	return nil
}

func (p Profile) Validate() error {
	return p.validate()
}

func Load(file string) (map[string]Profile, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var profiles []Profile
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&profiles); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid profile list")
	}
	result := make(map[string]Profile)
	for _, p := range profiles {
		if err = p.validate(); err != nil {
			return nil, err
		}
		if _, ok := result[p.ID]; ok {
			return nil, errors.New("duplicate isolated agent")
		}
		result[p.ID] = p
	}
	return result, nil
}

var imageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Resolve mutable tags on the same Docker daemon that will run the worker.
// Launch by content ID so a retag cannot change an approved invocation.
func (p Profile) ResolveImage(ctx context.Context) (string, error) {
	if err := p.validate(); err != nil {
		return "", err
	}
	if imageID.MatchString(p.Image) {
		return p.Image, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	b, err := p.docker(ctx, []string{"image", "inspect", "--format", "{{.Id}}", p.Image}).Output()
	id := strings.TrimSpace(string(b))
	if err != nil || !imageID.MatchString(id) {
		return "", errors.New("无法确认隔离镜像，请检查运行位置和本地镜像")
	}
	return id, nil
}

func (p Profile) command(ctx context.Context) *exec.Cmd {
	args := []string{"run", "--pull=never", "--rm", "-i", "--init", "--network=none", "--log-driver=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=1000:1000", "--pids-limit=256", "--memory=2g", "--cpus=2",
		"--tmpfs=/tmp:rw,nosuid,nodev,size=512m,mode=1777",
		"--tmpfs=" + runner.Workdir + ":rw,nosuid,nodev,size=512m,uid=1000,gid=1000,mode=0700",
		"--env=HOME=/tmp/home", "--entrypoint=/usr/local/bin/im-runner", p.Image}
	args = append(args, p.Command...)
	return p.docker(ctx, args)
}

func (p Profile) docker(ctx context.Context, args []string) *exec.Cmd {
	bin := "docker"
	if p.SSH != "" {
		// OpenSSH combines the remote argv into a single shell command.
		for i, arg := range args {
			args[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
		}
		args = []string{"-T", "-a", "-x", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oClearAllForwardings=yes", "-oControlMaster=no", "-oControlPath=none", "-oConnectTimeout=10", "--", p.SSH, "docker " + strings.Join(args, " ")}
		bin = "ssh"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + os.Getenv("HOME"), "DOCKER_CONFIG=/nonexistent"}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

type Session struct {
	net.Conn
	control net.Conn
	mux     *yamux.Session
	cancel  context.CancelFunc
	done    chan struct{}
	once    sync.Once
}

func Open(ctx context.Context, p Profile, files map[string]runner.File, secret string, stderr io.Writer) (*Session, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	start, gateway, err := startRequest(p, files, secret)
	if err != nil {
		return nil, err
	}
	return p.open(ctx, start, gateway, stderr)
}

func (p Profile) open(ctx context.Context, start runner.Start, gateway *modelGateway, stderr io.Writer) (*Session, error) {
	runCtx, cancel := context.WithTimeout(ctx, runner.Lifetime)
	cmd := p.command(runCtx)
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		stdout.Close()
		return nil, err
	}
	pipes := runner.Pipes{ReadCloser: stdout, WriteCloser: stdin}
	if err = cmd.Start(); err != nil {
		cancel()
		pipes.Close()
		return nil, err
	}
	s := &Session{done: make(chan struct{}), cancel: cancel}
	go func() { cmd.Wait(); close(s.done) }()
	s.mux, err = yamux.Client(pipes, runner.Config())
	if err != nil {
		cancel()
		pipes.Close()
		return nil, err
	}
	if s.control, err = s.mux.Open(); err == nil {
		s.control.SetDeadline(time.Now().Add(30 * time.Second))
		err = runner.Send(s.control, start)
	}
	if err == nil {
		s.Conn, err = s.mux.Open()
	}
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("start isolated runner: %w", err)
	}
	go serveEgress(runCtx, s.mux, p, gateway)
	return s, nil
}

func (s *Session) Collect() (map[string]*runner.File, error) {
	s.control.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := s.control.Write([]byte{1}); err != nil {
		return nil, err
	}
	var result runner.Result
	if err := runner.Receive(s.control, &result, runner.MaxPatch*6+1<<20); err != nil {
		return nil, fmt.Errorf("incomplete isolated patch: %w", err)
	}
	if result.Error != "" || result.Changes == nil {
		return nil, fmt.Errorf("isolated patch rejected: %.256s", result.Error)
	}
	return result.Changes, nil
}

func (s *Session) Close() error {
	s.once.Do(func() {
		// EOF terminates the guest even when the docker CLI is disconnected.
		s.mux.Close()
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
		}
		s.cancel()
	})
	return nil
}
