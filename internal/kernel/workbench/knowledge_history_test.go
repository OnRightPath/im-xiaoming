package workbench

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/learning"
)

func TestGraphVersionsRequireExplicitConsent(t *testing.T) {
	s, tc := teachingService(t)
	call := func(p graphRequest, wantErr bool) map[string]any {
		t.Helper()
		if p.Workspace == "" {
			p.Workspace = "ws"
		}
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		r, err := s.graphCommand(tc, raw)
		if wantErr {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		return r
	}
	read := func(r map[string]any) string { return r["graph"].(*learning.KnowledgeGraph).Notes["n"].Text }
	n := learning.KnowledgeNote{ID: "n", Kind: "reflection", Point: learning.FirstPoint, Text: "第一次", Source: "自述"}
	c := learning.KnowledgeChange{Action: "note", ID: "n", Note: &n}
	p := graphRequest{Change: &c}
	call(p, true)
	require.Empty(t, call(graphRequest{}, false)["versions"])
	p.Confirmed = true
	v1 := call(p, false)["revision"].(uint64)
	c.Action = "revise"
	n.Text = "第二次"
	call(p, true)
	p.Revision = v1
	v2 := call(p, false)["revision"].(uint64)
	preview := graphRequest{Restore: &v1, Revision: v2, Preview: true}
	require.Equal(t, "第一次", read(call(preview, false)))
	require.Equal(t, "第二次", read(call(graphRequest{}, false)))
	call(graphRequest{Workspace: "elsewhere", Restore: &v1, Preview: true}, true)
	preview.Preview = false
	call(preview, true)
	preview.Confirmed = true
	restored := call(preview, false)
	require.Equal(t, "第一次", read(restored))
	require.Len(t, restored["versions"], 3)
	p.Revision = restored["revision"].(uint64)
	n.Text = "第三次"
	branch := call(p, false)
	require.Equal(t, "第三次", read(branch))
	zero := uint64(0)
	initial := call(graphRequest{Restore: &zero, Confirmed: true, Revision: branch["revision"].(uint64)}, false)
	require.Empty(t, read(initial))
	call(graphRequest{Confirmed: true, Revision: initial["revision"].(uint64), Restore: &v2, Change: &c}, true)
	again := call(graphRequest{Confirmed: true, Revision: initial["revision"].(uint64), Restore: &v2}, false)
	require.Equal(t, "第二次", read(again))
	require.Len(t, again["versions"], 6)
	require.Equal(t, "第二次", read(call(graphRequest{}, false)))
}

func TestLegacySingleGraphEditStillReplays(t *testing.T) {
	var l graphLog
	require.NoError(t, l.read(7, time.Time{}, json.RawMessage(`{"action":"note","id":"n","note":{"id":"n","point":"base:backprop","source":"原话","text":"旧记录"}}`)))
	g, err := l.project(nil)
	require.NoError(t, err)
	require.Equal(t, "旧记录", g.Personal().Notes["n"].Text)
	require.Error(t, l.read(9, time.Time{}, json.RawMessage(`{"restore":8}`)))
}
