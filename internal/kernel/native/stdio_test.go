package native

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNativeStdioScope(t *testing.T) {
	b, err := NewBroker(filepath.Join(t.TempDir(), "n.sock"))
	require.NoError(t, err)
	defer b.Close()
	nativeToken := b.Register(func(ctx context.Context, c Call) (string, error) {
		_, _, err := c.Parse()
		return "native-result", err
	})
	call := func(token, tool string) string {
		input := `{"id":1,"method":"initialize"}
{"id":2,"method":"tools/list"}
{"id":3,"method":"tools/call","params":{"name":"` + tool + `","arguments":{}}}`
		var out bytes.Buffer
		require.NoError(t, runStdio(strings.NewReader(input), &out, b.SocketPath(), token))
		return out.String()
	}
	result := call(nativeToken, "workspace_status")
	require.Contains(t, result, "native-result")
	require.Contains(t, result, "whiteboard_guide")
	require.Contains(t, result, "knowledge_lookup")
	require.NotContains(t, result, "learn.graph")
	for _, name := range []string{"knowledge_list", "knowledge_create", "knowledge_update", "knowledge_delete"} {
		require.Contains(t, result, name)
	}
	b.Revoke(nativeToken)
	require.Contains(t, call(nativeToken, "workspace_status"), "invalid native")
}
