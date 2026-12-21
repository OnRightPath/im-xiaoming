package quota

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
)

func readAntigravityQuota(ctx context.Context) (Result, error) {
	bin := resolveBinary("", []string{"agy"})
	out, err := exec.CommandContext(ctx, bin, "-p", "/usage", "--output-format", "json").Output()
	if err != nil {
		return Result{}, err
	}
	return parseAntigravityUsageJSON(out)
}

func parseAntigravityUsageJSON(out []byte) (Result, error) {
	var data struct {
		Command struct {
			Data struct {
				Groups []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Buckets     []struct {
						Window    string   `json:"window"`
						Remaining *float64 `json:"remaining_fraction"`
						Reset     string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(out, &data); err != nil {
		return Result{}, err
	}
	result := Result{Groups: []Group{}}
	for _, v := range data.Command.Data.Groups {
		g := Group{Name: v.Name, Description: v.Description}
		for _, b := range v.Buckets {
			if b.Remaining == nil {
				continue
			}
			switch strings.ToLower(b.Window) {
			case "5h", "five_hour", "five-hour":
				g.FiveHour = makeWindow(*b.Remaining*100, b.Reset)
			case "weekly", "week", "7d":
				g.Week = makeWindow(*b.Remaining*100, b.Reset)
			}
		}
		if g.FiveHour != nil || g.Week != nil {
			result.Groups = append(result.Groups, g)
		}
	}
	if len(result.Groups) == 0 {
		return result, errors.New("antigravity quota missing")
	}
	return result, nil
}
