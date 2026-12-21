package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const minimaxOAuthClientID = "mcode-public"

type minimaxCredentials struct {
	dir        string
	region     string
	apiKey     string
	oauthToken string
}

func resolveMiniMaxDir(extraEnv map[string]string) string {
	if extraEnv != nil {
		if p := strings.TrimSpace(extraEnv["MINIMAX_HOME"]); p != "" {
			return p
		}
		if h := strings.TrimSpace(extraEnv["HOME"]); h != "" {
			return filepath.Join(h, ".minimax")
		}
	}
	if p := strings.TrimSpace(os.Getenv("MINIMAX_HOME")); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".minimax")
}

func readMiniMaxRegion(dir string) string {
	if dir == "" {
		return "cn"
	}
	raw, err := os.ReadFile(filepath.Join(dir, "preferences", "mcode-region.json"))
	if err != nil {
		return "cn"
	}
	var doc struct {
		Regions map[string]string `json:"regions"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return "cn"
	}
	switch strings.ToLower(strings.TrimSpace(doc.Regions["prod"])) {
	case "en", "io":
		return "io"
	case "com":
		return "com"
	default:
		return "cn"
	}
}

func readMiniMaxConfigAPIKey(configPath string) string {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return ""
	}
	return parseMiniMaxAPIKeyFromYAML(string(raw))
}

func parseMiniMaxAPIKeyFromYAML(content string) string {
	inSection := false
	sectionIndent := 0
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if inSection && indent <= sectionIndent {
			inSection = false
		}
		if !inSection {
			if trimmed == "minimax_api:" || strings.HasPrefix(trimmed, "minimax_api: #") {
				inSection = true
				sectionIndent = indent
			}
			continue
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok || strings.TrimSpace(key) != "apiKey" {
			continue
		}
		return unquoteYAMLScalar(val)
	}
	return ""
}

func unquoteYAMLScalar(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
		q := v[0]
		if end := strings.IndexByte(v[1:], q); end >= 0 {
			return strings.TrimSpace(v[1 : 1+end])
		}
	}
	if idx := strings.Index(v, " #"); idx >= 0 {
		v = v[:idx]
	}
	return strings.TrimSpace(v)
}

func readMiniMaxOAuthToken(dir, preferredRegion string, now time.Time) (string, string) {
	if dir == "" {
		return "", preferredRegion
	}
	regions := []string{preferredRegion}
	for _, r := range []string{"cn", "io", "com", "en"} {
		if r != preferredRegion {
			regions = append(regions, r)
		}
	}
	nowMs := now.UnixMilli()
	for _, region := range regions {
		ns := filepath.Join(dir, "auth", "prod", region, minimaxOAuthClientID)
		prefClientID := minimaxOAuthClientID
		var prefGen *int64

		if stateBytes, err := os.ReadFile(filepath.Join(ns, "auth-state.json")); err == nil {
			var st struct {
				Status     string `json:"status"`
				StoreKind  string `json:"storeKind"`
				ClientID   string `json:"clientId"`
				Generation *int64 `json:"generation"`
			}
			if json.Unmarshal(stateBytes, &st) == nil {
				if strings.EqualFold(st.Status, "anonymous") {
					continue
				}
				if st.StoreKind != "" && !strings.EqualFold(st.StoreKind, "file") {
					continue
				}
				if strings.TrimSpace(st.ClientID) != "" {
					prefClientID = strings.TrimSpace(st.ClientID)
				}
				prefGen = st.Generation
			}
		}

		credBytes, err := os.ReadFile(filepath.Join(ns, "auth.json"))
		if err != nil {
			continue
		}
		if tok := parseMiniMaxOAuthToken(credBytes, prefClientID, prefGen, nowMs); tok != "" {
			return tok, region
		}
	}
	return "", preferredRegion
}

func parseMiniMaxOAuthToken(raw []byte, prefClientID string, prefGen *int64, nowMs int64) string {
	var doc struct {
		Records map[string]struct {
			AccessToken string `json:"accessToken"`
			ClientID    string `json:"clientId"`
			Generation  *int64 `json:"generation"`
			ExpiresAtMs int64  `json:"expiresAtMs"`
		} `json:"records"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Records) == 0 {
		return ""
	}
	bestToken := ""
	bestScore := -1
	bestKey := ""
	for k, rec := range doc.Records {
		tok := strings.TrimSpace(rec.AccessToken)
		if tok == "" {
			continue
		}
		if rec.ExpiresAtMs > 0 && rec.ExpiresAtMs <= nowMs {
			continue
		}
		score := 0
		if rec.ClientID == prefClientID {
			score += 2
		}
		if prefGen != nil && rec.Generation != nil && *rec.Generation == *prefGen {
			score += 1
		}
		if score > bestScore || (score == bestScore && k < bestKey) {
			bestScore = score
			bestToken = tok
			bestKey = k
		}
	}
	return bestToken
}

func resolveMiniMaxCredentials(extraEnv map[string]string, now time.Time) minimaxCredentials {
	dir := resolveMiniMaxDir(extraEnv)
	region := readMiniMaxRegion(dir)
	apiKey := ""
	if extraEnv != nil {
		apiKey = strings.TrimSpace(extraEnv["MINIMAX_API_KEY"])
	}
	if apiKey == "" && dir != "" {
		apiKey = readMiniMaxConfigAPIKey(filepath.Join(dir, "config.yaml"))
	}
	oauthToken, foundRegion := readMiniMaxOAuthToken(dir, region, now)
	if oauthToken != "" {
		region = foundRegion
	}
	return minimaxCredentials{
		dir:        dir,
		region:     region,
		apiKey:     apiKey,
		oauthToken: oauthToken,
	}
}

func fetchMiniMaxPlanKeyFromOAuth(ctx context.Context, oauthToken, region string) (string, error) {
	endpoint := minimaxOpenHost(region) + "/backend/account/token_plan_credit?business=Agent&device_platform=desktop"
	body, status, err := minimaxDoJSON(ctx, http.MethodGet, endpoint, oauthToken, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("minimax credit status %d", status)
	}
	var doc struct {
		APIKey   string `json:"api_key"`
		BaseResp *struct {
			StatusCode int `json:"status_code"`
		} `json:"base_resp"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", err
	}
	if doc.BaseResp != nil && doc.BaseResp.StatusCode != 0 {
		return "", fmt.Errorf("minimax credit code %d", doc.BaseResp.StatusCode)
	}
	return strings.TrimSpace(doc.APIKey), nil
}
