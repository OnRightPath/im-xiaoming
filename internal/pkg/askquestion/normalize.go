package askquestion

import (
	"encoding/json"
	"strings"
)

// Canonical key groups. Keys are matched after canonicalKey, so a model may
// spell them `multi-select`, `multi_select`, `multiSelect`, or `multiselect`.
var (
	questionArrayKeys = []string{KeyQuestions, "items", "parameters"}
	wrapperKeys       = []string{"params", "parameters", "data", "input", "args"}
	questionKeys      = []string{"question", "message", "title", "text", "prompt"}
	optionKeys        = []string{"options", "choices", "answers", "values"}
	labelKeys         = []string{"label", "value", "text", "title"}
	descKeys          = []string{"description", "desc", "detail"}
	multiKeys         = []string{"multiselect", "ismultiselect", "multiple", "multi"}
)

// nonAskToolKinds lists standard ACP/agent tool kinds that can never be an
// interactive user-question tool (preventing shell/read/edit commands whose
// title happens to mention "ask_question" from being misclassified).
var nonAskToolKinds = map[string]bool{
	"execute": true,
	"bash":    true,
	"read":    true,
	"edit":    true,
	"write":   true,
	"search":  true,
	"fetch":   true,
	"delete":  true,
	"move":    true,
	"think":   true,
}

// IsToolName reports whether a tool call's title or kind represents a native
// interactive question tool across ACP backends (Antigravity `ask_question` /
// `Run ask_question`, Claude Code `AskUserQuestion` / `ask_user_question`,
// Codex `request_user_input`, etc.).
func IsToolName(title, kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	if nonAskToolKinds[k] {
		return false
	}
	if isAskIdentifier(k) {
		return true
	}
	return isAskIdentifier(strings.ToLower(strings.TrimSpace(title)))
}

func isAskIdentifier(s string) bool {
	if s == "" {
		return false
	}
	folded := canonicalKey(s)
	switch folded {
	case "askquestion",
		"runaskquestion",
		"askuserquestion",
		"runaskuserquestion",
		"requestuserinput",
		"runrequestuserinput":
		return true
	}
	// Accept prefixed tool titles such as "ask_question: ..." or "AskUserQuestion (...)"
	for _, prefix := range []string{
		"run ask_question",
		"ask_question",
		"askuserquestion",
		"ask_user_question",
		"request_user_input",
	} {
		if strings.HasPrefix(s, prefix) {
			if len(s) == len(prefix) {
				return true
			}
			next := s[len(prefix)]
			if next == ' ' || next == '\t' || next == ':' || next == '(' || next == '[' || next == '-' {
				return true
			}
		}
	}
	return false
}

// NormalizeRaw converts an arbitrary raw tool input (map, slice, JSON bytes, or
// JSON string) into canonical askquestion items.
func NormalizeRaw(raw any) []Item {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case map[string]any:
		return NormalizeInput(v)
	case []any:
		return itemsFromArray(v)
	case []Item:
		if len(v) == 0 {
			return nil
		}
		out := make([]Item, 0, len(v))
		for _, it := range v {
			if strings.TrimSpace(it.Question) == "" && len(it.Options) == 0 {
				continue
			}
			cp := it
			if cp.Options == nil {
				cp.Options = []Option{}
			} else {
				cp.Options = append([]Option(nil), it.Options...)
			}
			out = append(out, cp)
		}
		return out
	case json.RawMessage:
		return normalizeJSONBytes(v)
	case []byte:
		return normalizeJSONBytes(v)
	case string:
		trimmed := strings.TrimSpace(v)
		if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
			return nil
		}
		return normalizeJSONBytes([]byte(trimmed))
	default:
		if b, err := json.Marshal(v); err == nil {
			return normalizeJSONBytes(b)
		}
	}
	return nil
}

func normalizeJSONBytes(b []byte) []Item {
	trimmed := strings.TrimSpace(string(b))
	if strings.HasPrefix(trimmed, "[") {
		var arr []any
		if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
			return itemsFromArray(arr)
		}
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err == nil {
		return NormalizeInput(m)
	}
	return nil
}

// canonicalKey folds a raw map key to its comparison form: it strips the
// stray quote/space characters some models emit (real data contains a literal
// `"question` key) and removes separators, so `multi-select`, `multi_select`
// and `multiSelect` all collapse to `multiselect`.
func canonicalKey(k string) string {
	k = strings.TrimSpace(k)
	k = strings.Trim(k, `"'`)
	k = strings.ToLower(k)
	// Strip separators only. An explicit set (rather than unicode.IsSpace) keeps
	// this identical to the TypeScript mirror's [-_\s] class; a tab or NBSP in a
	// key name is not a separator a model would emit.
	k = strings.NewReplacer("-", "", "_", "", " ", "", "\t", "", "\n", "", "\r", "").Replace(k)
	return k
}

// lookup finds the value whose canonical key equals canonicalName.
//
// Go map iteration is randomized, so a payload carrying two keys that fold to
// the same canonical form (production data contains both `question` and the
// stray-quoted `"question`) would otherwise resolve differently on each run —
// and differently from the TypeScript mirror, which iterates keys in insertion
// order. To keep both sides deterministic and identical, the exact canonical
// key wins; otherwise the lexicographically smallest raw key is chosen.
func lookup(m map[string]any, canonicalName string) (any, bool) {
	var bestKey string
	var bestVal any
	found := false
	for k, v := range m {
		if canonicalKey(k) != canonicalName {
			continue
		}
		if !found || preferKey(k, bestKey, canonicalName) {
			bestKey, bestVal, found = k, v, true
		}
	}
	return bestVal, found
}

