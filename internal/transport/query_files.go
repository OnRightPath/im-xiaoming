package transport

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"im-xiaoming/internal/adapter/docx"
	"im-xiaoming/internal/adapter/preview"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const (
	maxTextFilePreviewBytes = 16 * 1024 * 1024 // 16 MiB inline text viewer cap
	maxRawFileStreamBytes   = 1 << 30          // 1 GiB raw preview/download cap
	maxSkillFileBytes       = 256 * 1024       // 256KB max SKILL.md size
)

func (s *Server) HandleQueryFiles(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := r.URL.Query().Get("workspaceId")
	rel := r.URL.Query().Get("path")
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	dir, scopedTC, err := s.workbench.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, false)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	nodes, err := s.workspace.ListDir(scopedTC, dir, rel)
	if err != nil {
		if errors.Is(err, tenant.ErrPathEscape) || errors.Is(err, tenant.ErrForbidden) {
			writeDomainErr(w, err)
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	readOnly := false
	displayRoot := dir
	if ownerUserID != tc.UserID {
		readOnly = scopedTC.ScopedWorkspaceReadOnly
		if !tc.IsAdmin() {
			displayRoot = ""
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"root": displayRoot, "path": rel, "entries": nodes, "readOnly": readOnly})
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

// threadReferencedPaths collects workspace-relative paths explicitly referenced by
// a shared thread's non-isolated turns or snapshots (for thread-only shares).
func threadReferencedPaths(st *projection.TenantState, ownerID int64, threadID, wsRoot string) map[string]bool {
	allowed := map[string]bool{}
	if st == nil || threadID == "" {
		return allowed
	}
	addPath := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if filepath.IsAbs(p) && wsRoot != "" {
			if rel, err := filepath.Rel(wsRoot, filepath.Clean(p)); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				p = rel
			} else {
				return
			}
		}
		norm := filepath.ToSlash(filepath.Clean(p))
		if norm == "." || norm == ".." || strings.HasPrefix(norm, "../") || strings.HasPrefix(norm, "/") {
			return
		}
		allowed[norm] = true
	}
	page := st.ThreadSnapshot(threadID)
	for round, targets := range projection.DialogueRounds(page.Turns) {
		if !targets.Native() {
			continue
		}
		// Only the owner's explicit references in this round can publish a
		// read-only attachment. Never derive a grant from a collaborator's text.
		mentioned := map[string]bool{}
		var sender int64
		for _, t := range round {
			if t == nil {
				continue
			}
			if t.Role == "user" {
				sender = t.SenderUserID
				if sender != ownerID {
					continue
				}
				for _, word := range strings.Fields(t.Content) {
					mentioned[strings.Trim(word, "。，,()（）[]<>\x60\"'")] = true
				}
				continue
			}
			// A collaborator's relative path can refer to a different sandbox.
			// It cannot grant access to a matching name in the owner's directory.
			actor := t.TriggeredByUserID
			if actor == 0 {
				actor = sender
			}
			if actor != 0 && actor != ownerID {
				continue
			}
			for _, tv := range t.Tools {
				if tv.ActionContext != nil {
					for _, ap := range tv.ActionContext.Paths {
						// A tool inspecting an existing file does not publish it.
						if ap.Write || mentioned[ap.Path] || mentioned[filepath.Join(wsRoot, ap.Path)] {
							addPath(ap.Path)
						}
					}
				}
			}
			if t.Snapshot != nil && t.Snapshot.TreeID == "" {
				for _, f := range t.Snapshot.ChangedFiles {
					addPath(f)
				}
			}
		}
	}
	return allowed
}

