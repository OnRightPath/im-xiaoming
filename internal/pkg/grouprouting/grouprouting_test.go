package grouprouting

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseSingleMention(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="B">请回应 A 的质疑</im-xiaoming-mention>`)
	if !r.Found {
		t.Fatal("expected Found=true")
	}
	if r.End {
		t.Fatal("expected End=false")
	}
	if !reflect.DeepEqual(r.Speakers, []string{"B"}) {
		t.Fatalf("speakers=%v", r.Speakers)
	}
	if r.Instruction != "请回应 A 的质疑" {
		t.Fatalf("instruction=%q", r.Instruction)
	}
}

func TestParseMultipleTargets(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A, B ,C">各自表态</im-xiaoming-mention>`)
	if !reflect.DeepEqual(r.Speakers, []string{"A", "B", "C"}) {
		t.Fatalf("speakers=%v", r.Speakers)
	}
}

func TestParseEndSignal(t *testing.T) {
	r := Parse(`讨论已充分。<im-xiaoming-group-end/>`)
	if !r.End {
		t.Fatal("expected End=true")
	}
}

// TestParseMentionAndEnd: a message may carry a mention AND an end tag.
func TestParseMentionAndEnd(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="B">请回应</im-xiaoming-mention><im-xiaoming-group-end/>`)
	if !r.End {
		t.Fatal("expected End=true")
	}
	if r.Instruction != "请回应" {
		t.Fatalf("instruction=%q", r.Instruction)
	}
}

func TestParseMalformedKeepsRaw(t *testing.T) {
	in := `<im-xiaoming-mention targets="">空名单</im-xiaoming-mention>`
	r := Parse(in)
	if r.Found {
		t.Fatal("empty targets must not be Found")
	}
	if r.Raw != "" && r.Raw != in {
		t.Fatalf("Raw must equal source or be empty, got %q", r.Raw)
	}
}

func TestParseNoTag(t *testing.T) {
	r := Parse("普通发言，没有标签")
	if r.Found || r.End {
		t.Fatal("expected no tag")
	}
}

// TestParseBeforeAfter: prose outside the tag is the speaker's background
// (Before) and trailing prose (After).
func TestParseBeforeAfter(t *testing.T) {
	r := Parse(`背景在此 <im-xiaoming-mention targets="B">请回应</im-xiaoming-mention> 收尾语`)
	if r.Before != "背景在此" {
		t.Fatalf("before=%q want %q", r.Before, "背景在此")
	}
	if r.After != "收尾语" {
		t.Fatalf("after=%q want %q", r.After, "收尾语")
	}
}

// TestParseBeforeMalformed: a malformed tag is not Found, but Before still
// slices the prose ahead of it (Parse never strips).
func TestParseBeforeMalformed(t *testing.T) {
	r := Parse(`背景在此 <im-xiaoming-mention targets="">空</im-xiaoming-mention>`)
	if r.Found {
		t.Fatal("empty targets must not be Found")
	}
	if r.Before != "背景在此" {
		t.Fatalf("before=%q want %q", r.Before, "背景在此")
	}
}

// StripEndTag removes the end-signal tag and leaves everything else.
func TestStripEndTag(t *testing.T) {
	cases := []struct{ in, want string }{
		{"no tag here", "no tag here"},
		{"讨论充分。<im-xiaoming-group-end/> 结论：可以发布", "讨论充分。 结论：可以发布"},
		{"<im-xiaoming-group-end/>", ""},
		{"a <im-xiaoming-group-end/> b <im-xiaoming-group-end/> c", "a  b  c"},
		// goal-satisfied is stripped by the same primitive (both are internal
		// protocol that must not leak into an injected context or a bubble).
		{"完成。<im-xiaoming-goal-satisfied/>", "完成。"},
		{"<im-xiaoming-goal-satisfied/>", ""},
		{"结论 <im-xiaoming-goal-satisfied/> <im-xiaoming-group-end/>", "结论"},
	}
	for _, tc := range cases {
		if got := StripEndTag(tc.in); got != tc.want {
			t.Errorf("StripEndTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestStripGoalSatisfied pins the SINGLE-CHAT strip primitive: it removes only
// the completion signal and leaves mention-like prose untouched (a single chat
// must not be parsed for mentions — regression 58879). Mirrors the TS
// stripGoalSatisfiedTag.
func TestStripGoalSatisfied(t *testing.T) {
	cases := []struct{ in, want string }{
		{"no tag here", "no tag here"},
		{"任务已完成。<im-xiaoming-goal-satisfied/>", "任务已完成。"},
		{"<im-xiaoming-goal-satisfied/>", ""},
		{"a <im-xiaoming-goal-satisfied/> b", "a  b"},
		// The end tag is NOT this primitive's job — it stays put.
		{"done <im-xiaoming-goal-satisfied/> <im-xiaoming-group-end/>", "done  <im-xiaoming-group-end/>"},
		// Mention-like prose must survive verbatim (58879).
		{"写 `<im-xiaoming-mention private>` 是语法", "写 `<im-xiaoming-mention private>` 是语法"},
	}
	for _, tc := range cases {
		if got := StripGoalSatisfied(tc.in); got != tc.want {
			t.Errorf("StripGoalSatisfied(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// ── Auto-cruise completion signal (goal-satisfied) ───────────────────────
//
// <im-xiaoming-goal-satisfied/> is the auto-cruise completion declaration. It is
// computed OUTSIDE every mention span (like End), so a signal inside a private
// note never counts.

func TestParseGoalSatisfied(t *testing.T) {
	r := Parse("任务已完成，验收通过。<im-xiaoming-goal-satisfied/>")
	if !r.GoalSatisfied {
		t.Fatal("expected GoalSatisfied=true")
	}
	if r.End {
		t.Fatal("goal-satisfied must not imply End")
	}
}

func TestParseGoalSatisfiedAbsent(t *testing.T) {
	r := Parse("还在讨论中，未完成。")
	if r.GoalSatisfied {
		t.Fatal("expected GoalSatisfied=false")
	}
}

// TestParseGoalSatisfiedWithEnd: the two signals are independent; a message may
// carry both (host writes the end tag, then declares satisfaction).
func TestParseGoalSatisfiedWithEnd(t *testing.T) {
	r := Parse("<im-xiaoming-goal-satisfied/><im-xiaoming-group-end/>")
	if !r.GoalSatisfied || !r.End {
		t.Fatalf("goalSatisfied=%v end=%v, want both true", r.GoalSatisfied, r.End)
	}
}

// TestParseGoalSatisfiedInsidePrivateNotCounted: a signal inside a private note
// is addressed to its target, not a public declaration, so it must not count.
func TestParseGoalSatisfiedInsidePrivateNotCounted(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A" private>我想结束 <im-xiaoming-goal-satisfied/></im-xiaoming-mention>`)
	if r.GoalSatisfied {
		t.Fatal("a goal-satisfied inside a private note must not count")
	}
}

