package docx

import (
	"bytes"
	"fmt"
	"html"
	"strings"
	"time"
)

func buildRunXML(rPr []byte, text string, isDel bool) string {
	tag := "w:t"
	if isDel {
		tag = "w:delText"
	}
	var sb strings.Builder
	sb.WriteString("<w:r>")
	if len(rPr) > 0 {
		sb.Write(rPr)
	}
	lines := strings.Split(text, "\n")
	for idx, line := range lines {
		if idx > 0 {
			sb.WriteString("<w:br/>")
		}
		if line != "" {
			sb.WriteString(`<` + tag + ` xml:space="preserve">`)
			sb.WriteString(html.EscapeString(line))
			sb.WriteString(`</` + tag + `>`)
		}
	}
	sb.WriteString("</w:r>")
	return sb.String()
}

// extractPreservedMediaRuns extracts any top-level `<w:r>` containing `<w:drawing>` / `<w:pict>`
// while tracking nested `<w:r>` depth (e.g. runs inside drawing textboxes) so editing
// caption/adjacent text never truncates embedded shapes or produces invalid XML.
func extractPreservedMediaRuns(pXML []byte) []byte {
	var preserved bytes.Buffer
	i := 0
	for i < len(pXML) {
		if pXML[i] == '<' && isExactTagAt(pXML, i, "w:r") {
			tagEnd, sc := findOpenTagEnd(pXML, i)
			if sc {
				i = tagEnd
				continue
			}
			_, rEnd := findMatchingCloseTag(pXML, tagEnd, "w:r")
			runSlice := pXML[i:rEnd]
			if reDrawing.Match(runSlice) {
				preserved.Write(runSlice)
			}
			i = rEnd
			continue
		}
		i++
	}
	return preserved.Bytes()
}

func buildPatchedParagraphXML(
	origPXML []byte,
	oldVisibleText string,
	newText string,
	redline bool,
	nextRevID *int,
	author string,
	nowUTC time.Time,
) []byte {
	openTag := reOpenPTag.Find(origPXML)
	if len(openTag) == 0 {
		openTag = []byte("<w:p>")
	} else if bytes.HasSuffix(openTag, []byte("/>")) {
		// Copy into a new slice so we never mutate origPXML's backing array.
		trimmed := bytes.TrimSuffix(openTag, []byte("/>"))
		fixed := make([]byte, len(trimmed)+1)
		copy(fixed, trimmed)
		fixed[len(trimmed)] = '>'
		openTag = fixed
	}

	pPr := rePPrBlock.Find(origPXML)
	// Find first run properties `<w:rPr>` outside `<w:pPr>` so runs inherit font/size/color
	bodyAfterPPr := origPXML
	if loc := rePPrBlock.FindIndex(origPXML); loc != nil {
		bodyAfterPPr = origPXML[loc[1]:]
	}
	rPr := reRPrBlock.Find(bodyAfterPPr)
	mediaRuns := extractPreservedMediaRuns(origPXML)

	var out bytes.Buffer
	out.Write(openTag)
	if len(pPr) > 0 {
		out.Write(pPr)
	}
	if len(mediaRuns) > 0 {
		out.Write(mediaRuns)
	}

	if !redline {
		if newText != "" {
			out.WriteString(buildRunXML(rPr, newText, false))
		}
		out.WriteString("</w:p>")
		return out.Bytes()
	}

	isoDate := nowUTC.Format("2006-01-02T15:04:05Z")
	escapedAuthor := html.EscapeString(author)
	ops := diffTokens(oldVisibleText, newText)

	for _, op := range ops {
		switch op.kind {
		case "eq":
			out.WriteString(buildRunXML(rPr, op.text, false))
		case "del":
			*nextRevID++
			fmt.Fprintf(&out, `<w:del w:id="%d" w:author="%s" w:date="%s">%s</w:del>`,
				*nextRevID, escapedAuthor, isoDate, buildRunXML(rPr, op.text, true))
		case "ins":
			*nextRevID++
			fmt.Fprintf(&out, `<w:ins w:id="%d" w:author="%s" w:date="%s">%s</w:ins>`,
				*nextRevID, escapedAuthor, isoDate, buildRunXML(rPr, op.text, false))
		}
	}

	out.WriteString("</w:p>")
	return out.Bytes()
}

