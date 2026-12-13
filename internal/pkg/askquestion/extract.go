package askquestion

import (
	"regexp"
	"strings"
)

// Locating <im-xiaoming-ask-question> spans in free text.
//
// A span runs from its open tag to its matching close tag. It never reaches
// past that close: a closing token is only accepted when it plausibly belongs
// to this tag, which is checked by rejecting any candidate that contains the
// start of a later payload. That guard exists because an earlier "accept the
// next closing token" rule deleted real prose — a tag mentioned in a sentence
// followed by a genuine question removed the whole sentence.
//
// Every tag is returned, not just the last one: production text blocks contain
// two or more tags, and converting only the last leaked the rest as raw markup.

// tagName is the tag this package understands, without the angle brackets.
const tagName = "im-xiaoming-ask-question"

var (
	reOpenTag     = regexp.MustCompile(`<` + tagName + `\b[^>]*>`)
	reStdCloseTag = regexp.MustCompile(`<` + `/` + tagName + `\s*>`)
)

// span is a half-open byte range.
type span struct{ start, end int }

// Extract locates every ask-question span outside a code context.
//
// Two tag names are recognized: the current <im-xiaoming-ask-question> (whose
// Markdown payload becomes a card) and the pre-rename <ask-question>, which is
// no longer read as a card and instead degrades to readable Markdown — see
// legacy.go. Matches are returned in source order, which Strip requires.
//
// A returned Match with Parsed == false could not be understood; its Raw must
// be kept in the visible text.
func Extract(text string) []Match {
	code := codeSpans(text)
	matches := extractCurrent(text, code)
	legacy := extractLegacy(text, code)
	if len(legacy) == 0 {
		return matches
	}
	if len(matches) == 0 {
		return legacy
	}
	// Both tag names occur in one block: merge in source order. Strip and the
	// frontend both walk the matches linearly, so an out-of-order slice would
	// drop spans.
	return mergeByStart(matches, legacy)
}

// mergeByStart merges two start-ordered slices into one start-ordered slice.
func mergeByStart(a, b []Match) []Match {
	out := make([]Match, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i].Start <= b[j].Start {
			out = append(out, a[i])
			i++
		} else {
			out = append(out, b[j])
			j++
		}
	}
	out = append(out, a[i:]...)
	out = append(out, b[j:]...)
	return out
}

// extractCurrent locates every <im-xiaoming-ask-question> span.
func extractCurrent(text string, code []span) []Match {
	if !strings.Contains(text, "<"+tagName) {
		return nil
	}
	opens := reOpenTag.FindAllStringIndex(text, -1)
	if len(opens) == 0 {
		return nil
	}

	var matches []Match
	consumedTo := 0
	for _, loc := range opens {
		openStart, openEnd := loc[0], loc[1]
		if openStart < consumedTo {
			continue // inside a span already accounted for
		}
		if inAnySpan(code, openStart) {
			continue // documented inside code, not a live question
		}
		m := locate(text, openStart, openEnd, code)
		if m.End > consumedTo {
			consumedTo = m.End
		}
		matches = append(matches, m)
	}
	return matches
}

// codeSpans returns the byte ranges occupied by CommonMark fenced code blocks
// (backtick or tilde fences of length >= 3, including unclosed fences to EOF)
// and single-line N-backtick inline code spans.
func codeSpans(text string) []span {
	if !strings.Contains(text, "`") && !strings.Contains(text, "~~~") {
		return nil
	}
	var spans []span
	var fenceChar byte
	fenceLen := 0
	fenceStart := -1

	offset := 0
	for offset <= len(text) {
		nl := strings.IndexByte(text[offset:], '\n')
		lineEnd := len(text)
		if nl >= 0 {
			lineEnd = offset + nl
		}
		line := strings.TrimSuffix(text[offset:lineEnd], "\r")

		if fenceChar != 0 {
			if isClosingCodeFence(line, fenceChar, fenceLen) {
				spans = append(spans, span{start: fenceStart, end: lineEnd})
				fenceChar = 0
				fenceLen = 0
				fenceStart = -1
			}
		} else if ch, n, ok := parseOpeningCodeFence(line); ok {
			fenceChar = ch
			fenceLen = n
			fenceStart = offset
		} else {
			spans = appendInlineCodeSpans(spans, offset, line)
		}

		if nl < 0 {
			break
		}
		offset = lineEnd + 1
	}

	if fenceChar != 0 && fenceStart >= 0 {
		spans = append(spans, span{start: fenceStart, end: len(text)})
	}
	return spans
}

