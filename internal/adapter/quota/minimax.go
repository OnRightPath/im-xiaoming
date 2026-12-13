package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	minimaxOAuthClientID    = "mcode-public"
	minimaxResetCardPageCap = 5
	minimaxResetCardPerPage = 20
)

var (
	minimaxHTTPClient = &http.Client{Timeout: 10 * time.Second}
	minimaxNow        = time.Now
	minimaxRemainsURL = func(region string) string {
		if region == "en" || region == "io" {
			return "https://platform.minimax.io/v1/api/openplatform/coding_plan/remains?business=Agent&device_platform=mcode"
		}
		return "https://www.minimaxi.com/v1/api/openplatform/coding_plan/remains?business=Agent&device_platform=mcode"
	}
	minimaxOpenHost = func(_ string) string {
		return "https://www.minimaxi.com"
	}
)

type minimaxCredentials struct {
	dir        string
	region     string
	apiKey     string
	oauthToken string
}

type minimaxRawResetCard struct {
	ID          string
	Title       string
	SourceType  string
	OutBizNo    string
	CreatedAtMs int64
	ExpiresAtMs int64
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

func readMiniMaxQuota(ctx context.Context, extraEnv map[string]string) (Result, error) {
	now := minimaxNow()
	creds := resolveMiniMaxCredentials(extraEnv, now)

	apiKey := creds.apiKey
	if apiKey == "" && creds.oauthToken != "" {
		if fetchedKey, err := fetchMiniMaxPlanKeyFromOAuth(ctx, creds.oauthToken, creds.region); err == nil && fetchedKey != "" {
			apiKey = fetchedKey
		}
	}

	var group *Group
	if apiKey != "" {
		if g, err := fetchMiniMaxRemains(ctx, apiKey, creds.region); err == nil {
			group = &g
		}
	}

	var resetCards *ResetCards
	if creds.oauthToken == "" {
		resetCards = &ResetCards{
			State:          "auth_required",
			AvailableCount: 0,
		}
	} else {
		rawCards, total, err := fetchMiniMaxRawResetCards(ctx, creds.oauthToken, creds.region, now)
		if err != nil {
			if errors.Is(err, ErrResetCardAuthRequired) {
				resetCards = &ResetCards{State: "auth_required", AvailableCount: 0}
			} else {
				resetCards = &ResetCards{State: "unavailable", AvailableCount: 0}
			}
		} else {
			cards := make([]ResetCard, 0, len(rawCards))
			for _, rc := range rawCards {
				card := ResetCard{
					ID:         rc.ID,
					Title:      rc.Title,
					Status:     "available",
					Consumable: rc.SourceType != "" && rc.OutBizNo != "",
				}
				if rc.CreatedAtMs > 0 {
					card.GrantedAt = time.UnixMilli(rc.CreatedAtMs).UTC().Format(time.RFC3339)
				}
				if rc.ExpiresAtMs > 0 {
					card.ExpiresAt = time.UnixMilli(rc.ExpiresAtMs).UTC().Format(time.RFC3339)
				}
				cards = append(cards, card)
			}
			sortResetCards(cards)
			count := len(cards)
			if total > count && len(rawCards) >= minimaxResetCardPageCap*minimaxResetCardPerPage {
				count = total
			}
			resetCards = &ResetCards{
				State:          "available",
				AvailableCount: count,
				Cards:          cards,
			}
		}
	}

	if group == nil && (resetCards == nil || resetCards.State != "available") {
		return Result{}, errors.New("minimax quota unavailable")
	}
	res := Result{ResetCards: resetCards}
	if group != nil {
		res.Groups = []Group{*group}
	} else {
		res.Groups = []Group{{}}
	}
	return res, nil
}

func fetchMiniMaxPlanKeyFromOAuth(ctx context.Context, oauthToken, region string) (string, error) {
	endpoint := minimaxOpenHost(region) + "/backend/account/token_plan_credit?business=Agent&device_platform=desktop"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+oauthToken)
	resp, err := minimaxHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("minimax credit status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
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

func fetchMiniMaxRemains(ctx context.Context, apiKey, region string) (Group, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, minimaxRemainsURL(region), nil)
	if err != nil {
		return Group{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := minimaxHTTPClient.Do(req)
	if err != nil {
		return Group{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Group{}, fmt.Errorf("minimax remains status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Group{}, err
	}
	return parseMiniMaxRemainsJSON(body)
}

func parseMiniMaxRemainsJSON(raw []byte) (Group, error) {
	var doc struct {
		ModelRemains []struct {
			ModelName                       string          `json:"model_name"`
			EndTime                         int64           `json:"end_time"`
			WeeklyEndTime                   int64           `json:"weekly_end_time"`
			CurrentIntervalStatus           int             `json:"current_interval_status"`
			CurrentIntervalRemainingPercent *float64        `json:"current_interval_remaining_percent"`
			CurrentIntervalUsedPercent      json.RawMessage `json:"current_interval_used_percent"`
			CurrentIntervalTotalCount       float64         `json:"current_interval_total_count"`
			CurrentIntervalUsageCount       float64         `json:"current_interval_usage_count"`
			CurrentWeeklyStatus             int             `json:"current_weekly_status"`
			CurrentWeeklyRemainingPercent   *float64        `json:"current_weekly_remaining_percent"`
			CurrentWeeklyUsedPercent        json.RawMessage `json:"current_weekly_used_percent"`
			CurrentWeeklyTotalCount         float64         `json:"current_weekly_total_count"`
			CurrentWeeklyUsageCount         float64         `json:"current_weekly_usage_count"`
		} `json:"model_remains"`
		BaseResp *struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Group{}, err
	}
	if doc.BaseResp != nil && doc.BaseResp.StatusCode != 0 {
		return Group{}, fmt.Errorf("minimax remains error %d", doc.BaseResp.StatusCode)
	}
	if len(doc.ModelRemains) == 0 {
		return Group{}, errors.New("minimax quota missing")
	}

	picked := doc.ModelRemains[0]
	for _, item := range doc.ModelRemains {
		if strings.EqualFold(strings.TrimSpace(item.ModelName), "general") {
			picked = item
			break
		}
	}
	if strings.Contains(strings.ToLower(picked.ModelName), "video") {
		for _, item := range doc.ModelRemains {
			if !strings.Contains(strings.ToLower(item.ModelName), "video") {
				picked = item
				break
			}
		}
	}

	g := Group{}
	if picked.CurrentIntervalStatus != 3 {
		if rem, ok := resolveMiniMaxRemaining(picked.CurrentIntervalRemainingPercent, picked.CurrentIntervalUsedPercent, picked.CurrentIntervalTotalCount, picked.CurrentIntervalUsageCount); ok {
			reset := ""
			if picked.EndTime > 0 {
				reset = time.UnixMilli(picked.EndTime).UTC().Format(time.RFC3339)
			}
			g.FiveHour = makeWindow(rem, reset)
		}
	}
	if picked.CurrentWeeklyStatus != 3 {
		if rem, ok := resolveMiniMaxRemaining(picked.CurrentWeeklyRemainingPercent, picked.CurrentWeeklyUsedPercent, picked.CurrentWeeklyTotalCount, picked.CurrentWeeklyUsageCount); ok {
			reset := ""
			if picked.WeeklyEndTime > 0 {
				reset = time.UnixMilli(picked.WeeklyEndTime).UTC().Format(time.RFC3339)
			}
			g.Week = makeWindow(rem, reset)
		}
	}
	if g.FiveHour == nil && g.Week == nil {
		return Group{}, errors.New("minimax quota missing")
	}
	return g, nil
}

func resolveMiniMaxRemaining(remPct *float64, usedRaw json.RawMessage, totalCount, usageCount float64) (float64, bool) {
	if remPct != nil {
		return *remPct, true
	}
	if used, ok := parsePercentScalar(usedRaw); ok {
		return 100 - used, true
	}
	if totalCount > 0 {
		return (usageCount / totalCount) * 100, true
	}
	return 0, false
}

func parsePercentScalar(raw json.RawMessage) (float64, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return 0, false
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
		v, err := strconv.ParseFloat(s, 64)
		return v, err == nil
	}
	var v float64
	if json.Unmarshal(raw, &v) != nil {
		return 0, false
	}
	return v, true
}

func fetchMiniMaxRawResetCards(ctx context.Context, oauthToken, region string, now time.Time) ([]minimaxRawResetCard, int, error) {
	nowMs := now.UnixMilli()
	out := make([]minimaxRawResetCard, 0)
	total := 0
	seenRaw := 0
	for page := 1; page <= minimaxResetCardPageCap; page++ {
		endpoint := fmt.Sprintf("%s/backend/account/reset_card/list?page=%d&size=%d", minimaxOpenHost(region), page, minimaxResetCardPerPage)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+oauthToken)
		resp, err := minimaxHTTPClient.Do(req)
		if err != nil {
			return nil, 0, err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, 0, readErr
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, 0, ErrResetCardAuthRequired
		}
		if resp.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("minimax reset cards status %d", resp.StatusCode)
		}
		pageCards, rawCount, pageTotal, err := parseMiniMaxResetCardPage(body, nowMs)
		if err != nil {
			return nil, 0, err
		}
		if pageTotal > total {
			total = pageTotal
		}
		seenRaw += rawCount
		out = append(out, pageCards...)
		if rawCount == 0 || (total > 0 && seenRaw >= total) || rawCount < minimaxResetCardPerPage {
			break
		}
	}
	return out, total, nil
}

func parseMiniMaxResetCardPage(raw []byte, nowMs int64) ([]minimaxRawResetCard, int, int, error) {
	var doc struct {
		Cards []struct {
			CardID     string `json:"card_id"`
			ExpireTime int64  `json:"expire_time"`
			CreateTime int64  `json:"create_time"`
			SourceType string `json:"source_type"`
			Extra      string `json:"extra"`
			OutBizNo   string `json:"out_biz_no"`
		} `json:"cards"`
		Total    int `json:"total"`
		BaseResp *struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, 0, 0, err
	}
	if doc.BaseResp != nil && doc.BaseResp.StatusCode != 0 {
		if doc.BaseResp.StatusCode == 1004 {
			return nil, 0, 0, ErrResetCardAuthRequired
		}
		return nil, 0, 0, fmt.Errorf("minimax reset cards code %d", doc.BaseResp.StatusCode)
	}
	cards := make([]minimaxRawResetCard, 0, len(doc.Cards))
	for _, c := range doc.Cards {
		id := strings.TrimSpace(c.CardID)
		if id == "" || c.ExpireTime <= 0 {
			continue
		}
		if nowMs > 0 && c.ExpireTime <= nowMs {
			continue
		}
		sourceType := strings.TrimSpace(c.SourceType)
		title := strings.TrimSpace(c.Extra)
		if title == "" {
			title = minimaxResetCardTitle(sourceType)
		}
		cards = append(cards, minimaxRawResetCard{
			ID:          id,
			Title:       title,
			SourceType:  sourceType,
			OutBizNo:    strings.TrimSpace(c.OutBizNo),
			CreatedAtMs: c.CreateTime,
			ExpiresAtMs: c.ExpireTime,
		})
	}
	return cards, len(doc.Cards), doc.Total, nil
}

func minimaxResetCardTitle(sourceType string) string {
	switch strings.ToLower(strings.TrimSpace(sourceType)) {
	case "mcode_signin":
		return "签到重置卡"
	case "mcode_inner_privilege":
		return "权益重置卡"
	case "":
		return "额度重置卡"
	default:
		return sourceType
	}
}

func consumeMiniMaxResetCard(ctx context.Context, extraEnv map[string]string, cardID string) (ConsumeResult, error) {
	now := minimaxNow()
	creds := resolveMiniMaxCredentials(extraEnv, now)
	if creds.oauthToken == "" {
		return ConsumeResult{}, ErrResetCardAuthRequired
	}
	rawCards, _, err := fetchMiniMaxRawResetCards(ctx, creds.oauthToken, creds.region, now)
	if err != nil {
		return ConsumeResult{}, err
	}
	if len(rawCards) == 0 {
		return ConsumeResult{Outcome: "no_credit", Message: "当前没有可用重置卡"}, nil
	}

	var picked *minimaxRawResetCard
	if cardID != "" {
		for i := range rawCards {
			if rawCards[i].ID == cardID {
				picked = &rawCards[i]
				break
			}
		}
		if picked == nil {
			return ConsumeResult{Outcome: "already_redeemed", Message: "该重置卡已失效或已使用"}, nil
		}
	} else {
		for i := range rawCards {
			if rawCards[i].SourceType == "" || rawCards[i].OutBizNo == "" {
				continue
			}
			if picked == nil || rawCards[i].ExpiresAtMs < picked.ExpiresAtMs {
				picked = &rawCards[i]
			}
		}
		if picked == nil {
			return ConsumeResult{Outcome: "no_credit", Message: "当前没有可核销的重置卡"}, nil
		}
	}
	if picked.SourceType == "" || picked.OutBizNo == "" {
		return ConsumeResult{}, errors.New("该重置卡缺少核销凭据")
	}

	payload, err := json.Marshal(map[string]string{
		"source_type": picked.SourceType,
		"out_biz_no":  picked.OutBizNo,
	})
	if err != nil {
		return ConsumeResult{}, err
	}
	endpoint := minimaxOpenHost(creds.region) + "/backend/account/reset_card/use?business=Agent&device_platform=desktop"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return ConsumeResult{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.oauthToken)

	resp, err := minimaxHTTPClient.Do(req)
	if err != nil {
		return ConsumeResult{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ConsumeResult{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ConsumeResult{}, ErrResetCardAuthRequired
	}
	if resp.StatusCode != http.StatusOK {
		return ConsumeResult{}, fmt.Errorf("MiniMax 重置卡核销失败: HTTP %d", resp.StatusCode)
	}
	return parseMiniMaxConsumeResponse(body)
}

func parseMiniMaxConsumeResponse(raw []byte) (ConsumeResult, error) {
	var doc struct {
		Outcome  string `json:"outcome"`
		BaseResp *struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ConsumeResult{}, err
	}
	if doc.BaseResp != nil && doc.BaseResp.StatusCode != 0 {
		if doc.BaseResp.StatusCode == 1004 {
			return ConsumeResult{}, ErrResetCardAuthRequired
		}
		msg := strings.TrimSpace(doc.BaseResp.StatusMsg)
		if msg == "" {
			msg = fmt.Sprintf("MiniMax 拒绝核销: %d", doc.BaseResp.StatusCode)
		}
		return ConsumeResult{}, errors.New(msg)
	}
	switch strings.ToUpper(strings.TrimSpace(doc.Outcome)) {
	case "", "SUCCESS", "OK":
		return ConsumeResult{Outcome: "reset", Message: "重置卡已使用，额度已刷新"}, nil
	case "NOT_FOUND":
		return ConsumeResult{Outcome: "already_redeemed", Message: "该重置卡已失效或已使用"}, nil
	default:
		return ConsumeResult{}, fmt.Errorf("重置卡核销未完成: %s", strings.TrimSpace(doc.Outcome))
	}
}
