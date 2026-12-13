package privacy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var (
	// Matches canonical [[TYPE_N]] and Markdown-escaped \[\[TYPE_N\]\] placeholders.
	unmaskPlaceholderRe = regexp.MustCompile(`\\?\[\\?\[([A-Z][A-Z0-9_]*_\d+)\\?\]\\?\]`)
)

type persistedVault struct {
	UserID       int64             `json:"userId"`
	ThreadID     string            `json:"threadId"`
	OrigToToken  map[string]string `json:"origToToken"`
	TypeCounters map[string]int    `json:"typeCounters"`
}

type vaultPair struct {
	orig string
	tok  string
}

// ThreadVault stores reversible original <-> placeholder mappings scoped to one (user, thread).
// Same original value always receives the same placeholder across turns and restarts.
type ThreadVault struct {
	mu           sync.RWMutex
	userID       int64
	threadID     string
	persistPath  string
	origToToken  map[string]string
	tokenToOrig  map[string]string
	typeCounters map[string]int
	sortedPairs  []vaultPair
	maxTokenLen  int
	version      uint64
}

func NewThreadVault() *ThreadVault {
	return &ThreadVault{
		origToToken:  make(map[string]string),
		tokenToOrig:  make(map[string]string),
		typeCounters: make(map[string]int),
	}
}

func newPersistedThreadVault(userID int64, threadID, persistPath string) *ThreadVault {
	v := NewThreadVault()
	v.userID = userID
	v.threadID = threadID
	v.persistPath = persistPath
	if persistPath != "" {
		v.loadFromDiskLocked()
	}
	return v
}

func (v *ThreadVault) rebuildSortedPairsLocked() {
	pairs := make([]vaultPair, 0, len(v.origToToken))
	for orig, tok := range v.origToToken {
		if len(orig) >= 2 {
			pairs = append(pairs, vaultPair{orig: orig, tok: tok})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if len(pairs[i].orig) != len(pairs[j].orig) {
			return len(pairs[i].orig) > len(pairs[j].orig)
		}
		return pairs[i].orig < pairs[j].orig
	})
	v.sortedPairs = pairs
}

func (v *ThreadVault) loadFromDiskLocked() {
	raw, err := os.ReadFile(v.persistPath)
	if err != nil || len(raw) == 0 {
		return
	}
	var pv persistedVault
	if err := json.Unmarshal(raw, &pv); err != nil {
		return
	}
	for orig, tok := range pv.OrigToToken {
		if orig == "" || tok == "" {
			continue
		}
		v.origToToken[orig] = tok
		v.tokenToOrig[tok] = orig
		if len(tok) > v.maxTokenLen {
			v.maxTokenLen = len(tok)
		}
	}
	for k, c := range pv.TypeCounters {
		if c > v.typeCounters[k] {
			v.typeCounters[k] = c
		}
	}
	v.rebuildSortedPairsLocked()
}

func (v *ThreadVault) saveToDiskLocked() {
	if v.persistPath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(v.persistPath), 0o700); err != nil {
		return
	}
	pv := persistedVault{
		UserID:       v.userID,
		ThreadID:     v.threadID,
		OrigToToken:  v.origToToken,
		TypeCounters: v.typeCounters,
	}
	raw, err := json.Marshal(pv)
	if err != nil {
		return
	}
	tmp := v.persistPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, v.persistPath)
}

func (v *ThreadVault) registerLocked(entityType, original string) (tok string, created bool) {
	if original == "" {
		return "", false
	}
	if existing, ok := v.origToToken[original]; ok {
		return existing, false
	}
	norm := normalizeEntityType(entityType)
	v.typeCounters[norm]++
	tok = fmt.Sprintf("[[%s_%d]]", norm, v.typeCounters[norm])
	v.origToToken[original] = tok
	v.tokenToOrig[tok] = original
	if len(tok) > v.maxTokenLen {
		v.maxTokenLen = len(tok)
	}
	v.version++
	return tok, true
}