// preferKey reports whether candidate is a better match than current. An exact
// key match (no decoration to strip) is preferred; ties break on raw key order.
func preferKey(candidate, current, canonicalName string) bool {
	candExact := candidate == canonicalName
	curExact := current == canonicalName
	if candExact != curExact {
		return candExact
	}
	return candidate < current
}

// NormalizeInput converts a Path-A tool input into canonical items.
//
// It accepts every malformed shape observed in production: a flat
// {question, options} object without the `questions` wrapper, `{items:[...]}`,
// `{params:{items:[...]}}`, `{parameters:[...]}`, `choices` instead of
// `options`, `message`/`title` instead of `question`, and string-typed booleans
// and option arrays.
//
// Objects that carry no question and no option — hallucinated shapes such as
// {type:"ask-question"}, {askUserQuestion:true}, {taskId:""} or {schema:[...]}
// — yield no items rather than an invented question.
func NormalizeInput(raw map[string]any) []Item {
	if len(raw) == 0 {
		return nil
	}
	if arr := findQuestionArray(raw, 0); arr != nil {
		return itemsFromArray(arr)
	}
	// No wrapper at all: the object may itself be a single question.
	if it, ok := normalizeItem(raw); ok {
		return []Item{it}
	}
	return nil
}

// findQuestionArray locates the questions array, unwrapping one level of
// parameter-style nesting (`{params:{items:[...]}}`). depth caps the recursion.
func findQuestionArray(m map[string]any, depth int) []any {
	for _, key := range questionArrayKeys {
		if v, ok := lookup(m, key); ok {
			if arr := asArray(v); arr != nil {
				return arr
			}
		}
	}
	if depth >= 2 {
		return nil
	}
	for _, key := range wrapperKeys {
		v, ok := lookup(m, key)
		if !ok {
			continue
		}
		if inner, ok := v.(map[string]any); ok {
			if arr := findQuestionArray(inner, depth+1); arr != nil {
				return arr
			}
		}
	}
	return nil
}

// asArray accepts a JSON array or a string holding one (models sometimes
// double-encode the options list as a JSON string).
func asArray(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case string:
		s := strings.TrimSpace(t)
		if !strings.HasPrefix(s, "[") {
			return nil
		}
		var arr []any
		if err := json.Unmarshal([]byte(s), &arr); err != nil {
			return nil
		}
		return arr
	}
	return nil
}

// itemsFromArray normalizes each element, dropping unrenderable entries.
func itemsFromArray(arr []any) []Item {
	var items []Item
	for _, el := range arr {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		if it, ok := normalizeItem(m); ok {
			items = append(items, it)
		}
	}
	return items
}

// normalizeItem maps one question object onto Item. It reports false when the
// object carries neither question text nor options, which is how the
// hallucinated shapes are discarded.
func normalizeItem(m map[string]any) (Item, bool) {
	it := Item{
		Question: firstString(m, questionKeys),
		Header:   firstString(m, []string{"header"}),
		Options:  optionsFrom(m),
	}
	it.MultiSelect = firstBool(m, multiKeys)
	if it.Options == nil {
		// Keep the JSON shape identical to the TypeScript mirror, which always
		// yields an array.
		it.Options = []Option{}
	}
	if strings.TrimSpace(it.Question) == "" && len(it.Options) == 0 {
		return Item{}, false
	}
	return it, true
}

// optionsFrom reads the option list under any accepted synonym.
func optionsFrom(m map[string]any) []Option {
	for _, key := range optionKeys {
		v, ok := lookup(m, key)
		if !ok {
			continue
		}
		if arr := asArray(v); arr != nil {
			return normalizeOptions(arr)
		}
	}
	return nil
}

// normalizeOptions converts string and object options to Option, skipping
// entries with no usable label.
func normalizeOptions(arr []any) []Option {
	var opts []Option
	for _, el := range arr {
		switch t := el.(type) {
		case string:
			if s := strings.TrimSpace(t); s != "" {
				opts = append(opts, Option{Label: s})
			}
		case map[string]any:
			label := firstString(t, labelKeys)
			if label == "" {
				continue
			}
			opts = append(opts, Option{
				Label:       label,
				Description: firstString(t, descKeys),
			})
		}
	}
	return opts
}

// firstString returns the first non-empty string under any of the keys.
func firstString(m map[string]any, keys []string) string {
	for _, key := range keys {
		v, ok := lookup(m, key)
		if !ok {
			continue
		}
		if s, ok := v.(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

// firstBool reads a boolean that may have been emitted as the string
// "true"/"false" (observed in production).
func firstBool(m map[string]any, keys []string) bool {
	for _, key := range keys {
		v, ok := lookup(m, key)
		if !ok {
			continue
		}
		switch t := v.(type) {
		case bool:
			return t
		case string:
			return strings.EqualFold(strings.TrimSpace(t), "true")
		}
	}
	return false
}
