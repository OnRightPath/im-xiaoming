package actor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

func TestExtractAgentHandoffTargets(t *testing.T) {
	candidates := []*store.AgentRecord{
		{ID: "antigravity", Name: "Antigravity"},
		{ID: "codex", Name: "Codex"},
		{ID: "codex-2c5ac53a", Name: "Codex qq"},
		{ID: "kimi", Name: "Kimi"},
	}
	idsOf := func(list []*store.AgentRecord) []string {
		out := make([]string, len(list))
		for i, ag := range list {
			out[i] = ag.ID
		}
		return out
	}

	cases := []struct {
		name   string
		selfID string
		reply  string
		want   []string
	}{
		{
			name:   "dedicated_handoff_line_at_end",
			selfID: "antigravity",
			reply:  "改动已完成并通过单测。\n\n@codex-2c5ac53a 请审查这版改动是否有边界问题。",
			want:   []string{"codex-2c5ac53a"},
		},
		{
			name:   "first_line_handoff",
			selfID: "codex",
			reply:  "@antigravity 发现 1 处边界问题，请修复后再交我复核。",
			want:   []string{"antigravity"},
		},
		{
			name:   "fullwidth_at_and_slight_indent",
			selfID: "antigravity",
			reply:  "  ＠codex 请帮我看下这段逻辑",
			want:   []string{"codex"},
		},
		{
			name:   "chained_targets_on_same_line_space_and_cn_comma",
			selfID: "antigravity",
			reply:  "@codex，@kimi 请分别从后端和前端角度审查",
			want:   []string{"codex", "kimi"},
		},
		{
			name:   "multiple_handoff_lines_deduped_in_order",
			selfID: "antigravity",
			reply:  "@codex 审查后端\n\n@kimi 审查前端\n@codex 补充压力测试",
			want:   []string{"codex", "kimi"},
		},
		{
			name:   "stops_after_leading_target_so_mid_sentence_mention_ignored",
			selfID: "antigravity",
			reply:  "@codex 请复核刚才 @kimi 修改的文件",
			want:   []string{"codex"},
		},
		{
			name:   "mid_sentence_mention_never_triggers",
			selfID: "codex",
			reply:  "复核通过，刚才 @antigravity 的修复已验收完成，如后续有需要你可以再 @kimi。",
			want:   []string{},
		},
		{
			name:   "self_mention_never_triggers",
			selfID: "antigravity",
			reply:  "@antigravity 自己复查完毕，工作已完成。",
			want:   []string{},
		},
		{
			name:   "blockquote_ignored",
			selfID: "antigravity",
			reply:  "> @codex 请检查\n\n已经全部处理完毕。",
			want:   []string{},
		},
		{
			name:   "closed_and_unclosed_fences_ignored",
			selfID: "antigravity",
			reply:  "```md\n@codex 示例代码\n```\n\n~~~txt\n@kimi 示例\n~~~\n\n```ts\n@codex 未闭合围栏",
			want:   []string{},
		},
		{
			name:   "inline_triple_backtick_line_does_not_swallow_real_handoff",
			selfID: "antigravity",
			reply:  "```inline```\n@codex 请审查最终改动",
			want:   []string{"codex"},
		},
		{
			name:   "indented_code_block_and_inline_code_line_ignored",
			selfID: "antigravity",
			reply:  "    @codex 缩进代码块\n\t@kimi tab 代码块\n`@codex` 这是行内代码",
			want:   []string{},
		},
		{
			name:   "display_name_not_matched_only_exact_agent_id",
			selfID: "antigravity",
			reply:  "@Codex qq 请帮我审查",
			want:   []string{"codex"}, // exact ID "codex" matches, NEVER hijacked by "Codex qq"
		},
		{
			name:   "unknown_prefix_and_domain_ignored",
			selfID: "antigravity",
			reply:  "@codex-unknown 请看\n@codex.dev 域名不是点名",
			want:   []string{},
		},
		{
			name:   "colon_after_id_allowed",
			selfID: "antigravity",
			reply:  "@codex: 请审查 foo.go",
			want:   []string{"codex"},
		},
		{
			name:   "request_starting_with_scoped_package_kept",
			selfID: "antigravity",
			reply:  "@codex @types/node 类型冲突请修复",
			want:   []string{"codex"},
		},
		{
			name:   "peer_followed_by_self_and_request_routes_to_peer",
			selfID: "antigravity",
			reply:  "@codex @antigravity 请一起复核",
			want:   []string{"codex"},
		},
		{
			name:   "slash_chained_peers_supported",
			selfID: "antigravity",
			reply:  "@codex/@kimi 请分别检查",
			want:   []string{"codex", "kimi"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, idsOf(extractAgentHandoffTargets(tc.reply, tc.selfID, candidates)))
		})
	}

	// Display name without matching exact ID must not trigger agent-to-agent relay.
	onlySpaced := []*store.AgentRecord{
		{ID: "antigravity", Name: "Antigravity"},
		{ID: "codex-2c5ac53a", Name: "Codex qq"},
	}
	require.Empty(t, extractAgentHandoffTargets("@Codex qq 请审查", "antigravity", onlySpaced))
}

