package workbench

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

func TestScratchVersionAndReplay(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	svc := NewService(config.Default(), nil, j, p, nil, nil, nil, nil)
	tc := &tenant.Context{UserID: 1, Username: "test"}
	cmd := func(name, raw string) map[string]any {
		response, err := svc.Dispatch(t.Context(), tc, "scratch."+name, json.RawMessage(raw))
		require.NoError(t, err)
		return response
	}
	state, err := p.StateFor(1)
	require.NoError(t, err)
	cmd("create", `{"id":"a","title":"title","content":"v1","tags":["tag"]}`)

	cmd("update", `{"id":"a","version":1,"content":"v2","tags":[]}`)
	require.Empty(t, state.Bootstrap().Scratches[0].Tags)
	_, err = svc.Dispatch(t.Context(), tc, "scratch.update", json.RawMessage(`{"id":"a","version":1,"content":"old"}`))
	require.ErrorIs(t, err, journal.ErrSequenceChanged)
	_, err = svc.Dispatch(t.Context(), tc, "scratch.create", json.RawMessage(`{"id":"a","content":"duplicate"}`))
	require.ErrorIs(t, err, journal.ErrSequenceChanged)
	replay := projection.NewEngine(j)
	defer replay.Close()
	cold, err := replay.StateFor(1)
	require.NoError(t, err)
	sc := cold.Bootstrap().Scratches[0]
	require.Empty(t, sc.Tags)
	require.Equal(t, "v2", sc.Content)
	require.Equal(t, uint64(2), sc.Version)
	cmd("delete", `{"id":"a","version":2}`)
	_, err = svc.Dispatch(t.Context(), tc, "scratch.update", json.RawMessage(`{"id":"a","version":2,"content":"late"}`))
	require.ErrorIs(t, err, policy.ErrNotFound)
}