// resolveReadableFileTargetForOwner authorizes a file path for own or cross-tenant reads.
// A thread-only share permits read-only access to owner outputs and files
// both named by the owner and referenced by a tool in that round.
func (s *Server) resolveReadableFileTargetForOwner(tc *tenant.Context, ownerUserID int64, wsID, threadID, rawPath string) (string, string, string, bool, error) {
	if ownerUserID == 0 || ownerUserID == tc.UserID {
		safeRoot, relInside, displayPath, err := s.resolveReadableFileTarget(tc, wsID, rawPath)
		return safeRoot, relInside, displayPath, false, err
	}
	if s.shares == nil {
		return "", "", "", true, tenant.ErrForbidden
	}

	p := strings.TrimSpace(rawPath)
	if strings.HasPrefix(p, "file://") {
		if u, err := url.Parse(p); err == nil && u.Path != "" {
			p = u.Path
		} else {
			p = strings.TrimPrefix(p, "file://")
		}
	}
	if p == "" || strings.ContainsRune(p, 0) {
		return "", "", "", true, tenant.ErrPathEscape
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

	// Case 1: Workspace is directly shared with tc.
	wsID = strings.TrimSpace(wsID)
	if wsID != "" && s.shares.WorkspacePermission(ownerUserID, wsID, tc.UserID) != "" {
		dir, scopedTC, err := s.workbench.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, false)
		if err != nil {
			return "", "", "", true, err
		}
		relReq := p
		if filepath.IsAbs(relReq) {
			rel, relErr := filepath.Rel(dir, filepath.Clean(relReq))
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				return "", "", "", true, tenant.ErrPathEscape
			}
			relReq = rel
		}
		safeRoot, target, authErr := s.policy.AuthorizeWorkspacePath(scopedTC, dir, relReq)
		if authErr != nil {
			return "", "", "", true, authErr
		}
		canonRoot, relInside, relErr := canonicalRel(safeRoot, target)
		if relErr != nil {
			return "", "", "", true, relErr
		}
		return canonRoot, relInside, filepath.ToSlash(relInside), scopedTC.ScopedWorkspaceReadOnly, nil
	}

	// Case 2: Thread-only share — authorize strictly referenced paths in that thread.
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return "", "", "", true, tenant.ErrForbidden
	}
	ownerSt, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return "", "", "", true, err
	}
	th, ok := ownerSt.GetThread(tid)
	if !ok || th.ScheduledJobID != "" {
		return "", "", "", true, tenant.ErrForbidden
	}
	if wsID != "" && wsID != th.WorkspaceID {
		return "", "", "", true, tenant.ErrForbidden
	}
	if _, _, allowed := s.authorizeCrossTenantThread(ownerUserID, tc, ownerSt, th); !allowed {
		return "", "", "", true, tenant.ErrForbidden
	}
	ownerRec, err := s.control.GetUserByID(ownerUserID)
	if err != nil || ownerRec == nil || ownerRec.Disabled {
		return "", "", "", true, tenant.ErrForbidden
	}
	ownerTC := s.auth.TenantContext(ownerRec)
	ownerWS, ok := ownerSt.GetWorkspace(th.WorkspaceID)
	if !ok {
		return "", "", "", true, tenant.ErrForbidden
	}
	ownerDir, canShare, _ := share.CanShareWorkspace(ownerTC, ownerWS)
	if !canShare {
		return "", "", "", true, tenant.ErrForbidden
	}
	relReq := p
	if filepath.IsAbs(relReq) {
		rel, relErr := filepath.Rel(ownerDir, filepath.Clean(relReq))
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return "", "", "", true, tenant.ErrPathEscape
		}
		relReq = rel
	}
	scopedTC := tc.WithSharedWorkspace(ownerDir, true)
	safeRoot, target, authErr := s.policy.AuthorizeWorkspacePath(scopedTC, ownerDir, relReq)
	if authErr != nil {
		return "", "", "", true, authErr
	}
	canonRoot, relInside, relErr := canonicalRel(safeRoot, target)
	if relErr != nil {
		return "", "", "", true, relErr
	}
	slashRel := filepath.ToSlash(filepath.Clean(relInside))
	allowed := threadReferencedPaths(ownerSt, ownerUserID, th.ID, canonRoot)
	if !allowed[slashRel] {
		return "", "", "", true, tenant.ErrForbidden
	}
	return canonRoot, relInside, slashRel, true, nil
}

