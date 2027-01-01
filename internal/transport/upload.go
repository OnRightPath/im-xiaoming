package transport

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
)

const (
	maxUploadFileBytes    = 1 << 30 // 1 GiB per file
	maxUploadRequestBytes = 2 << 30 // 2 GiB total per upload request
	maxUploadFieldBytes   = 8 * 1024
)

var randomImageFilenameRe = regexp.MustCompile(`(?i)^img-[0-9a-f]{8,}\.[a-z0-9]{1,8}$`)

type uploadedFileResult struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	Size          int64  `json:"size"`
	JournalFailed bool   `json:"journalFailed,omitempty"`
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

func parseUploadBoolParam(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, true
	case "1", "true":
		return true, true
	default:
		return false, false
	}
}

func isExtendedImageExt(name string) bool {
	if isImageExt(name) {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".svg", ".heic", ".heif", ".tif", ".tiff":
		return true
	default:
		return false
	}
}

func isImageUpload(name, contentType string) bool {
	if isExtendedImageExt(name) {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(contentType)
	}
	return strings.HasPrefix(strings.ToLower(mediaType), "image/")
}

func resolveImageUploadExt(name, contentType string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if isExtendedImageExt("x" + ext) {
		return ext
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(contentType)
	}
	switch strings.ToLower(mediaType) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/avif":
		return ".avif"
	case "image/bmp":
		return ".bmp"
	case "image/x-icon", "image/vnd.microsoft.icon":
		return ".ico"
	case "image/svg+xml":
		return ".svg"
	case "image/heic":
		return ".heic"
	case "image/heif":
		return ".heif"
	case "image/tiff":
		return ".tiff"
	default:
		return ".png"
	}
}

func randomUploadHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func withRandomUploadName(name string, isImg bool, contentType string) string {
	if isImg {
		return "img-" + randomUploadHex(4) + resolveImageUploadExt(name, contentType)
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem = name
		ext = ""
	}
	stem = truncateUTF8Bytes(stem, 180)
	return stem + "-" + randomUploadHex(4) + ext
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
	queryOwnerID, okOwner := parseOwnerUserIDQuery(r, tc)
	if !okOwner {
		writeErr(w, http.StatusBadRequest, "invalid ownerUserId")
		return
	}
	queryUniqueRaw := strings.TrimSpace(r.URL.Query().Get("unique"))
	queryUnique, okUnique := parseUploadBoolParam(queryUniqueRaw)
	if !okUnique {
		writeErr(w, http.StatusBadRequest, "invalid unique")
		return
	}
	hasQueryOwner := strings.TrimSpace(r.URL.Query().Get("ownerUserId")) != ""
	hasQueryUnique := queryUniqueRaw != ""
	ownerUserID := queryOwnerID
	wsID := queryWSID
	subDir := queryDir
	uniqueNames := queryUnique
	normQueryDir := ""
	if queryDir != "" {
		normQueryDir, err = normalizeUploadSubDir(queryDir)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
	}

	var rootDir string
	var scopedTC *tenant.Context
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
		rootDir, scopedTC, err = s.workbench.ResolveWorkspaceDirForOwner(ownerUserID, tc, wsID, true)
		if err != nil {
			status, msg := classifyDomainErr(err)
			return status, msg, err
		}
		cleanDir, err = normalizeUploadSubDir(subDir)
		if err != nil {
			status, msg := classifyDomainErr(err)
			return status, msg, err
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
			case "ownerUserId":
				if val != "" {
					parsed, pErr := strconv.ParseInt(val, 10, 64)
					if pErr != nil || parsed < 0 {
						writeUploadErr(w, http.StatusBadRequest, "无效的 ownerUserId", results, false)
						return
					}
					if parsed == 0 {
						parsed = tc.UserID
					}
					if !resolved {
						if hasQueryOwner && parsed != queryOwnerID {
							writeUploadErr(w, http.StatusBadRequest, "表单字段 ownerUserId 与 URL 参数冲突", results, false)
							return
						}
						ownerUserID = parsed
					} else if parsed != ownerUserID {
						writeUploadErr(w, http.StatusBadRequest, "文件字段后出现冲突的 ownerUserId 参数", results, false)
						return
					}
				}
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
					status, msg := classifyDomainErr(normErr)
					writeUploadErr(w, status, msg, results, false)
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
			case "unique":
				if val != "" {
					parsed, ok := parseUploadBoolParam(val)
					if !ok {
						writeUploadErr(w, http.StatusBadRequest, "无效的 unique 参数", results, false)
						return
					}
					if !resolved {
						if hasQueryUnique && parsed != queryUnique {
							writeUploadErr(w, http.StatusBadRequest, "表单字段 unique 与 URL 参数冲突", results, false)
							return
						}
						uniqueNames = parsed
					} else if parsed != uniqueNames {
						writeUploadErr(w, http.StatusBadRequest, "文件字段后出现冲突的 unique 参数", results, false)
						return
					}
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

		contentType := part.Header.Get("Content-Type")
		isImg := isImageUpload(name, contentType)
		baseNameForSuffix := name
		if uniqueNames && isImg && !randomImageFilenameRe.MatchString(name) {
			name = withRandomUploadName(baseNameForSuffix, true, contentType)
		}
		makeRelTarget := func(leaf string) string {
			if cleanDir != "" {
				return cleanDir + "/" + leaf
			}
			return leaf
		}
		relTarget := makeRelTarget(name)

		var written int64
		var writeErrVal error
		if uniqueNames {
			for committed[relTarget] {
				name = withRandomUploadName(baseNameForSuffix, isImg, contentType)
				relTarget = makeRelTarget(name)
			}
			var finalRel string
			finalRel, written, writeErrVal = s.workspace.WriteUniqueFileStream(
				scopedTC,
				rootDir,
				relTarget,
				part,
				maxUploadFileBytes,
				func(_ int) string {
					for range 16 {
						cand := withRandomUploadName(baseNameForSuffix, isImg, contentType)
						if !committed[makeRelTarget(cand)] {
							return cand
						}
					}
					return withRandomUploadName(baseNameForSuffix, isImg, contentType)
				},
			)
			if writeErrVal == nil {
				relTarget = finalRel
				name = path.Base(finalRel)
			}
		} else {
			// Two distinct client paths may resolve to one leaf. Preserve the
			// committed file and report its path through the partial response.
			if committed[relTarget] {
				_ = part.Close()
				writeUploadErr(w, http.StatusConflict, "同一批上传包含重名文件："+name, results, false)
				return
			}
			written, writeErrVal = s.workspace.WriteFileStream(scopedTC, rootDir, relTarget, part, maxUploadFileBytes)
		}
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
			status, msg := classifyDomainErr(writeErrVal)
			writeUploadErr(w, status, msg, results, false)
			return
		}

		entry := uploadedFileResult{
			Name: name,
			Path: relTarget,
			Size: written,
		}
		if _, jErr := s.journal.AppendForUser(ownerUserID, journal.EventWorkspaceFileMutated, wsID, "", "", tc.Username, journal.FileMutation{Op: "upload", Path: relTarget, Size: &written}); jErr != nil {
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
