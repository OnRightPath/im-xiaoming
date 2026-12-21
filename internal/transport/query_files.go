package transport

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"im-xiaoming/internal/adapter/docx"
	"im-xiaoming/internal/adapter/preview"
	"im-xiaoming/internal/kernel/tenant"
)

const (
	maxTextFilePreviewBytes = 16 * 1024 * 1024 // 16 MiB inline text viewer cap
	maxRawFileStreamBytes   = 1 << 30          // 1 GiB raw preview/download cap
	maxSkillFileBytes       = 256 * 1024       // 256KB max SKILL.md size
)

func (s *Server) HandleQueryFiles(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := r.URL.Query().Get("workspaceId")
	rel := r.URL.Query().Get("path")
	dir, err := s.workbench.ResolveWorkspaceDir(tc, wsID)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	nodes, err := s.workspace.ListDir(tc, dir, rel)
	if err != nil {
		if errors.Is(err, tenant.ErrPathEscape) || errors.Is(err, tenant.ErrForbidden) {
			writeDomainErr(w, err)
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"root": dir, "path": rel, "entries": nodes})
}

func isImageExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".avif":
		return true
	default:
		return false
	}
}

func isPDFExt(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".pdf")
}

func isAudioExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp3", ".wav", ".m4a", ".ogg", ".flac", ".aac", ".opus":
		return true
	default:
		return false
	}
}

func isVideoExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".webm", ".mov", ".m4v", ".ogv":
		return true
	default:
		return false
	}
}

func isKnownBinaryExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar",
		".xlsx", ".xls", ".pptx", ".ppt", ".doc", ".odt", ".ods", ".odp",
		".db", ".sqlite", ".sqlite3", ".wasm", ".exe", ".dll", ".so", ".dylib",
		".bin", ".dat", ".dmg", ".iso", ".apk", ".ipa", ".deb", ".rpm",
		".woff", ".woff2", ".ttf", ".otf", ".eot", ".pyc", ".class", ".jar", ".o", ".a":
		return true
	default:
		return false
	}
}

// resolveReadableFileTarget authorizes a relative workspace path or (for admins) an absolute host path.
// Returns (safeRoot, relInside, displayPath, err).
func (s *Server) resolveReadableFileTarget(tc *tenant.Context, wsID, rawPath string) (string, string, string, error) {
	p := strings.TrimSpace(rawPath)
	if strings.HasPrefix(p, "file://") {
		if u, err := url.Parse(p); err == nil && u.Path != "" {
			p = u.Path
		} else {
			p = strings.TrimPrefix(p, "file://")
		}
	}
	if p == "" || strings.ContainsRune(p, 0) {
		return "", "", "", tenant.ErrPathEscape
	}
	if strings.HasPrefix(p, "~/") && tc.IsAdmin() {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}

	dir, err := s.workbench.ResolveWorkspaceDir(tc, wsID)
	if err != nil {
		return "", "", "", err
	}

	canonicalRel := func(safeRoot, target string) (string, string, error) {
		if evalRoot, evalErr := filepath.EvalSymlinks(safeRoot); evalErr == nil {
			safeRoot = evalRoot
		}
		relInside, relErr := filepath.Rel(safeRoot, target)
		if relErr != nil || relInside == ".." || strings.HasPrefix(relInside, ".."+string(os.PathSeparator)) {
			return "", "", tenant.ErrPathEscape
		}
		return safeRoot, relInside, nil
	}

	if filepath.IsAbs(p) {
		cleanAbs := filepath.Clean(p)
		if rel, relErr := filepath.Rel(dir, cleanAbs); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			safeRoot, target, authErr := s.policy.AuthorizeWorkspacePath(tc, dir, rel)
			if authErr != nil {
				return "", "", "", authErr
			}
			canonRoot, relInside, relErr2 := canonicalRel(safeRoot, target)
			if relErr2 != nil {
				return "", "", "", relErr2
			}
			return canonRoot, relInside, filepath.ToSlash(relInside), nil
		}
		if !tc.IsAdmin() {
			return "", "", "", tenant.ErrPathEscape
		}
		parent := filepath.Dir(cleanAbs)
		base := filepath.Base(cleanAbs)
		if cleanAbs == parent {
			return cleanAbs, ".", cleanAbs, nil
		}
		return parent, base, cleanAbs, nil
	}

	safeRoot, target, authErr := s.policy.AuthorizeWorkspacePath(tc, dir, p)
	if authErr != nil {
		return "", "", "", authErr
	}
	canonRoot, relInside, relErr := canonicalRel(safeRoot, target)
	if relErr != nil {
		return "", "", "", relErr
	}
	return canonRoot, relInside, filepath.ToSlash(relInside), nil
}

