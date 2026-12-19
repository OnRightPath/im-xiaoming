package learning

import (
	"crypto/sha256"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// AxisChange is the interface contract the user chose before editing.
// Only the indicated tuple on a single line can be verified.
type AxisChange struct {
	Order []string `json:"order"`
	Axis  string   `json:"axis"`
	Size  int      `json:"size"`
}

type AxisCheck struct {
	line               int
	original, expected []int
	surrounding        [32]byte
}

var dimensions = regexp.MustCompile(`\[\s*[0-9]+(?:\s*,\s*[0-9]+){1,7}\s*\]|\(\s*[0-9]+(?:\s*,\s*[0-9]+){1,7}\s*\)`)

func tuple(content string, line int) ([]int, [32]byte) {
	var empty [32]byte
	start := 0
	for i := 1; i < line; i++ {
		next := strings.IndexByte(content[start:], '\n')
		if next < 0 {
			return nil, empty
		}
		start += next + 1
	}
	row, _, _ := strings.Cut(content[start:], "\n")
	spans := dimensions.FindAllStringIndex(row, 2)
	if len(spans) != 1 {
		return nil, empty
	}
	left, right := start+spans[0][0]+1, start+spans[0][1]-1
	var values []int
	for _, field := range strings.Split(content[left:right], ",") {
		raw := strings.TrimSpace(field)
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 9999999 || strconv.Itoa(n) != raw {
			return nil, empty
		}
		values = append(values, n)
	}
	return values, sha256.Sum256([]byte(content[:left] + "\x00" + content[right:]))
}

func PrepareAxisCheck(content string, line int, rule AxisChange) (*AxisCheck, error) {
	if line < 1 || strings.ContainsRune(content, 0) || rule.Size < 1 || rule.Size > 9999999 {
		return nil, errors.New("请核对行号和新的维度大小")
	}
	seen := map[string]bool{}
	for _, label := range rule.Order {
		if label == "" || label != strings.TrimSpace(label) || len(label) > 64 || seen[label] {
			return nil, errors.New("轴名必须非空且各不相同")
		}
		seen[label] = true
	}
	values, surrounding := tuple(content, line)
	idx := slices.Index(rule.Order, rule.Axis)
	if idx < 0 || len(values) != len(rule.Order) {
		return nil, errors.New("这一行需包含唯一一组与轴序对应的整数，例如 [4, 4, 5]")
	}
	if values[idx] == rule.Size {
		return nil, errors.New("目标大小与原值相同，无法区分这次修改")
	}
	check := &AxisCheck{line: line, original: values, expected: slices.Clone(values), surrounding: surrounding}
	check.expected[idx] = rule.Size
	return check, nil
}

func (c *AxisCheck) Verify(content string) string {
	values, surrounding := tuple(content, c.line)
	if surrounding != c.surrounding || len(values) != len(c.expected) || slices.Equal(values, c.original) {
		return "unknown"
	}
	if slices.Equal(values, c.expected) {
		return "match"
	}
	return "mismatch"
}