func buildFileQueryURL(base, wsID, displayPath string, ownerUserID, selfUserID int64, threadID string) string {
	u := base + "?workspaceId=" + url.QueryEscape(wsID) + "&path=" + url.QueryEscape(displayPath)
	if ownerUserID > 0 && ownerUserID != selfUserID {
		u += "&ownerUserId=" + strconv.FormatInt(ownerUserID, 10)
	}
	if strings.TrimSpace(threadID) != "" {
		u += "&threadId=" + url.QueryEscape(strings.TrimSpace(threadID))
	}
	return u
}

func (s *Server) HandleQueryFile(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := r.URL.Query().Get("workspaceId")
	rawPath := r.URL.Query().Get("path")
	threadID := r.URL.Query().Get("threadId")
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	safeRoot, relInside, displayPath, readOnly, err := s.resolveReadableFileTargetForOwner(tc, ownerUserID, wsID, threadID, rawPath)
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
		writeJSON(w, http.StatusOK, map[string]any{"path": displayPath, "kind": "dir", "readOnly": readOnly})
		return
	}
	if !info.Mode().IsRegular() {
		writeErr(w, http.StatusBadRequest, "not a regular file")
		return
	}

	rawURL := buildFileQueryURL("/api/query/file/raw", wsID, displayPath, ownerUserID, tc.UserID, threadID)
	previewURL := ""
	if s.preview != nil && s.preview.Available() && preview.CanConvertToPDF(displayPath) {
		previewURL = buildFileQueryURL("/api/query/file/preview", wsID, displayPath, ownerUserID, tc.UserID, threadID)
	}
	ext := strings.ToLower(filepath.Ext(displayPath))

	if ext == ".docx" {
		doc, parseErr := docx.ParseRoot(safeRoot, relInside)
		resp := map[string]any{
			"path":     displayPath,
			"kind":     "docx",
			"format":   "docx",
			"size":     info.Size(),
			"rawUrl":   rawURL,
			"readOnly": readOnly,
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
			"path":     displayPath,
			"kind":     "image",
			"size":     info.Size(),
			"rawUrl":   rawURL,
			"readOnly": readOnly,
		})
		return
	}

	if isPDFExt(displayPath) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":     displayPath,
			"kind":     "pdf",
			"size":     info.Size(),
			"rawUrl":   rawURL,
			"readOnly": readOnly,
		})
		return
	}

	if preview.IsOfficeDocExt(displayPath) {
		resp := map[string]any{
			"path":     displayPath,
			"kind":     "office",
			"format":   strings.TrimPrefix(ext, "."),
			"size":     info.Size(),
			"rawUrl":   rawURL,
			"readOnly": readOnly,
		}
		if previewURL != "" {
			resp["previewUrl"] = previewURL
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if preview.IsSpreadsheetExt(displayPath) {
		resp := map[string]any{
			"path":     displayPath,
			"kind":     "spreadsheet",
			"format":   strings.TrimPrefix(ext, "."),
			"size":     info.Size(),
			"rawUrl":   rawURL,
			"readOnly": readOnly,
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
			"path":     displayPath,
			"kind":     "audio",
			"size":     info.Size(),
			"rawUrl":   rawURL,
			"readOnly": readOnly,
		})
		return
	}

	if isVideoExt(displayPath) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":     displayPath,
			"kind":     "video",
			"size":     info.Size(),
			"rawUrl":   rawURL,
			"readOnly": readOnly,
		})
		return
	}

	if preview.IsArchiveExt(displayPath) {
		if listing, listErr := preview.InspectArchiveRoot(safeRoot, relInside); listErr == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"path":     displayPath,
				"kind":     "archive",
				"format":   listing.Format,
				"size":     info.Size(),
				"rawUrl":   rawURL,
				"archive":  listing,
				"readOnly": readOnly,
			})
			return
		}
	}

	if isKnownBinaryExt(displayPath) || info.Size() > maxTextFilePreviewBytes {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":     displayPath,
			"kind":     "binary",
			"size":     info.Size(),
			"rawUrl":   rawURL,
			"readOnly": readOnly,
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
			"path":     displayPath,
			"kind":     "binary",
			"size":     size,
			"rawUrl":   rawURL,
			"readOnly": readOnly,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": displayPath, "kind": "text", "size": size, "rawUrl": rawURL, "content": string(raw), "version": tenant.FileVersion(raw), "readOnly": readOnly})
}

