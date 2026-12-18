package search

import (
	"context"
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/adapter/embedding"
	"im-xiaoming/internal/kernel/projection"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchIndex(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "tenants/u1"), 0700))
	ctx := context.Background()
	docs := []projection.SearchDocument{{Thread: "a", ID: "b", Text: "你好 Docker 登录 C++ " + strings.Repeat("a", 448*53)}}
	docs = append(docs, projection.SearchDocument{Thread: "a", ID: "private", Text: "private draft", LocalOnly: true})
	seq := uint64(1)
	open := func() *Index { idx, e := Open(ctx, root, 1, docs, seq); require.NoError(t, e); return idx }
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
	seq++
	docs = nil
	idx = open()
	defer idx.Close()
	hits, e := idx.Lexical(ctx, "Docker")
	require.NoError(t, e)
	require.Empty(t, hits)
	var n int
	require.NoError(t, idx.db.QueryRow("SELECT count(*) FROM vectors").Scan(&n))
	require.Zero(t, n)
}
