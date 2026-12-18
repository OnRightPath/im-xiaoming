package grouprouting

import (
	"regexp"
	"strings"
)

var slashCommandPattern = regexp.MustCompile(`^/[\pL\pN_-][\pL\pN_:-]*(?:\s|$)`)

func IsSlashCommand(prompt string) bool {
	return slashCommandPattern.MatchString(prompt)
}

var isolatedMention = regexp.MustCompile(`(?i)(?:^|[^a-z0-9._%+@＠-])[@＠](isolated-[a-z0-9._-]+)`)

var codeFenceRe = regexp.MustCompile("(?s)```.*?```")

// MentionText omits examples which cannot select a recipient.
func MentionText(s string) string {
	// Remove closed fenced code blocks first, then treat any remaining unclosed ``` fence
	// as extending to EOF (matching CommonMark & frontend autocomplete detection),
	// and finally strip paired inline backtick spans.
	noFences := codeFenceRe.ReplaceAllString(s, " ")
	if unclosed := strings.Index(noFences, "```"); unclosed >= 0 {
		noFences = noFences[:unclosed]
	}
	var b strings.Builder
	b.Grow(len(noFences))
	for i := 0; i < len(noFences); {
		if noFences[i] == '`' {
			closeIdx := strings.IndexByte(noFences[i+1:], '`')
			if closeIdx >= 0 {
				b.WriteByte(' ')
				i += closeIdx + 2
				continue
			}
		}
		b.WriteByte(noFences[i])
		i++
	}
	return b.String()
}

func DisallowedBeforeMention(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '%' || r == '+' || r == '-' ||
		r == '@' || r == '＠'
}

// HasMention is independent of the current roster. A name on an old queue
// item could have belonged to a different agent when the item was submitted.
func HasMention(text string) bool {
	if !strings.ContainsAny(text, "@＠") || IsSlashCommand(text) {
		return false
	}
	var prev rune
	for _, r := range MentionText(text) {
		if (r == '@' || r == '＠') && !DisallowedBeforeMention(prev) {
			return true
		}
		prev = r
	}
	return false
}

// IsolatedMentions reserves the isolated ID namespace even for deleted agents.
func IsolatedMentions(text string) []string {
	if !strings.ContainsAny(text, "@＠") || IsSlashCommand(text) {
		return nil
	}
	var ids []string
	for _, match := range isolatedMention.FindAllStringSubmatch(MentionText(text), -1) {
		ids = append(ids, match[1])
	}
	return ids
}