func (s *Server) HandleQueryFile(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := r.URL.Query().Get("workspaceId")
	rawPath := r.URL.Query().Get("path")
	safeRoot, relInside, displayPath, err := s.resolveReadableFileTarget(tc, wsID, rawPath)
	if err != nil {
		writeDomainErr(w, err)
		return
	}

	root, err := os.OpenRoot(safeRoot)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defer root.Close()

	info, err := root.Stat(relInside)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if info.IsDir() {
		writeJSON(w, http.StatusOK, map[string]any{"path": displayPath, "kind": "dir"})
		return
	}
	if !info.Mode().IsRegular() {
		writeErr(w, http.StatusBadRequest, "not a regular file")
		return
	}

	rawURL := "/api/query/file/raw?workspaceId=" + url.QueryEscape(wsID) + "&path=" + url.QueryEscape(displayPath)
	previewURL := ""
	if s.preview != nil && s.preview.Available() && preview.CanConvertToPDF(displayPath) {
		previewURL = "/api/query/file/preview?workspaceId=" + url.QueryEscape(wsID) + "&path=" + url.QueryEscape(displayPath)
	}
	ext := strings.ToLower(filepath.Ext(displayPath))

	if ext == ".docx" {
		doc, parseErr := docx.ParseRoot(safeRoot, relInside)
		resp := map[string]any{
			"path":   displayPath,
			"kind":   "docx",
			"format": "docx",
			"size":   info.Size(),
			"rawUrl": rawURL,
		}
		if previewURL != "" {
			resp["previewUrl"] = previewURL
		}
		if parseErr == nil {
			resp["document"] = doc
		} else {
			resp["parseError"] = parseErr.Error()
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if isImageExt(displayPath) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":   displayPath,
			"kind":   "image",
			"size":   info.Size(),
			"rawUrl": rawURL,
		})
		return
	}

	if isPDFExt(displayPath) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":   displayPath,
			"kind":   "pdf",
			"size":   info.Size(),
			"rawUrl": rawURL,
		})
		return
	}

	if preview.IsOfficeDocExt(displayPath) {
		resp := map[string]any{
			"path":   displayPath,
			"kind":   "office",
			"format": strings.TrimPrefix(ext, "."),
			"size":   info.Size(),
			"rawUrl": rawURL,
		}
		if previewURL != "" {
			resp["previewUrl"] = previewURL
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if preview.IsSpreadsheetExt(displayPath) {
		resp := map[string]any{
			"path":   displayPath,
			"kind":   "spreadsheet",
			"format": strings.TrimPrefix(ext, "."),
			"size":   info.Size(),
			"rawUrl": rawURL,
		}
		if previewURL != "" {
			resp["previewUrl"] = previewURL
		}
		if (ext == ".csv" || ext == ".tsv") && info.Size() <= maxTextFilePreviewBytes {
			if raw, _, readErr := tenant.ReadRegularFileFromRoot(root, relInside, maxTextFilePreviewBytes); readErr == nil && !preview.IsBinaryContent(raw) {
				resp["content"] = string(raw)
				resp["version"] = tenant.FileVersion(raw)
			}
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if isAudioExt(displayPath) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":   displayPath,
			"kind":   "audio",
			"size":   info.Size(),
			"rawUrl": rawURL,
		})
		return
	}

	if isVideoExt(displayPath) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":   displayPath,
			"kind":   "video",
			"size":   info.Size(),
			"rawUrl": rawURL,
		})
		return
	}

	if preview.IsArchiveExt(displayPath) {
		if listing, listErr := preview.InspectArchiveRoot(safeRoot, relInside); listErr == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"path":    displayPath,
				"kind":    "archive",
				"format":  listing.Format,
				"size":    info.Size(),
				"rawUrl":  rawURL,
				"archive": listing,
			})
			return
		}
	}

	if isKnownBinaryExt(displayPath) || info.Size() > maxTextFilePreviewBytes {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":   displayPath,
			"kind":   "binary",
			"size":   info.Size(),
			"rawUrl": rawURL,
		})
		return
	}

	raw, size, err := tenant.ReadRegularFileFromRoot(root, relInside, maxTextFilePreviewBytes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if preview.IsBinaryContent(raw) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":   displayPath,
			"kind":   "binary",
			"size":   size,
			"rawUrl": rawURL,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": displayPath, "kind": "text", "size": size, "rawUrl": rawURL, "content": string(raw), "version": tenant.FileVersion(raw)})
}