func TestAgentCollaborationGuideAndHandoffBlock(t *testing.T) {
	solo := []*store.AgentRecord{{ID: "antigravity", Name: "Antigravity"}}
	require.Empty(t, formatAgentCollaborationGuide("antigravity", solo), "single-agent workspace must incur zero prompt overhead")

	peers := []*store.AgentRecord{
		{ID: "antigravity", Name: "Antigravity", Specialty: "架构"},
		{ID: "codex-d4c750f2", Name: "Codex gmail", Specialty: "代码审查"},
	}
	guide := formatAgentCollaborationGuide("antigravity", peers)
	require.Contains(t, guide, "`@codex-d4c750f2` (Codex gmail — 代码审查)")
	require.NotContains(t, guide, "`@antigravity`")

	midHop := formatRelayHandoffBlock(&relayTurnContext{
		fromAgentID: "codex-d4c750f2", fromAgentName: "Codex gmail", hop: 2, maxHops: 8,
	})
	require.Contains(t, midHop, "Hop 2/8")
	require.Contains(t, midHop, "@codex-d4c750f2 (Codex gmail)")

	sameNameHop := formatRelayHandoffBlock(&relayTurnContext{
		fromAgentID: "antigravity", fromAgentName: "Antigravity", hop: 1, maxHops: 8,
	})
	require.Contains(t, sameNameHop, "[Handoff From @antigravity — Hop 1/8]")

	finalHop := formatRelayHandoffBlock(&relayTurnContext{
		fromAgentID: "codex", fromAgentName: "Codex", hop: 8, maxHops: 8,
	})
	require.Contains(t, finalHop, "Final Autonomous Hop 8/8")
	require.Contains(t, finalHop, "will not auto-run")
}

type relayProbe struct {
	Transport
	run func(RunRequest) (*RunResult, error)
}

func (p relayProbe) RunTurn(_ context.Context, req RunRequest) (*RunResult, error) {
	return p.run(req)
}