// Register returns the stable placeholder for original, creating and persisting one if absent.
func (v *ThreadVault) Register(entityType, original string) string {
	if original == "" {
		return ""
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	tok, created := v.registerLocked(entityType, original)
	if created {
		v.rebuildSortedPairsLocked()
		v.saveToDiskLocked()
	}
	return tok
}

// RegisterBatch registers multiple (entityType, original) pairs under a single lock and persists
// the vault JSON at most once, avoiding per-entity disk writes on multi-entity files or prompts.
func (v *ThreadVault) RegisterBatch(items []struct{ Type, Original string }) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, len(items))
	v.mu.Lock()
	changed := false
	for i, it := range items {
		tok, created := v.registerLocked(it.Type, it.Original)
		out[i] = tok
		if created {
			changed = true
		}
	}
	if changed {
		v.rebuildSortedPairsLocked()
		v.saveToDiskLocked()
	}
	v.mu.Unlock()
	return out
}

func (v *ThreadVault) Version() uint64 {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.version
}

func (v *ThreadVault) Size() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.origToToken)
}

// ApplyKnown replaces any previously registered originals in text with their stable placeholders,
// matching longest originals first and skipping existing [[...]] placeholders.
func (v *ThreadVault) ApplyKnown(text string) (string, int) {
	v.mu.RLock()
	pairs := v.sortedPairs
	v.mu.RUnlock()
	if len(pairs) == 0 {
		return text, 0
	}

	count := 0
	out := text
	for _, p := range pairs {
		if !strings.Contains(out, p.orig) {
			continue
		}
		replaced, n := replaceOutsidePlaceholders(out, p.orig, p.tok)
		if n > 0 {
			out = replaced
			count += n
		}
	}
	return out, count
}

func replaceOutsidePlaceholders(text, target, replacement string) (string, int) {
	if target == "" || !strings.Contains(text, target) {
		return text, 0
	}
	reserved := placeholderRe.FindAllStringIndex(text, -1)
	var b strings.Builder
	b.Grow(len(text))
	pos := 0
	count := 0
	resIdx := 0
	for pos < len(text) {
		for resIdx < len(reserved) && reserved[resIdx][1] <= pos {
			resIdx++
		}
		segEnd := len(text)
		if resIdx < len(reserved) && reserved[resIdx][0] < segEnd {
			segEnd = reserved[resIdx][0]
		}
		if pos < segEnd {
			seg := text[pos:segEnd]
			n := strings.Count(seg, target)
			if n > 0 {
				b.WriteString(strings.ReplaceAll(seg, target, replacement))
				count += n
			} else {
				b.WriteString(seg)
			}
			pos = segEnd
		}
		if resIdx < len(reserved) && reserved[resIdx][0] == pos {
			b.WriteString(text[reserved[resIdx][0]:reserved[resIdx][1]])
			pos = reserved[resIdx][1]
			resIdx++
		}
	}
	return b.String(), count
}