// TestParseGoalSatisfiedUnclosedNotMatched: an unclosed tag is not a signal.
func TestParseGoalSatisfiedUnclosedNotMatched(t *testing.T) {
	if Parse("<im-xiaoming-goal-satisfied").GoalSatisfied {
		t.Fatal("an unclosed goal-satisfied must not match")
	}
}

// TestParseGoalSatisfiedWhitespace: the tag tolerates whitespace before `/>`,
// matching the group-end contract (and JS parity).
func TestParseGoalSatisfiedWhitespace(t *testing.T) {
	if !Parse("<im-xiaoming-goal-satisfied  />").GoalSatisfied {
		t.Fatal("whitespace before /> must still match")
	}
}

// ── Private notes (密送) ──────────────────────────────────────────────────
//
// A private note is a mention carrying the `private` attribute:
//
//	<im-xiaoming-mention targets="A" private>只有 A 看得到的话</im-xiaoming-mention>
//
// It is parsed for the DISPLAY card and, on the injection boundary, removed
// entirely (fail-closed).

func TestParsePrivateSingleTarget(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A">请表态</im-xiaoming-mention><im-xiaoming-mention targets="A" private>你重点看性能</im-xiaoming-mention>`)
	if len(r.Bcc) != 1 {
		t.Fatalf("bcc=%v want 1 entry", r.Bcc)
	}
	if !reflect.DeepEqual(r.Bcc[0].Targets, []string{"A"}) {
		t.Fatalf("targets=%v", r.Bcc[0].Targets)
	}
	if r.Bcc[0].Content != "你重点看性能" {
		t.Fatalf("content=%q", r.Bcc[0].Content)
	}
	// The private note must NOT survive in the public directive.
	if r.Instruction != "请表态" {
		t.Fatalf("instruction=%q want %q", r.Instruction, "请表态")
	}
	if strings.Contains(r.Instruction, "性能") {
		t.Fatalf("private note leaked into instruction: %q", r.Instruction)
	}
}

