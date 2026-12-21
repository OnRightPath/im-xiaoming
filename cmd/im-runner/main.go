// im-runner runs only inside the disposable guest. Its first two streams
// are host-initiated (snapshot/patch and ACP). Reverse streams carry proxy and model requests.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/yamux"
	"im-xiaoming/internal/pkg/runner"
)

func main() {
	time.AfterFunc(runner.Lifetime, func() { os.Exit(124) })
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 {
		return errors.New("missing ACP command")
	}
	mode := runner.Access(os.Getenv("IM_GUEST_MODE"))
	if mode != "" {
		if err := guestReady(); err != nil {
			return err
		}
		for _, key := range []string{"IM_GUEST_MODE", "IM_GUEST_ID", "IM_GUEST_MIB", "IM_GUEST_TAG"} {
			os.Unsetenv(key)
		}
	}
	mux, err := yamux.Server(runner.Pipes{ReadCloser: os.Stdin, WriteCloser: os.Stdout}, runner.Config())
	if err != nil {
		return err
	}
	go func() { <-mux.CloseChan(); os.Exit(0) }()
	control, err := mux.Accept()
	if err != nil {
		return err
	}
	var start runner.Start
	if err = runner.Receive(control, &start, runner.MaxTotal*6+8<<20); err != nil {
		return err
	}
	if err = start.Validate(); err != nil {
		return err
	}
	if start.Access != mode {
		return errors.New("guest access mode mismatch")
	}
	if start.Access == "" || start.Access == runner.Copy {
		if err = runner.Materialize(start.Files); err != nil {
			return err
		}
	}
	acp, err := mux.Accept()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				s, err := mux.Open()
				if err != nil {
					return
				}
				defer s.Close()
				go func() { io.Copy(s, c); s.Close() }()
				io.Copy(c, s)
			}()
		}
	}()
	cmd := exec.Command(os.Args[1], os.Args[2:]...)
	cmd.Dir = runner.Workdir
	proxy := "http://" + listener.Addr().String()
	if start.Version == runner.GatewayVersion || start.Gateway {
		if start.Env["ANTHROPIC_API_KEY"] == "" {
			return errors.New("missing gateway credential")
		}
		start.Env["ANTHROPIC_BASE_URL"] = proxy
	}
	cmd.Env = childEnvironment(os.Environ(), start.Env, proxy)
	cmd.Stdout, cmd.Stderr = acp, os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	if err = cmd.Start(); err != nil {
		return err
	}
	go func() { io.Copy(input, acp); input.Close() }()
	go func() { cmd.Wait(); acp.Close() }()
	var op [1]byte
	if _, err = io.ReadFull(control, op[:]); err != nil {
		return err
	}
	if op[0] != 1 {
		return fmt.Errorf("unexpected control op %d", op[0])
	}
	if start.Access == runner.Shared || start.Access == runner.Empty {
		return errors.New("patch collection disabled")
	}
	// Freeze this process group while collecting. The host independently
	// validates the returned bytes and never trusts a guest-provided baseline.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGSTOP)
	changes, err := collect(runner.Workdir, start.Files)
	result := runner.Result{Changes: changes}
	if err != nil {
		result = runner.Result{Error: err.Error()}
	}
	if err = runner.Send(control, result); err != nil {
		return err
	}
	// Keep the container alive until the host has consumed the complete frame.
	_, err = io.Copy(io.Discard, control)
	return err
}

func childEnvironment(base []string, additional map[string]string, proxy string) []string {
	forced := map[string]bool{
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "http_proxy": true, "https_proxy": true,
		"NO_PROXY": true, "no_proxy": true,
	}
	for key := range additional {
		forced[key] = true
	}
	env := make([]string, 0, len(base)+len(additional)+6)
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || forced[key] || credentialEnvironmentKey(key) {
			continue
		}
		env = append(env, entry)
	}
	for key, value := range additional {
		env = append(env, key+"="+value)
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		env = append(env, key+"="+proxy)
	}
	env = append(env, "NO_PROXY=localhost,127.0.0.1", "no_proxy=localhost,127.0.0.1")
	return env
}

func credentialEnvironmentKey(key string) bool {
	key = strings.ToUpper(key)
	if key == "GOOGLE_APPLICATION_CREDENTIALS" || key == "AZURE_CLIENT_SECRET" {
		return true
	}
	for _, suffix := range []string{"_API_KEY", "_AUTH_TOKEN", "_ACCESS_TOKEN", "_TOKEN", "_SECRET", "_SECRET_KEY", "_PASSWORD", "_ACCESS_KEY", "_ACCESS_KEY_ID", "_SECRET_ACCESS_KEY", "_CREDENTIALS"} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

func collect(dir string, base map[string]runner.File) (map[string]*runner.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	changes := make(map[string]*runner.File)
	seen := map[string]bool{}
	var total, bytesRead int
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if strings.HasPrefix(path.Base(name), ".") || d.Name() == "node_modules" || d.Name() == "__pycache__" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !utf8.ValidString(name) || len(seen) >= runner.MaxFiles {
			return fs.ErrInvalid
		}
		old, exists := base[name]
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > runner.MaxFile {
			return fmt.Errorf("unsupported file %q", name)
		}
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !os.SameFile(opened, info) || !opened.Mode().IsRegular() || opened.Sys().(*syscall.Stat_t).Nlink != 1 {
			return fs.ErrInvalid
		}
		b, err := io.ReadAll(io.LimitReader(f, runner.MaxFile+1))
		if err != nil {
			return err
		}
		bytesRead += len(b)
		if bytesRead > runner.MaxTotal+runner.MaxPatch || len(b) > runner.MaxFile || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return fmt.Errorf("unsupported content %q", name)
		}
		seen[name] = true
		cur := runner.File{Text: string(b), Mode: old.Mode&0666 | opened.Mode()&0111}
		if !exists {
			cur.Mode |= 0644
		}
		if !exists || old != cur {
			total += len(b)
			if len(changes) >= runner.MaxChanges || total > runner.MaxPatch {
				return errors.New("patch too large")
			}
			changes[name] = &cur
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for name := range base {
		if !seen[name] {
			changes[name] = nil
		}
	}
	if len(changes) > runner.MaxChanges {
		return nil, errors.New("too many changes")
	}
	return changes, nil
}