// Unmask replaces all known placeholders (canonical [[TYPE_N]] and Markdown-escaped
// \[\[TYPE_N\]\]) back to their original values.
func (v *ThreadVault) Unmask(text string) string {
	if text == "" || (!strings.Contains(text, "[[") && !strings.Contains(text, `\[`)) {
		return text
	}
	v.mu.RLock()
	if len(v.tokenToOrig) == 0 {
		v.mu.RUnlock()
		return text
	}
	out := unmaskPlaceholderRe.ReplaceAllStringFunc(text, func(match string) string {
		// Normalize escaped brackets to canonical [[TYPE_N]] for lookup.
		clean := strings.ReplaceAll(match, `\`, "")
		if orig, ok := v.tokenToOrig[clean]; ok {
			return orig
		}
		return match
	})
	v.mu.RUnlock()
	return out
}

// StreamUnmasker restores placeholders across arbitrary streaming text chunks
// without breaking tokens split across chunk boundaries (e.g. "[[" + "PERSON_1]]"
// or `\[` + `\[PERSON_1\]\]`).
type StreamUnmasker struct {
	vault   *ThreadVault
	mu      sync.Mutex
	pending string
}

func NewStreamUnmasker(v *ThreadVault) *StreamUnmasker {
	return &StreamUnmasker{vault: v}
}

// Write ingests the next stream delta and returns the safe-to-emit restored prefix.
func (s *StreamUnmasker) Write(chunk string) string {
	if chunk == "" {
		return ""
	}
	if s.vault == nil || s.vault.Size() == 0 {
		return chunk
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	buf := s.pending + chunk
	buf = s.vault.Unmask(buf)

	maxHold := s.vault.maxPlaceholderHold()
	holdStart := findPartialPlaceholderStart(buf, maxHold)
	if holdStart < len(buf) {
		emit := buf[:holdStart]
		s.pending = buf[holdStart:]
		return emit
	}
	s.pending = ""
	return buf
}

// Flush emits any remaining buffered tail with final unmasking.
func (s *StreamUnmasker) Flush() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == "" {
		return ""
	}
	out := s.pending
	s.pending = ""
	if s.vault != nil {
		out = s.vault.Unmask(out)
	}
	return out
}

func (v *ThreadVault) maxPlaceholderHold() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	// Add +4 slack for optional Markdown backslash escapes (\[\[...\]\]).
	if v.maxTokenLen > 0 {
		return v.maxTokenLen + 4
	}
	return 36
}

// findPartialPlaceholderStart returns the byte index in buf where a trailing partial
// placeholder ("[" / "[[" / "\" / "\[" / "\[\[" ... without closing "]]"/"\]\]") begins,
// or len(buf) if none.
func findPartialPlaceholderStart(buf string, maxHold int) int {
	if buf == "" {
		return 0
	}
	if maxHold < 12 {
		maxHold = 36
	}
	scanFrom := len(buf) - maxHold
	if scanFrom < 0 {
		scanFrom = 0
	}
	// Scan candidate start positions from earliest in window to end; first suffix that is a
	// valid incomplete placeholder prefix wins (keeps the full opening sequence intact).
	for pos := scanFrom; pos < len(buf); pos++ {
		if buf[pos] != '[' && buf[pos] != '\\' {
			continue
		}
		if isIncompletePlaceholderPrefix(buf[pos:]) {
			return pos
		}
	}
	return len(buf)
}

func isIncompletePlaceholderPrefix(s string) bool {
	// Parse optional opening: \?\[\?\[
	i := 0
	openBrackets := 0
	for i < len(s) && openBrackets < 2 {
		if s[i] == '\\' {
			i++
			if i == len(s) {
				return true // trailing '\' could start '\['
			}
			if s[i] != '[' {
				return false
			}
			openBrackets++
			i++
		} else if s[i] == '[' {
			openBrackets++
			i++
		} else {
			return false
		}
	}
	if i == len(s) {
		return openBrackets > 0
	}
	// Body: [A-Z][A-Z0-9_]*
	bodyLen := 0
	for i < len(s) {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (bodyLen > 0 && ((c >= '0' && c <= '9') || c == '_')) {
			bodyLen++
			i++
			continue
		}
		break
	}
	if i == len(s) {
		return true
	}
	if bodyLen == 0 {
		return false
	}
	// Closing: partial \?\]\?\] (not yet complete, i.e., fewer than 2 closing brackets)
	closeBrackets := 0
	for i < len(s) && closeBrackets < 2 {
		if s[i] == '\\' {
			i++
			if i == len(s) {
				return true
			}
			if s[i] != ']' {
				return false
			}
			closeBrackets++
			i++
		} else if s[i] == ']' {
			closeBrackets++
			i++
		} else {
			return false
		}
	}
	// If we reached 2 closing brackets, it's complete (already unmasked or unknown token), don't hold.
	return i == len(s) && closeBrackets < 2
}
