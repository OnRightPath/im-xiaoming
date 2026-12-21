package transport

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"im-xiaoming/internal/kernel/tenant"
)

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
