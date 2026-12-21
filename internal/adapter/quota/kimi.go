package quota

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"time"
)

var kimiLocalURL = regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+/#token=([A-Za-z0-9_-]+)`)

func readKimiQuota(ctx context.Context) (Result, error) {
	bin := resolveBinary("", []string{"kimi"})
	cmd := exec.CommandContext(ctx, bin, "web", "--port", "0", "--no-open")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	if err = cmd.Start(); err != nil {
		return Result{}, err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	scanner := bufio.NewScanner(stdout)
	var address, token string
	for scanner.Scan() {
		line := scanner.Text()
		m := kimiLocalURL.FindStringSubmatch(line)
		if len(m) == 2 {
			parsed, e := url.Parse(m[0])
			if e != nil {
				return Result{}, e
			}
			address = parsed.Scheme + "://" + parsed.Host
			token = m[1]
			break
		}
	}
	if address == "" {
		return Result{}, errors.New("kimi server unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/api/v1/oauth/usage", nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("kimi status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Result{}, err
	}
	return parseKimiUsageJSON(body)
}

func parseKimiUsageJSON(raw []byte) (Result, error) {
	var data struct {
		Data struct {
			Kind  string `json:"kind"`
			Quota struct {
				Usages struct {
					Five *struct {
						Used  *float64 `json:"usedRatio"`
						Reset string   `json:"resetAt"`
					} `json:"limit5h"`
					Week *struct {
						Used  *float64 `json:"usedRatio"`
						Reset string   `json:"resetAt"`
					} `json:"limit7d"`
				} `json:"usages"`
			} `json:"quota"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return Result{}, err
	}
	if data.Data.Kind != "ok" {
		return Result{}, errors.New("kimi quota unavailable")
	}
	g := Group{}
	if v := data.Data.Quota.Usages.Five; v != nil && v.Used != nil {
		g.FiveHour = makeWindow((1-*v.Used)*100, v.Reset)
	}
	if v := data.Data.Quota.Usages.Week; v != nil && v.Used != nil {
		g.Week = makeWindow((1-*v.Used)*100, v.Reset)
	}
	if g.FiveHour == nil && g.Week == nil {
		return Result{}, errors.New("kimi quota missing")
	}
	return Result{Groups: []Group{g}}, nil
}
