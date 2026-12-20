package actor

import (
	"strings"
	"testing"
)

func TestWhiteboardGuideOnDemand(t *testing.T) {
	got := buildFreshSessionPrompt("Be concise.", "", "帮我快速搞懂这篇论文")
	if !strings.Contains(got, "[System Instructions]\nBe concise.") {
		t.Fatalf("expected system instructions in prompt")
	}
	if strings.Contains(got, "Whiteboard") || !strings.Contains(got, "帮我快速搞懂这篇论文") {
		t.Fatal(got)
	}
	got, _ = WhiteboardGuide("")
	for _, want := range []string{
		"[im 小明 Native Whiteboard",
		"每轮只讲一个新概念",
		`"topics"`,
		"Pointer Events",
		"每页最多新增 3 个符号",
		"数值与数量错开",
		"kind=\"interactive\"",
		"wb-theme-change",
		"data-say=",
		"data-step=\"3-3\"",
		"--marker",
		"--accent-soft",
		"\"kind\":\"compare\"",
		"\"kind\":\"quiz\"",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected upgraded inline whiteboard guide to contain %q", want)
		}
	}
}

func TestBuildFreshSessionPrompt_SkipsInlineGuideForDedicatedWhiteboardSpec(t *testing.T) {
	dedicated := "# 白板教学回答格式（严格遵守）\n\n只输出 JSON 行..."
	got := buildFreshSessionPrompt("Be concise.", "", dedicated)
	if !strings.Contains(got, "[System Instructions]\nBe concise.") {
		t.Fatalf("expected system instructions to remain present")
	}
	if strings.Contains(got, "<im-xiaoming-whiteboard") {
		t.Fatalf("must not inject conflicting <im-xiaoming-whiteboard> guide when dedicated NDJSON whiteboard spec is present")
	}
	if !strings.Contains(got, "[User]\n"+dedicated) {
		t.Fatalf("expected dedicated whiteboard prompt under [User]")
	}
}

func TestBuildFreshSessionPrompt_OmitsGuideForRoutineTasks(t *testing.T) {
	got := buildFreshSessionPrompt("Be concise.", "", "把 main.go 第 10 行的端口改成 8080")
	if strings.Contains(got, "Native Whiteboard") {
		t.Fatalf("unexpected whiteboard guide for routine coding task")
	}
	if strings.Contains(got, "wb-theme-change") {
		t.Fatalf("must not inject heavy 9-view guide for simple coding edits")
	}
}

func TestBuildFreshSessionPrompt_DedicatedFollowUpGetsRecoveryGuideOnly(t *testing.T) {
	followUp := "# 白板教学续讲（沿用首轮 NDJSON 白板规范）\n\n【学习者继续追问】\n展开讲第 2 步"
	got := buildFreshSessionPrompt("Be concise.", "", followUp)
	if !strings.Contains(got, "[im 小明 Dedicated Whiteboard · NDJSON 恢复规范]") {
		t.Fatalf("expected compact NDJSON recovery guide on fresh session rebuild for whiteboard follow-up")
	}
	if strings.Contains(got, "<im-xiaoming-whiteboard") {
		t.Fatalf("must not inject inline <im-xiaoming-whiteboard> guide for dedicated whiteboard follow-up")
	}
}

func TestBuildFreshSessionPrompt_VisualContinuityKeepsHistoryOnly(t *testing.T) {
	prior := "Assistant: 看图：<im-xiaoming-whiteboard title=\"架构\">{\"kind\":\"draw\"}</im-xiaoming-whiteboard>"
	got := buildFreshSessionPrompt("Be concise.", prior, "下一步呢")
	if strings.Contains(got, "wb-theme-change") || !strings.Contains(got, prior) {
		t.Fatalf("history should not inject guide")
	}
}

func TestWhiteboardTeachingWithGraphContext(t *testing.T) {
	for _, kind := range []string{"", "studio", "graph"} {
		guide, err := WhiteboardGuide(kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"从一个具体例子讲起", "才用 graph 作主图", `"kind":"graph"`} {
			if !strings.Contains(guide, want) {
				t.Errorf("guide %q missing %q", kind, want)
			}
		}
		if kind == "graph" && !strings.Contains(guide, "board 仅供参考") {
			t.Error("a course lookup should not automatically render a graph")
		}
	}
}

func TestWhiteboardMCPFormats(t *testing.T) {
	for _, kind := range []string{"steps", "draw", "interactive", "quiz", "formula", "instance", "compare", "cause", "analogy", "graph", "studio"} {
		guide, err := WhiteboardGuide(kind)
		if err != nil || !strings.Contains(guide, whiteboardTeaching) {
			t.Fatalf("missing guide %q: %v", kind, err)
		}
		if kind == "studio" && !strings.Contains(guide, `{"t":"view"`) {
			t.Fatal("studio needs NDJSON")
		}
		if kind == "draw" && strings.Contains(guide, "wb-theme-change") {
			t.Fatal("draw received interactive rules")
		}
	}
	if _, err := BoardText("x", "studio", "{}"); err == nil {
		t.Fatal("studio is not an inline view")
	}
	if _, err := BoardText("x", "interactive", "</im-xiaoming-whiteboard>"); err == nil {
		t.Fatal("unexpected outer tag")
	}
}
