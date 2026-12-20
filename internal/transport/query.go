package transport

import (
	"encoding/json"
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
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/adapter/docx"
	"im-xiaoming/internal/adapter/preview"
	"im-xiaoming/internal/adapter/quota"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/usage"
	"im-xiaoming/internal/store"
)

func (s *Server) HandleQueryBootstrap(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	_, _ = s.workbench.AutoArchiveStaleThreadsForUser(tc.UserID, time.Now().UTC())
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	boot := st.Bootstrap()
	agents, _ := s.control.ListAgents()
	userDefaults, _ := s.control.ListUserAgentDefaults(tc.UserID)
	filtered := make([]any, 0, len(agents))
	for _, a := range agents {
		if a.Enabled && tc.AllowsAgent(a.ID) && (!a.AdminOnly || tc.IsAdmin()) {
			v := a.ToPublic()
			v.DefaultModel, v.DefaultEffort = store.ResolveAgentDefaults(a, userDefaults[a.ID])
			if v.DefaultModel != "" && !tc.AllowsModel(v.DefaultModel) {
				v.DefaultModel = ""
			}
			if s.agentAuth != nil {
				v.AuthState, v.AuthDetail, v.CanManageAuth = s.agentAuth.QuickState(tc, a)
			}
			filtered = append(filtered, v)
		}
	}
	defaultProjectRoot := tc.WorkspaceRoot
	if tc.IsAdmin() {
		if cand := strings.TrimSpace(s.cfg.AdminProjectsDir); cand != "" {
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				defaultProjectRoot = cand
			}
		}
	}
	sandboxStatus := s.sandbox.Status()
	sandboxStatus["posture"] = s.sandbox.Posture(tc)
	sandboxStatus["nativeBroker"] = s.workbench.NativeAvailable()
	writeJSON(w, http.StatusOK, map[string]any{
		"bootstrap": boot,
		"agents":    filtered,
		"kernel": map[string]any{
			"version":               s.cfg.Version,
			"architecture":          "Event-Sourced Actor & Snapshot Workspace Kernel",
			"tenantUserId":          tc.UserID,
			"workspaceRoot":         tc.WorkspaceRoot,
			"defaultProjectRoot":    defaultProjectRoot,
			"latestSeq":             boot.Seq,
			"sandbox":               sandboxStatus,
			"privacy":               s.privacy.StatusForUser(r.Context(), tc.UserID),
			"threadAutoArchiveDays": s.workbench.ThreadAutoArchiveDays(),
		},
	})
}

