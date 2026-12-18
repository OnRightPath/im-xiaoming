package actor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

func projectedPath(path string, write bool) *projection.ToolActionContext {
	return &projection.ToolActionContext{Paths: []projection.ToolActionPath{{Path: path, Write: write, Explicit: true}}}
}

func projectedPaths(paths ...projection.ToolActionPath) *projection.ToolActionContext {
	return &projection.ToolActionContext{Paths: paths}
}

func projectedCommand(command, workdir string) *projection.ToolActionContext {
	return &projection.ToolActionContext{Command: command, Workdir: workdir}
}

func TestContextHandoff_WorkspaceAnchorAndCrossDirectoryDetection(t *testing.T) {
	base := t.TempDir()
	boundDir := filepath.Join(base, "temp-ws")
	repoDir := filepath.Join(base, "im-xiaoming")
	require.NoError(t, os.MkdirAll(boundDir, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(repoDir, "internal", "actor"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module im-xiaoming\n"), 0o644))

	extFile := filepath.Join(repoDir, "internal", "actor", "turn_prompt.go")
	extPatchFile := filepath.Join(repoDir, "README.md")

	turns := []*projection.TurnView{
		{
			ID: "u1", Role: "user", Content: "修一下上下文传递",
		},
		{
			ID: "a1", Role: "assistant", ActorID: "codex", ActorName: "Codex", Status: "done",
			Content: "已修改关键文件。",
			Tools: []projection.ToolView{
				{
					ToolCallID: "tc1", Title: "read_file", Kind: "read", Status: "completed",
					ActionContext: projectedPath("notes.md", false),
				},
				{
					ToolCallID: "tc2", Title: "edit_file", Kind: "edit", Status: "completed",
					ActionContext: projectedPath(extFile, true),
				},
				{
					ToolCallID: "tc3", Title: "apply_patch", Kind: "edit", Status: "completed",
					ActionContext: projectedPath(extPatchFile, true),
				},
				{
					ToolCallID: "tc4", Title: "run_command", Kind: "execute", Status: "failed",
					ActionContext: projectedCommand("go test ./internal/kernel/actor", repoDir),
				},
			},
			Plan: []projection.PlanStep{
				{Content: "补齐确定性事实锚点", Status: "completed"},
				{Content: "跑通全部测试", Status: "in_progress"},
			},
			Snapshot: &projection.SnapshotView{
				ChangedFiles: []string{"local_change.txt"},
			},
		},
	}

	facts := extractThreadFacts(turns, boundDir, "")
	require.Contains(t, facts.ModifiedFiles, filepath.Join(boundDir, "local_change.txt"))
	require.Contains(t, facts.ModifiedFiles, extFile)
	require.Contains(t, facts.ModifiedFiles, extPatchFile)
	require.Contains(t, facts.ReadFiles, filepath.Join(boundDir, "notes.md"))
	require.Contains(t, facts.ExternalRoots, repoDir)
	require.Len(t, facts.RecentCommands, 1)
	require.Contains(t, facts.RecentCommands[0], "go test ./internal/kernel/actor")
	require.Contains(t, facts.RecentCommands[0], "failed")

	anchor := formatWorkspaceAnchor(workspaceContextInfo{
		WorkspaceName: "临时",
		CWD:           boundDir,
		WorkspaceRoot: base,
		IsAdmin:       true,
		Git: &workspace.GitStatus{
			IsRepo:   true,
			Branch:   "main",
			HeadOID:  "abc1234",
			Clean:    false,
			Modified: []workspace.GitFileItem{{Path: "local_change.txt", Status: "M"}},
		},
	}, facts)

	require.Contains(t, anchor, "Bound workspace: 临时 (`"+boundDir+"`)")
	require.Contains(t, anchor, "Active project paths outside bound CWD: `"+repoDir+"`")
	require.Contains(t, anchor, "main @ abc1234 (1 modified)")
	require.Contains(t, anchor, extFile)
	require.Contains(t, anchor, "local_change.txt")
	require.Contains(t, anchor, "notes.md")
	require.Contains(t, anchor, "[in_progress] 跑通全部测试")
}

func TestContextHandoff_UsesCompactToolActionContext(t *testing.T) {
	root := t.TempDir()
	turns := []*projection.TurnView{{
		ID: "assistant", Role: "assistant", Status: "done", ActorID: "codex",
		Tools: []projection.ToolView{
			{
				ToolCallID: "edit", Title: "edit_file", Kind: "edit", Status: "completed",
				ActionContext: &projection.ToolActionContext{Paths: []projection.ToolActionPath{{Path: "src/main.go", Write: true, Explicit: true}}},
			},
			{
				ToolCallID: "command", Title: "run_command", Kind: "execute", Status: "failed",
				ActionContext: &projection.ToolActionContext{Workdir: root, Command: "go test ./..."},
			},
		},
	}}
	facts := extractThreadFacts(turns, root, "")
	require.Contains(t, facts.ModifiedFiles, filepath.Join(root, "src/main.go"))
	require.Len(t, facts.RecentCommands, 1)
	require.Contains(t, facts.RecentCommands[0], "go test ./...")
	require.Contains(t, facts.RecentCommands[0], "failed")
}

func TestContextHandoff_NonAdminFiltersPathsOutsideWorkspaceRoot(t *testing.T) {
	base := t.TempDir()
	userRoot := filepath.Join(base, "u2")
	outside := filepath.Join(base, "secret", "keys.txt")
	inside := filepath.Join(userRoot, "app.go")

	turns := []*projection.TurnView{
		{
			ID: "a1", Role: "assistant", ActorID: "codex", Status: "done",
			Tools: []projection.ToolView{
				{ToolCallID: "t1", Kind: "edit", Status: "completed", ActionContext: projectedPath(outside, true)},
				{ToolCallID: "t2", Kind: "edit", Status: "completed", ActionContext: projectedPath(inside, true)},
			},
		},
	}

	facts := extractThreadFacts(turns, userRoot, userRoot)
	require.Equal(t, []string{inside}, facts.ModifiedFiles)
	require.Empty(t, facts.ExternalRoots)

	anchor := formatWorkspaceAnchor(workspaceContextInfo{
		CWD:           userRoot,
		WorkspaceRoot: userRoot,
		IsAdmin:       false,
	}, facts)
	require.Contains(t, anchor, "Sandbox root")
	require.NotContains(t, anchor, outside)
	require.Contains(t, anchor, "app.go")
}

func TestContextHandoff_BudgetedHeadIndexTailAndToolOnlyTurns(t *testing.T) {
	cwd := t.TempDir()
	var turns []*projection.TurnView
	turns = append(turns, &projection.TurnView{
		ID: "u0", Role: "user", Content: "原始目标：绝对不能破坏兼容性，端口必须保持 8080。",
	})
	turns = append(turns, &projection.TurnView{
		ID: "a0", Role: "assistant", ActorName: "Codex", Status: "done",
		Content: "", // tool-only turn with empty prose must still survive
		Tools: []projection.ToolView{
			{ToolCallID: "t0", Kind: "edit", Status: "completed", ActionContext: projectedPath("server.go", true)},
		},
	})
	for i := 1; i <= 18; i++ {
		turns = append(turns, &projection.TurnView{
			ID:      fmt.Sprintf("u%d", i),
			Role:    "user",
			Content: fmt.Sprintf("第 %d 轮需求：%s", i, strings.Repeat("详细讨论内容", 60)),
		})
		turns = append(turns, &projection.TurnView{
			ID:        fmt.Sprintf("a%d", i),
			Role:      "assistant",
			ActorName: "Antigravity",
			Status:    "done",
			Content:   fmt.Sprintf("第 %d 轮回复：%s", i, strings.Repeat("实现分析与结论", 60)),
			Tools: []projection.ToolView{
				{ToolCallID: fmt.Sprintf("tc-%d", i), Kind: "edit", Status: "completed", ActionContext: projectedPath(fmt.Sprintf("pkg/mod_%d.go", i), true)},
			},
		})
	}

	packed := formatTurnsBudgeted(turns, 0, len(turns), cwd, "", 3200)
	require.NotEmpty(t, packed)
	// Original goal in head is preserved.
	require.Contains(t, packed, "原始目标：绝对不能破坏兼容性")
	// Tool-only turn with empty Content is preserved.
	require.Contains(t, packed, "edited server.go")
	// Middle turns condensed into index.
	require.Contains(t, packed, "[Earlier Turns Condensed:")
	// Newest tail turn is preserved with its tool trail.
	require.Contains(t, packed, "第 18 轮回复")
	require.Contains(t, packed, "edited pkg/mod_18.go")
	// Overall output stays cleanly bounded around budget.
	require.LessOrEqual(t, utf8.RuneCountInString(packed), 3600)
}

func TestContextHandoff_IgnoresEditTargetSnippetsAndCommandSystemPaths(t *testing.T) {
	// Place boundDir & repoDir under a home-like non-/tmp prefix so external root detection
	// distinguishes real project paths from /tmp and /var/tmp noise.
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	boundDir := filepath.Join(home, "cb-test-bound-ws")
	realFile := filepath.Join(home, "cb-test-real-repo", "en-US.json")

	turns := []*projection.TurnView{
		{
			ID: "a1", Role: "assistant", ActorID: "agy", Status: "done",
			Tools: []projection.ToolView{
				{
					ToolCallID: "tc-edit", Title: "edit_file", Kind: "edit", Status: "completed",
					ActionContext: projectedPath(realFile, true),
				},
				{
					ToolCallID: "tc-cmd", Title: "run_command /usr/bin/systemctl restart && mktemp -d /var/tmp/cb-build-XXXXXX", Kind: "execute", Status: "completed",
					ActionContext: projectedCommand("/usr/bin/systemctl --user restart im-xiaoming.service && ls /var/tmp/cb-build-123", ""),
				},
				{
					ToolCallID: "tc-scratch", Title: "read_file", Kind: "read", Status: "completed",
					ActionContext: projectedPath(filepath.Join(home, ".gemini", "antigravity-cli", "brain", "abc", "scratch", "tmp", "out.log"), false),
				},
			},
		},
	}

	facts := extractThreadFacts(turns, boundDir, "")
	require.Equal(t, []string{realFile}, facts.ModifiedFiles, "edit_file Target snippet must never be treated as a modified file path")
	require.Equal(t, []string{filepath.Join(home, "cb-test-real-repo")}, facts.ExternalRoots, "command /usr/bin, /var/tmp, and .gemini scratch paths must be excluded from external roots")
	require.Len(t, facts.RecentCommands, 1)
}

func TestContextHandoff_LongMessageNoPrematureTruncationAndHeadTailOverflow(t *testing.T) {
	cwd := t.TempDir()
	longBody := "OPENING_GOAL: 必须保持兼容。\n" + strings.Repeat("中间分析背景细节段落。", 460) + "\nCLOSING_REQUIREMENT: 结尾硬约束绝对不能丢失。"
	require.Greater(t, utf8.RuneCountInString(longBody), 5000)

	turns := []*projection.TurnView{
		{
			ID: "u1", Role: "user", Content: longBody,
		},
		{
			ID: "a1", Role: "assistant", ActorName: "Codex", Status: "done",
			Content: "收到，已处理。",
			Tools: []projection.ToolView{
				{ToolCallID: "t1", Kind: "edit", Status: "completed", ActionContext: projectedPath("core.go", true)},
			},
		},
	}

	// Within the 24K fresh budget, a 5000+ rune turn must NOT be truncated at all.
	fullPacked := formatTurnsBudgeted(turns, 0, len(turns), cwd, "", freshHistoryMaxRunes)
	require.Contains(t, fullPacked, "OPENING_GOAL: 必须保持兼容。")
	require.Contains(t, fullPacked, "CLOSING_REQUIREMENT: 结尾硬约束绝对不能丢失。")
	require.NotContains(t, fullPacked, "omitted")
	require.NotContains(t, fullPacked, "truncated")

	// Under a tight budget that forces compression, head+tail keeps BOTH opening and closing constraints
	// while preserving the [Actions: ...] trail intact.
	turnsWithActions := []*projection.TurnView{
		{
			ID: "a-big", Role: "assistant", ActorName: "Codex", Status: "done",
			Content: longBody,
			Tools: []projection.ToolView{
				{ToolCallID: "t-big", Kind: "edit", Status: "completed", ActionContext: projectedPath("keep_me.go", true)},
			},
		},
	}
	tightPacked := formatTurnsBudgeted(turnsWithActions, 0, len(turnsWithActions), cwd, "", 1600)
	require.Contains(t, tightPacked, "OPENING_GOAL: 必须保持兼容。")
	require.Contains(t, tightPacked, "CLOSING_REQUIREMENT: 结尾硬约束绝对不能丢失。")
	require.Contains(t, tightPacked, "edited keep_me.go")
	require.LessOrEqual(t, utf8.RuneCountInString(tightPacked), 1700)
}

func TestContextHandoff_LosslessFileExtractionRecencyOrderPatchAndOmissionNotice(t *testing.T) {
	cwd := t.TempDir()

	// 1. Modify file_00.go first, then 24 other files, then modify file_00.go again at the end.
	var turns []*projection.TurnView
	turns = append(turns, &projection.TurnView{
		ID: "a-init", Role: "assistant", ActorID: "codex", Status: "done",
		Tools: []projection.ToolView{
			{ToolCallID: "t0", Kind: "edit", Status: "completed", ActionContext: projectedPath("file_00.go", true)},
		},
	})
	patchPaths := make([]projection.ToolActionPath, 0, 26)
	for i := 1; i <= 25; i++ {
		patchPaths = append(patchPaths, projection.ToolActionPath{Path: fmt.Sprintf("pkg/file_%02d.go", i), Write: true, Explicit: true})
	}
	patchPaths = append(patchPaths, projection.ToolActionPath{Path: "pkg/file_moved.go", Write: true, Explicit: true})
	turns = append(turns, &projection.TurnView{
		ID: "a-patch", Role: "assistant", ActorID: "codex", Status: "done",
		Tools: []projection.ToolView{
			{ToolCallID: "t-patch", Title: "apply_patch", Kind: "edit", Status: "completed", ActionContext: projectedPaths(patchPaths...)},
		},
	})
	turns = append(turns, &projection.TurnView{
		ID: "a-reedit", Role: "assistant", ActorID: "codex", Status: "done",
		Tools: []projection.ToolView{
			{ToolCallID: "t-reedit", Kind: "edit", Status: "completed", ActionContext: projectedPath("file_00.go", true)},
		},
	})

	facts := extractThreadFacts(turns, cwd, "")
	// All 27 unique files (file_00 + 25 patch files + Move to target) must be extracted with no 16/20 cap.
	require.Len(t, facts.ModifiedFiles, 27)
	// Re-edited file_00.go must be ranked first (most recently modified), never buried by first-seen order.
	require.Equal(t, filepath.Join(cwd, "file_00.go"), facts.ModifiedFiles[0])
	require.Contains(t, facts.ModifiedFiles, filepath.Join(cwd, "pkg", "file_25.go"))
	require.Contains(t, facts.ModifiedFiles, filepath.Join(cwd, "pkg", "file_moved.go"))

	// Workspace anchor renders top 20 and discloses exact omitted count (+7).
	anchor := formatWorkspaceAnchor(workspaceContextInfo{CWD: cwd, IsAdmin: true}, facts)
	require.Contains(t, anchor, "  - file_00.go")
	require.Contains(t, anchor, "+7 earlier modified files omitted")

	// Delta handoff warning raises cap to 50 and discloses omitted count when >50 files changed.
	var manyTurns []*projection.TurnView
	manyTurns = append(manyTurns, &projection.TurnView{ID: "a-prev", Role: "assistant", ActorID: "agy", Status: "done", Content: "prev"})
	var bigTools []projection.ToolView
	for i := 1; i <= 55; i++ {
		bigTools = append(bigTools, projection.ToolView{
			ToolCallID: fmt.Sprintf("m-%d", i), Kind: "edit", Status: "completed",
			ActionContext: projectedPath(fmt.Sprintf("many/f_%02d.go", i), true),
		})
	}
	// Re-edit f_01.go last so it must surface at the very top of the stale-file alert.
	bigTools = append(bigTools, projection.ToolView{
		ToolCallID: "m-re", Kind: "edit", Status: "completed",
		ActionContext: projectedPath("many/f_01.go", true),
	})
	manyTurns = append(manyTurns, &projection.TurnView{ID: "a-many", Role: "assistant", ActorID: "codex", Status: "done", Content: "bulk edit", Tools: bigTools})
	tl := promptTimeline{allPrior: manyTurns, beforeUser: manyTurns}
	delta := buildDeltaHandoffForActor(tl, "agy", cwd, "")
	require.Contains(t, delta, "[Files Modified Since Your Last Reply — Re-read before editing]")
	require.Contains(t, delta, "- many/f_01.go")
	require.Contains(t, delta, "+5 earlier modified files omitted")
}

func TestContextHandoff_PeerReplyEditsTriggerDeltaFileWarningWithoutDuplicatingUserTurn(t *testing.T) {
	cwd := t.TempDir()
	turns := []*projection.TurnView{
		{ID: "u1", Role: "user", Content: "初始问题"},
		{ID: "a1", Role: "assistant", ActorID: "agy", ActorName: "Antigravity", Status: "done", Content: "初始回答"},
		{ID: "u2", Role: "user", Content: "@codex @antigravity 一起修 bug"},
		{
			ID: "a2-codex", Role: "assistant", ActorID: "codex", ActorName: "Codex", Status: "done",
			Content: "我先改了 core.go",
			Tools: []projection.ToolView{
				{ToolCallID: "t-edit", Kind: "edit", Status: "completed", ActionContext: projectedPath("core.go", true)},
			},
		},
		{ID: "a2-agy", Role: "assistant", ActorID: "agy", ActorName: "Antigravity", Status: "streaming"},
	}

	tl := splitTimelineAroundCurrentTurn(turns, "u2", "a2-agy", "@codex @antigravity 一起修 bug")
	require.Len(t, tl.beforeUser, 2)
	require.Len(t, tl.peerReplies, 1)
	require.Equal(t, "a2-codex", tl.peerReplies[0].ID)

	delta := buildDeltaHandoffForActor(tl, "agy", cwd, "")
	require.Contains(t, delta, "[Files Modified Since Your Last Reply — Re-read before editing]")
	require.Contains(t, delta, "- core.go")
	require.NotContains(t, delta, "@codex @antigravity 一起修 bug")
}

func TestMatchMentionedAgents_UnifiedSyntaxMatrix(t *testing.T) {
	candidates := []*store.AgentRecord{
		{ID: "codex", Name: "Codex"},
		{ID: "codex-2c5ac53a", Name: "Codex qq"},
		{ID: "antigravity", Name: "Antigravity"},
	}
	idsOf := func(matched []*store.AgentRecord) []string {
		out := make([]string, len(matched))
		for i, ag := range matched {
			out[i] = ag.ID
		}
		return out
	}

	cases := []struct {
		name string
		text string
		want []string
	}{
		{"plain_space", "@codex @antigravity 看看", []string{"codex", "antigravity"}},
		{"cn_comma_prefix", "你好，@codex", []string{"codex"}},
		{"cn_char_prefix", "请@codex看看", []string{"codex"}},
		{"cn_comma_pair", "@codex，@antigravity", []string{"codex", "antigravity"}},
		{"cn_dunhao_pair", "@codex、@antigravity 一起查", []string{"codex", "antigravity"}},
		{"cn_suffix_no_space", "@codex帮我改一下", []string{"codex"}},
		{"fullwidth_at", "＠codex 帮我看", []string{"codex"}},
		{"longest_prefix_id", "@codex-2c5ac53a @antigravity", []string{"codex-2c5ac53a", "antigravity"}},
		{"exact_id_beats_multiword_display_name", "@codex qq 登录是什么问题", []string{"codex"}},
		{"sentence_period", "Ask @codex. Thanks!", []string{"codex"}},
		{"parens_wrapped", "（@codex）和(@antigravity)", []string{"codex", "antigravity"}},
		{"email_blocked", "user@codex.dev 和 a.b@codex", []string{}},
		{"domain_suffix_blocked", "@codex.dev 和 @codex-unknown", []string{}},
		{"double_at_blocked", "@@codex", []string{}},
		{"code_blocks_blocked", "```\n@codex\n```\n以及 `@antigravity`", []string{}},
		{"unclosed_code_fence_blocked", "看这段报错：\n```ts\n@codex\n@antigravity", []string{}},
		{"mention_before_unclosed_fence_kept", "@antigravity 看下：\n```ts\n@codex", []string{"antigravity"}},
		{"unclosed_backtick_does_not_swallow", "typo ` here then @codex", []string{"codex"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, idsOf(matchMentionedAgents(tc.text, candidates)))
		})
	}

	// When no exact "codex" agent ID exists, typing a multi-word display name still matches.
	onlySpaced := []*store.AgentRecord{
		{ID: "codex-2c5ac53a", Name: "Codex qq"},
		{ID: "antigravity", Name: "Antigravity"},
	}
	require.Equal(t, []string{"codex-2c5ac53a"}, idsOf(matchMentionedAgents("@Codex qq 帮我评审", onlySpaced)))
}

func TestContextHandoff_WorkspaceSwitchPreservesHistoricalWorkspacePaths(t *testing.T) {
	base := t.TempDir()
	oldWS := filepath.Join(base, "repo-old")
	newWS := filepath.Join(base, "repo-new")
	require.NoError(t, os.MkdirAll(oldWS, 0o755))
	require.NoError(t, os.MkdirAll(newWS, 0o755))

	turns := []*projection.TurnView{
		{
			ID: "a-old", WorkspaceID: "ws-old", Role: "assistant", ActorID: "codex", ActorName: "Codex", Status: "done",
			Content: "改了旧仓库文件",
			Tools: []projection.ToolView{
				{ToolCallID: "t1", Kind: "edit", Status: "completed", ActionContext: projectedPath("pkg/auth.go", true)},
				{ToolCallID: "t2", Kind: "read", Status: "completed", ActionContext: projectedPath("README.md", false)},
			},
			Snapshot: &projection.SnapshotView{
				WorkspaceID:  "ws-old",
				ChangedFiles: []string{"main.go"},
			},
		},
		{
			ID: "a-deleted-ws", WorkspaceID: "ws-deleted", Role: "assistant", ActorID: "codex", ActorName: "Codex", Status: "done",
			Content: "旧删除工作区",
			Snapshot: &projection.SnapshotView{
				WorkspaceID:  "ws-deleted",
				ChangedFiles: []string{"ghost.go"},
			},
		},
		{
			ID: "a-new", WorkspaceID: "ws-new", Role: "assistant", ActorID: "codex", ActorName: "Codex", Status: "done",
			Content: "改了新仓库文件",
			Snapshot: &projection.SnapshotView{
				WorkspaceID:  "ws-new",
				ChangedFiles: []string{"server.go"},
			},
		},
	}

	wsIndex := workspacePathIndex{
		currentWSID: "ws-new",
		currentCWD:  newWS,
		byID: map[string]string{
			"ws-old": oldWS,
			"ws-new": newWS,
		},
	}

	facts := extractThreadFactsInContext(turns, wsIndex, "", true)
	require.Contains(t, facts.ModifiedFiles, filepath.Join(oldWS, "main.go"))
	require.Contains(t, facts.ModifiedFiles, filepath.Join(oldWS, "pkg", "auth.go"))
	require.Contains(t, facts.ModifiedFiles, filepath.Join(newWS, "server.go"))
	require.Contains(t, facts.ReadFiles, filepath.Join(oldWS, "README.md"))
	// Must NEVER misresolve old-workspace or deleted-workspace relative paths into newWS.
	require.NotContains(t, facts.ModifiedFiles, filepath.Join(newWS, "main.go"))
	require.NotContains(t, facts.ModifiedFiles, filepath.Join(newWS, "pkg", "auth.go"))
	require.NotContains(t, facts.ModifiedFiles, filepath.Join(newWS, "ghost.go"))
	// Switching workspaces must not mislabel oldWS as an active external root of newWS.
	require.Empty(t, facts.ExternalRoots)

	anchor := formatWorkspaceAnchor(workspaceContextInfo{WorkspaceName: "New", CWD: newWS, IsAdmin: true}, facts)
	require.Contains(t, anchor, "  - "+filepath.Join(oldWS, "main.go"))
	require.Contains(t, anchor, "  - server.go")
	require.NotContains(t, anchor, "  - main.go\n")

	hist := formatTurnsBudgetedInContext(turns, 0, len(turns), wsIndex, "", freshHistoryMaxRunes)
	require.Contains(t, hist, filepath.Join(oldWS, "main.go"))
	require.Contains(t, hist, "edited server.go")
}

func TestContextHandoff_ToolOutcomeDistinguishesSucceededFailedAndAttempted(t *testing.T) {
	cwd := t.TempDir()
	extDir := filepath.Join(t.TempDir(), "nonexistent-proj")
	turns := []*projection.TurnView{
		{
			ID: "a1", Role: "assistant", ActorID: "codex", ActorName: "Codex", Status: "done",
			Content: "尝试修改",
			Tools: []projection.ToolView{
				{ToolCallID: "t-fail", Title: "edit_file", Kind: "edit", Status: "failed", ActionContext: projectedPath("broken.go", true)},
				{ToolCallID: "t-denied", Title: "edit_file", Kind: "edit", Status: "denied", ActionContext: projectedPath("denied.go", true)},
				{ToolCallID: "t-pend", Title: "edit_file", Kind: "edit", Status: "in_progress", ActionContext: projectedPath("unconfirmed.go", true)},
				{ToolCallID: "t-pend-snap", Title: "edit_file", Kind: "edit", Status: "in_progress", ActionContext: projectedPath("confirmed_by_snap.go", true)},
				{ToolCallID: "t-fail-read", Title: "read_file", Kind: "read", Status: "failed", ActionContext: projectedPath(filepath.Join(extDir, "missing.go"), false)},
				{ToolCallID: "t-ok", Title: "edit_file", Kind: "edit", Status: "completed", ActionContext: projectedPath("ok.go", true)},
			},
			Snapshot: &projection.SnapshotView{
				ChangedFiles: []string{"confirmed_by_snap.go"},
			},
		},
	}

	facts := extractThreadFacts(turns, cwd, "")
	require.ElementsMatch(t, []string{
		filepath.Join(cwd, "ok.go"),
		filepath.Join(cwd, "confirmed_by_snap.go"),
	}, facts.ModifiedFiles)
	require.ElementsMatch(t, []string{
		filepath.Join(cwd, "broken.go"),
		filepath.Join(cwd, "denied.go"),
	}, facts.FailedWriteFiles)
	require.Equal(t, []string{filepath.Join(cwd, "unconfirmed.go")}, facts.AttemptedWriteFiles)
	require.Empty(t, facts.ReadFiles, "failed read must not enter ReadFiles")
	require.Empty(t, facts.ExternalRoots, "failed tool must not enter ExternalRoots")

	anchor := formatWorkspaceAnchor(workspaceContextInfo{CWD: cwd, IsAdmin: true}, facts)
	require.Contains(t, anchor, "Failed edit attempts")
	require.Contains(t, anchor, "broken.go")
	require.Contains(t, anchor, "Unconfirmed edit attempts")
	require.Contains(t, anchor, "unconfirmed.go")

	actions := summarizeTurnActionsInContext(turns[0], workspacePathIndex{currentCWD: cwd}, "")
	require.Contains(t, actions, "edited confirmed_by_snap.go, ok.go")
	require.Contains(t, actions, "edit failed ")
	require.Contains(t, actions, "broken.go")
	require.Contains(t, actions, "edit unconfirmed unconfirmed.go")

	// Retry succeeding later clears the file from FailedWriteFiles.
	turns = append(turns, &projection.TurnView{
		ID: "a2", Role: "assistant", ActorID: "codex", Status: "done",
		Tools: []projection.ToolView{
			{ToolCallID: "t-retry", Title: "edit_file", Kind: "edit", Status: "completed", ActionContext: projectedPath("broken.go", true)},
		},
	})
	factsAfterRetry := extractThreadFacts(turns, cwd, "")
	require.Contains(t, factsAfterRetry.ModifiedFiles, filepath.Join(cwd, "broken.go"))
	require.NotContains(t, factsAfterRetry.FailedWriteFiles, filepath.Join(cwd, "broken.go"))
}

func TestContextHandoff_ExactBudgetBoundaryNeverTriggersCompression(t *testing.T) {
	cwd := t.TempDir()
	// Construct two turns whose joined formatted string is EXACTLY 24000 runes (freshHistoryMaxRunes).
	// Format: "User: " (6) + body1 + "\n\n" (2) + "Assistant (Codex): " (19) + body2 = 24000
	// => len(body1) + len(body2) = 24000 - 27 = 23973.
	body1 := strings.Repeat("甲", 12000)
	body2 := strings.Repeat("乙", 11973)
	turns := []*projection.TurnView{
		{ID: "u1", Role: "user", Content: body1},
		{ID: "a1", Role: "assistant", ActorName: "Codex", Status: "done", Content: body2},
	}

	packed := formatTurnsBudgeted(turns, 0, len(turns), cwd, "", freshHistoryMaxRunes)
	require.Equal(t, freshHistoryMaxRunes, utf8.RuneCountInString(packed))
	require.NotContains(t, packed, "omitted")
	require.NotContains(t, packed, "Condensed")
}

// [K-11]: Recipient-aware formatting in group threads strips private notes from
// non-target agents across both full turns and condensed index lines, while direct
// threads keep tag-discussing prose verbatim.
func TestContextHandoff_RecipientAwareGroupPrivateNotes(t *testing.T) {
	cwd := t.TempDir()
	wsIndex := workspacePathIndex{currentCWD: cwd}

	hostTurn := &projection.TurnView{
		ID: "a-host", Role: "assistant", ActorID: "host", ActorName: "Host", Status: "done",
		Content: `<im-xiaoming-mention targets="c" private>SECRET_HEAD_FOR_C</im-xiaoming-mention>` +
			`<im-xiaoming-mention targets="b,c">PUBLIC_TASK_BODY</im-xiaoming-mention>` +
			`<im-xiaoming-group-end/>`,
	}

	// Non-target B never sees SECRET_HEAD_FOR_C.
	forB := formatTurnsBudgetedForRecipientInContext([]*projection.TurnView{hostTurn}, 0, 1, wsIndex, "", freshHistoryMaxRunes, turnRecipient{
		groupThread: true, recipientID: "b", recipientName: "MemberB",
	})
	require.Contains(t, forB, "PUBLIC_TASK_BODY")
	require.NotContains(t, forB, "SECRET_HEAD_FOR_C")
	require.NotContains(t, forB, "<im-xiaoming-mention")
	require.NotContains(t, forB, "<im-xiaoming-group-end")

	// Intended target C receives both public text and its private note.
	forC := formatTurnsBudgetedForRecipientInContext([]*projection.TurnView{hostTurn}, 0, 1, wsIndex, "", freshHistoryMaxRunes, turnRecipient{
		groupThread: true, recipientID: "c", recipientName: "MemberC",
	})
	require.Contains(t, forC, "PUBLIC_TASK_BODY")
	require.Contains(t, forC, "SECRET_HEAD_FOR_C")

	// Condensed middle index under a tight budget also never leaks SECRET_HEAD_FOR_C to B.
	var longTurns []*projection.TurnView
	for i := 0; i < 6; i++ {
		longTurns = append(longTurns, &projection.TurnView{
			ID: fmt.Sprintf("u-%d", i), Role: "user", Content: fmt.Sprintf("第 %d 轮 %s", i, strings.Repeat("填充文本", 120)),
		})
		if i == 3 {
			longTurns = append(longTurns, hostTurn)
		} else {
			longTurns = append(longTurns, &projection.TurnView{
				ID: fmt.Sprintf("a-%d", i), Role: "assistant", ActorID: "host", ActorName: "Host", Status: "done",
				Content: fmt.Sprintf("第 %d 回复 %s", i, strings.Repeat("详细分析", 120)),
			})
		}
	}
	condensedForB := formatTurnsBudgetedForRecipientInContext(longTurns, 0, len(longTurns), wsIndex, "", 1600, turnRecipient{
		groupThread: true, recipientID: "b", recipientName: "MemberB",
	})
	require.Contains(t, condensedForB, "[Earlier Turns Condensed:")
	require.NotContains(t, condensedForB, "SECRET_HEAD_FOR_C")

	// Direct (non-group) threads must keep mention-syntax prose intact.
	directTurn := &projection.TurnView{
		ID: "a-direct", Role: "assistant", ActorID: "codex", ActorName: "Codex", Status: "done",
		Content: "示例语法：<im-xiaoming-mention targets=\"c\" private>demo</im-xiaoming-mention>",
	}
	directOut := formatTurnsBudgetedForRecipientInContext([]*projection.TurnView{directTurn}, 0, 1, wsIndex, "", freshHistoryMaxRunes, turnRecipient{
		groupThread: false, recipientID: "b", recipientName: "MemberB",
	})
	require.Contains(t, directOut, `<im-xiaoming-mention targets="c" private>demo</im-xiaoming-mention>`)
}

func TestContextHandoff_PagedHistoryMatchesCompleteTranscript(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	var batch []journal.BatchEvent
	add := func(kind journal.EventKind, id string, data any) {
		batch = append(batch, journal.BatchEvent{Kind: kind, ThreadID: "thread", WorkspaceID: "ws", TurnID: id, Payload: data})
	}
	add(journal.EventThreadCreated, "", projection.ThreadView{ID: "thread", WorkspaceID: "ws"})
	for n := 0; n < 110; n++ {
		id := fmt.Sprint(n)
		add(journal.EventTurnUserMessage, "q"+id, projection.UserMessage{Content: "question " + id})
		add(journal.EventTurnStarted, id, nil)
		add(journal.EventTurnTextDelta, id, map[string]string{"text": "answer " + id + "\n" + strings.Repeat("文", n%8*987)})
		add(journal.EventTurnThoughtDelta, id, map[string]string{"text": "never in history"})
		add(journal.EventTurnTextDelta, id, map[string]string{"text": "conclusion " + id})
		add(journal.EventTurnCompleted, id, nil)
	}
	_, err := j.AppendBatchForUser(1, batch)
	require.NoError(t, err)
	state, err := p.StateFor(1)
	require.NoError(t, err)
	all, err := state.ReadTimeline(t.Context(), "thread", projection.TimelineOptions{})
	require.NoError(t, err)
	var entries []formattedTurn
	size := 0
	for _, turn := range all.Turns {
		entry, ok := buildFormattedTurnInContext(turn, workspacePathIndex{}, "", turnRecipient{})
		require.True(t, ok)
		entries = append(entries, entry)
		size += entry.fullRunes
	}
	size += 2 * (len(entries) - 1)
	h := promptHistory{page: state.ThreadSnapshot("thread")}
	for _, budget := range []int{peerRepliesMaxRunes, deltaHistoryMaxRunes, freshHistoryMaxRunes, size} {
		got, err := h.format(t.Context(), h.page.Turns, budget)
		require.NoError(t, err)
		require.NotContains(t, got, "never in history")
		require.Equal(t, packHistory(entries, size, budget), got)
	}
}
