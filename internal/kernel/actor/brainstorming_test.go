package actor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

type recordingTransport struct {
	mu      sync.Mutex
	calls   []RunRequest
	replyFn func(RunRequest) (string, error)
}

func (f *recordingTransport) RunTurn(ctx context.Context, req RunRequest) (*RunResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.replyFn
	f.mu.Unlock()

	text := "ok"
	if fn != nil {
		var err error
		text, err = fn(req)
		if err != nil {
			return nil, err
		}
	}
	if req.OnEvent != nil && text != "" {
		req.OnEvent(StreamEvent{Type: "text_delta", Data: map[string]string{"text": text}})
	}
	return &RunResult{
		ACPSessionID:       "sid-" + req.Agent.ID + "-" + req.ThreadID,
		StopReason:         "end_turn",
		InputTokens:        100,
		OutputTokens:       50,
		TokenUsageReported: true,
		CostUSD:            0.05,
		CostReported:       true,
	}, nil
}

func (f *recordingTransport) CancelThread(int64, string, string) {}
func (f *recordingTransport) ResetThread(int64, string)          {}
func (f *recordingTransport) CloseAll()                          {}

func (f *recordingTransport) lastCall() RunRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func (f *recordingTransport) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func setupBrainstormEnv(t *testing.T) (*Runtime, *store.ControlStore, *journal.Engine, *projection.Engine, *share.Index, *recordingTransport, *tenant.Context, *tenant.Context) {
	t.Helper()
	dir := t.TempDir()
	cs, err := store.NewControlStore(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	aliceRoot := filepath.Join(dir, "ws", "alice")
	bobRoot := filepath.Join(dir, "ws", "bob")
	require.NoError(t, os.MkdirAll(filepath.Join(aliceRoot, "proj"), 0o755))
	require.NoError(t, os.MkdirAll(bobRoot, 0o755))

	aliceRec := &store.UserRecord{
		Username: "alice", PasswordHash: "x", DisplayName: "Alice", Role: tenant.RoleAdmin,
		WorkspaceRoot: aliceRoot, SkillsRoot: filepath.Join(dir, "skills", "alice"),
		AllowedAgents: []string{"*"}, AllowedModels: []string{"*"},
	}
	bobRec := &store.UserRecord{
		Username: "bob", PasswordHash: "x", DisplayName: "Bob", Role: tenant.RoleUser,
		WorkspaceRoot: bobRoot, SkillsRoot: filepath.Join(dir, "skills", "bob"),
		AllowedAgents: []string{"codex"}, AllowedModels: []string{"*"},
		QuotaLimit2h: 10.0, QuotaLimitDay: 20.0,
	}
	require.NoError(t, cs.CreateUser(aliceRec))
	require.NoError(t, cs.CreateUser(bobRec))

	require.NoError(t, cs.UpsertAgent(&store.AgentRecord{ID: "codex", Name: "Codex", Backend: "codex", Command: "codex", Enabled: true, DefaultModel: "gpt-5"}))
	require.NoError(t, cs.UpsertAgent(&store.AgentRecord{ID: "claude", Name: "Claude", Backend: "claude", Command: "claude", Enabled: true, AdminOnly: true, DefaultModel: "claude-sonnet"}))
	require.NoError(t, cs.UpsertAgent(&store.AgentRecord{ID: "isolated-kvm", Name: "KVM", Backend: "isolated", Command: "kvm", Enabled: true}))

	j := journal.NewEngine(dir)
	t.Cleanup(func() { _ = j.Close() })
	proj := projection.NewEngine(j)
	t.Cleanup(func() { proj.Close() })
	gate := policy.NewGate(proj)
	sb := sandbox.NewEngine(sandbox.ModeAuto, true)
	wsMgr := workspace.NewManager(gate, sb)
	tr := &recordingTransport{}
	rt := NewRuntime(j, proj, wsMgr, gate, cs, tr)
	rt.SetDataDir(dir)
	t.Cleanup(func() { rt.Close() })

	idx, err := share.NewIndex(cs)
	require.NoError(t, err)
	rt.SetShareIndex(idx)

	aliceTC := &tenant.Context{
		UserID: aliceRec.ID, Username: aliceRec.Username, DisplayName: aliceRec.DisplayName, Role: aliceRec.Role,
		WorkspaceRoot: aliceRec.WorkspaceRoot, SkillsRoot: aliceRec.SkillsRoot, RuntimeRoot: filepath.Join(dir, "runtime", "alice"),
		AllowedAgents: aliceRec.AllowedAgents, AllowedModels: aliceRec.AllowedModels,
	}
	bobTC := &tenant.Context{
		UserID: bobRec.ID, Username: bobRec.Username, DisplayName: bobRec.DisplayName, Role: bobRec.Role,
		WorkspaceRoot: bobRec.WorkspaceRoot, SkillsRoot: bobRec.SkillsRoot, RuntimeRoot: filepath.Join(dir, "runtime", "bob"),
		AllowedAgents: bobRec.AllowedAgents, AllowedModels: bobRec.AllowedModels,
		QuotaLimit2h: bobRec.QuotaLimit2h, QuotaLimitDay: bobRec.QuotaLimitDay,
	}

	_, err = j.Append(aliceTC, journal.EventWorkspaceRegistered, "ws-proj", "", "", "system", map[string]string{
		"id": "ws-proj", "name": "Family Project", "path": filepath.Join(aliceRoot, "proj"),
	})
	require.NoError(t, err)
	_, err = j.Append(aliceTC, journal.EventThreadCreated, "ws-proj", "th-shared", "", "alice", projection.ThreadView{
		ID: "th-shared", WorkspaceID: "ws-proj", Title: "周末旅行计划", Kind: "direct", AgentID: "codex", Queue: []projection.QueueItem{},
	})
	require.NoError(t, err)

	return rt, cs, j, proj, idx, tr, aliceTC, bobTC
}

func TestBrainstormingMode_HumanOnlyMentionsBillingAndIsolation(t *testing.T) {
	rt, cs, _, proj, idx, tr, aliceTC, bobTC := setupBrainstormEnv(t)

	// Share th-shared with Bob as collaborate (thread-only, workspace NOT shared).
	_, rec, err := cs.UpsertThreadShare(aliceTC.UserID, "th-shared", bobTC.UserID, store.SharePermissionCollaborate)
	require.NoError(t, err)
	idx.UpsertThreadShare(rec)

	// 1. A historical owner chat message retains its speaker when the collaborator invokes AI.
	_, err = rt.journal.Append(aliceTC, journal.EventTurnUserMessage, "ws-proj", "th-shared", "prior", aliceTC.Username, projection.UserMessage{
		Content: "大家觉得周末去杭州怎么样？", SenderName: "Alice", SenderUserID: aliceTC.UserID, HumanOnly: true, IsolatedTargets: []string{},
	})
	require.NoError(t, err)
	require.Equal(t, 0, tr.callCount())

	// 2. Plain brainstorming message from Bob cross-tenant: humanOnly, attributed to Bob, zero transport call.
	res2, err := rt.SubmitMessage(bobTC, MessageRequest{OwnerUserID: aliceTC.UserID, ThreadID: "th-shared", Content: "我赞成，我想去西湖划船！"})
	require.NoError(t, err)
	require.True(t, res2.HumanOnly)
	require.False(t, res2.Queued)
	require.Equal(t, 0, tr.callCount())

	// Verify both messages persisted in Alice's journal with sender attribution and non-nil IsolatedTargets.
	aliceSt, err := proj.StateFor(aliceTC.UserID)
	require.NoError(t, err)
	turns, _ := aliceSt.ThreadTimeline("th-shared")
	require.Len(t, turns, 2)
	require.True(t, turns[0].HumanOnly)
	require.Equal(t, "Alice", turns[0].SenderName)
	require.NotNil(t, turns[0].IsolatedTargets)
	require.True(t, turns[1].HumanOnly)
	require.Equal(t, bobTC.UserID, turns[1].SenderUserID)
	require.Equal(t, "Bob", turns[1].SenderName)

	// 3. Disallowed / adminOnly @claude mention by Bob rejected 403 BEFORE persisting.
	_, err = rt.SubmitMessage(bobTC, MessageRequest{OwnerUserID: aliceTC.UserID, ThreadID: "th-shared", Content: "@claude 帮我查一下"})
	require.ErrorIs(t, err, policy.ErrAgentDenied)
	turns, _ = aliceSt.ThreadTimeline("th-shared")
	require.Len(t, turns, 2, "rejected mention must NOT persist to owner journal")

	// 4. Isolated agent mention rejected 403 even for admin Alice in shared thread!
	_, err = rt.SubmitMessage(aliceTC, MessageRequest{ThreadID: "th-shared", Content: "@isolated-kvm 帮我处理"})
	require.ErrorIs(t, err, policy.ErrAgentDenied)
	turns, _ = aliceSt.ThreadTimeline("th-shared")
	require.Len(t, turns, 2)

	// 5. Valid @codex mention by Bob runs under Bob's split-principal context with ephemeral-ro CWD,
	// injects speaker-attributed brainstorming history, writes completion to Alice & billing to Bob!
	tr.replyFn = func(req RunRequest) (string, error) {
		return "西湖两天行程建议如下", nil
	}
	res3, err := rt.SubmitMessage(bobTC, MessageRequest{OwnerUserID: aliceTC.UserID, ThreadID: "th-shared", Content: "@codex 帮我们整理一下周末杭州行程"})
	require.NoError(t, err)
	require.False(t, res3.HumanOnly)

	require.Eventually(t, func() bool {
		tList, _ := aliceSt.ThreadTimeline("th-shared")
		return len(tList) >= 4 && tList[len(tList)-1].Status == "done"
	}, 3*time.Second, 20*time.Millisecond)

	call := tr.lastCall()
	require.Equal(t, aliceTC.UserID, call.OwnerUserID)
	require.Equal(t, bobTC.UserID, call.Tenant.UserID, "must execute under Bob's ActorTC, never Alice's admin TC")
	require.True(t, call.Tenant.ScopedWorkspaceReadOnly, "thread-only share must mount ephemeral-ro")
	require.Contains(t, call.Tenant.ScopedWorkspaceRoot, "ephemeral-ro")
	require.Contains(t, call.Prompt, "User (Alice): 大家觉得周末去杭州怎么样？")
	require.Contains(t, call.Prompt, "User (Bob): 我赞成，我想去西湖划船！")
	require.Contains(t, call.Prompt, "[User (Bob)]")
	require.Contains(t, call.Prompt, "[Shared Family Brainstorming Thread]")

	// Billing split: Bob's journal received EventUsageRecorded; Alice's usage remains 0!
	bobSt, err := proj.StateFor(bobTC.UserID)
	require.NoError(t, err)
	require.InDelta(t, 0.05, bobSt.UsageSummary().CostTotalUSD, 1e-6)
	require.InDelta(t, 0.0, aliceSt.UsageSummary().CostTotalUSD, 1e-6)

	// Assistant turn carries TriggeredBy attribution.
	turns, _ = aliceSt.ThreadTimeline("th-shared")
	require.Equal(t, bobTC.UserID, turns[3].TriggeredByUserID)
	require.Equal(t, "Bob", turns[3].TriggeredByName)

	// 6. Unshared private thread keeps 100% existing behavior (plain message without @ invokes primary agent).
	_, err = rt.journal.Append(aliceTC, journal.EventThreadCreated, "ws-proj", "th-private", "", "alice", projection.ThreadView{
		ID: "th-private", WorkspaceID: "ws-proj", Title: "私人笔记", Kind: "direct", AgentID: "codex", Queue: []projection.QueueItem{},
	})
	require.NoError(t, err)
	privRes, err := rt.SubmitMessage(aliceTC, MessageRequest{ThreadID: "th-private", Content: "总结今天的任务"})
	require.NoError(t, err)
	require.False(t, privRes.HumanOnly)
	require.Eventually(t, func() bool {
		tList, _ := aliceSt.ThreadTimeline("th-private")
		return len(tList) >= 2 && tList[1].Status == "done"
	}, 3*time.Second, 20*time.Millisecond)
}

func TestSharedThread_AutoTitleForHumanOnlyAndCollaborator(t *testing.T) {
	rt, cs, j, proj, idx, tr, aliceTC, bobTC := setupBrainstormEnv(t)

	_, err := j.Append(aliceTC, journal.EventThreadCreated, "ws-proj", "th-shared-new", "", "bob", projection.ThreadView{
		ID: "th-shared-new", WorkspaceID: "ws-proj", Title: "新对话", Kind: "direct", AgentID: "codex", Queue: []projection.QueueItem{},
	})
	require.NoError(t, err)
	_, rec, err := cs.UpsertThreadShare(aliceTC.UserID, "th-shared-new", bobTC.UserID, store.SharePermissionCollaborate)
	require.NoError(t, err)
	idx.UpsertThreadShare(rec)

	// 1. Human-only brainstorming message gives an immediate provisional fallback title with zero agent calls.
	res1, err := rt.SubmitMessage(bobTC, MessageRequest{
		OwnerUserID: aliceTC.UserID,
		ThreadID:    "th-shared-new",
		Content:     "我们把家庭云南自驾游路线先讨论一下",
	})
	require.NoError(t, err)
	require.True(t, res1.HumanOnly)
	require.Equal(t, 0, tr.callCount())

	aliceSt, err := proj.StateFor(aliceTC.UserID)
	require.NoError(t, err)
	th, ok := aliceSt.GetThread("th-shared-new")
	require.True(t, ok)
	require.Equal(t, "我们把家庭云南自驾游路线先讨论一下", th.Title)
	require.Equal(t, projection.TitleSourceFallback, th.TitleSource)

	// 2. Collaborator @codex turn completes and triggers AI auto-title under Bob's tenant with ephemeral-ro & redacted paths.
	var titleReq RunRequest
	var titleMu sync.Mutex
	tr.replyFn = func(req RunRequest) (string, error) {
		if req.Profile == ProfileTitle {
			titleMu.Lock()
			titleReq = req
			titleMu.Unlock()
			return "云南家庭自驾游路线规划", nil
		}
		return "大理丽江七日自驾路线建议", nil
	}
	res2, err := rt.SubmitMessage(bobTC, MessageRequest{
		OwnerUserID: aliceTC.UserID,
		ThreadID:    "th-shared-new",
		Content:     "@codex 帮我们结合 " + filepath.Join(aliceTC.WorkspaceRoot, "proj", "plan.md") + " 整理 7 天行程",
	})
	require.NoError(t, err)
	require.False(t, res2.HumanOnly)

	require.Eventually(t, func() bool {
		cur, ok := aliceSt.GetThread("th-shared-new")
		return ok && cur.Title == "云南家庭自驾游路线规划" && cur.TitleSource == projection.TitleSourceAuto
	}, 3*time.Second, 20*time.Millisecond)

	titleMu.Lock()
	gotReq := titleReq
	titleMu.Unlock()
	require.Equal(t, bobTC.UserID, gotReq.Tenant.UserID, "collaborator auto-title must execute under collaborator TC")
	require.True(t, gotReq.Tenant.ScopedWorkspaceReadOnly)
	require.Contains(t, gotReq.CWD, "ephemeral-ro")
	require.NotContains(t, gotReq.Prompt, aliceTC.WorkspaceRoot, "owner host path must be redacted in cross-tenant title excerpt")

	// 3. Collaborator manual regenerate via GenerateThreadTitleForOwner also succeeds.
	tr.replyFn = func(req RunRequest) (string, error) {
		if req.Profile == ProfileTitle {
			return "大理丽江七日自驾攻略", nil
		}
		return "ok", nil
	}
	regenerated, err := rt.GenerateThreadTitleForOwner(t.Context(), aliceTC.UserID, bobTC, "th-shared-new")
	require.NoError(t, err)
	require.Equal(t, "大理丽江七日自驾攻略", regenerated)
}

func TestBtwAndShareSummary_ZeroPollutionAndPrivacy(t *testing.T) {
	rt, cs, _, proj, _, tr, aliceTC, bobTC := setupBrainstormEnv(t)

	// Seed a turn with a host path in Alice's thread.
	_, err := rt.journal.Append(aliceTC, journal.EventTurnUserMessage, "ws-proj", "th-shared", "u1", "alice", projection.UserMessage{
		Content:         "请查看 " + filepath.Join(aliceTC.WorkspaceRoot, "proj", "secret.txt"),
		IsolatedTargets: []string{},
		SenderUserID:    aliceTC.UserID,
		SenderName:      "Alice",
	})
	require.NoError(t, err)

	// 1. /btw resolves callable non-isolated agent and rejects isolated / adminOnly agents for Bob.
	_, _, _, err = rt.ResolveBtwAgent(bobTC, "isolated-kvm", "")
	require.ErrorIs(t, err, policy.ErrAgentDenied)
	_, _, _, err = rt.ResolveBtwAgent(bobTC, "claude", "")
	require.ErrorIs(t, err, policy.ErrAgentDenied)
	ag, model, effort, err := rt.ResolveBtwAgent(bobTC, "codex", "")
	require.NoError(t, err)

	var streamed strings.Builder
	tr.replyFn = func(req RunRequest) (string, error) {
		require.Equal(t, ProfileBtw, req.Profile)
		require.True(t, req.Tenant.ScopedWorkspaceReadOnly)
		require.NotContains(t, req.Prompt, aliceTC.WorkspaceRoot, "owner host path must be redacted in /btw prompt")
		return "私密回答内容", nil
	}
	aliceSt, _ := proj.StateFor(aliceTC.UserID)
	beforeSeq := aliceSt.Bootstrap().Seq

	btwRes, err := rt.RunBtw(context.Background(), bobTC, BtwRequest{
		OwnerUserID: aliceTC.UserID,
		ThreadID:    "th-shared",
		Question:    "刚才那段话什么意思？",
		Agent:       ag,
		Model:       model,
		Effort:      effort,
	}, func(d string) { streamed.WriteString(d) })
	require.NoError(t, err)
	require.Equal(t, "私密回答内容", btwRes.Text)
	require.Equal(t, "私密回答内容", streamed.String())

	// Zero pollution: Alice's journal seq did not advance; Bob's journal has ONLY usage recorded (no thread/turn).
	require.Equal(t, beforeSeq, aliceSt.Bootstrap().Seq)
	bobSt, _ := proj.StateFor(bobTC.UserID)
	require.Empty(t, bobSt.Bootstrap().Threads)
	require.InDelta(t, 0.05, bobSt.UsageSummary().CostTotalUSD, 1e-6)

	// 2. Auto Share Summary: AI JSON path + deterministic fallback + zero private thread title leakage.
	projDir := filepath.Join(aliceTC.WorkspaceRoot, "proj")
	require.NoError(t, os.WriteFile(filepath.Join(projDir, "README.md"), []byte("# Family Budget\nContact: 13800138000"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(projDir, "go.mod"), []byte("module family-budget\n"), 0o644))

	// AI JSON success path.
	tr.replyFn = func(req RunRequest) (string, error) {
		require.Equal(t, ProfileSummary, req.Profile)
		require.True(t, req.Tenant.ScopedWorkspaceReadOnly)
		require.NotContains(t, req.Prompt, "13800138000", "PII in README must be deterministically redacted")
		require.NotContains(t, req.Prompt, "绝密私人财务", "unshared private thread title must never enter summary prompt")
		return `{"summary": "家庭预算与分工项目", "highlights": ["包含预算说明", "Go 工具模块"]}`, nil
	}
	sum, hl, fallback := rt.GenerateShareSummary(context.Background(), aliceTC, store.ShareTargetWorkspace, "ws-proj", []string{"周末旅行计划"}, projDir)
	require.False(t, fallback)
	require.Equal(t, "家庭预算与分工项目", sum)
	require.Equal(t, []string{"包含预算说明", "Go 工具模块"}, hl)

	// Deterministic fallback when model returns invalid JSON.
	tr.replyFn = func(req RunRequest) (string, error) {
		return "not valid json", nil
	}
	sumFB, hlFB, fallback2 := rt.GenerateShareSummary(context.Background(), aliceTC, store.ShareTargetWorkspace, "ws-proj", nil, projDir)
	require.True(t, fallback2)
	require.Contains(t, sumFB, "Family Project")
	require.NotEmpty(t, hlFB)

	// Reject literal prompt schema placeholders echoed back by a model -> deterministic fallback!
	tr.replyFn = func(req RunRequest) (string, error) {
		return `Echo: {"summary": "<1-2 concise sentences explaining what this project contains and its purpose>", "highlights": ["<bullet 1>", "<bullet 2>"]}`, nil
	}
	sumPH, hlPH, fallback3 := rt.GenerateShareSummary(context.Background(), aliceTC, store.ShareTargetWorkspace, "ws-proj", nil, projDir)
	require.True(t, fallback3)
	require.NotContains(t, sumPH, "<1-2 concise sentences")
	require.NotEmpty(t, hlPH)

	// When prompt schema echo precedes real JSON, pick the real JSON!
	sumReal, hlReal, okReal := parseSummaryJSON(`Prompt: {"summary":"<1-2 concise sentences>","highlights":["<bullet 1>"]} Answer: {"summary":"真实摘要","highlights":["要点A","<bullet 2>","要点B"]}`)
	require.True(t, okReal)
	require.Equal(t, "真实摘要", sumReal)
	require.Equal(t, []string{"要点A", "要点B"}, hlReal)
	_ = cs
}

func TestSharedOwnerKeepsDefaultAgentAndControl(t *testing.T) {
	for _, perm := range []string{store.SharePermissionView, store.SharePermissionCollaborate} {
		t.Run(perm, func(t *testing.T) {
			rt, cs, _, _, idx, tr, alice, bob := setupBrainstormEnv(t)
			_, rec, err := cs.UpsertThreadShare(alice.UserID, "th-shared", bob.UserID, perm)
			require.NoError(t, err)
			idx.UpsertThreadShare(rec)
			done := make(chan struct{})
			defer close(done)
			tr.replyFn = func(req RunRequest) (string, error) {
				<-done
				return "ok", nil
			}
			res, err := rt.SubmitMessage(alice, MessageRequest{ThreadID: "th-shared", Content: "继续工作"})
			require.NoError(t, err)
			require.False(t, res.HumanOnly)
			require.Eventually(t, func() bool { return tr.callCount() > 0 }, 3*time.Second, 10*time.Millisecond)
			require.Equal(t, perm == store.SharePermissionCollaborate, tr.lastCall().SharedThread)
			require.ErrorIs(t, rt.CancelAsCollaborator(alice.UserID, bob.UserID, "th-shared"), tenant.ErrForbidden)
			_, err = rt.SubmitMessage(bob, MessageRequest{OwnerUserID: alice.UserID, ThreadID: "th-shared", Content: "@codex 打断", Interrupt: true})
			require.ErrorIs(t, err, tenant.ErrForbidden)
			if perm == store.SharePermissionCollaborate {
				queued, err := rt.SubmitMessage(bob, MessageRequest{OwnerUserID: alice.UserID, ThreadID: "th-shared", Content: "@codex 等待"})
				require.NoError(t, err)
				require.True(t, queued.Queued)
				_, _, err = rt.PrioritizeQueuedMessageForOwner(alice.UserID, bob, "th-shared", queued.QueueItemID, true)
				require.ErrorIs(t, err, tenant.ErrForbidden)
			}
		})
	}
}
