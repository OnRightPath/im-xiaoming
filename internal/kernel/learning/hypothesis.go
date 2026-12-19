package learning

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// A candidate is a visible retell response and a possible counterexample.
// Neither its presence nor its wording can contribute to Attribution.
type Hypothesis struct {
	Source    string `json:"source"`
	Reply     string `json:"reply"`
	Statement string `json:"statement"`
	Probe     string `json:"probe"`
	Related   string `json:"related,omitempty"`
}

func RetellHypothesis(source, reply, content string) *Hypothesis {
	for line := range strings.SplitSeq(content, "\n") {
		if len(line) > 4096 || !strings.Contains(line, `"probe"`) {
			continue
		}
		var item struct {
			Kind    string `json:"t"`
			Text    string `json:"md"`
			Probe   string `json:"probe"`
			Related string `json:"related"`
		}
		if json.Unmarshal([]byte(line), &item) != nil || item.Kind != "text" {
			continue
		}
		statement, probe, related := strings.TrimSpace(item.Text), strings.TrimSpace(item.Probe), strings.TrimSpace(item.Related)
		if statement == "" || probe == "" || utf8.RuneCountInString(statement) > 240 || utf8.RuneCountInString(probe) > 160 || utf8.RuneCountInString(related) > 60 {
			continue
		}
		return &Hypothesis{Source: source, Reply: reply, Statement: statement, Probe: probe, Related: related}
	}
	return nil
}
