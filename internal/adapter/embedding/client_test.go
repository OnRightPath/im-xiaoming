package embedding

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"strings"
	"testing"
)

type mockTransport func(*http.Request) (*http.Response, error)

func (m mockTransport) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }
func TestEmbedding(t *testing.T) {
	t.Setenv("ALIYUN_EMBEDDING_API_KEY", "test")
	t.Setenv("ALIYUN_EMBEDDING_BASE_URL", "https://example.com")
	c := fromEnv()
	require.False(t, c.Ready())
	c.base = "https://example.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	vector := make([]float32, Dimensions)
	vector[0] = 3
	vector[1] = 4
	c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, c.base+"/embeddings", r.URL.String())
		require.Equal(t, "Bearer test", r.Header.Get("Authorization"))
		b, _ := json.Marshal(map[string]any{"data": []any{map[string]any{"index": 0, "embedding": vector}}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})
	v, e := c.Embed(context.Background(), []string{"hello"})
	require.NoError(t, e)
	require.Equal(t, float32(.6), v[0][0])
	vector = vector[:2]
	_, e = c.Embed(context.Background(), []string{"hello"})
	require.Error(t, e)
}