func TestParsePrivateMultipleTargetsTrimmed(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A,B" private>都注意</im-xiaoming-mention>`)
	if len(r.Bcc) != 1 {
		t.Fatalf("bcc=%v", r.Bcc)
	}
	if !reflect.DeepEqual(r.Bcc[0].Targets, []string{"A", "B"}) {
		t.Fatalf("targets=%v", r.Bcc[0].Targets)
	}
}

// TestParsePrivateBeforeTagNotInBefore: a private span placed BEFORE a public
// mention must not leak into Before (the shared background).
func TestParsePrivateBeforeTagNotInBefore(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A" private>私下话</im-xiaoming-mention>背景在此 <im-xiaoming-mention targets="A">请回应</im-xiaoming-mention>`)
	if strings.Contains(r.Before, "私下话") {
		t.Fatalf("private note leaked into before: %q", r.Before)
	}
	if !strings.Contains(r.Before, "背景在此") {
		t.Fatalf("background lost: %q", r.Before)
	}
	if len(r.Bcc) != 1 || r.Bcc[0].Content != "私下话" {
		t.Fatalf("bcc=%v", r.Bcc)
	}
}

// TestParsePrivateOrderPreserved: multiple notes keep their order.
func TestParsePrivateOrderPreserved(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A,B">表态</im-xiaoming-mention>` +
		`<im-xiaoming-mention targets="A" private>给A一</im-xiaoming-mention>` +
		`<im-xiaoming-mention targets="B" private>给B二</im-xiaoming-mention>`)
	if len(r.Bcc) != 2 {
		t.Fatalf("bcc=%v", r.Bcc)
	}
	if r.Bcc[0].Content != "给A一" || r.Bcc[1].Content != "给B二" {
		t.Fatalf("order/content wrong: %v", r.Bcc)
	}
}

// TestParsePrivateMalformedKept: a malformed private-ish span (single quotes /
// no targets / empty targets / uppercase attr) is NOT recognized as a note (no
// card) — the display contract stays fail-open. The INJECTION contract is the
// opposite (see StripProtocolTags).
func TestParsePrivateMalformedKept(t *testing.T) {
	cases := []string{
		`<im-xiaoming-mention private>无 targets</im-xiaoming-mention>`,
		`<im-xiaoming-mention targets="" private>空名单</im-xiaoming-mention>`,
		`<im-xiaoming-mention targets='A' private>单引号</im-xiaoming-mention>`,
		`<im-xiaoming-mention Targets="A" private>大写</im-xiaoming-mention>`,
	}
	for _, in := range cases {
		r := Parse(in)
		if len(r.Bcc) != 0 {
			t.Errorf("malformed %q must not parse a private note, got %v", in, r.Bcc)
		}
	}
	// Fail-closed: an unclosed note's tail must NOT reach the instruction.
	r := Parse(`<im-xiaoming-mention targets="A">请谈</im-xiaoming-mention> <im-xiaoming-mention targets="A" private>未闭合`)
	if strings.Contains(r.Instruction, "未闭合") || strings.Contains(r.Instruction, "im-xiaoming-mention") {
		t.Fatalf("an unclosed note leaked into the instruction (fail-closed): %q", r.Instruction)
	}
	if r.Instruction != "请谈" {
		t.Fatalf("instruction=%q want %q", r.Instruction, "请谈")
	}
}

// TestParseEndInsidePrivateNotEnd: an end tag INSIDE a private note is private
// instruction to the target, not a discussion-ending signal for the group.
func TestParseEndInsidePrivateNotEnd(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A">表态</im-xiaoming-mention> <im-xiaoming-mention targets="A" private>如果没意见就 <im-xiaoming-group-end/> 收尾</im-xiaoming-mention>`)
	if r.End {
		t.Fatal("an end tag inside a private note must not end the discussion")
	}
	if len(r.Bcc) != 1 || !strings.Contains(r.Bcc[0].Content, "收尾") {
		t.Fatalf("bcc=%v", r.Bcc)
	}
}