func (s *Server) HandleQueryFileRaw(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := r.URL.Query().Get("workspaceId")
	rawPath := r.URL.Query().Get("path")
	threadID := r.URL.Query().Get("threadId")
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	safeRoot, relInside, displayPath, _, err := s.resolveReadableFileTargetForOwner(tc, ownerUserID, wsID, threadID, rawPath)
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
	threadID := r.URL.Query().Get("threadId")
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	safeRoot, relInside, displayPath, _, err := s.resolveReadableFileTargetForOwner(tc, ownerUserID, wsID, threadID, rawPath)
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
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	dir, scopedTC, err := s.workbench.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, false)
	if err != nil {
		writeDomainErr(w, err)
		return
	}
	st, err := s.workspace.GitStatus(r.Context(), scopedTC, dir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": st})
}

func (s *Server) HandleQueryGitDiff(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	wsID := strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	fromOID := strings.TrimSpace(r.URL.Query().Get("from"))
	toOID := strings.TrimSpace(r.URL.Query().Get("to"))
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	ownerUserID, ok := parseOwnerUserIDQuery(r, tc)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	var dir string
	var scopedTC *tenant.Context
	var err error
	if ownerUserID == tc.UserID || (s.shares != nil && wsID != "" && s.shares.WorkspacePermission(ownerUserID, wsID, tc.UserID) != "") {
		dir, scopedTC, err = s.workbench.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, false)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
	} else {
		// Thread-only share: authorize ONLY OIDs belonging to a non-isolated snapshot of that thread.
		if s.shares == nil || threadID == "" || fromOID == "" || toOID == "" {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		ownerSt, stErr := s.proj.StateFor(ownerUserID)
		if stErr != nil {
			writeDomainErr(w, stErr)
			return
		}
		th, exists := ownerSt.GetThread(threadID)
		if !exists || th.ScheduledJobID != "" {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		if wsID != "" && wsID != th.WorkspaceID {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		if _, _, allowed := s.authorizeCrossTenantThread(ownerUserID, tc, ownerSt, th); !allowed {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		matchedSnap := false
		page := ownerSt.ThreadSnapshot(th.ID)
		for round, targets := range projection.DialogueRounds(page.Turns) {
			if !targets.Native() {
				continue
			}
			for _, t := range round {
				if t != nil && t.Snapshot != nil && t.Snapshot.TreeID == "" && t.Snapshot.BeforeOID == fromOID && t.Snapshot.AfterOID == toOID {
					matchedSnap = true
					break
				}
			}
			if matchedSnap {
				break
			}
		}
		if !matchedSnap {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		ownerRec, uErr := s.control.GetUserByID(ownerUserID)
		if uErr != nil || ownerRec == nil || ownerRec.Disabled {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		ownerWS, wsOK := ownerSt.GetWorkspace(th.WorkspaceID)
		if !wsOK {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		ownerTC := s.auth.TenantContext(ownerRec)
		dir, err = ownerTC.ResolveWorkspacePath(ownerWS.Path)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		scopedTC = tc.WithSharedWorkspace(dir, true)
	}
	_ = store.SharePermissionView
	var paths []string
	if path := r.URL.Query().Get("path"); path != "" && fromOID != "" && toOID != "" {
		paths = []string{path}
	}
	diffPreview, err := s.workspace.PreviewChanges(r.Context(), scopedTC, dir, fromOID, toOID, paths...)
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