func TestRelayDispatchBoundaries(t *testing.T) {
	const legacy = "<im-xiaoming-mention targets=\"b,c\">review</im-xiaoming-mention>"
	const legacyEnd = "<im-xiaoming-mention targets=\"b\">review</im-xiaoming-mention><im-xiaoming-group-end/>"
	for _, test := range []struct {
		name, first, want                        string
		prompt, stop, askBy, wantStatus          string
		disablePending, disableDuringA, priorAsk bool
		limit                                    int
	}{
		{name: "paused", first: "@b review", stop: "paused", wantStatus: "paused", want: "a"},
		{name: "refusal", first: "@b review", stop: "refusal", wantStatus: "blocked", want: "a"},
		{name: "token_limit", first: "@b review", stop: "max_tokens", wantStatus: "limited", want: "a"},
		{name: "cancelled", first: "@b review", stop: "cancelled", wantStatus: "cancelled", want: "a"},
		{name: "command", prompt: "/review @b", first: "@c result", want: "a"},
		{name: "group_command", prompt: "/review @b", first: "@c result", want: "a"},
		{name: "ask_before_explicit_peer", prompt: "@a @b start", first: "@c review", askBy: "a", want: "a"},
		{name: "disabled_while_pending", first: "@b @c review", disablePending: true, want: "ab"},
		{name: "pending_disabled_does_not_displace_next_peer", first: "@b @c @d review", disablePending: true, limit: 2, want: "abd"},
		{name: "disabled_first_in_list_keeps_second_peer", first: "@b @c review", disableDuringA: true, limit: 1, want: "ac"},
		{name: "disabled_during_turn_does_not_burn_hop", first: "@b review backend\n@c review frontend", disableDuringA: true, limit: 1, want: "ac"},
		{name: "host_ask", first: legacy, askBy: "b", want: "ab"},
		{name: "host_hop_limit", first: legacy, limit: 1, want: "ab"},
		{name: "host_normal", first: legacy, want: "abc"},
		{name: "host_group_end_stops", first: legacyEnd, want: "a"},
		{name: "peer_ask_same_tool_id", first: "@b review", askBy: "b", priorAsk: true, want: "ab"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.prompt == "" {
				test.prompt = "start"
			}
			if test.stop == "" {
				test.stop = "end_turn"
			}
			dir := t.TempDir()
			ctrl, err := store.NewControlStore(dir)
			require.NoError(t, err)
			defer ctrl.Close()
			ids := []string{"a", "b", "c", "d"}
			for _, id := range ids {
				require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: id, Name: id, Backend: "acp", Command: "/bin/true", Enabled: true}))
			}
			j := journal.NewEngine(dir)
			defer j.Close()
			proj := projection.NewEngine(j)
			defer proj.Close()
			gate := policy.NewGate(proj)
			ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
			tc := &tenant.Context{UserID: 1, Username: "user", Role: tenant.RoleUser, WorkspaceRoot: dir}
			th := projection.ThreadView{ID: "thread", WorkspaceID: "ws", Title: "Review", AgentID: "a", Kind: "direct"}
			if test.first == legacy || test.first == legacyEnd {
				th.Kind, th.GroupMode, th.GroupHostID, th.GroupMembers = "group", "host", "a", ids
			}
			if test.name == "group_command" {
				th.Kind, th.GroupMode, th.GroupHostID, th.GroupMembers = "group", "free", "a", ids
			}
			_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": dir})
			require.NoError(t, err)
			_, err = j.Append(tc, journal.EventThreadCreated, "ws", th.ID, "", "sys", th)
			require.NoError(t, err)
			if test.priorAsk {
				_, err = j.Append(tc, journal.EventTurnStarted, "ws", th.ID, "old", "a", map[string]string{"actorName": "a"})
				require.NoError(t, err)
				_, err = j.Append(tc, journal.EventTurnToolEvent, "ws", th.ID, "old", "a", map[string]any{"toolCallId": "q1", "title": "ask_question", "kind": "ask"})
				require.NoError(t, err)
				_, err = j.Append(tc, journal.EventTurnCompleted, "ws", th.ID, "old", "a", map[string]any{})
				require.NoError(t, err)
			}
			_, err = j.Append(tc, journal.EventTurnUserMessage, "ws", th.ID, "user", tc.Username, map[string]string{"content": test.prompt})
			require.NoError(t, err)
			calls := ""
			tr := relayProbe{run: func(req RunRequest) (*RunResult, error) {
				id := req.Agent.ID
				calls += id
				text, stop := "done", "end_turn"
				if id == "a" {
					text, stop = test.first, test.stop
					if test.disableDuringA {
						require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "b", Name: "b", Enabled: false}))
					}
				}
				if id == "d" && test.disablePending {
					require.Contains(t, req.Prompt, "Final Autonomous Hop 2/2")
				}
				if id == "b" && test.disablePending {
					require.NoError(t, ctrl.UpsertAgent(&store.AgentRecord{ID: "c", Name: "c", Enabled: false}))
				}
				if id == test.askBy {
					req.OnEvent(StreamEvent{Type: "tool_call", Data: map[string]any{
						"toolCallId": "q1", "title": "ask_question", "kind": "ask", "status": "completed",
						"rawInput": map[string]any{"questions": []any{map[string]any{"question": "Proceed?", "options": []any{"Yes", "No"}}}},
					}})
					text = "@c review"
				}
				req.OnEvent(StreamEvent{Type: "text_delta", Data: map[string]string{"text": text}})
				return &RunResult{StopReason: stop, InputTokens: 120, OutputTokens: 45}, nil
			}}
			rt := NewRuntime(j, proj, ws, gate, ctrl, tr)
			defer rt.Close()
			if test.limit > 0 {
				rt.maxRelayHops = test.limit
			}
			rt.runThreadPrompt(context.Background(), tc, th.ID, projection.QueueItem{IsolatedTargets: []string{}, ID: "user", Content: test.prompt})
			require.Equal(t, test.want, calls)

			// Non-successful stops still record usage transactionally on live and replay.
			if test.wantStatus != "" {
				st, err := proj.StateFor(tc.UserID)
				require.NoError(t, err)
				thView, ok := st.GetThread(th.ID)
				require.True(t, ok)
				require.Equal(t, test.wantStatus, thView.LastCompletedStatus)
				turns, _ := st.ThreadTimeline(th.ID)
				require.Len(t, turns, 2)
				require.Equal(t, test.wantStatus, turns[1].Status)
				require.EqualValues(t, 120, turns[1].InputTokens)
				require.EqualValues(t, 45, turns[1].OutputTokens)
				require.EqualValues(t, 1, st.UsageSummary().TurnsTotal)
				require.EqualValues(t, 165, st.UsageSummary().TokensTotal)

				pReplay := projection.NewEngine(j)
				defer pReplay.Close()
				stReplay, err := pReplay.StateFor(tc.UserID)
				require.NoError(t, err)
				thReplay, ok := stReplay.GetThread(th.ID)
				require.True(t, ok)
				require.Equal(t, test.wantStatus, thReplay.LastCompletedStatus)
				replayTurns, _ := stReplay.ThreadTimeline(th.ID)
				require.Len(t, replayTurns, 2)
				require.Equal(t, test.wantStatus, replayTurns[1].Status)
				require.EqualValues(t, 1, stReplay.UsageSummary().TurnsTotal)
			}
		})
	}
}