// TestParsePrivateWithEndTag: a real end tag alongside a private note is honored.
func TestParsePrivateWithEndTag(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A">表态</im-xiaoming-mention> <im-xiaoming-mention targets="A" private>私</im-xiaoming-mention><im-xiaoming-group-end/>`)
	if !r.End {
		t.Fatal("expected End=true")
	}
	if len(r.Bcc) != 1 {
		t.Fatalf("bcc=%v", r.Bcc)
	}
	if strings.Contains(r.Instruction, "im-xiaoming-group-end") || strings.Contains(r.Instruction, "私") {
		t.Fatalf("leak into instruction: %q", r.Instruction)
	}
}

// ── Fail-closed stripping for injection ───────────────────────────────────
//
// StripProtocolTags unwraps public mentions (their body survives), removes
// private mentions entirely, and drops the end signal. It is the security
// boundary: a private note must never reach a non-target member.

func TestStripProtocolTags(t *testing.T) {
	cases := []struct{ in, want string }{
		{"no tag here", "no tag here"},
		{`<im-xiaoming-mention targets="A">请回应</im-xiaoming-mention>`, "请回应"},
		{`前 <im-xiaoming-mention targets="A">中</im-xiaoming-mention> 后`, "前 中 后"},
		{`<im-xiaoming-mention targets="A" private>秘密</im-xiaoming-mention>`, ""},
		{`公开<im-xiaoming-mention targets="A" private>秘密</im-xiaoming-mention>尾巴`, "公开尾巴"},
		{`收尾 <im-xiaoming-group-end/>`, "收尾"},
	}
	for _, tc := range cases {
		if got := StripProtocolTags(tc.in); got != tc.want {
			t.Errorf("StripProtocolTags(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A malformed private-like span is removed entirely by the injection boundary
// (fail-closed), whatever its shape.
func TestStripProtocolTags_FailClosedMalformed(t *testing.T) {
	cases := []string{
		`<im-xiaoming-mention targets='A' private>秘密一</im-xiaoming-mention>`,
		`<im-xiaoming-mention private>秘密二</im-xiaoming-mention>`,
		`<im-xiaoming-mention Targets="A" private>秘密三</im-xiaoming-mention>`,
		`<im-xiaoming-mention targets="A" private>未闭合秘密`,
	}
	for _, in := range cases {
		got := StripProtocolTags(in)
		if strings.Contains(got, "秘密") || strings.Contains(got, "im-xiaoming-mention") {
			t.Errorf("StripProtocolTags(%q) = %q, must drop the whole span", in, got)
		}
	}
}

// Nested / stray closing tags must not leave protocol residue.
func TestStripProtocolTags_NestedAndStray(t *testing.T) {
	nested := `<im-xiaoming-mention targets="A">外<im-xiaoming-mention targets="B">内</im-xiaoming-mention></im-xiaoming-mention>`
	got := StripProtocolTags(nested)
	if strings.Contains(got, "im-xiaoming-mention") {
		t.Fatalf("nested tags left residue: %q", got)
	}
	stray := `<im-xiaoming-mention targets="A">笔记</im-xiaoming-mention></im-xiaoming-mention>`
	if got := StripProtocolTags(stray); strings.Contains(got, "im-xiaoming-mention") {
		t.Fatalf("stray closing tag left residue: %q", got)
	}
}

// ── Public-mention joining ────────────────────────────────────────────────

// TestParseDedupSpeakersAcrossMentions: the flat Speakers view de-duplicates
// targets across several public mentions while Instruction joins every body.
func TestParseDedupSpeakersAcrossMentions(t *testing.T) {
	r := Parse(`<im-xiaoming-mention targets="A">先说</im-xiaoming-mention><im-xiaoming-mention targets="A,B">再说</im-xiaoming-mention>`)
	if !reflect.DeepEqual(r.Speakers, []string{"A", "B"}) {
		t.Fatalf("speakers=%v", r.Speakers)
	}
	if r.Instruction != "先说\n\n再说" {
		t.Fatalf("instruction=%q", r.Instruction)
	}
}
