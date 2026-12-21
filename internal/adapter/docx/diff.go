package docx

import (
	"strings"
	"unicode"
)

// tokenizeForWordDiff splits text into CJK characters, contiguous word tokens,
// whitespace runs, and punctuation so word-level redlines never split English
// words mid-syllable while giving CJK character-level precision.
func tokenizeForWordDiff(s string) []string {
	var tokens []string
	var buf strings.Builder
	bufKind := 0 // 0=none, 1=word, 2=space

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
			bufKind = 0
		}
	}

	for _, r := range s {
		if isCJKRune(r) {
			flush()
			tokens = append(tokens, string(r))
			continue
		}
		if r == '\n' {
			flush()
			tokens = append(tokens, "\n")
			continue
		}
		if unicode.IsSpace(r) {
			if bufKind != 2 {
				flush()
				bufKind = 2
			}
			buf.WriteRune(r)
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' || r == '-' {
			if bufKind != 1 {
				flush()
				bufKind = 1
			}
			buf.WriteRune(r)
			continue
		}
		flush()
		tokens = append(tokens, string(r))
	}
	flush()
	return tokens
}

func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		(r >= 0x3040 && r <= 0x30FF) || // Hiragana + Katakana
		(r >= 0xAC00 && r <= 0xD7AF) // Hangul
}

type diffOp struct {
	kind string // "eq" | "del" | "ins"
	text string
}

// diffTokens computes token-level LCS diff and merges consecutive same-kind ops.
func diffTokens(oldText, newText string) []diffOp {
	a := tokenizeForWordDiff(oldText)
	b := tokenizeForWordDiff(newText)
	m, n := len(a), len(b)

	// Guard huge paragraphs (>2000 tokens) with a clean prefix/suffix trim + block replace
	if m*n > 4_000_000 {
		p := 0
		for p < m && p < n && a[p] == b[p] {
			p++
		}
		s := 0
		for s < (m-p) && s < (n-p) && a[m-1-s] == b[n-1-s] {
			s++
		}
		var ops []diffOp
		if p > 0 {
			ops = append(ops, diffOp{kind: "eq", text: strings.Join(a[:p], "")})
		}
		if m-p-s > 0 {
			ops = append(ops, diffOp{kind: "del", text: strings.Join(a[p:m-s], "")})
		}
		if n-p-s > 0 {
			ops = append(ops, diffOp{kind: "ins", text: strings.Join(b[p:n-s], "")})
		}
		if s > 0 {
			ops = append(ops, diffOp{kind: "eq", text: strings.Join(a[m-s:], "")})
		}
		return ops
	}

	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var raw []diffOp
	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			raw = append(raw, diffOp{kind: "eq", text: a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			raw = append(raw, diffOp{kind: "del", text: a[i]})
			i++
		} else {
			raw = append(raw, diffOp{kind: "ins", text: b[j]})
			j++
		}
	}
	for ; i < m; i++ {
		raw = append(raw, diffOp{kind: "del", text: a[i]})
	}
	for ; j < n; j++ {
		raw = append(raw, diffOp{kind: "ins", text: b[j]})
	}

	var merged []diffOp
	for _, op := range raw {
		if op.text == "" {
			continue
		}
		if len(merged) > 0 && merged[len(merged)-1].kind == op.kind {
			merged[len(merged)-1].text += op.text
		} else {
			merged = append(merged, op)
		}
	}
	return merged
}
