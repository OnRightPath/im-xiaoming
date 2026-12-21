package search

import (
	"context"
	"database/sql"
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/adapter/embedding"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchIndex(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	j := journal.NewEngine(root)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	appendEvent := func(kind journal.EventKind, id string, data any) {
		_, err := j.AppendForUser(1, kind, "ws", "a", id, "", data)
		require.NoError(t, err)
	}
	appendEvent(journal.EventThreadCreated, "", projection.ThreadView{ID: "a"})
	appendEvent(journal.EventTurnUserMessage, "b", projection.UserMessage{Content: "你好 Docker 登录 C++ " + strings.Repeat("a", 448*53)})
	appendEvent(journal.EventTurnUserMessage, "private", projection.UserMessage{Content: "private draft", IsolatedTargets: []string{"isolated-test"}})
	state, err := p.StateFor(1)
	require.NoError(t, err)
	open := func() *Index { idx, e := Open(ctx, root, 1, state); require.NoError(t, e); return idx }
	idx := open()
	for _, q := range []string{"你好", "Docker 登录", "C++", "登", "DOCKER", "private draft"} {
		hits, e := idx.Lexical(ctx, q)
		require.NoError(t, e)
		require.Len(t, hits, 1, q)
	}
	count := 0
	embed := func(_ context.Context, t []string) ([][]float32, error) {
		count += len(t)
		out := make([][]float32, len(t))
		for j := range out {
			out[j] = make([]float32, embedding.Dimensions)
			out[j][0] = 1
		}
		return out, nil
	}
	allow := func(projection.SearchDocument) bool { return true }
	_, partial, err := idx.Semantic(ctx, "容器", allow, embed)
	require.NoError(t, err)
	require.True(t, partial)
	require.Equal(t, 1, count)
	for j := 0; j < 2; j++ {
		_, _, err = idx.Semantic(ctx, "", allow, embed)
		require.NoError(t, err)
		hits, partial, e := idx.Semantic(ctx, "容器", func(projection.SearchDocument) bool { return true }, embed)
		require.NoError(t, e)
		require.False(t, partial)
		require.Len(t, hits, 1)
		idx.Close()
		idx = open()
	}
	require.Equal(t, 56, count)
	idx.Close()
	appendEvent(journal.EventThreadDeleted, "", nil)
	idx = open()
	defer idx.Close()
	hits, e := idx.Lexical(ctx, "Docker")
	require.NoError(t, e)
	require.Empty(t, hits)
	var n int
	require.NoError(t, idx.db.QueryRow("SELECT count(*) FROM vectors").Scan(&n))
	require.Zero(t, n)
}

func TestIncrementalSearchUpgradeAndRecovery(t *testing.T) {
	root := t.TempDir()
	j := journal.NewEngine(root)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	add := func(kind journal.EventKind, id string, data any) {
		_, err := j.AppendForUser(1, kind, "ws", "th", id, "a", data)
		require.NoError(t, err)
	}
	add(journal.EventThreadCreated, "", projection.ThreadView{ID: "th"})
	add(journal.EventTurnUserMessage, "question", projection.UserMessage{Content: "Explain SQLite"})
	state, err := proj.StateFor(1)
	require.NoError(t, err)
	add(journal.EventTurnStarted, "reply", nil)
	add(journal.EventTurnTextDelta, "reply", map[string]string{"text": "SQLite word"})
	path := filepath.Join(root, "tenants", "u1", "search.db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE docs(id TEXT PRIMARY KEY,hash BLOB);
        CREATE VIRTUAL TABLE body USING fts5(text,tokenize='trigram');
        CREATE TABLE watermark(singleton INTEGER PRIMARY KEY,seq INTEGER);
        INSERT INTO watermark VALUES(1,4);`)
	require.NoError(t, err)
	ctx := t.Context()
	open := func() *Index {
		idx, e := Open(ctx, root, 1, state)
		require.NoError(t, e)
		return idx
	}
	idx := open()
	hits, err := idx.Lexical(ctx, "sqlite")
	require.NoError(t, err)
	require.Len(t, hits, 2)
	for _, hit := range hits {
		require.Contains(t, hit.Snippet, "SQLite")
	}
	idx.Close()
	_, err = db.Exec(`CREATE TRIGGER keep_previous BEFORE UPDATE ON docs WHEN old.id='question' BEGIN SELECT RAISE(ABORT,'unchanged message rewritten'); END;
        CREATE TRIGGER fail_update BEFORE UPDATE ON docs WHEN old.id='reply' BEGIN SELECT RAISE(ABORT,'write interrupted'); END;`)
	require.NoError(t, err)
	add(journal.EventTurnThoughtDelta, "reply", map[string]string{"text": "undisclosed"})
	idx = open()
	previous := idx.Seq
	idx.Close()
	add(journal.EventTurnTextDelta, "reply", map[string]string{"text": "continued reply"})
	add(journal.EventTurnCompleted, "reply", nil)
	_, err = Open(ctx, root, 1, state)
	require.ErrorContains(t, err, "write interrupted")
	var seq uint64
	require.NoError(t, db.QueryRow("SELECT seq FROM watermark").Scan(&seq))
	require.Equal(t, previous, seq)
	_, err = db.Exec("DROP TRIGGER fail_update")
	require.NoError(t, err)
	idx = open()
	hits, err = idx.Lexical(ctx, "continued")
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "reply", hits[0].Turn)
	hits, err = idx.Lexical(ctx, "undisclosed")
	require.NoError(t, err)
	require.Empty(t, hits)
	idx.Close()
	add(journal.EventTurnDeleted, "reply", nil)
	idx = open()
	defer idx.Close()
	hits, err = idx.Lexical(ctx, "SQLite")
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "question", hits[0].Turn)
}

func TestSearchIndex_SpecialCharsPathCreatesDir(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "claw#prod?a=1&b=%23 space 中文")
	ctx := t.Context()
	j := journal.NewEngine(root)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()

	// Do not create any journal events for user 2 so tenants/u2 directory does not exist yet.
	state, err := p.StateFor(1)
	require.NoError(t, err)
	idx, err := Open(ctx, root, 2, state)
	require.NoError(t, err)
	defer idx.Close()

	hits, err := idx.Lexical(ctx, "anything")
	require.NoError(t, err)
	require.Empty(t, hits)
}
