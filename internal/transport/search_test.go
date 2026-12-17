package transport

import (
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchTenantIsolation(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	s := &Server{proj: p, workbench: &workbench.Service{}}
	s.cfg.DataDir = dir
	for _, uid := range []int64{1, 2} {
		_, e := j.AppendForUser(uid, journal.EventThreadCreated, "w", "t", "", "", map[string]string{"id": "t"})
		require.NoError(t, e)
		_, e = j.AppendForUser(uid, journal.EventTurnUserMessage, "w", "t", "msg", "", map[string]string{"content": []string{"", "only alice", "only bob"}[uid]})
		require.NoError(t, e)
	}
	run := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.HandleSearch(w, httptest.NewRequest("POST", "/api/query/search", strings.NewReader(body)), &tenant.Context{UserID: 1})
		return w
	}
	w := run(`{"q":"only","userId":2}`)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "alice")
	require.NotContains(t, w.Body.String(), "bob")
	require.NotContains(t, run(`{"q":"only","threads":[]}`).Body.String(), "alice")
	require.Equal(t, 403, run(`{"q":"only","semantic":true}`).Code)
	require.False(t, searchableCloudText("key sk-ws-123456789ABCDEFG"))
	_, e := j.AppendForUser(1, journal.EventThreadDeleted, "w", "t", "", "", nil)
	require.NoError(t, e)
	require.NotContains(t, run(`{"q":"only"}`).Body.String(), "alice")
}
