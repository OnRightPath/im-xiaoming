package docx

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type paraSpan struct {
	index      int
	id         string
	start      int
	end        int
	inTable    bool
	tableIndex int
	rowIndex   int
	colIndex   int
}

var (
	rePStyle   = regexp.MustCompile(`<w:pStyle\b[^>]*\bw:val="([^"]+)"`)
	reJc       = regexp.MustCompile(`<w:jc\b[^>]*\bw:val="([^"]+)"`)
	reNumPr    = regexp.MustCompile(`<w:numPr\b`)
	reDrawing  = regexp.MustCompile(`<w:(?:drawing|pict|object)\b`)
	rePPrBlock = regexp.MustCompile(`(?s)<w:pPr\b[^>]*>.*?</w:pPr>|<w:pPr\b[^>]*/>`)
	reRPrBlock = regexp.MustCompile(`(?s)<w:rPr\b[^>]*>.*?</w:rPr>|<w:rPr\b[^>]*/>`)
	reOpenPTag = regexp.MustCompile(`(?s)^<w:p(?:\s[^>]*|)>`)
	reRevID    = regexp.MustCompile(`\bw:id="(\d+)"`)
)

// isExactTagAt checks whether `xmlBytes[pos:]` starts with `<tagName` followed
// by whitespace, `>`, or `/>` (so `<w:p` does NOT match `<w:pPr` or `<w:pageSz`).
func isExactTagAt(xmlBytes []byte, pos int, tag string) bool {
	if pos+len(tag)+1 > len(xmlBytes) || xmlBytes[pos] != '<' {
		return false
	}
	if string(xmlBytes[pos+1:pos+1+len(tag)]) != tag {
		return false
	}
	next := xmlBytes[pos+1+len(tag)]
	return next == '>' || next == '/' || next == ' ' || next == '\t' || next == '\r' || next == '\n'
}

func isCloseTagAt(xmlBytes []byte, pos int, tag string) (int, bool) {
	prefix := "</" + tag
	if pos+len(prefix)+1 > len(xmlBytes) {
		return 0, false
	}
	if string(xmlBytes[pos:pos+len(prefix)]) != prefix {
		return 0, false
	}
	rest := xmlBytes[pos+len(prefix):]
	for i := 0; i < len(rest); i++ {
		if rest[i] == '>' {
			return pos + len(prefix) + i + 1, true
		}
		if rest[i] != ' ' && rest[i] != '\t' && rest[i] != '\r' && rest[i] != '\n' {
			return 0, false
		}
	}
	return 0, false
}

// findOpenTagEnd returns the index right after the `>` of the opening tag at `pos`,
// and whether the opening tag was self-closing (`/>`).
func findOpenTagEnd(xmlBytes []byte, pos int) (end int, selfClosing bool) {
	inQuote := byte(0)
	for i := pos; i < len(xmlBytes); i++ {
		c := xmlBytes[i]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '>' {
			sc := i > pos && xmlBytes[i-1] == '/'
			return i + 1, sc
		}
	}
	return len(xmlBytes), true
}

// findMatchingCloseTag scans xmlBytes starting at startPos (right after an opening `<tag>`)
// while tracking nested `<tag>` elements. It returns innerEnd (start of `</tag>`) and
// closeEnd (right after `</tag>`), or (len(xmlBytes), len(xmlBytes)) if unmatched.
func findMatchingCloseTag(xmlBytes []byte, startPos int, tag string) (innerEnd, closeEnd int) {
	depth := 1
	j := startPos
	for j < len(xmlBytes) {
		if xmlBytes[j] != '<' {
			j++
			continue
		}
		if isExactTagAt(xmlBytes, j, tag) {
			subEnd, subSc := findOpenTagEnd(xmlBytes, j)
			if !subSc {
				depth++
			}
			j = subEnd
			continue
		}
		if cEnd, ok := isCloseTagAt(xmlBytes, j, tag); ok {
			depth--
			if depth == 0 {
				return j, cEnd
			}
			j = cEnd
			continue
		}
		j++
	}
	return len(xmlBytes), len(xmlBytes)
}

