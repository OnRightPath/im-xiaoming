package transport

import (
	"errors"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

const (
	maxUploadFileBytes    = 1 << 30 // 1 GiB per file
	maxUploadRequestBytes = 2 << 30 // 2 GiB total per upload request
	maxUploadFieldBytes   = 8 * 1024
)

type uploadedFileResult struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	Size          int64  `json:"size"`
	JournalFailed bool   `json:"journalFailed,omitempty"`
}

func domainErrStatus(err error) int {
	switch {
	case errors.Is(err, tenant.ErrUnauthenticated):
		return http.StatusUnauthorized
	case errors.Is(err, tenant.ErrForbidden),
		errors.Is(err, tenant.ErrPathEscape),
		errors.Is(err, policy.ErrAgentDenied),
		errors.Is(err, policy.ErrModelDenied),
		errors.Is(err, sandbox.ErrSandboxUnavailable):
		return http.StatusForbidden
	case errors.Is(err, policy.ErrQuotaExceeded):
		return http.StatusTooManyRequests
	case errors.Is(err, policy.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, policy.ErrInvalidInput):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func writeUploadErr(w http.ResponseWriter, status int, msg string, committed []uploadedFileResult, journalFailed bool) {
	if len(committed) == 0 && !journalFailed {
		writeErr(w, status, msg)
		return
	}
	payload := map[string]any{
		"ok":       false,
		"code":     status,
		"error":    msg,
		"partial":  true,
		"uploaded": committed,
	}
	if journalFailed {
		payload["journalFailed"] = true
	}
	writeJSON(w, status, payload)
}

func sanitizeUploadFilename(raw string) (string, bool) {
	// Normalize Windows/Unix separators and keep only the leaf filename.
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", false
	}
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	base := path.Base(trimmed)
	if base == "" || base == "." || base == ".." || base == "/" || strings.ContainsAny(base, `/\`) {
		return "", false
	}
	return base, true
}

func normalizeUploadSubDir(subDir string) (string, error) {
	trimmed := strings.TrimSpace(subDir)
	if strings.ContainsRune(trimmed, 0) {
		return "", tenant.ErrPathEscape
	}
	trimmed = strings.TrimLeft(trimmed, "/")
	if trimmed == "" || trimmed == "." {
		return "", nil
	}
	norm := filepath.ToSlash(filepath.Clean(trimmed))
	if filepath.IsAbs(norm) || norm == ".." || strings.HasPrefix(norm, "../") {
		return "", tenant.ErrPathEscape
	}
	if norm == "." {
		return "", nil
	}
	return norm, nil
}

// HandleWorkspaceUpload streams authenticated multipart file uploads directly into a workspace
// directory without buffering large files into RAM or /tmp.
func (s *Server) HandleWorkspaceUpload(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadRequestBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "无效的上传请求")
		return
	}

	queryWSID := strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	queryDir := strings.TrimSpace(r.URL.Query().Get("dir"))
	wsID := queryWSID
	subDir := queryDir
	normQueryDir := ""
	if queryDir != "" {
		normQueryDir, err = normalizeUploadSubDir(queryDir)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
	}

	var rootDir string
	var cleanDir string
	var resolved bool

	resolveTarget := func() (int, string, error) {
		if resolved {
			return 0, "", nil
		}
		if wsID == "" {
			return http.StatusBadRequest, "缺少目标工作区 workspaceId（请通过 URL 参数或在文件字段之前提供）", policy.ErrInvalidInput
		}
		var err error
		rootDir, err = s.workbench.ResolveWorkspaceDir(tc, wsID)
		if err != nil {
			return domainErrStatus(err), err.Error(), err
		}
		cleanDir, err = normalizeUploadSubDir(subDir)
		if err != nil {
			return domainErrStatus(err), err.Error(), err
		}
		resolved = true
		return 0, "", nil
	}

	results := make([]uploadedFileResult, 0, 4)
	committed := make(map[string]bool)
	for {
		part, err := mr.NextPart()
		// Only a bare EOF denotes a valid closing multipart boundary.
		if err == io.EOF {
			break
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeUploadErr(w, http.StatusRequestEntityTooLarge, "上传总大小超过 2GB 限制", results, false)
				return
			}
			writeUploadErr(w, http.StatusBadRequest, "读取上传数据流失败", results, false)
			return
		}

		fieldName := part.FormName()
		fileName := part.FileName()
		if fileName == "" {
			rawVal, readErr := io.ReadAll(io.LimitReader(part, maxUploadFieldBytes+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					writeUploadErr(w, http.StatusRequestEntityTooLarge, "上传总大小超过 2GB 限制", results, false)
					return
				}
				writeUploadErr(w, http.StatusBadRequest, "读取表单字段失败", results, false)
				return
			}
			if len(rawVal) > maxUploadFieldBytes {
				writeUploadErr(w, http.StatusBadRequest, "表单字段过长", results, false)
				return
			}
			val := strings.TrimSpace(string(rawVal))
			switch fieldName {
			case "workspaceId":
				if !resolved {
					if queryWSID != "" && val != "" && val != queryWSID {
						writeUploadErr(w, http.StatusBadRequest, "表单字段 workspaceId 与 URL 参数冲突", results, false)
						return
					}
					if val != "" {
						wsID = val
					}
				} else if val != "" && val != wsID {
					writeUploadErr(w, http.StatusBadRequest, "文件字段后出现冲突的 workspaceId 参数", results, false)
					return
				}
			case "dir":
				normVal, normErr := normalizeUploadSubDir(val)
				if normErr != nil {
					writeUploadErr(w, domainErrStatus(normErr), normErr.Error(), results, false)
					return
				}
				if !resolved {
					if queryDir != "" && val != "" && normVal != normQueryDir {
						writeUploadErr(w, http.StatusBadRequest, "表单字段 dir 与 URL 参数冲突", results, false)
						return
					}
					if val != "" {
						subDir = val
					}
				} else if normVal != cleanDir {
					writeUploadErr(w, http.StatusBadRequest, "文件字段后出现冲突的 dir 参数", results, false)
					return
				}
			}
			continue
		}

		if fieldName != "files" && fieldName != "file" {
			_ = part.Close()
			continue
		}

		if status, msg, err := resolveTarget(); err != nil {
			_ = part.Close()
			writeUploadErr(w, status, msg, results, false)
			return
		}

		name, ok := sanitizeUploadFilename(fileName)
		if !ok {
			_ = part.Close()
			writeUploadErr(w, http.StatusBadRequest, "包含非法文件名", results, false)
			return
		}
		relTarget := name
		if cleanDir != "" {
			relTarget = cleanDir + "/" + name
		}

		// Two distinct client paths may resolve to one leaf. Preserve the
		// committed file and report its path through the partial response.
		if committed[relTarget] {
			_ = part.Close()
			writeUploadErr(w, http.StatusConflict, "同一批上传包含重名文件："+name, results, false)
			return
		}
		written, writeErrVal := s.workspace.WriteFileStream(tc, rootDir, relTarget, part, maxUploadFileBytes)
		_ = part.Close()
		if writeErrVal != nil {
			var maxErr *http.MaxBytesError
			if errors.As(writeErrVal, &maxErr) {
				writeUploadErr(w, http.StatusRequestEntityTooLarge, "上传总大小超过 2GB 限制", results, false)
				return
			}
			if errors.Is(writeErrVal, tenant.ErrFileTooLarge) {
				writeUploadErr(w, http.StatusRequestEntityTooLarge, "单个文件超过 1GB 限制", results, false)
				return
			}
			writeUploadErr(w, domainErrStatus(writeErrVal), writeErrVal.Error(), results, false)
			return
		}

		entry := uploadedFileResult{
			Name: name,
			Path: relTarget,
			Size: written,
		}
		if _, jErr := s.journal.Append(tc, journal.EventWorkspaceFileMutated, wsID, "", "", tc.Username, map[string]any{
			"op":   "upload",
			"path": relTarget,
			"size": written,
		}); jErr != nil {
			entry.JournalFailed = true
			results = append(results, entry)
			writeUploadErr(w, http.StatusInternalServerError, "文件已保存但事件日志写入失败，请刷新核对工作区状态", results, true)
			return
		}
		results = append(results, entry)
		committed[relTarget] = true
	}

	if len(results) == 0 {
		writeErr(w, http.StatusBadRequest, "未选择要上传的文件")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"uploaded": results,
	})
}
