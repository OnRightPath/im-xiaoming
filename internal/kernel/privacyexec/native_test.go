package privacyexec

import (
	"bytes"
	"context"
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/tenant"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeStdioScope(t *testing.T) {
	b, err := NewBroker(filepath.Join(t.TempDir(), "n.sock"), nil, nil)
	require.NoError(t, err)
	defer b.Close()
	nativeToken := b.RegisterNative(func(ctx context.Context, c native.Call) (string, error) {
		_, _, err := c.Parse()
		return "native-result", err
	})
	execToken := b.RegisterSession(&tenant.Context{UserID: 1}, "th", t.TempDir())
	call := func(token string, platform bool, tool string) string {
		input := `{"id":1,"method":"initialize"}
{"id":2,"method":"tools/list"}
{"id":3,"method":"tools/call","params":{"name":"` + tool + `","arguments":{}}}`
		var out bytes.Buffer
		require.NoError(t, runStdio(strings.NewReader(input), &out, b.SocketPath(), token, platform))
		return out.String()
	}
	result := call(nativeToken, true, "workspace_status")
	require.Contains(t, result, "native-result")
	require.Contains(t, result, "whiteboard_guide")
	require.Contains(t, result, "knowledge_lookup")
	require.NotContains(t, result, "learn.graph")
	for _, name := range []string{"knowledge_list", "knowledge_create", "knowledge_update", "knowledge_delete"} {
		require.Contains(t, result, name)
	}
	require.NotContains(t, result, "privacy_exec")
	require.Contains(t, call(nativeToken, false, "privacy_exec"), "invalid privacy-exec")
	require.Contains(t, call(execToken, true, "workspace_status"), "invalid native")
	b.RevokeSession(nativeToken)
	require.Contains(t, call(nativeToken, true, "workspace_status"), "invalid native")
}
