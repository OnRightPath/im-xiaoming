// Package docx implements lossless, byte-preserving OOXML (.docx) inspection,
// paragraph co-editing, word/CJK-token-level ECMA-376 Track Changes redlining
// (`<w:ins>` / `<w:del>`), and per-revision Accept / Reject resolution.
//
// Design invariant: untouched ZIP entries (media, headers, footers, styles,
// numbering, relationships) and untouched byte ranges inside `word/document.xml`
// are copied verbatim so XML namespace prefixes, complex layouts, drawings, and
// custom styles never degrade on round-trip.
package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"im-xiaoming/internal/kernel/tenant"
)

var (
	ErrNotDocx          = errors.New("not a valid .docx archive (missing word/document.xml)")
	ErrBlockNotFound    = errors.New("docx block not found")
	ErrInvalidOperation = errors.New("invalid docx operation")
)

const documentXMLPath = "word/document.xml"

// Segment represents an inline run or tracked revision inside a paragraph.
type Segment struct {
	Kind   string `json:"kind"`             // "text" | "ins" | "del"
	Text   string `json:"text"`             // visible or deleted text
	RevID  string `json:"revId,omitempty"`  // w:id on <w:ins> or <w:del>
	Author string `json:"author,omitempty"` // w:author
	Date   string `json:"date,omitempty"`   // w:date
	Bold   bool   `json:"bold,omitempty"`
	Italic bool   `json:"italic,omitempty"`
}

// Block represents an editable `<w:p>` paragraph (including table cell paragraphs).
type Block struct {
	ID         string    `json:"id"`                   // e.g. "p-0", "p-1"
	Index      int       `json:"index"`                // 0-based paragraph index
	Style      string    `json:"style"`                // "normal" | "title" | "heading1".."heading6" | "list"
	Align      string    `json:"align,omitempty"`      // "left" | "center" | "right" | "both"
	InTable    bool      `json:"inTable,omitempty"`    // true when nested inside <w:tbl>
	TableIndex int       `json:"tableIndex,omitempty"` // 0-based table index when InTable
	RowIndex   int       `json:"rowIndex,omitempty"`   // 0-based row index when InTable
	ColIndex   int       `json:"colIndex,omitempty"`   // 0-based cell index when InTable
	HasMedia   bool      `json:"hasMedia,omitempty"`   // contains <w:drawing> / <w:pict>
	Text       string    `json:"text"`                 // accepted visible text (text + ins)
	Segments   []Segment `json:"segments"`             // inline runs & tracked changes
}

// RevisionSummary summarizes active tracked changes across the document.
type RevisionSummary struct {
	Count      int `json:"count"`
	Insertions int `json:"insertions"`
	Deletions  int `json:"deletions"`
}

// DocumentModel is the structured JSON representation returned to the frontend and AI agents.
type DocumentModel struct {
	Version   string          `json:"version"`
	Blocks    []Block         `json:"blocks"`
	Revisions RevisionSummary `json:"revisions"`
}

// BlockEdit describes a single paragraph update for Edit or Redline operations.
type BlockEdit struct {
	BlockID string `json:"blockId"`
	NewText string `json:"newText"`
}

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

const (
	maxDocxArchiveBytes = 32 * 1024 * 1024 // 32MB max compressed .docx archive
	maxDocxEntryBytes   = 20 * 1024 * 1024 // 20MB max per decompressed entry
	maxDocxTotalBytes   = 50 * 1024 * 1024 // 50MB cumulative decompressed cap (anti multi-entry ZIP bomb)
	maxDocxEntries      = 500              // max ZIP entries allowed
)

