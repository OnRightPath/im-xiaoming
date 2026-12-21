package embedding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const Model = "text-embedding-v4"
const Dimensions = 1024

var endpoint = regexp.MustCompile(`^https://[a-z0-9-]+\.cn-beijing\.maas\.aliyuncs\.com/compatible-mode/v1$`)

type Client struct {
	base, key string
	http      *http.Client
}

// Capture credentials before the server launches any agents or tools.
var Cloud = fromEnv()

func fromEnv() *Client {
	key := strings.TrimSpace(os.Getenv("ALIYUN_EMBEDDING_API_KEY"))
	os.Unsetenv("ALIYUN_EMBEDDING_API_KEY")
	return &Client{strings.TrimRight(strings.TrimSpace(os.Getenv("ALIYUN_EMBEDDING_BASE_URL")), "/"), key, &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (c *Client) Ready() bool { return c.key != "" && endpoint.MatchString(c.base) }

var unavailable = errors.New("embedding unavailable")

func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if !c.Ready() || len(texts) == 0 || len(texts) > 10 {
		return nil, unavailable
	}
	body, err := json.Marshal(map[string]any{"input": texts, "model": Model, "dimensions": Dimensions, "encoding_format": "float"})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, unavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.key)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, unavailable
	}
	defer res.Body.Close()
	var payload struct {
		Data []struct {
			Index     *int
			Embedding []float32
		}
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&payload) != nil || len(payload.Data) != len(texts) {
		return nil, unavailable
	}
	out := make([][]float32, len(texts))
	for _, item := range payload.Data {
		i, v := item.Index, item.Embedding
		if i == nil || *i < 0 || *i >= len(out) || out[*i] != nil || len(v) != Dimensions {
			return nil, unavailable
		}
		var n float64
		for _, x := range v {
			n += float64(x) * float64(x)
		}
		norm := math.Sqrt(n)
		if math.IsNaN(norm) || math.IsInf(norm, 0) || norm == 0 {
			return nil, unavailable
		}
		for j, x := range v {
			v[j] = float32(float64(x) / norm)
		}
		out[*i] = v
	}
	return out, nil
}