func (s *Server) HandleQueryFileRaw(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := r.URL.Query().Get("workspaceId")
	rawPath := r.URL.Query().Get("path")
	safeRoot, relInside, displayPath, err := s.resolveReadableFileTarget(tc, wsID, rawPath)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	root, err := os.OpenRoot(safeRoot)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	defer root.Close()

	f, err := root.OpenFile(relInside, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	if !info.Mode().IsRegular() {
		writeErr(w, http.StatusBadRequest, "not a regular file")
		return
	}
	if info.Size() > maxRawFileStreamBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "file exceeds 1GB download limit")
		return
	}

	ext := strings.ToLower(filepath.Ext(displayPath))
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	mediaType, _, _ := mime.ParseMediaType(ct)
	forceAttachment := r.URL.Query().Get("download") == "1" ||
		ext == ".html" || ext == ".htm" || ext == ".xhtml" || ext == ".svg" || ext == ".svgz" || ext == ".xml" ||
		mediaType == "text/html" || mediaType == "application/xhtml+xml" ||
		strings.HasSuffix(mediaType, "+xml") || mediaType == "text/xml" || mediaType == "application/xml"
	if forceAttachment {
		if disp := mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(displayPath)}); disp != "" {
			w.Header().Set("Content-Disposition", disp)
		} else {
			w.Header().Set("Content-Disposition", "attachment")
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filepath.Base(displayPath), info.ModTime(), io.NewSectionReader(f, 0, info.Size()))
}

func (s *Server) HandleQueryFilePreview(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if s.preview == nil || !s.preview.Available() {
		writeErr(w, http.StatusServiceUnavailable, "document preview converter unavailable")
		return
	}
	wsID := r.URL.Query().Get("workspaceId")
	rawPath := r.URL.Query().Get("path")
	safeRoot, relInside, displayPath, err := s.resolveReadableFileTarget(tc, wsID, rawPath)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	if !preview.CanConvertToPDF(displayPath) {
		writeErr(w, http.StatusBadRequest, "file format does not support pdf preview conversion")
		return
	}
	root, err := os.OpenRoot(safeRoot)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	defer root.Close()

	info, err := root.Stat(relInside)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if !info.Mode().IsRegular() {
		writeErr(w, http.StatusBadRequest, "not a regular file")
		return
	}

	pdfPath, err := s.preview.RenderPDFRoot(r.Context(), safeRoot, relInside, info.ModTime(), info.Size())
	if err != nil {
		if errors.Is(err, preview.ErrConverterUnavailable) {
			writeErr(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	pdfFile, err := os.Open(pdfPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer pdfFile.Close()

	baseName := strings.TrimSuffix(filepath.Base(displayPath), filepath.Ext(displayPath)) + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	if disp := mime.FormatMediaType("inline", map[string]string{"filename": baseName}); disp != "" {
		w.Header().Set("Content-Disposition", disp)
	}
	w.Header().Set("Cache-Control", "private, max-age=60")
	http.ServeContent(w, r, baseName, info.ModTime(), pdfFile)
}

func (s *Server) HandleQueryGitStatus(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := r.URL.Query().Get("workspaceId")
	dir, err := s.workbench.ResolveWorkspaceDir(tc, wsID)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	st, err := s.workspace.GitStatus(r.Context(), tc, dir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": st})
}

func (s *Server) HandleQueryGitDiff(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := r.URL.Query().Get("workspaceId")
	fromOID := r.URL.Query().Get("from")
	toOID := r.URL.Query().Get("to")
	dir, err := s.workbench.ResolveWorkspaceDir(tc, wsID)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	diffPreview, err := s.workspace.PreviewChanges(r.Context(), tc, dir, fromOID, toOID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, diffPreview)
}

func (s *Server) HandleQuerySkills(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	type skillItem struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	list := []skillItem{}
	root, err := os.OpenRoot(tc.SkillsRoot)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"skills": list})
		return
	}
	defer root.Close()

	dirFile, err := root.Open(".")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"skills": list})
		return
	}
	defer dirFile.Close()

	entries, err := dirFile.ReadDir(-1)
	if err == nil {
		for _, e := range entries {
			// Skip symlinks and non-directories; strictly read regular SKILL.md inside os.Root.
			if !e.Type().IsDir() {
				continue
			}
			raw, _, readErr := tenant.ReadRegularFileFromRoot(root, filepath.Join(e.Name(), "SKILL.md"), maxSkillFileBytes)
			if readErr == nil {
				list = append(list, skillItem{Name: e.Name(), Content: string(raw)})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": list})
}