// scanParagraphSpans locates all outer `<w:p>...</w:p>` byte spans inside
// `word/document.xml` along with table cell coordinates when inside `<w:tbl>`.
func scanParagraphSpans(docXML []byte) []paraSpan {
	var spans []paraSpan
	type tblCtx struct {
		tableIdx int
		rowIdx   int
		colIdx   int
	}
	var tblStack []tblCtx
	nextTableIdx := 0

	i := 0
	for i < len(docXML) {
		if docXML[i] != '<' {
			i++
			continue
		}

		// Track table / row / cell nesting
		if isExactTagAt(docXML, i, "w:tbl") {
			tagEnd, sc := findOpenTagEnd(docXML, i)
			if !sc {
				tblStack = append(tblStack, tblCtx{tableIdx: nextTableIdx, rowIdx: -1, colIdx: -1})
				nextTableIdx++
			}
			i = tagEnd
			continue
		}
		if endPos, ok := isCloseTagAt(docXML, i, "w:tbl"); ok {
			if len(tblStack) > 0 {
				tblStack = tblStack[:len(tblStack)-1]
			}
			i = endPos
			continue
		}
		if len(tblStack) > 0 {
			top := &tblStack[len(tblStack)-1]
			if isExactTagAt(docXML, i, "w:tr") {
				tagEnd, sc := findOpenTagEnd(docXML, i)
				if !sc {
					top.rowIdx++
					top.colIdx = -1
				}
				i = tagEnd
				continue
			}
			if isExactTagAt(docXML, i, "w:tc") {
				tagEnd, sc := findOpenTagEnd(docXML, i)
				if !sc {
					top.colIdx++
				}
				i = tagEnd
				continue
			}
		}

		// Paragraph `<w:p>`
		if isExactTagAt(docXML, i, "w:p") {
			pStart := i
			tagEnd, sc := findOpenTagEnd(docXML, i)
			pEnd := tagEnd
			if !sc {
				_, pEnd = findMatchingCloseTag(docXML, tagEnd, "w:p")
			}

			idx := len(spans)
			sp := paraSpan{index: idx, id: fmt.Sprintf("p-%d", idx), start: pStart, end: pEnd}
			if len(tblStack) > 0 {
				top := tblStack[len(tblStack)-1]
				sp.inTable = true
				sp.tableIndex = top.tableIdx
				sp.rowIndex = max(0, top.rowIdx)
				sp.colIndex = max(0, top.colIdx)
			}
			spans = append(spans, sp)
			i = pEnd
			continue
		}

		i++
	}
	return spans
}

func normalizeHeadingStyle(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "title", "标题":
		return "title"
	case "subtitle", "副标题":
		return "heading2"
	}
	for n := 1; n <= 6; n++ {
		ns := strconv.Itoa(n)
		if s == "heading"+ns || s == "heading "+ns || s == "标题 "+ns || s == "标题"+ns || s == ns {
			return "heading" + ns
		}
	}
	return "normal"
}

