package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildSampleDocxBytes(t *testing.T, docXML string, extraFiles map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	w, err := zw.Create("word/document.xml")
	require.NoError(t, err)
	_, err = w.Write([]byte(docXML))
	require.NoError(t, err)

	for name, content := range extraFiles {
		ew, cErr := zw.Create(name)
		require.NoError(t, cErr)
		_, cErr = ew.Write(content)
		require.NoError(t, cErr)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

const sampleOOXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <w:body>
    <w:p>
      <w:pPr><w:pStyle w:val="Heading1"/></w:pPr>
      <w:r><w:rPr><w:b/></w:rPr><w:t>服务协议总则</w:t></w:r>
    </w:p>
    <w:p>
      <w:pPr><w:jc w:val="both"/></w:pPr>
      <w:r><w:rPr><w:sz w:val="24"/></w:rPr><w:t>甲方应在收到发票后 30 日内完成付款，逾期按每日万分之五支付违约金。</w:t></w:r>
    </w:p>
    <w:p>
      <w:r><w:drawing><wp:inline xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"/></w:drawing></w:r>
      <w:r><w:t>附图一：系统架构示意图</w:t></w:r>
    </w:p>
    <w:tbl>
      <w:tr>
        <w:tc><w:p><w:r><w:t>阶段一</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>交付初稿</w:t></w:r></w:p></w:tc>
      </w:tr>
    </w:tbl>
    <w:sectPr/>
  </w:body>
</w:document>`

func TestDocxLosslessRedlineAndResolveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	docxPath := filepath.Join(dir, "contract.docx")
	fakePNG := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0xAA, 0xBB}

	raw := buildSampleDocxBytes(t, sampleOOXML, map[string][]byte{
		"word/media/image1.png": fakePNG,
		"word/styles.xml":       []byte(`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"/>`),
	})
	require.NoError(t, os.WriteFile(docxPath, raw, 0o644))

	// 1. Parse structured document
	parsed, err := ParseFile(docxPath)
	require.NoError(t, err)
	require.Len(t, parsed.Blocks, 5)
	assert.Equal(t, "heading1", parsed.Blocks[0].Style)
	assert.Equal(t, "服务协议总则", parsed.Blocks[0].Text)
	assert.True(t, parsed.Blocks[2].HasMedia)
	assert.True(t, parsed.Blocks[3].InTable)
	assert.Equal(t, 0, parsed.Blocks[3].RowIndex)
	assert.Equal(t, 0, parsed.Blocks[3].ColIndex)
	assert.Equal(t, 1, parsed.Blocks[4].ColIndex)
	assert.Equal(t, 0, parsed.Revisions.Count)

	// 2. Apply word/CJK-level Track Changes redline on paragraph p-1 and caption p-2
	redlined, err := ApplyEdits(docxPath, []BlockEdit{
		{
			BlockID: "p-1",
			NewText: "甲方应在收到发票后 15 个工作日内完成付款，逾期按每日万分之三支付违约金。",
		},
		{
			BlockID: "p-2",
			NewText: "附图一：新版云原生架构图",
		},
	}, true, "im 小明 AI")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, redlined.Revisions.Count, 4)
	assert.GreaterOrEqual(t, redlined.Revisions.Insertions, 2)
	assert.GreaterOrEqual(t, redlined.Revisions.Deletions, 2)
	assert.Equal(t, "甲方应在收到发票后 15 个工作日内完成付款，逾期按每日万分之三支付违约金。", redlined.Blocks[1].Text)
	// Embedded <w:drawing> run in p-2 must still be preserved!
	assert.True(t, redlined.Blocks[2].HasMedia)

	// Untouched binary media entry inside ZIP must stay byte-for-byte identical
	savedZip, err := os.ReadFile(docxPath)
	require.NoError(t, err)
	savedPNG, err := readZipEntry(savedZip, "word/media/image1.png")
	require.NoError(t, err)
	assert.Equal(t, fakePNG, savedPNG)

	// 3. Reject a single deletion revision in p-1 while keeping other revisions intact
	var firstDelRevID string
	for _, seg := range redlined.Blocks[1].Segments {
		if seg.Kind == "del" && seg.RevID != "" {
			firstDelRevID = seg.RevID
			break
		}
	}
	require.NotEmpty(t, firstDelRevID)

	afterRejectOne, err := ResolveRevisions(docxPath, "reject", []string{firstDelRevID}, false)
	require.NoError(t, err)
	assert.Equal(t, redlined.Revisions.Count-1, afterRejectOne.Revisions.Count)
	assert.Contains(t, afterRejectOne.Blocks[1].Text, "30")

	// 4. Accept all remaining revisions across the document
	afterAcceptAll, err := ResolveRevisions(docxPath, "accept", nil, true)
	require.NoError(t, err)
	assert.Equal(t, 0, afterAcceptAll.Revisions.Count)
	assert.Equal(t, "附图一：新版云原生架构图", afterAcceptAll.Blocks[2].Text)

	// 5. Direct co-edit (`redline=false`) on table cell p-4
	afterDirect, err := ApplyEdits(docxPath, []BlockEdit{
		{BlockID: "p-4", NewText: "交付终版合同"},
	}, false, "alice")
	require.NoError(t, err)
	assert.Equal(t, "交付终版合同", afterDirect.Blocks[4].Text)
	assert.Equal(t, 0, afterDirect.Revisions.Count)
}