func readBoundedFile(path string) ([]byte, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, _, err := tenant.ReadRegularFileInRoot(filepath.Dir(abs), filepath.Base(abs), maxDocxArchiveBytes)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// ParseRoot safely reads and parses relPath strictly inside rootDir via os.OpenRoot.
func ParseRoot(rootDir, relPath string) (*DocumentModel, error) {
	rawZip, _, err := tenant.ReadRegularFileInRoot(rootDir, relPath, maxDocxArchiveBytes)
	if err != nil {
		return nil, err
	}
	return ParseBytes(rawZip)
}

// ApplyEditsRoot safely edits relPath strictly inside rootDir via os.OpenRoot.
func ApplyEditsRoot(rootDir, relPath, version string, edits []BlockEdit, redline bool, author string) (*DocumentModel, error) {
	if len(edits) == 0 {
		return ParseRoot(rootDir, relPath)
	}
	if strings.TrimSpace(author) == "" {
		author = "im 小明 AI"
	}
	rawZip, _, err := tenant.ReadRegularFileInRoot(rootDir, relPath, maxDocxArchiveBytes)
	if err != nil {
		return nil, err
	}
	if tenant.FileVersion(rawZip) != version {
		return nil, tenant.ErrFileChanged
	}
	docXML, err := readZipEntry(rawZip, documentXMLPath)
	if err != nil {
		return nil, err
	}
	nextDocXML, err := patchDocumentEdits(docXML, edits, redline, author, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if err := validateDocumentXML(nextDocXML); err != nil {
		return nil, err
	}
	nextZip, err := replaceZipEntry(rawZip, documentXMLPath, nextDocXML)
	if err != nil {
		return nil, err
	}
	model, err := parseDocumentXML(nextDocXML)
	if err != nil {
		return nil, err
	}
	if err := tenant.SaveVersionInRoot(rootDir, relPath, nextZip, version); err != nil {
		return nil, err
	}
	model.Version = tenant.FileVersion(nextZip)
	return model, nil
}

// ResolveRevisionsRoot safely resolves tracked changes inside rootDir via os.OpenRoot.
func ResolveRevisionsRoot(rootDir, relPath, version, action string, revIDs []string, all bool) (*DocumentModel, error) {
	if action != "accept" && action != "reject" {
		return nil, ErrInvalidOperation
	}
	if !all && len(revIDs) == 0 {
		return ParseRoot(rootDir, relPath)
	}
	rawZip, _, err := tenant.ReadRegularFileInRoot(rootDir, relPath, maxDocxArchiveBytes)
	if err != nil {
		return nil, err
	}
	if tenant.FileVersion(rawZip) != version {
		return nil, tenant.ErrFileChanged
	}
	docXML, err := readZipEntry(rawZip, documentXMLPath)
	if err != nil {
		return nil, err
	}
	nextDocXML := resolveDocumentRevisions(docXML, action, revIDs, all)
	if err := validateDocumentXML(nextDocXML); err != nil {
		return nil, err
	}
	nextZip, err := replaceZipEntry(rawZip, documentXMLPath, nextDocXML)
	if err != nil {
		return nil, err
	}
	model, err := parseDocumentXML(nextDocXML)
	if err != nil {
		return nil, err
	}
	if err := tenant.SaveVersionInRoot(rootDir, relPath, nextZip, version); err != nil {
		return nil, err
	}
	model.Version = tenant.FileVersion(nextZip)
	return model, nil
}

// ParseFile reads a `.docx` file on disk and returns its structured blocks and tracked changes.
func ParseFile(path string) (*DocumentModel, error) {
	rawZip, err := readBoundedFile(path)
	if err != nil {
		return nil, err
	}
	return ParseBytes(rawZip)
}

// ParseBytes parses `.docx` bytes in memory.
func ParseBytes(rawZip []byte) (*DocumentModel, error) {
	docXML, err := readZipEntry(rawZip, documentXMLPath)
	if err != nil {
		return nil, err
	}
	model, err := parseDocumentXML(docXML)
	if err != nil {
		return nil, err
	}
	model.Version = tenant.FileVersion(rawZip)
	return model, nil
}

// ApplyEdits applies direct paragraph updates (`redline=false`) or ECMA-376
// word-level Track Changes (`redline=true`) to `path` atomically.
func ApplyEdits(path string, edits []BlockEdit, redline bool, author string) (*DocumentModel, error) {
	if len(edits) == 0 {
		return ParseFile(path)
	}
	if strings.TrimSpace(author) == "" {
		author = "im 小明 AI"
	}
	rawZip, err := readBoundedFile(path)
	if err != nil {
		return nil, err
	}
	docXML, err := readZipEntry(rawZip, documentXMLPath)
	if err != nil {
		return nil, err
	}

	nextDocXML, err := patchDocumentEdits(docXML, edits, redline, author, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if err := validateDocumentXML(nextDocXML); err != nil {
		return nil, err
	}

	nextZip, err := replaceZipEntry(rawZip, documentXMLPath, nextDocXML)
	if err != nil {
		return nil, err
	}
	model, err := parseDocumentXML(nextDocXML)
	if err != nil {
		return nil, err
	}
	if err := atomicWriteFile(path, nextZip); err != nil {
		return nil, err
	}
	return model, nil
}

// ResolveRevisions accepts or rejects specific revision IDs (or all revisions
// when `all=true`) inside `path` atomically.
func ResolveRevisions(path string, action string, revIDs []string, all bool) (*DocumentModel, error) {
	if action != "accept" && action != "reject" {
		return nil, ErrInvalidOperation
	}
	if !all && len(revIDs) == 0 {
		return ParseFile(path)
	}
	rawZip, err := readBoundedFile(path)
	if err != nil {
		return nil, err
	}
	docXML, err := readZipEntry(rawZip, documentXMLPath)
	if err != nil {
		return nil, err
	}

	nextDocXML := resolveDocumentRevisions(docXML, action, revIDs, all)
	if err := validateDocumentXML(nextDocXML); err != nil {
		return nil, err
	}
	nextZip, err := replaceZipEntry(rawZip, documentXMLPath, nextDocXML)
	if err != nil {
		return nil, err
	}
	model, err := parseDocumentXML(nextDocXML)
	if err != nil {
		return nil, err
	}
	if err := atomicWriteFile(path, nextZip); err != nil {
		return nil, err
	}
	return model, nil
}

func readZipEntry(rawZip []byte, entryName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(rawZip), int64(len(rawZip)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotDocx, err)
	}
	if len(zr.File) > maxDocxEntries {
		return nil, fmt.Errorf("%w: archive exceeds max entry count", ErrNotDocx)
	}
	for _, f := range zr.File {
		if f.Name == entryName {
			rc, openErr := f.Open()
			if openErr != nil {
				return nil, openErr
			}
			defer rc.Close()
			data, readErr := io.ReadAll(io.LimitReader(rc, maxDocxEntryBytes+1))
			if readErr != nil {
				return nil, readErr
			}
			if int64(len(data)) > maxDocxEntryBytes {
				return nil, fmt.Errorf("%w: decompressed entry exceeds size limit", ErrNotDocx)
			}
			return data, nil
		}
	}
	return nil, ErrNotDocx
}

var errArchiveTooLarge = fmt.Errorf("%w: compressed archive exceeds size limit", ErrNotDocx)

type boundedBufferWriter struct {
	buf   *bytes.Buffer
	limit int64
}

func (w *boundedBufferWriter) Write(p []byte) (int, error) {
	if int64(w.buf.Len())+int64(len(p)) > w.limit {
		return 0, errArchiveTooLarge
	}
	return w.buf.Write(p)
}

func validateDocumentXML(docXML []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(docXML))
	dec.Strict = true
	for {
		if _, err := dec.Token(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("%w: invalid document XML: %v", ErrInvalidOperation, err)
		}
	}
}

func replaceZipEntry(rawZip []byte, entryName string, newContent []byte) ([]byte, error) {
	return replaceZipEntryWithLimits(rawZip, entryName, newContent, maxDocxEntryBytes, maxDocxTotalBytes, maxDocxArchiveBytes)
}

func replaceZipEntryWithLimits(rawZip []byte, entryName string, newContent []byte, maxEntry, maxTotal, maxArchive int64) ([]byte, error) {
	if int64(len(newContent)) > maxEntry {
		return nil, fmt.Errorf("%w: decompressed entry exceeds size limit", ErrNotDocx)
	}
	zr, err := zip.NewReader(bytes.NewReader(rawZip), int64(len(rawZip)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) > maxDocxEntries {
		return nil, fmt.Errorf("%w: archive exceeds max entry count", ErrNotDocx)
	}
	var out bytes.Buffer
	bw := &boundedBufferWriter{buf: &out, limit: maxArchive}
	zw := zip.NewWriter(bw)
	replaced := false
	var totalBytes int64

	for _, f := range zr.File {
		hdr := f.FileHeader
		hdr.Method = zip.Deflate
		w, createErr := zw.CreateHeader(&hdr)
		if createErr != nil {
			_ = zw.Close()
			return nil, createErr
		}
		if f.Name == entryName {
			totalBytes += int64(len(newContent))
			if totalBytes > maxTotal {
				_ = zw.Close()
				return nil, fmt.Errorf("%w: cumulative decompressed size exceeds limit", ErrNotDocx)
			}
			if _, wErr := w.Write(newContent); wErr != nil {
				_ = zw.Close()
				return nil, wErr
			}
			replaced = true
			continue
		}
		rc, openErr := f.Open()
		if openErr != nil {
			_ = zw.Close()
			return nil, openErr
		}
		remaining := maxTotal - totalBytes
		entryLimit := maxEntry
		if remaining < entryLimit {
			entryLimit = remaining
		}
		n, copyErr := io.Copy(w, io.LimitReader(rc, entryLimit+1))
		_ = rc.Close()
		if copyErr != nil {
			_ = zw.Close()
			return nil, copyErr
		}
		if n > entryLimit {
			_ = zw.Close()
			return nil, fmt.Errorf("%w: decompressed size exceeds limit", ErrNotDocx)
		}
		totalBytes += n
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}
	if !replaced {
		return nil, ErrNotDocx
	}
	if int64(out.Len()) > maxArchive {
		return nil, errArchiveTooLarge
	}
	return out.Bytes(), nil
}

func atomicWriteFile(targetPath string, data []byte) error {
	mode := os.FileMode(0o644)
	if st, err := os.Stat(targetPath); err == nil {
		mode = st.Mode()
	}
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".im-xiaoming-docx-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, targetPath)
}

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

// findTagEnd returns the index right after the `>` of the opening tag at `pos`,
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
			if sc {
				idx := len(spans)
				sp := paraSpan{index: idx, id: fmt.Sprintf("p-%d", idx), start: pStart, end: tagEnd}
				if len(tblStack) > 0 {
					top := tblStack[len(tblStack)-1]
					sp.inTable = true
					sp.tableIndex = top.tableIdx
					sp.rowIndex = maxInt(0, top.rowIdx)
					sp.colIndex = maxInt(0, top.colIdx)
				}
				spans = append(spans, sp)
				i = tagEnd
				continue
			}

			// Find matching `</w:p>`, accounting for rare nested `<w:p>` in textbox shapes
			depth := 1
			j := tagEnd
			pEnd := len(docXML)
			for j < len(docXML) {
				if docXML[j] != '<' {
					j++
					continue
				}
				if isExactTagAt(docXML, j, "w:p") {
					subEnd, subSc := findOpenTagEnd(docXML, j)
					if !subSc {
						depth++
					}
					j = subEnd
					continue
				}
				if closeEnd, ok := isCloseTagAt(docXML, j, "w:p"); ok {
					depth--
					if depth == 0 {
						pEnd = closeEnd
						break
					}
					j = closeEnd
					continue
				}
				j++
			}

			idx := len(spans)
			sp := paraSpan{index: idx, id: fmt.Sprintf("p-%d", idx), start: pStart, end: pEnd}
			if len(tblStack) > 0 {
				top := tblStack[len(tblStack)-1]
				sp.inTable = true
				sp.tableIndex = top.tableIdx
				sp.rowIndex = maxInt(0, top.rowIdx)
				sp.colIndex = maxInt(0, top.colIdx)
			}
			spans = append(spans, sp)
			i = pEnd
			continue
		}

		i++
	}
	return spans
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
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
			depth := 1
			j := tagEnd
			rEnd := len(pXML)
			for j < len(pXML) {
				if pXML[j] != '<' {
					j++
					continue
				}
				if isExactTagAt(pXML, j, "w:r") {
					subEnd, subSc := findOpenTagEnd(pXML, j)
					if !subSc {
						depth++
					}
					j = subEnd
					continue
				}
				if closeEnd, ok := isCloseTagAt(pXML, j, "w:r"); ok {
					depth--
					if depth == 0 {
						rEnd = closeEnd
						break
					}
					j = closeEnd
					continue
				}
				j++
			}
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
	}
	// If self-closing `<w:p/>`, normalize to `<w:p>`
	if bytes.HasSuffix(openTag, []byte("/>")) {
		openTag = append(bytes.TrimSuffix(openTag, []byte("/>")), '>')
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
		if blk.Text == newText && !redline {
			continue
		}
		if blk.Text == newText && redline {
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

				// Locate matching close tag `</w:ins>` or `</w:del>`
				depth := 1
				j := openEnd
				innerEnd := len(buf)
				closeEnd := len(buf)
				for j < len(buf) {
					if buf[j] == '<' && isExactTagAt(buf, j, kind) {
						subOpenEnd, subSc := findOpenTagEnd(buf, j)
						if !subSc {
							depth++
						}
						j = subOpenEnd
						continue
					}
					if cEnd, ok := isCloseTagAt(buf, j, kind); ok {
						depth--
						if depth == 0 {
							innerEnd = j
							closeEnd = cEnd
							break
						}
						j = cEnd
						continue
					}
					j++
				}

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
