package quota

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/kernel/tenant"
)

func codexAppServerRPC[T any](
	ctx context.Context,
	extraEnv map[string]string,
	method string,
	params any,
	parse func([]byte) (T, bool, error),
	noRespErr error,
) (T, error) {
	var zero T
	bin := resolveBinary("CODEX_PATH", []string{"codex"})
	cmd := exec.CommandContext(ctx, bin, "app-server", "-c", `cli_auth_credentials_store="file"`)
	if account.IsProjectedCodex(extraEnv) {
		// Never let ambient host credentials or a project config override a projection.
		cmd.Dir = extraEnv["CODEX_HOME"]
		cmd.Env = mergeEnv((&tenant.Context{Role: tenant.RoleAdmin}).SubprocessEnv(nil), extraEnv)
	} else if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return zero, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return zero, err
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return zero, err
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	if params == nil {
		params = map[string]any{}
	}
	reqBytes, err := json.Marshal(map[string]any{
		"id":     2,
		"method": method,
		"params": params,
	})
	if err != nil {
		return zero, err
	}

	payload := "{\"id\":1,\"method\":\"initialize\",\"params\":{\"clientInfo\":{\"name\":\"im-xiaoming\",\"version\":\"1\"}}}\n{\"method\":\"initialized\",\"params\":{}}\n" + string(reqBytes) + "\n"
	if _, err = io.WriteString(stdin, payload); err != nil {
		return zero, err
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		res, matched, parseErr := parse(scanner.Bytes())
		if !matched {
			continue
		}
		return res, parseErr
	}
	return zero, noRespErr
}

func readCodexQuota(ctx context.Context, extraEnv map[string]string) (Result, error) {
	return codexAppServerRPC(
		ctx,
		extraEnv,
		"account/rateLimits/read",
		nil,
		parseCodexRateLimitLine,
		errors.New("codex quota unavailable"),
	)
}

func parseCodexRateLimitLine(line []byte) (Result, bool, error) {
	var reply struct {
		ID     int `json:"id"`
		Result struct {
			RateLimits struct {
				Primary *struct {
					Used     *float64 `json:"usedPercent"`
					Reset    int64    `json:"resetsAt"`
					Duration int      `json:"windowDurationMins"`
				} `json:"primary"`
				Secondary *struct {
					Used     *float64 `json:"usedPercent"`
					Reset    int64    `json:"resetsAt"`
					Duration int      `json:"windowDurationMins"`
				} `json:"secondary"`
			} `json:"rateLimits"`
			RateLimitResetCredits *struct {
				AvailableCount int `json:"availableCount"`
				Credits        []struct {
					ID          string  `json:"id"`
					ResetType   string  `json:"resetType"`
					Status      string  `json:"status"`
					GrantedAt   int64   `json:"grantedAt"`
					ExpiresAt   *int64  `json:"expiresAt"`
					Title       *string `json:"title"`
					Description *string `json:"description"`
				} `json:"credits"`
			} `json:"rateLimitResetCredits"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(line, &reply) != nil || reply.ID != 2 {
		return Result{}, false, nil
	}
	if len(reply.Error) > 0 {
		return Result{}, true, errors.New("codex quota unavailable")
	}
	g := Group{}
	if v := reply.Result.RateLimits.Primary; v != nil && v.Used != nil && (v.Duration == 0 || v.Duration == 300) {
		reset := ""
		if v.Reset > 0 {
			reset = time.Unix(v.Reset, 0).UTC().Format(time.RFC3339)
		}
		g.FiveHour = makeWindow(100-*v.Used, reset)
	}
	if v := reply.Result.RateLimits.Secondary; v != nil && v.Used != nil && (v.Duration == 0 || v.Duration == 10080) {
		reset := ""
		if v.Reset > 0 {
			reset = time.Unix(v.Reset, 0).UTC().Format(time.RFC3339)
		}
		g.Week = makeWindow(100-*v.Used, reset)
	}
	if g.FiveHour == nil && g.Week == nil {
		return Result{}, true, errors.New("codex quota missing")
	}

	resetCards := &ResetCards{
		State:          "available",
		AvailableCount: 0,
	}
	if rc := reply.Result.RateLimitResetCredits; rc != nil {
		resetCards.AvailableCount = rc.AvailableCount
		cards := make([]ResetCard, 0, len(rc.Credits))
		avail := 0
		for _, c := range rc.Credits {
			id := strings.TrimSpace(c.ID)
			if id == "" {
				continue
			}
			status := strings.ToLower(strings.TrimSpace(c.Status))
			if status == "" {
				status = "available"
			}
			if status == "redeemed" {
				continue
			}
			card := ResetCard{
				ID:         id,
				Status:     status,
				Consumable: status == "available",
			}
			if c.Title != nil {
				card.Title = strings.TrimSpace(*c.Title)
			}
			if c.Description != nil {
				card.Description = strings.TrimSpace(*c.Description)
			}
			if c.GrantedAt > 0 {
				card.GrantedAt = time.Unix(c.GrantedAt, 0).UTC().Format(time.RFC3339)
			}
			if c.ExpiresAt != nil && *c.ExpiresAt > 0 {
				card.ExpiresAt = time.Unix(*c.ExpiresAt, 0).UTC().Format(time.RFC3339)
			}
			if card.Consumable {
				avail++
			}
			cards = append(cards, card)
		}
		sortResetCards(cards)
		resetCards.Cards = cards
		if resetCards.AvailableCount < avail {
			resetCards.AvailableCount = avail
		}
	}

	return Result{Groups: []Group{g}, ResetCards: resetCards}, true, nil
}

func consumeCodexResetCard(ctx context.Context, extraEnv map[string]string, cardID string) (ConsumeResult, error) {
	params := map[string]any{
		"idempotencyKey": uuid.NewString(),
	}
	if cardID != "" {
		params["creditId"] = cardID
	}
	return codexAppServerRPC(
		ctx,
		extraEnv,
		"account/rateLimitResetCredit/consume",
		params,
		parseCodexConsumeResetCardLine,
		errors.New("Codex 重置卡核销无响应"),
	)
}

func parseCodexConsumeResetCardLine(line []byte) (ConsumeResult, bool, error) {
	var reply struct {
		ID     int `json:"id"`
		Result struct {
			Outcome string `json:"outcome"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &reply) != nil || reply.ID != 2 {
		return ConsumeResult{}, false, nil
	}
	if reply.Error != nil {
		msg := strings.TrimSpace(reply.Error.Message)
		if msg == "" {
			msg = "Codex 重置卡核销失败"
		}
		return ConsumeResult{}, true, errors.New(msg)
	}
	switch reply.Result.Outcome {
	case "reset":
		return ConsumeResult{Outcome: "reset", Message: "重置卡已使用，额度已刷新"}, true, nil
	case "nothingToReset":
		return ConsumeResult{Outcome: "nothing_to_reset", Message: "当前额度未消耗，无需重置"}, true, nil
	case "noCredit":
		return ConsumeResult{Outcome: "no_credit", Message: "当前没有可用重置卡"}, true, nil
	case "alreadyRedeemed":
		return ConsumeResult{Outcome: "already_redeemed", Message: "该重置卡已使用"}, true, nil
	default:
		return ConsumeResult{}, true, errors.New("重置卡核销结果未知")
	}
}
