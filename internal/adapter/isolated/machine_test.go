package isolated

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/pkg/runner"
)

func TestMachineTemplates(test *testing.T) {
	const dir = "../../../deploy/isolated/kvm/"
	profiles, err := Load(dir + "profiles.json")
	require.NoError(test, err)
	profile := profiles["isolated-claude-kvm"]
	require.NotNil(test, profile.KVM)
	data, err := os.ReadFile(dir + "guest.json")
	require.NoError(test, err)
	var manifest runner.Manifest
	require.NoError(test, json.Unmarshal(data, &manifest))
	request := runner.Launch{Version: runner.GuestVersion, ID: strings.Repeat("a", 32), MemoryMiB: profile.KVM.MemoryMiB, Release: runner.Release(profile.Image, profile.Command), Resource: runner.Resource{Access: runner.Shared, Share: profile.KVM.Projects[0].ID}}
	require.NoError(test, manifest.Validate(request))
	request.Tree = strings.Repeat("b", 32)
	require.NoError(test, manifest.Validate(request))
	request.Access = runner.Empty
	require.Error(test, manifest.Validate(request))
	request.Access = runner.Shared
	request.Tree = "../project"
	require.Error(test, manifest.Validate(request))
	request.Tree = ""
	request.Release = "different"
	require.Error(test, manifest.Validate(request))
	args := profile.command(test.Context()).Args
	require.True(test, slices.Contains(args, "/etc/im-xiaoming/ssh_config"))
	require.NotContains(test, strings.Join(args, " "), "/srv/projects")
	for _, change := range []func(*Profile){
		func(profile *Profile) { profile.SSH = "" },
		func(profile *Profile) { profile.KVM.MemoryMiB = 4096 },
		func(profile *Profile) { profile.Image = "local/image" },
		func(profile *Profile) { profile.Credential = "AGENT_TOKEN" },
		func(profile *Profile) { profile.KVM.Projects[0].Trees = profile.KVM.Projects[0].Root + "/nested" },
	} {
		modified := profile.Clone()
		change(&modified)
		require.Error(test, modified.Validate())
		require.NoError(test, profile.Validate())
	}
}

func TestGuestPreflight(test *testing.T) {
	for _, fail := range []string{"", "binding", "check", "started", "revoked"} {
		test.Run("case-"+fail, func(test *testing.T) {
			client, guest := net.Pipe()
			defer client.Close()
			client.SetDeadline(time.Now().Add(2 * time.Second))
			ctx, cancel := context.WithCancel(test.Context())
			defer cancel()
			checks, reads := 0, 0
			invocation := Invocation{Launch: runner.Launch{ID: strings.Repeat("a", 32), MemoryMiB: runner.LightMiB, Resource: runner.Resource{Access: runner.Copy}},
				Check: func(context.Context) error {
					checks++
					if fail == "check" || fail == "revoked" && checks == 2 {
						return errors.New("denied")
					}
					return nil
				}, ReadFiles: func(context.Context) (map[string]runner.File, error) {
					reads++
					return map[string]runner.File{"selected": {Text: "test"}}, nil
				},
			}
			go func() {
				defer guest.Close()
				var launch runner.Launch
				if runner.Receive(guest, &launch, 2048) != nil {
					return
				}
				if fail == "binding" {
					launch.Access = runner.Shared
				}
				if runner.Send(guest, launch) != nil {
					return
				}
				var confirmed string
				if runner.Receive(guest, &confirmed, 128) != nil || confirmed != launch.ID {
					return
				}
				if fail == "started" {
					confirmed = "unexpected"
				}
				_ = runner.Send(guest, confirmed)
			}()
			start := runner.Start{Access: runner.Copy, Version: runner.GuestVersion}
			err := invocation.handshake(ctx, client, &start, cancel)
			if fail == "" {
				require.NoError(test, err)
				require.Equal(test, 2, checks)
				require.Equal(test, 1, reads)
				require.Equal(test, "test", start.Files["selected"].Text)
			} else {
				require.Error(test, err)
				if fail != "revoked" {
					require.Zero(test, reads)
				}
			}
		})
	}
}
