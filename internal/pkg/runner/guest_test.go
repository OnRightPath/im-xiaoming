package runner

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGuestAccessModes(test *testing.T) {
	for _, start := range []Start{{Version: 1}, {Version: GatewayVersion}, {Version: GuestVersion, Access: Empty}, {Version: GuestVersion, Access: Shared, Gateway: true}, {Version: GuestVersion, Access: Copy, Files: map[string]File{}}} {
		require.NoError(test, start.Validate())
	}
	for _, start := range []Start{{Version: 1, Access: Shared}, {Version: 2, Gateway: true}, {Version: GuestVersion}, {Version: GuestVersion, Access: Shared, Files: map[string]File{}}, {Version: GuestVersion, Access: Copy}, {Version: 4, Access: Empty}} {
		require.Error(test, start.Validate())
	}
	table := "123 1 0:35 / /workspace rw,nosuid - virtiofs demo rw\n124 1 0:12 /git /workspace/.git ro - ext4 /dev/vda rw"
	require.NoError(test, CheckMount(table, Workdir, "virtiofs", "demo", "rw"))
	require.NoError(test, CheckMount(table, Workdir+"/.git", "", "", "ro"))
	require.Error(test, CheckMount(table, Workdir, "virtiofs", "other", "rw"))
	require.Error(test, CheckMount(table, Workdir+"/.git", "", "", "rw"))
	args := strings.Join(DockerArgs("demo", []string{"agent"}, 512, []string{"--mount=example"}), " ")
	require.NotContains(test, args, "tmpfs=/workspace")
	for _, arg := range []string{"--network=none", "--memory=512m", "--memory-swap=512m", "--user=1000:1000", "--read-only", "--cap-drop=ALL"} {
		require.Contains(test, args, arg)
	}
}