func patchDocumentEdits(docXML []byte, edits []BlockEdit, redline bool, author string, nowUTC time.Time) ([]byte, error) {
	spans := scanParagraphSpans(docXML)
	spanByID := make(map[string]paraSpan, len(spans))
	for _, sp := range spans {
		spanByID[sp.id] = sp
	}

	editByID := make(map[string]string, len(edits))
	for _, e := range edits {
		id := strings.TrimSpace(e.BlockID)
		if _, ok := spanByID[id]; !ok {
			return nil, fmt.Errorf("%w: %s", ErrBlockNotFound, id)
		}
		editByID[id] = strings.ReplaceAll(e.NewText, "\r\n", "\n")
	}

	nextID := maxExistingRevID(docXML) + 100
	var out bytes.Buffer
	cursor := 0

	for _, sp := range spans {
		newText, hasEdit := editByID[sp.id]
		if !hasEdit {
			continue
		}
		origSlice := docXML[sp.start:sp.end]
		blk, _ := parseParagraphBlock(sp, origSlice)
		if blk.Text == newText {
			continue
		}

		out.Write(docXML[cursor:sp.start])
		patched := buildPatchedParagraphXML(origSlice, blk.Text, newText, redline, &nextID, author, nowUTC)
		out.Write(patched)
		cursor = sp.end
	}
	out.Write(docXML[cursor:])
	return out.Bytes(), nil
}

// resolveDocumentRevisions unwraps or removes `<w:ins>` / `<w:del>` elements
// matching `targetSet` (or all when `all=true`) directly on the XML bytes.
func resolveDocumentRevisions(docXML []byte, action string, revIDs []string, all bool) []byte {
	targetSet := make(map[string]bool, len(revIDs))
	for _, id := range revIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			targetSet[trimmed] = true
		}
	}

	var walk func(buf []byte) []byte
	walk = func(buf []byte) []byte {
		var out bytes.Buffer
		i := 0
		for i < len(buf) {
			if buf[i] == '<' && (isExactTagAt(buf, i, "w:ins") || isExactTagAt(buf, i, "w:del")) {
				kind := "w:ins"
				if isExactTagAt(buf, i, "w:del") {
					kind = "w:del"
				}
				openEnd, sc := findOpenTagEnd(buf, i)
				openTagBytes := buf[i:openEnd]
				revID := ""
				if m := reRevID.FindSubmatch(openTagBytes); len(m) == 2 {
					revID = string(m[1])
				}
				matched := all || targetSet[revID]

				if sc {
					if !matched {
						out.Write(openTagBytes)
					}
					i = openEnd
					continue
				}

				innerEnd, closeEnd := findMatchingCloseTag(buf, openEnd, kind)
				inner := walk(buf[openEnd:innerEnd])
				if !matched {
					out.Write(openTagBytes)
					out.Write(inner)
					out.Write(buf[innerEnd:closeEnd])
				} else if kind == "w:ins" {
					if action == "accept" {
						// Accept insertion: unwrap `<w:ins>`, keep inner `<w:r>` runs
						out.Write(inner)
					}
					// Reject insertion: drop entirely
				} else {
					if action == "reject" {
						// Reject deletion: restore deleted runs by converting `w:delText` → `w:t`
						restored := bytes.ReplaceAll(inner, []byte("<w:delText"), []byte("<w:t"))
						restored = bytes.ReplaceAll(restored, []byte("</w:delText>"), []byte("</w:t>"))
						out.Write(restored)
					}
					// Accept deletion: drop entirely
				}
				i = closeEnd
				continue
			}

			out.WriteByte(buf[i])
			i++
		}
		return out.Bytes()
	}

	return walk(docXML)
}
