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
	"errors"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/tenant"
)

var (
	ErrNotDocx          = errors.New("not a valid .docx archive (missing word/document.xml)")
	ErrBlockNotFound    = errors.New("docx block not found")
	ErrInvalidOperation = errors.New("invalid docx operation")
)

const (
	documentXMLPath     = "word/document.xml"
	maxDocxArchiveBytes = 32 * 1024 * 1024 // 32MB max compressed .docx archive
	maxDocxEntryBytes   = 20 * 1024 * 1024 // 20MB max per decompressed entry
	maxDocxTotalBytes   = 50 * 1024 * 1024 // 50MB cumulative decompressed cap (anti multi-entry ZIP bomb)
	maxDocxEntries      = 500              // max ZIP entries allowed
)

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
