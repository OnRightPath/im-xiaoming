package actor

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

type toolOutcome int

const (
	toolOutcomeSucceeded toolOutcome = iota
	toolOutcomeAttempted
	toolOutcomeFailed
)

func classifyToolOutcome(status string) toolOutcome {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "done", "ok", "success", "succeeded":
		return toolOutcomeSucceeded
	case "failed", "error", "cancelled", "canceled", "denied", "rejected":
		return toolOutcomeFailed
	default:
		return toolOutcomeAttempted
	}
}

var (
	absPathTokenRe = regexp.MustCompile(`(?:^|[\s"'` + "`" + `(=:])(/(?:[^\s"'` + "`" + `,;)>\]}]+))`)
)

type extractedToolPath struct {
	path     string
	isWrite  bool
	explicit bool
}

func extractToolPaths(tv projection.ToolView) []extractedToolPath {
	var out []extractedToolPath
	if tv.ActionContext != nil {
		for _, path := range tv.ActionContext.Paths {
			out = append(out, extractedToolPath{path: path.Path, isWrite: path.Write, explicit: path.Explicit})
		}
	}
	// Fall back to absolute paths embedded in tool titles (e.g. "Edited /abs/path/foo.go").
	if len(out) == 0 && tv.Title != "" {
		for _, match := range absPathTokenRe.FindAllStringSubmatch(tv.Title, 4) {
			if len(match) > 1 {
				out = append(out, extractedToolPath{path: match[1], explicit: false})
			}
		}
	}
	return out
}

func extractToolWorkdir(tv projection.ToolView) string {
	if tv.ActionContext != nil {
		return tv.ActionContext.Workdir
	}
	return ""
}

func formatCommandEntry(tv projection.ToolView) string {
	cmd := ""
	if tv.ActionContext != nil {
		cmd = strings.TrimSpace(tv.ActionContext.Command)
	}
	if cmd == "" {
		cmd = strings.TrimSpace(tv.Title)
	}
	if cmd == "" {
		return ""
	}
	cmd = strings.Join(strings.Fields(firstNonEmptyLine(cmd)), " ")
	cmd = truncateContextBody(cmd, 96)
	status := strings.ToLower(strings.TrimSpace(tv.Status))
	switch status {
	case "failed", "error":
		return fmt.Sprintf("`%s` -> failed", cmd)
	case "completed", "done", "ok":
		return fmt.Sprintf("`%s` -> ok", cmd)
	default:
		if status != "" {
			return fmt.Sprintf("`%s` -> %s", cmd, status)
		}
		return fmt.Sprintf("`%s`", cmd)
	}
}

func isWriteTool(tv projection.ToolView) bool {
	switch strings.ToLower(strings.TrimSpace(tv.Kind)) {
	case "edit", "delete", "move":
		return true
	}
	title := strings.ToLower(tv.Title)
	for _, kw := range []string{
		"write_file", "edit_file", "apply_patch", "replace_file", "multi_replace",
		"write_to_file", "create_file", "delete_file", "edited ", "wrote ", "created ",
		"patched ", "updated ",
	} {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

func isCommandTool(tv projection.ToolView) bool {
	if strings.EqualFold(strings.TrimSpace(tv.Kind), "execute") {
		return true
	}
	if tv.ActionContext != nil && tv.ActionContext.Command != "" {
		return true
	}
	title := strings.ToLower(tv.Title)
	for _, kw := range []string{"run_command", "bash", "shell", "terminal"} {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

func normalizeContextPath(raw, cwd string, explicit bool) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`+"`")
	s = strings.TrimRight(s, ".,;:)")
	if s == "" || len(s) > 512 || strings.ContainsAny(s, "\n\r\t\x00\"'`{};|<>?*") || strings.Contains(s, ": ") {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "file://") {
		return ""
	}
	if s == "." || s == ".." || s == "/" {
		return ""
	}
	if filepath.IsAbs(s) {
		return filepath.Clean(s)
	}
	if !explicit && !strings.Contains(s, "/") && !strings.Contains(s, ".") {
		return ""
	}
	if cwd == "" {
		return filepath.Clean(s)
	}
	return filepath.Clean(filepath.Join(cwd, s))
}

func isNoiseExternalPath(absPath string) bool {
	if !filepath.IsAbs(absPath) {
		return false
	}
	clean := filepath.Clean(absPath)
	if clean == "/" || clean == "/tmp" || clean == "/var" || clean == "/var/tmp" {
		return true
	}
	for _, prefix := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/dev", "/proc", "/sys", "/run", "/opt"} {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			return true
		}
	}
	for _, seg := range []string{"/.gemini/", "/.cache/", "/.local/state/", "/.config/"} {
		if strings.Contains(clean, seg) {
			return true
		}
	}
	return false
}

func displayContextPath(absPath, cwd string) string {
	if cwd != "" && tenant.IsPathWithin(cwd, absPath) {
		if rel, err := filepath.Rel(filepath.Clean(cwd), filepath.Clean(absPath)); err == nil && rel != "." && rel != "" {
			return filepath.ToSlash(rel)
		}
	}
	return absPath
}

// truncateHeadTail preserves both opening context (60%) and closing instructions (40%)
// when an oversized single message must be compressed to fit within maxRunes.
func truncateHeadTail(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	const markerReserve = 36
	if maxRunes < 80 || maxRunes <= markerReserve+40 {
		return truncateContextBody(s, maxRunes)
	}
	usable := maxRunes - markerReserve
	headN := (usable * 60) / 100
	tailN := usable - headN
	omitted := len(runes) - headN - tailN
	if omitted <= 0 {
		return s
	}
	return string(runes[:headN]) + fmt.Sprintf("\n…(%d chars omitted)…\n", omitted) + string(runes[len(runes)-tailN:])
}

func firstNonEmptyLine(s string) string {
	for line := range strings.SplitSeq(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}