func parseOpeningCodeFence(line string) (byte, int, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return 0, 0, false
	}
	ch := line[i]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for i+n < len(line) && line[i+n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	// Backtick fence info strings may not contain backticks (CommonMark §4.5);
	// otherwise the line is an inline code span like ```foo```.
	if ch == '`' && strings.IndexByte(line[i+n:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func isClosingCodeFence(line string, ch byte, minLen int) bool {
	s := strings.TrimSpace(line)
	if len(s) < minLen || s[0] != ch {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ch {
			return false
		}
	}
	return true
}

func appendInlineCodeSpans(spans []span, base int, line string) []span {
	for j := 0; j < len(line); {
		if line[j] != '`' {
			j++
			continue
		}
		tickLen := 1
		for j+tickLen < len(line) && line[j+tickLen] == '`' {
			tickLen++
		}
		closeIdx := findMatchingBacktickRun(line, j+tickLen, tickLen)
		if closeIdx >= 0 {
			spans = append(spans, span{start: base + j, end: base + closeIdx + tickLen})
			j = closeIdx + tickLen
		} else {
			j += tickLen
		}
	}
	return spans
}

func findMatchingBacktickRun(line string, from, tickLen int) int {
	for k := from; k < len(line); {
		if line[k] != '`' {
			k++
			continue
		}
		runLen := 1
		for k+runLen < len(line) && line[k+runLen] == '`' {
			runLen++
		}
		if runLen == tickLen {
			return k
		}
		k += runLen
	}
	return -1
}

// inAnySpan reports whether idx falls inside one of the spans.
func inAnySpan(spans []span, idx int) bool {
	for _, s := range spans {
		if idx >= s.start && idx < s.end {
			return true
		}
	}
	return false
}

// locate builds the Match for one open tag.
func locate(text string, openStart, openEnd int, code []span) Match {
	closeStart, closeEnd, reason := boundSpan(text, openEnd, code)

	if closeStart < 0 {
		// No usable close tag: there is no payload to parse. Report the open
		// tag alone so the caller can degrade it to text.
		raw := text[openStart:openEnd]
		return Match{
			Start:    openStart,
			End:      openEnd,
			Raw:      raw,
			Reason:   reason,
			Fallback: fallbackText(raw),
		}
	}

	inner := text[openEnd:closeStart]
	items := ParseItems(inner)
	if len(items) > 0 {
		return Match{
			Start:  openStart,
			End:    closeEnd,
			Raw:    text[openStart:closeEnd],
			Items:  items,
			Parsed: true,
		}
	}

	raw := text[openStart:closeEnd]
	return Match{
		Start:    openStart,
		End:      closeEnd,
		Raw:      raw,
		Reason:   reason,
		Fallback: fallbackText(raw),
	}
}

// boundSpan finds the close tag that belongs to the payload opened at openEnd.
// It returns the close tag's bounds, or -1 when there is no usable close.
//
// The overriding rule is that a span may never reach past its own payload, so a
// candidate close is rejected when another payload starts before it — that
// close belongs to the later tag.
func boundSpan(text string, openEnd int, code []span) (closeStart, closeEnd int, reason string) {
	searchFrom := openEnd
	for searchFrom < len(text) {
		loc := reStdCloseTag.FindStringIndex(text[searchFrom:])
		if loc == nil {
			return -1, -1, ReasonNoStandardClose
		}
		cs := searchFrom + loc[0]
		ce := searchFrom + loc[1]
		if inAnySpan(code, cs) {
			searchFrom = ce
			continue
		}

		// A later payload opening before this close means the close belongs to
		// that tag, not this one.
		if hasSiblingPayload(text, openEnd, cs, code) {
			return -1, -1, ReasonNoStandardClose
		}
		return cs, ce, ReasonParseFailed
	}
	return -1, -1, ReasonNoStandardClose
}

// reNestedOpen matches an open tag at the start of a line.
var reNestedOpen = regexp.MustCompile(`(?m)^[ \t]*<` + tagName + `\b`)

// hasSiblingPayload reports whether text[from:closeStart] contains the start of
// a genuine sibling payload rather than a mere mention of the tag.
//
// A payload may legitimately mention the tag in its own text — inline in a
// sentence, inside a fenced block, or in an indented example. Treating such a
// mention as a sibling both leaks the real payload and splits it.
//
// A candidate mention is a genuine sibling only when both hold:
//
//   - the enclosing tag does NOT already form a payload of its own, so the
//     close cannot belong to it, and
//   - the candidate DOES form a payload ending at this close.
//
// Both tests ask whether the text actually parses, which is what distinguishes
// a real payload from a mention: a fenced or indented example leaves the
// enclosing region without a list, while a mention that opens a real payload
// parses. Line-start is checked first only to skip the common inline case
// cheaply.
func hasSiblingPayload(text string, from, closeStart int, code []span) bool {
	for _, loc := range reNestedOpen.FindAllStringIndex(text[from:closeStart], -1) {
		sibOpenStart := from + loc[0]
		if lt := strings.IndexByte(text[sibOpenStart:from+loc[1]], '<'); lt >= 0 {
			sibOpenStart += lt
		}
		if inAnySpan(code, sibOpenStart) {
			continue
		}
		sibOpenEnd := from + loc[1]
		if len(ParseItems(text[from:sibOpenEnd])) > 0 {
			// The enclosing tag is itself a payload; the close is its own.
			return false
		}
		if len(ParseItems(text[sibOpenEnd:closeStart])) > 0 {
			return true
		}
	}
	return false
}

// fallbackText renders an unparsed span as plain text: the wrapper is removed,
// everything else is kept.
//
// If stripping the wrapper would leave nothing (an empty tag), the raw span is
// returned unchanged — an empty fallback would silently erase the span.
func fallbackText(raw string) string {
	stripped := strings.TrimSpace(stripAskTags(raw))
	if stripped == "" {
		return raw
	}
	return stripped
}
