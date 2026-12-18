package runner

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

type Access string

const (
	GuestVersion        = 3
	Copy         Access = "copy"
	Empty        Access = "empty"
	Shared       Access = "shared"
	LightMiB            = 512
	BudgetMiB           = 2048
)

var shareID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,23}$`)
var taskID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var imageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func ValidShare(id string) bool { return shareID.MatchString(id) }
func ValidID(id string) bool    { return taskID.MatchString(id) }
func ValidMemory(mib int) bool  { return mib == LightMiB || mib == 1024 || mib == BudgetMiB }

type Resource struct {
	Access Access
	Share  string
	Tree   string
}

func (resource Resource) Validate() error {
	switch resource.Access {
	case Empty, Copy:
		if resource.Share == "" && resource.Tree == "" {
			return nil
		}
	case Shared:
		if ValidShare(resource.Share) && (resource.Tree == "" || ValidID(resource.Tree)) {
			return nil
		}
	}
	return errors.New("invalid guest workspace")
}

type Launch struct {
	Version   int
	ID        string
	Release   string
	MemoryMiB int
	Resource
}

func Release(image string, command []string) string {
	data, _ := json.Marshal(append([]string{image}, command...))
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

type Manifest struct {
	Image   string          `json:"image"`
	Command []string        `json:"command"`
	Shares  map[string]bool `json:"shares"`
}

func (manifest Manifest) Validate(launch Launch) error {
	if launch.Version != GuestVersion || !ValidID(launch.ID) || !ValidMemory(launch.MemoryMiB) ||
		!imageID.MatchString(manifest.Image) || len(manifest.Command) == 0 || manifest.Command[0] == "" ||
		launch.Release != Release(manifest.Image, manifest.Command) {
		return errors.New("invalid guest release, task or limits")
	}
	if launch.Access == Shared {
		trees, ok := manifest.Shares[launch.Share]
		if !ok || launch.Tree != "" && !trees {
			return errors.New("unregistered guest share")
		}
	}
	return launch.Resource.Validate()
}

func DockerArgs(image string, command []string, memoryMiB int, mounts []string) []string {
	limit := fmt.Sprintf("%dm", memoryMiB)
	args := []string{"run", "--pull=never", "--rm", "-i", "--init", "--network=none", "--log-driver=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=1000:1000", "--pids-limit=256", "--memory=" + limit, "--cpus=2",
		"--tmpfs=/tmp:rw,nosuid,nodev,size=512m,mode=1777"}
	if len(mounts) == 0 {
		args = append(args, "--tmpfs="+Workdir+":rw,nosuid,nodev,size=512m,uid=1000,gid=1000,mode=0700")
	} else {
		args = append(args, "--memory-swap="+limit)
	}
	args = append(args, mounts...)
	args = append(args, "--env=HOME=/tmp/home", "--entrypoint=/usr/local/bin/im-runner", image)
	return append(args, command...)
}