func TestHandoffIgnoresNonRequests(t *testing.T) {
	peers := []*store.AgentRecord{{ID: "codex"}, {ID: "kimi"}}
	for _, s := range []string{"@codex", "@codex @kimi", "@codex @a", "@codex @unknown", "@codex/pkg install", "@codex/@unknown 请看", " \t@codex example", "@codex()", "@codex："} {
		require.Empty(t, extractAgentHandoffTargets(s, "a", peers), s)
	}
}

// [K-11]: Private group-routing notes addressed to C must NEVER leak into B's or D's
// Prompt or FreshSessionPrompt (including during session reconstruction and resumed deltas),
// while still being delivered to intended recipient C.
func TestGroupRouting_PrivateNotesNeverLeakToNonTargetAgents(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	for _, ag := range []*store.AgentRecord{
		{ID: "a", Name: "HostA", Backend: "acp", Command: "/bin/true", Enabled: true},
		{ID: "b", Name: "MemberB", Backend: "acp", Command: "/bin/true", Enabled: true},
		{ID: "c", Name: "MemberC", Backend: "acp", Command: "/bin/true", Enabled: true},
		{ID: "d", Name: "MemberD", Backend: "acp", Command: "/bin/true", Enabled: true},
	} {
		require.NoError(t, ctrl.UpsertAgent(ag))
	}

	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	gate := policy.NewGate(proj)
	ws := workspace.NewManager(gate, sandbox.NewEngine(sandbox.ModeDisabled, true))
	tc := &tenant.Context{UserID: 1, Username: "user", Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "W", "path": dir})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventThreadCreated, "ws", "grp-sec", "", "sys", projection.ThreadView{
		ID: "grp-sec", WorkspaceID: "ws", Title: "Group Privacy", Kind: "group",
		GroupMode: "host", GroupHostID: "a", GroupMembers: []string{"a", "b", "c", "d"},
	})
	require.NoError(t, err)

	const (
		publicSentinel  = "PUBLIC_DIRECTIVE_FOR_BC"
		privateForC     = "SECRET_PRIVATE_NOTE_FOR_C_ONLY"
		unclosedPrivate = "UNCLOSED_TRUNCATED_SECRET_TAIL"
	)

	var seen []RunRequest
	tr := relayProbe{run: func(req RunRequest) (*RunResult, error) {
		preview := req
		if _, err := preview.SelectSessionPrompt(context.Background(), true); err != nil {
			return nil, err
		}
		req.FreshSessionPrompt = preview.Prompt
		seen = append(seen, req)
		reply := "done from " + req.Agent.ID
		if req.Agent.ID == "a" && len(seen) == 1 {
			reply = "共享背景。\n" +
				`<im-xiaoming-mention targets="b,c">` + publicSentinel + `</im-xiaoming-mention>` + "\n" +
				`<im-xiaoming-mention targets="c" private>` + privateForC + `</im-xiaoming-mention>` + "\n" +
				`<im-xiaoming-mention targets="c" private>` + unclosedPrivate
		}
		req.OnEvent(StreamEvent{Type: "text_delta", Data: map[string]string{"text": reply}})
		return &RunResult{ACPSessionID: "sid-" + req.Agent.ID, StopReason: "end_turn"}, nil
	}}
	rt := NewRuntime(j, proj, ws, gate, ctrl, tr)
	defer rt.Close()

	// Round 1: Host A dispatches B and C with a private note only for C.
	_, err = j.Append(tc, journal.EventTurnUserMessage, "ws", "grp-sec", "u1", tc.Username, map[string]string{"content": "开始评审"})
	require.NoError(t, err)
	rt.runThreadPrompt(context.Background(), tc, "grp-sec", projection.QueueItem{IsolatedTargets: []string{}, ID: "u1", Content: "开始评审"})
	require.Len(t, seen, 3) // a, b, c

	reqB := seen[1]
	require.Equal(t, "b", reqB.Agent.ID)
	require.Contains(t, reqB.Prompt, publicSentinel)
	require.Contains(t, reqB.FreshSessionPrompt, publicSentinel)
	require.NotContains(t, reqB.Prompt, privateForC)
	require.NotContains(t, reqB.FreshSessionPrompt, privateForC)
	require.NotContains(t, reqB.Prompt, unclosedPrivate)
	require.NotContains(t, reqB.FreshSessionPrompt, unclosedPrivate)
	require.NotContains(t, reqB.Prompt, "<im-xiaoming-mention")
	require.NotContains(t, reqB.FreshSessionPrompt, "<im-xiaoming-mention")

	reqC := seen[2]
	require.Equal(t, "c", reqC.Agent.ID)
	require.Contains(t, reqC.Prompt, publicSentinel)
	require.Contains(t, reqC.FreshSessionPrompt, publicSentinel)
	require.Contains(t, reqC.Prompt, privateForC)
	require.Contains(t, reqC.FreshSessionPrompt, privateForC)
	require.NotContains(t, reqC.Prompt, unclosedPrivate)
	require.NotContains(t, reqC.FreshSessionPrompt, unclosedPrivate)

	// Round 2: Follow-up mentioning @b @d @c verifies both resumed delta prompts AND
	// fresh-session history reconstruction keep C's private note hidden from B and D.
	_, err = j.Append(tc, journal.EventTurnUserMessage, "ws", "grp-sec", "u2", tc.Username, map[string]string{"content": "@b @d @c 继续汇总"})
	require.NoError(t, err)
	rt.runThreadPrompt(context.Background(), tc, "grp-sec", projection.QueueItem{IsolatedTargets: []string{}, ID: "u2", Content: "@b @d @c 继续汇总"})
	require.Len(t, seen, 6)

	reqB2, reqD2, reqC2 := seen[3], seen[4], seen[5]
	require.Equal(t, "b", reqB2.Agent.ID)
	require.Equal(t, "sid-b", reqB2.ACPSessionID)
	require.NotContains(t, reqB2.Prompt, privateForC)
	require.NotContains(t, reqB2.FreshSessionPrompt, privateForC)

	require.Equal(t, "d", reqD2.Agent.ID)
	require.Equal(t, "", reqD2.ACPSessionID)
	require.Contains(t, reqD2.Prompt, publicSentinel)
	require.NotContains(t, reqD2.Prompt, privateForC)
	require.NotContains(t, reqD2.FreshSessionPrompt, privateForC)

	require.Equal(t, "c", reqC2.Agent.ID)
	require.Contains(t, reqC2.FreshSessionPrompt, privateForC)
}
