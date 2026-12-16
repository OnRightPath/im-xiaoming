package actor

import (
	"strings"
	"testing"
)

func TestBuildFreshSessionPrompt_MainChatIncludesUpgradedInlineGuide(t *testing.T) {
	got := buildFreshSessionPrompt("Be concise.", "", "帮我快速搞懂这篇论文")
	if !strings.Contains(got, "[System Instructions]\nBe concise.") {
		t.Fatalf("expected system instructions in prompt")
	}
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
		"[User]\n帮我快速搞懂这篇论文",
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

func TestBuildFreshSessionPrompt_UsesLiteGuideForRoutineTasks(t *testing.T) {
	got := buildFreshSessionPrompt("Be concise.", "", "把 main.go 第 10 行的端口改成 8080")
	if !strings.Contains(got, "[im 小明 Native Whiteboard · 轻量提示]") {
		t.Fatalf("expected compact lite whiteboard guide for routine coding task")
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

func TestBuildFreshSessionPrompt_VisualContinuityRestoresFullGuide(t *testing.T) {
	prior := "Assistant: 看图：<im-xiaoming-whiteboard title=\"架构\">{\"kind\":\"draw\"}</im-xiaoming-whiteboard>"
	got := buildFreshSessionPrompt("Be concise.", prior, "下一步呢")
	if !strings.Contains(got, "wb-theme-change") {
		t.Fatalf("expected full inline whiteboard guide when prior context already used whiteboards")
	}
}

func TestShouldUpgradeResumeWithFullWhiteboardGuide(t *testing.T) {
	if shouldUpgradeResumeWithFullWhiteboardGuide("ls 一下当前目录") {
		t.Fatalf("routine shell command should not trigger full whiteboard upgrade")
	}
	if !shouldUpgradeResumeWithFullWhiteboardGuide("用交互滑块给我讲讲 PID 调参原理") {
		t.Fatalf("explanation/simulation turn should trigger full whiteboard upgrade")
	}
	if shouldUpgradeResumeWithFullWhiteboardGuide("# 白板教学续讲\n\n【学习者继续追问】\n原理是什么") {
		t.Fatalf("dedicated whiteboard follow-up must never trigger inline whiteboard upgrade")
	}
}
