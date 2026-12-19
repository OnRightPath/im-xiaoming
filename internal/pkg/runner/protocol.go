// Package runner is the versioned, bounded wire format shared by the guest
// executable and the trusted ACP launcher. No host paths travel on this channel.
package runner

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"time"

	"github.com/hashicorp/yamux"
)

const (
	GatewayVersion = 2
	Workdir        = "/workspace"
	MaxFile        = 1 << 20
	MaxFiles       = 8000
	MaxTotal       = 24 << 20
	MaxChanges     = 150
	MaxPatch       = 4 << 20
	Lifetime       = time.Hour
)

type File struct {
	Text string      `json:"text"`
	Mode fs.FileMode `json:"mode"`
}

type Start struct {
	Version int
	Access  Access
	Gateway bool
	Files   map[string]File
	Env     map[string]string
}

func (start Start) Validate() error {
	switch start.Version {
	case 1, GatewayVersion:
		if start.Access == "" && !start.Gateway {
			return nil
		}
	case GuestVersion:
		switch start.Access {
		case Copy:
			if start.Files != nil {
				return nil
			}
		case Shared, Empty:
			if start.Files == nil {
				return nil
			}
		}
	}
	return errors.New("invalid runner protocol or workspace mode")
}

// A nil value is an explicit deletion. Omitted files are unchanged.
type Result struct {
	Changes map[string]*File
	Error   string
}

type Pipes struct {
	io.ReadCloser
	io.WriteCloser
}

func (p Pipes) Close() error { return errors.Join(p.ReadCloser.Close(), p.WriteCloser.Close()) }

func Config() *yamux.Config {
	c := yamux.DefaultConfig()
	c.AcceptBacklog = 16
	c.StreamOpenTimeout = 15 * time.Second
	c.LogOutput = io.Discard
	return c
}

func Send(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(b))); err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

func Receive(r io.Reader, v any, maxBytes int) error {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return err
	}
	if n == 0 || n > uint32(maxBytes) {
		return errors.New("invalid runner frame size")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func Materialize(files map[string]File) error {
	root, err := os.OpenRoot(Workdir)
	if err != nil {
		return err
	}
	defer root.Close()
	for name, f := range files {
		if !fs.ValidPath(name) || name == "." {
			return fs.ErrInvalid
		}
		if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		if err := root.WriteFile(name, []byte(f.Text), 0600|f.Mode&0111); err != nil {
			return err
		}
	}
	return nil
}