// [T-10] Editing caption text adjacent to a drawing containing a nested textbox <w:r>
// must preserve the full drawing/textbox run and produce strictly valid OOXML.
func TestDocx_NestedTextboxMediaRunPreservedAndValidated(t *testing.T) {
	nestedDocXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:wps="http://schemas.microsoft.com/office/word/2010/wordprocessingShape">
  <w:body>
    <w:p>
      <w:r>
        <w:drawing>
          <wp:anchor>
            <wps:wsp>
              <wps:txbx>
                <w:txbxContent>
                  <w:p>
                    <w:r><w:t>文本框内部文字一</w:t></w:r>
                    <w:r><w:t>文本框内部文字二</w:t></w:r>
                  </w:p>
                </w:txbxContent>
              </wps:txbx>
            </wps:wsp>
          </wp:anchor>
        </w:drawing>
      </w:r>
      <w:r><w:t>原图注说明</w:t></w:r>
    </w:p>
  </w:body>
</w:document>`

	dir := t.TempDir()
	raw := buildSampleDocxBytes(t, nestedDocXML, nil)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "textbox.docx"), raw, 0o644))

	parsed, err := ParseRoot(dir, "textbox.docx")
	require.NoError(t, err)
	require.Len(t, parsed.Blocks, 1)
	require.True(t, parsed.Blocks[0].HasMedia)
	require.Equal(t, "原图注说明", parsed.Blocks[0].Text)

	// Edit caption via both redline and direct edit.
	updated, err := ApplyEditsRoot(dir, "textbox.docx", parsed.Version, []BlockEdit{
		{BlockID: "p-0", NewText: "新图注说明"},
	}, true, "Tester")
	require.NoError(t, err)
	require.Len(t, updated.Blocks, 1)
	require.True(t, updated.Blocks[0].HasMedia)
	require.Equal(t, "新图注说明", updated.Blocks[0].Text)

	// Verify saved word/document.xml strictly parses and preserves both drawing & nested textbox runs intact.
	savedZip, err := os.ReadFile(filepath.Join(dir, "textbox.docx"))
	require.NoError(t, err)
	savedXML, err := readZipEntry(savedZip, documentXMLPath)
	require.NoError(t, err)

	dec := xml.NewDecoder(bytes.NewReader(savedXML))
	dec.Strict = true
	for {
		if _, err := dec.Token(); err != nil {
			require.ErrorIs(t, err, io.EOF, "rebuilt XML must be strictly well-formed")
			break
		}
	}
	xmlStr := string(savedXML)
	require.Contains(t, xmlStr, "<w:drawing>")
	require.Contains(t, xmlStr, "</w:drawing>")
	require.Contains(t, xmlStr, "文本框内部文字一")
	require.Contains(t, xmlStr, "文本框内部文字二")

	// Strict XML validation rejects malformed XML directly.
	require.Error(t, validateDocumentXML([]byte(`<w:document><w:body><w:p><w:r></w:p></w:body></w:document>`)))
}

// [T-22] Edits that push word/document.xml over maxDocxEntryBytes (20 MiB) or the output archive
// over maxDocxArchiveBytes (32 MiB) must be rejected before replacing the original file.
func TestDocx_EnforcesOutputEntryAndArchiveLimits(t *testing.T) {
	dir := t.TempDir()
	// Create a valid document whose word/document.xml is just below 20 MiB.
	const padBytes = maxDocxEntryBytes - 512
	docXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>` + strings.Repeat("a", padBytes) + `</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>short</w:t></w:r></w:p>` +
		`</w:body></w:document>`
	require.Less(t, len(docXML), maxDocxEntryBytes)

	origZip := buildSampleDocxBytes(t, docXML, nil)
	filePath := filepath.Join(dir, "near-limit.docx")
	require.NoError(t, os.WriteFile(filePath, origZip, 0o644))

	// Sanity check: original file is readable by ParseRoot.
	origModel, err := ParseRoot(dir, "near-limit.docx")
	require.NoError(t, err)
	require.Len(t, origModel.Blocks, 2)

	// Editing p-1 to add > 2 KiB pushes word/document.xml past 20 MiB -> must be rejected!
	_, err = ApplyEditsRoot(dir, "near-limit.docx", origModel.Version, []BlockEdit{
		{BlockID: "p-1", NewText: strings.Repeat("b", 4096)},
	}, false, "Tester")
	require.Error(t, err)

	// Original file on disk must remain untouched and still readable.
	afterBytes, err := os.ReadFile(filePath)
	require.NoError(t, err)
	require.Equal(t, origZip, afterBytes)
	reopened, err := ParseRoot(dir, "near-limit.docx")
	require.NoError(t, err)
	require.Equal(t, "short", reopened.Blocks[1].Text)

	// Also verify compressed archive limit enforcement via replaceZipEntryWithLimits.
	smallZip := buildSampleDocxBytes(t, sampleOOXML, nil)
	_, err = replaceZipEntryWithLimits(smallZip, documentXMLPath, []byte(sampleOOXML), maxDocxEntryBytes, maxDocxTotalBytes, 100)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrNotDocx)
}

func TestBuildPatchedParagraphXML_DoesNotMutateSelfClosingSource(t *testing.T) {
	src := []byte(`<w:p/><w:p><w:r><w:t>next</w:t></w:r></w:p>`)
	origCopy := append([]byte(nil), src...)
	nextRev := 1
	patched := buildPatchedParagraphXML(src[:6], "", "hello", false, &nextRev, "tester", time.Now().UTC())
	require.Equal(t, origCopy, src, "buildPatchedParagraphXML must not mutate caller backing slice")
	require.Contains(t, string(patched), "<w:p><w:r>")
	require.Contains(t, string(patched), "hello")
}