func (s *Server) HandleQueryThread(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	th, ok := st.GetThread(id)
	if !ok || th.ScheduledJobID != "" {
		writeErr(w, http.StatusNotFound, "thread not found")
		return
	}
	q := r.URL.Query()
	opts := projection.TimelineOptions{Slim: q.Get("full") != "1"}
	paged := opts.Slim && (q.Has("limit") || q.Has("before"))
	if paged {
		opts.Limit = 80
		if q.Has("limit") {
			opts.Limit, err = strconv.Atoi(q.Get("limit"))
			if err != nil || opts.Limit < 1 || opts.Limit > 200 {
				writeErr(w, http.StatusBadRequest, "invalid page size")
				return
			}
		}
		if q.Has("before") {
			opts.Before, err = strconv.ParseUint(q.Get("before"), 10, 63)
			if err != nil || opts.Before == 0 {
				writeErr(w, http.StatusBadRequest, "invalid history cursor")
				return
			}
		}
	}
	page, err := st.ReadTimeline(r.Context(), id, opts)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "thread history unavailable")
		return
	}
	resp := map[string]any{"seq": page.Seq, "thread": th, "turns": page.Turns}
	if paged {
		resp["hasMore"] = page.HasMore
		if page.HasMore {
			resp["before"] = strconv.FormatUint(page.Before, 10)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) HandleQueryThreadTool(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	turnID := strings.TrimSpace(r.URL.Query().Get("turnId"))
	toolCallID := strings.TrimSpace(r.URL.Query().Get("toolCallId"))
	if toolCallID == "" || (threadID == "" && turnID == "") {
		writeErr(w, http.StatusBadRequest, "threadId/turnId and toolCallId required")
		return
	}
	if s.proj != nil {
		state, err := s.proj.StateFor(tc.UserID)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		if threadID == "" {
			threadID, _, _, _ = state.TurnIdentity(turnID)
		}
		if thread, ok := state.GetThread(threadID); !ok || thread.ScheduledJobID != "" {
			writeErr(w, http.StatusNotFound, "tool call not found")
			return
		}
	}
	payloads, err := s.journal.ToolEvents(tc.UserID, threadID, turnID, toolCallID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tv, ok := projection.MergeToolDetails(payloads, toolCallID)
	if !ok {
		writeErr(w, http.StatusNotFound, "tool call not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tool": tv})
}

func (s *Server) HandleQueryThreadThinking(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	turnID := strings.TrimSpace(r.URL.Query().Get("turnId"))
	if turnID == "" {
		writeErr(w, http.StatusBadRequest, "turnId required")
		return
	}
	st, err := s.proj.StateFor(tc.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	thinking, thoughtBlocks, ok, err := st.ReadThinking(r.Context(), threadID, turnID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "thinking detail unavailable")
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "turn not found")
		return
	}
	resp := map[string]any{"turnId": turnID, "thinking": thinking}
	if len(thoughtBlocks) > 0 {
		resp["thoughtBlocks"] = thoughtBlocks
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) HandleQueryEvents(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	afterSeq, _ := strconv.ParseUint(r.URL.Query().Get("afterSeq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	evs, err := s.journal.Replay(tc.UserID, afterSeq, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range evs {
		evs[i] = publicEvent(evs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evs})
}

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

const (
	maxTextFilePreviewBytes = 16 * 1024 * 1024 // 16 MiB inline text viewer cap
	maxRawFileStreamBytes   = 1 << 30          // 1 GiB raw preview/download cap
)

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
	preview, err := s.workspace.PreviewChanges(r.Context(), tc, dir, fromOID, toOID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

const maxSkillFileBytes = 256 * 1024 // 256KB max SKILL.md size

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

func (s *Server) HandleQueryAgentMeta(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	agentID := strings.TrimSpace(r.URL.Query().Get("agentId"))
	if agentID != "" {
		agent, err := s.control.GetAgent(agentID)
		if err != nil || !agent.Enabled || !tc.AllowsAgent(agent.ID) || (agent.AdminOnly && !tc.IsAdmin()) {
			writeErr(w, http.StatusNotFound, "代理不存在或不可访问")
			return
		}
	}
	wsID := strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	meta, err := s.actor.ProbeAgent(r.Context(), tc, agentID, wsID, model, threadID)
	if err != nil {
		var requestErr *sdk.RequestError
		if errors.As(err, &requestErr) && requestErr.Code == -32000 {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, map[string]any{"authRequired": true})
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"meta": meta})
}

func (s *Server) resolveQuotaTarget(tc *tenant.Context, rawProvider, agentID string, requireAgentRecord bool) (string, map[string]string, *store.AgentRecord, int, string) {
	var (
		ag        *store.AgentRecord
		extraEnv  map[string]string
		agName    string
		agCmd     string
		agBackend string
	)
	if agentID != "" {
		if !tc.AllowsAgent(agentID) {
			return "", nil, nil, http.StatusForbidden, "agent access denied"
		}
		found, err := s.control.GetAgent(agentID)
		if err == nil && found != nil {
			if !found.Enabled {
				return "", nil, nil, http.StatusNotFound, "代理不存在或不可访问"
			}
			if found.AdminOnly && !tc.IsAdmin() {
				return "", nil, nil, http.StatusForbidden, "admin-only agent"
			}
			ag = found
			extraEnv = found.Env
			agName = found.Name
			agCmd = found.Command
			agBackend = found.Backend
		} else if requireAgentRecord {
			return "", nil, nil, http.StatusNotFound, "代理不存在或不可访问"
		}
	}
	provider := quota.InferProvider(rawProvider, agentID, agName, agCmd)
	if !quota.SupportedProvider(provider) && agBackend != "" {
		provider = quota.InferProvider(agBackend, agentID, agName, agCmd)
	}
	if !quota.SupportedProvider(provider) {
		return "", nil, nil, http.StatusBadRequest, "unsupported provider"
	}
	return provider, extraEnv, ag, 0, ""
}

func (s *Server) HandleQueryAccountQuota(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if s.quota == nil {
		writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
		return
	}
	rawProvider := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	agentID := strings.TrimSpace(r.URL.Query().Get("agentId"))
	provider, extraEnv, _, statusCode, errMsg := s.resolveQuotaTarget(tc, rawProvider, agentID, false)
	if statusCode != 0 {
		writeErr(w, statusCode, errMsg)
		return
	}
	forceRefresh := r.URL.Query().Get("refresh") == "1"
	res, err := s.quota.Read(r.Context(), provider, agentID, extraEnv, forceRefresh)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
		return
	}
	if tc.IsAdmin() {
		if res.ResetCards != nil {
			res.ResetCards.CanConsume = true
		}
	} else {
		res.ResetCards = nil
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) HandleConsumeAccountQuotaResetCard(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.quota == nil {
		writeErr(w, http.StatusServiceUnavailable, "quota unavailable")
		return
	}
	if s.policy != nil {
		if err := s.policy.AuthorizeAdmin(tc); err != nil {
			if errors.Is(err, tenant.ErrUnauthenticated) {
				writeErr(w, http.StatusUnauthorized, "unauthenticated")
				return
			}
			writeErr(w, http.StatusForbidden, "仅管理员可使用重置卡")
			return
		}
	} else if !tc.IsAdmin() {
		writeErr(w, http.StatusForbidden, "仅管理员可使用重置卡")
		return
	}
	var req struct {
		Provider string `json:"provider"`
		AgentID  string `json:"agentId"`
		CardID   string `json:"cardId"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 48<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeErr(w, http.StatusBadRequest, "无效的重置卡请求")
		return
	}
	agentID := strings.TrimSpace(req.AgentID)
	provider, extraEnv, _, statusCode, errMsg := s.resolveQuotaTarget(tc, req.Provider, agentID, agentID != "")
	if statusCode != 0 {
		writeErr(w, statusCode, errMsg)
		return
	}
	if !quota.SupportsResetCards(provider) {
		writeErr(w, http.StatusBadRequest, quota.ErrUnsupportedResetCards.Error())
		return
	}
	res, err := s.quota.ConsumeResetCard(r.Context(), provider, agentID, extraEnv, strings.TrimSpace(req.CardID))
	if err != nil {
		code := http.StatusServiceUnavailable
		switch {
		case errors.Is(err, quota.ErrConsumeInProgress):
			code = http.StatusConflict
		case errors.Is(err, quota.ErrUnsupportedResetCards), errors.Is(err, quota.ErrResetCardAuthRequired):
			code = http.StatusBadRequest
		}
		writeErr(w, code, err.Error())
		return
	}
	if res.Quota != nil && res.Quota.ResetCards != nil {
		res.Quota.ResetCards.CanConsume = tc.IsAdmin()
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) HandleQueryHostMetrics(w http.ResponseWriter, r *http.Request, _ *tenant.Context) {
	if s.sysmon == nil {
		writeErr(w, http.StatusServiceUnavailable, "host monitor unavailable")
		return
	}
	metrics, err := s.sysmon.Collect(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, metrics)
}

func (s *Server) HandleQueryHostDirs(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	reqPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if strings.ContainsRune(reqPath, 0) {
		writeErr(w, http.StatusBadRequest, "invalid path")
		return
	}

	var base, root, parent string
	if tc.IsAdmin() {
		home, _ := os.UserHomeDir()
		if reqPath == "~" && home != "" {
			reqPath = home
		} else if strings.HasPrefix(reqPath, "~/") && home != "" {
			reqPath = filepath.Join(home, strings.TrimPrefix(reqPath, "~/"))
		}
		if reqPath == "" {
			if cand := strings.TrimSpace(s.cfg.AdminProjectsDir); cand != "" {
				if st, err := os.Stat(cand); err == nil && st.IsDir() {
					reqPath = cand
				}
			}
			if reqPath == "" {
				reqPath = home
			}
		}
		if reqPath == "" {
			writeErr(w, http.StatusBadRequest, "no browsable directory available")
			return
		}
		cleanBase, err := filepath.Abs(filepath.Clean(reqPath))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		base = cleanBase
		if p := filepath.Dir(base); p != base {
			parent = p
		}
	} else {
		safeRoot, err := tenant.ResolveInside(tc.WorkspaceRoot, ".")
		if err != nil {
			writeErr(w, http.StatusForbidden, "workspace root unavailable")
			return
		}
		target := reqPath
		if target == "" {
			target = "."
		}
		safeBase, err := tenant.ResolveInside(safeRoot, target)
		if err != nil {
			writeErr(w, http.StatusForbidden, "path outside workspace root")
			return
		}
		root = safeRoot
		base = safeBase
		if base != safeRoot {
			parent = filepath.Dir(base)
		}
	}

	entries, err := os.ReadDir(base)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	type dirItem struct {
		Name  string `json:"name"`
		Path  string `json:"path"`
		IsGit bool   `json:"isGit"`
	}
	var dirs []dirItem
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || e.Name() == "_archives" {
			continue
		}
		full := filepath.Join(base, e.Name())
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if st, statErr := os.Stat(full); statErr == nil && st.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		if !tc.IsAdmin() {
			resolved, resErr := tenant.ResolveInside(root, full)
			if resErr != nil {
				continue
			}
			full = resolved
		}
		_, gitErr := os.Stat(filepath.Join(full, ".git"))
		dirs = append(dirs, dirItem{Name: e.Name(), Path: full, IsGit: gitErr == nil})
	}
	if dirs == nil {
		dirs = []dirItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"base":   base,
		"parent": parent,
		"root":   root,
		"dirs":   dirs,
	})
}

func (s *Server) HandleQueryAdminOverview(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		writeDomainErr(w, err)
		return
	}
	users, _ := s.control.ListUsers()
	adminAgents, _ := s.workbench.ListAdminAgentViews(tc)
	if adminAgents == nil {
		adminAgents = []store.AdminAgentView{}
	}
	pricing, _ := s.control.ListPricing()
	var pricingSync any
	if s.pricing != nil {
		pricingSync = s.pricing.Status()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":            users,
		"agents":           adminAgents,
		"isolatedProfiles": s.workbench.ListIsolatedProfiles(),
		"mcpServers":       s.workbench.ListAdminMCPViews(),
		"relays":           s.workbench.ListRelayViews(),
		"providerCatalog":  acp.ProviderCatalog(s.workbench.ListIsolatedProfiles()...),
		"pricing":          pricing,
		"pricingSync":      pricingSync,
		"sandbox":          s.sandbox.Status(),
		"privacy":          s.privacy.StatusForUser(r.Context(), tc.UserID),
		"system":           s.workbench.UserSystemSnapshot(r.Context(), tc.UserID),
	})
}

// HandleQueryAdminUsage aggregates immutable usage.recorded facts across every
// tenant journal for administrators. The response carries only counts, costs,
// agent and model identifiers — never prompts, messages or workspace content.
func (s *Server) HandleQueryAdminUsage(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if s.policy == nil {
		writeErr(w, http.StatusForbidden, "仅管理员可查看用量统计")
		return
	}
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		writeDomainErr(w, err)
		return
	}
	rng, ok := usage.ParseRange(r.URL.Query().Get("range"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid range")
		return
	}
	users, err := s.control.ListUsers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	agents, _ := s.control.ListAgents()
	names := make(map[string]string, len(agents))
	for _, a := range agents {
		if a != nil {
			names[a.ID] = a.Name
		}
	}
	rep := usage.Build(s.journal, users, names, rng, time.Now().UTC())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, rep)
}