func parseParagraphBlock(sp paraSpan, pXML []byte) (Block, RevisionSummary) {
	blk := Block{
		ID:         sp.id,
		Index:      sp.index,
		Style:      "normal",
		InTable:    sp.inTable,
		TableIndex: sp.tableIndex,
		RowIndex:   sp.rowIndex,
		ColIndex:   sp.colIndex,
		HasMedia:   reDrawing.Match(pXML),
		Segments:   []Segment{},
	}

	if pPr := rePPrBlock.Find(pXML); len(pPr) > 0 {
		if m := rePStyle.FindSubmatch(pPr); len(m) == 2 {
			blk.Style = normalizeHeadingStyle(string(m[1]))
		}
		if blk.Style == "normal" && reNumPr.Match(pPr) {
			blk.Style = "list"
		}
		if m := reJc.FindSubmatch(pPr); len(m) == 2 {
			blk.Align = string(m[1])
		}
	}

	// Token-stream `<w:p>` to extract ordered runs, `<w:ins>`, and `<w:del>`.
	dec := xml.NewDecoder(bytes.NewReader(pXML))
	dec.Strict = false

	type revCtx struct {
		kind   string // "ins" | "del"
		revID  string
		author string
		date   string
	}
	var revStack []revCtx
	inRun := false
	runBold := false
	runItalic := false
	inRPr := false
	inTextTag := "" // "t" | "delText"
	var textBuf strings.Builder
	var revSum RevisionSummary
	seenRevIDs := map[string]bool{}

	appendSeg := func(seg Segment) {
		if seg.Text == "" {
			return
		}
		// Coalesce adjacent identical segments
		if n := len(blk.Segments); n > 0 {
			last := &blk.Segments[n-1]
			if last.Kind == seg.Kind && last.RevID == seg.RevID && last.Bold == seg.Bold && last.Italic == seg.Italic {
				last.Text += seg.Text
				return
			}
		}
		blk.Segments = append(blk.Segments, seg)
	}

	attrVal := func(attrs []xml.Attr, local string) string {
		for _, a := range attrs {
			if a.Name.Local == local {
				return a.Value
			}
		}
		return ""
	}

	pDepth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			if local == "p" {
				pDepth++
				continue
			}
			if pDepth > 1 {
				// Skip nested textbox paragraphs so outer paragraph doesn't double-count
				continue
			}
			switch local {
			case "ins", "del":
				rid := attrVal(t.Attr, "id")
				auth := attrVal(t.Attr, "author")
				dt := attrVal(t.Attr, "date")
				revStack = append(revStack, revCtx{kind: local, revID: rid, author: auth, date: dt})
				revKey := local + ":" + rid
				if !seenRevIDs[revKey] {
					seenRevIDs[revKey] = true
					revSum.Count++
					if local == "ins" {
						revSum.Insertions++
					} else {
						revSum.Deletions++
					}
				}
			case "r":
				inRun = true
				runBold = false
				runItalic = false
			case "rPr":
				if inRun {
					inRPr = true
				}
			case "b":
				if inRPr {
					v := attrVal(t.Attr, "val")
					if v != "0" && v != "false" {
						runBold = true
					}
				}
			case "i":
				if inRPr {
					v := attrVal(t.Attr, "val")
					if v != "0" && v != "false" {
						runItalic = true
					}
				}
			case "t", "delText":
				inTextTag = local
				textBuf.Reset()
			case "tab":
				if inRun {
					kind := "text"
					var rc revCtx
					if len(revStack) > 0 {
						rc = revStack[len(revStack)-1]
						kind = rc.kind
					}
					appendSeg(Segment{Kind: kind, Text: "\t", RevID: rc.revID, Author: rc.author, Date: rc.date, Bold: runBold, Italic: runItalic})
				}
			case "br", "cr":
				if inRun {
					kind := "text"
					var rc revCtx
					if len(revStack) > 0 {
						rc = revStack[len(revStack)-1]
						kind = rc.kind
					}
					appendSeg(Segment{Kind: kind, Text: "\n", RevID: rc.revID, Author: rc.author, Date: rc.date, Bold: runBold, Italic: runItalic})
				}
			}

		case xml.CharData:
			if pDepth == 1 && inTextTag != "" {
				textBuf.Write([]byte(t))
			}

		case xml.EndElement:
			local := t.Name.Local
			if local == "p" {
				pDepth--
				continue
			}
			if pDepth > 1 {
				continue
			}
			switch local {
			case "t", "delText":
				if inTextTag == local {
					kind := "text"
					if local == "delText" {
						kind = "del"
					}
					var rc revCtx
					if len(revStack) > 0 {
						rc = revStack[len(revStack)-1]
						kind = rc.kind
					}
					appendSeg(Segment{
						Kind:   kind,
						Text:   textBuf.String(),
						RevID:  rc.revID,
						Author: rc.author,
						Date:   rc.date,
						Bold:   runBold,
						Italic: runItalic,
					})
					inTextTag = ""
					textBuf.Reset()
				}
			case "rPr":
				inRPr = false
			case "r":
				inRun = false
			case "ins", "del":
				if len(revStack) > 0 && revStack[len(revStack)-1].kind == local {
					revStack = revStack[:len(revStack)-1]
				}
			}
		}
	}

	var visible strings.Builder
	for _, s := range blk.Segments {
		if s.Kind != "del" {
			visible.WriteString(s.Text)
		}
	}
	blk.Text = visible.String()
	return blk, revSum
}

func parseDocumentXML(docXML []byte) (*DocumentModel, error) {
	spans := scanParagraphSpans(docXML)
	model := &DocumentModel{
		Blocks: make([]Block, 0, len(spans)),
	}
	for _, sp := range spans {
		blk, rev := parseParagraphBlock(sp, docXML[sp.start:sp.end])
		model.Blocks = append(model.Blocks, blk)
		model.Revisions.Count += rev.Count
		model.Revisions.Insertions += rev.Insertions
		model.Revisions.Deletions += rev.Deletions
	}
	return model, nil
}

func maxExistingRevID(docXML []byte) int {
	maxID := 0
	for _, m := range reRevID.FindAllSubmatch(docXML, -1) {
		if v, err := strconv.Atoi(string(m[1])); err == nil && v > maxID {
			maxID = v
		}
	}
	return maxID
}
