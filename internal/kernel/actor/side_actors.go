package actor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (r *Runtime) resolveWorkspaceCWD(tc *tenant.Context, workspaceID string) (string, error) {
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		return tc.WorkspaceRoot, nil
	}
	st, err := r.proj.StateFor(tc.UserID)
	if err != nil {
		return "", err
	}
	ws, ok := st.GetWorkspace(wsID)
	if !ok || strings.TrimSpace(ws.Path) == "" {
		return "", fmt.Errorf("%w: workspace %q not found", policy.ErrNotFound, wsID)
	}
	return ws.Path, nil
}

// ReplyAnchor runs a bounded, tool-disabled Review Actor reply attached to an Artifact Anchor.
func (r *Runtime) ReplyAnchor(ctx context.Context, tc *tenant.Context, anchorID, question, agentID string) (string, error) {
	return r.ReplyAnchorForOwner(ctx, tc.UserID, tc, "", anchorID, question, agentID)
}

func (r *Runtime) ReplyAnchorForOwner(ctx context.Context, ownerUserID int64, actorTC *tenant.Context, safeWorkspaceDir, anchorID, question, agentID string) (string, error) {
	if strings.TrimSpace(question) == "" {
		return "", fmt.Errorf("%w: question is empty", policy.ErrInvalidInput)
	}
	if ownerUserID <= 0 {
		ownerUserID = actorTC.UserID
	}
	st, err := r.proj.StateFor(ownerUserID)
	if err != nil {
		return "", err
	}
	anc, ok := st.GetAnchor(anchorID)
	if !ok {
		return "", fmt.Errorf("%w: anchor not found", policy.ErrNotFound)
	}

	ag := r.pickAgent(actorTC, agentID)
	if ag == nil || ag.IsIsolated() {
		return "", errors.New("no enabled agent available")
	}
	if err := r.policy.AuthorizeTurn(actorTC, ag.ID, ag.DefaultModel); err != nil {
		return "", err
	}

	wsID := ""
	if a, ok := st.GetArtifact(anc.ArtifactID); ok {
		wsID = a.WorkspaceID
	}

	execTC := actorTC
	var cwd string
	if ownerUserID == actorTC.UserID {
		cwd, err = r.resolveWorkspaceCWD(actorTC, wsID)
		if err != nil {
			return "", err
		}
	} else {
		if strings.TrimSpace(safeWorkspaceDir) != "" {
			execTC = actorTC.WithSharedWorkspace(safeWorkspaceDir, true)
			cwd = safeWorkspaceDir
		} else {
			roDir, roErr := r.ensureEphemeralRODir()
			if roErr != nil {
				return "", roErr
			}
			execTC = actorTC.WithSharedWorkspace(roDir, true)
			cwd = roDir
		}
	}

	_, _ = r.journal.AppendForUser(ownerUserID, journal.EventAnchorReplied, wsID, "", "", actorTC.Username, map[string]string{
		"anchorId": anchorID,
		"role":     "user",
		"actorId":  actorTC.Username,
		"content":  question,
	})

	runCtx, cancel := context.WithTimeout(ctx, sideActorTimeout)
	defer cancel()

	ephemeralThreadID := "anchor-" + anchorID + "-" + uuid.NewString()[:8]
	defer r.transport.ResetThread(actorTC.UserID, ephemeralThreadID)

	var reply lockedBuilder
	prompt := fmt.Sprintf("[Profile: review]\n上下文摘录：\n> %s\n\n用户追问：%s\n\n请给出精炼、直接、可执行的答复。", anc.Quote, question)
	res, err := r.transport.RunTurn(runCtx, RunRequest{
		OwnerUserID: ownerUserID,
		Tenant:      execTC,
		ThreadID:    ephemeralThreadID,
		Agent:       ag,
		CWD:         cwd,
		Profile:     ProfileReview,
		Prompt:      prompt,
		AutoApprove: false, // Never auto-approve tools for untrusted quote prompts
		Model:       ag.DefaultModel,
		OnEvent: func(ev StreamEvent) {
			if ev.Type == "text_delta" {
				if m, ok := ev.Data.(map[string]string); ok {
					reply.WriteString(m["text"])
				}
			}
		},
	})
	if err != nil {
		return "", err
	}
	ans := strings.TrimSpace(reply.String())
	_, _ = r.journal.AppendForUser(ownerUserID, journal.EventAnchorReplied, wsID, "", "", ag.ID, map[string]string{
		"anchorId": anchorID,
		"role":     "assistant",
		"actorId":  ag.ID,
		"content":  ans,
	})
	r.recordSideUsage(actorTC, "", "anchor-"+anchorID, ag, res)
	return ans, nil
}

// GenerateLearnTopic invokes a tool-disabled ProfileLearn Actor via ACP to synthesize a concept
// whiteboard, step breakdown, and mental models, persisting the result to the tenant Journal.
func (r *Runtime) GenerateLearnTopic(ctx context.Context, tc *tenant.Context, workspaceID, artifactID, title, sourceText, agentID string) (*projection.LearnTopicView, error) {
	topicID := uuid.NewString()
	if strings.TrimSpace(title) == "" {
		title = "概念白板拆解"
	}

	topic := projection.LearnTopicView{
		ID:            topicID,
		WorkspaceID:   workspaceID,
		ArtifactID:    artifactID,
		Title:         title,
		SourceText:    sourceText,
		RetellHistory: []projection.RetellAttempt{},
	}

	cwd, err := r.resolveWorkspaceCWD(tc, workspaceID)
	if err != nil {
		return nil, err
	}

	var ag *store.AgentRecord
	if agentID != "" {
		ag = r.pickAgent(tc, agentID)
	}
	if ag != nil {
		if err := r.policy.AuthorizeTurn(tc, ag.ID, ag.DefaultModel); err != nil {
			return nil, err
		}
		runCtx, cancel := context.WithTimeout(ctx, sideActorTimeout)
		defer cancel()

		ephemeralThreadID := "learn-" + topicID
		defer r.transport.ResetThread(tc.UserID, ephemeralThreadID)

		var raw lockedBuilder
		prompt := fmt.Sprintf(
			"[Profile: learn:generate]\nTitle: %s\nSource:\n%s\n\nReturn ONLY a JSON object with keys: whiteboardSvg (clean SVG), steps (array of {id,title,summary}), mentalModels (array of {name,explanation,example}).",
			title, sourceText,
		)
		res, err := r.transport.RunTurn(runCtx, RunRequest{
			Tenant:      tc,
			ThreadID:    ephemeralThreadID,
			Agent:       ag,
			CWD:         cwd,
			Profile:     ProfileLearn,
			Prompt:      prompt,
			AutoApprove: false,
			Model:       ag.DefaultModel,
			OnEvent: func(ev StreamEvent) {
				if ev.Type == "text_delta" {
					if m, ok := ev.Data.(map[string]string); ok {
						raw.WriteString(m["text"])
					}
				}
			},
		})
		if err == nil {
			r.recordSideUsage(tc, workspaceID, ephemeralThreadID, ag, res)
			var parsed struct {
				WhiteboardSVG string                   `json:"whiteboardSvg"`
				Steps         []projection.LearnStep   `json:"steps"`
				MentalModels  []projection.MentalModel `json:"mentalModels"`
			}
			if extractJSONObject(raw.String(), &parsed) {
				topic.WhiteboardSVG = parsed.WhiteboardSVG
				topic.Steps = parsed.Steps
				topic.MentalModels = parsed.MentalModels
			}
		}
	}

	if strings.TrimSpace(topic.WhiteboardSVG) == "" {
		topic.WhiteboardSVG = buildConceptWhiteboardSVG(title, sourceText)
	}
	if len(topic.Steps) == 0 {
		topic.Steps = []projection.LearnStep{
			{ID: "s1", Title: "问题输入", Summary: "识别片段中的核心输入与前置假设。"},
			{ID: "s2", Title: "关键机制", Summary: "追踪决定系统行为的核心不变量与状态转移。"},
			{ID: "s3", Title: "边界验证", Summary: "列出失效条件并用自己的话复述验证。"},
		}
	}
	if len(topic.MentalModels) == 0 {
		topic.MentalModels = []projection.MentalModel{
			{Name: "因果不变量", Explanation: "先锁定什么不能变，再看实现细节如何围绕它组织。"},
		}
	}

	actorID := "learn-actor"
	if ag != nil {
		actorID = ag.ID
	}
	_, err = r.journal.Append(tc, journal.EventLearnTopicUpserted, workspaceID, "", "", actorID, topic)
	return &topic, err
}

// EvaluateRetell is the legacy, explicit single-turn critique. An unverified
// opinion is never evidence of mastery and does not enter the learning journal.
func (r *Runtime) EvaluateRetell(ctx context.Context, tc *tenant.Context, topicID, attemptText, agentID string) (*projection.RetellAttempt, int, error) {
	attemptText = strings.TrimSpace(attemptText)
	if attemptText == "" {
		return nil, 0, fmt.Errorf("%w: retell input is empty", policy.ErrInvalidInput)
	}
	st, err := r.proj.StateFor(tc.UserID)
	if err != nil {
		return nil, 0, err
	}
	topic, ok := st.GetLearnTopic(topicID)
	if !ok {
		return nil, 0, fmt.Errorf("%w: learn topic not found", policy.ErrNotFound)
	}

	cwd, err := r.resolveWorkspaceCWD(tc, topic.WorkspaceID)
	if err != nil {
		return nil, 0, err
	}

	var result retellFeedback
	var ag *store.AgentRecord
	if agentID != "" {
		ag = r.pickAgent(tc, agentID)
	}
	if ag != nil {
		if err := r.policy.AuthorizeTurn(tc, ag.ID, ag.DefaultModel); err != nil {
			return nil, 0, err
		}
		runCtx, cancel := context.WithTimeout(ctx, sideActorTimeout)
		defer cancel()

		ephemeralThreadID := "learn-retell-" + topicID + "-" + uuid.NewString()[:8]
		defer r.transport.ResetThread(tc.UserID, ephemeralThreadID)

		var raw lockedBuilder
		prompt := fmt.Sprintf(
			"[Profile: learn:retell]\nTopic: %s\nReference:\n%s\n\nUser Retell:\n%s\n\nReturn ONLY a JSON object with keys: score (0-100 integer) and feedback (concise actionable critique).",
			topic.Title, topic.SourceText, attemptText,
		)
		res, err := r.transport.RunTurn(runCtx, RunRequest{
			Tenant:      tc,
			ThreadID:    ephemeralThreadID,
			Agent:       ag,
			CWD:         cwd,
			Profile:     ProfileLearn,
			Prompt:      prompt,
			AutoApprove: false,
			Model:       ag.DefaultModel,
			OnEvent: func(ev StreamEvent) {
				if ev.Type == "text_delta" {
					if m, ok := ev.Data.(map[string]string); ok {
						raw.WriteString(m["text"])
					}
				}
			},
		})
		if err == nil {
			r.recordSideUsage(tc, topic.WorkspaceID, "learn-retell-"+topicID, ag, res)
			result = parseRetellFeedback(raw.String())
		}
	}

	attempt := &projection.RetellAttempt{Input: attemptText, Feedback: result.Feedback}
	if result.Score != nil {
		attempt.Score = *result.Score
	} else {
		attempt.Unrated = true
		if attempt.Feedback == "" {
			attempt.Feedback = "这次没有可靠的评分。可以对照原文，检查关键一步为什么成立。"
		}
	}
	return attempt, topic.MasteryScore, nil
}

type retellFeedback struct {
	Score    *int   `json:"score"`
	Feedback string `json:"feedback"`
}

func parseRetellFeedback(raw string) retellFeedback {
	var result retellFeedback
	if !extractJSONObject(raw, &result) {
		return retellFeedback{}
	}
	if result.Score != nil && (*result.Score < 0 || *result.Score > 100) {
		result.Score = nil
	}
	result.Feedback = strings.TrimSpace(result.Feedback)
	return result
}

func (r *Runtime) recordSideUsage(tc *tenant.Context, wsID, threadID string, ag *store.AgentRecord, res *RunResult) {
	if res == nil || ag == nil {
		return
	}
	usage := r.turnUsage(threadID, ag.ID, ag.DefaultModel, res)
	if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CostSource == projection.CostUnavailable {
		return
	}
	_, _ = r.journal.Append(tc, journal.EventUsageRecorded, wsID, threadID, "", ag.ID, usage)
}

func (r *Runtime) pickAgent(tc *tenant.Context, agentID string) *store.AgentRecord {
	if agentID != "" {
		if ag, err := r.control.GetAgent(agentID); err == nil && ag.Enabled && tc.AllowsAgent(ag.ID) && (!ag.AdminOnly || tc.IsAdmin()) {
			return ag
		}
		return nil
	}
	if list, err := r.control.ListAgents(); err == nil {
		for _, ag := range list {
			if !ag.IsIsolated() && r.isAgentCallable(tc, ag) {
				return ag
			}
		}
	}
	return nil
}

func extractJSONObject(raw string, dst any) bool {
	s := strings.TrimSpace(raw)
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return false
	}
	return json.Unmarshal([]byte(s[start:end+1]), dst) == nil
}

func buildConceptWhiteboardSVG(title, excerpt string) string {
	esc := func(s string) string {
		s = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
		if runes := []rune(s); len(runes) > 22 {
			return string(runes[:22]) + "…"
		}
		return s
	}
	t := esc(title)
	e := esc(strings.TrimSpace(excerpt))
	if e == "" {
		e = "核心机制与数据流"
	}
	return fmt.Sprintf(`<svg viewBox="0 0 680 260" xmlns="http://www.w3.org/2000/svg" class="wb-svg">
  <defs>
    <marker id="arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 0 1 L 10 5 L 0 9 z" fill="currentColor" opacity="0.65"/>
    </marker>
  </defs>
  <g data-step="1">
    <rect x="24" y="84" width="170" height="84" rx="12" fill="none" stroke="currentColor" stroke-width="1.6"/>
    <text x="109" y="118" text-anchor="middle" font-size="13" font-weight="600" fill="currentColor">1. 原始问题</text>
    <text x="109" y="142" text-anchor="middle" font-size="11" fill="currentColor" opacity="0.72">%s</text>
  </g>
  <g data-step="2">
    <line x1="194" y1="126" x2="246" y2="126" stroke="currentColor" stroke-width="1.6" marker-end="url(#arrow)"/>
    <rect x="252" y="68" width="180" height="116" rx="14" fill="currentColor" fill-opacity="0.06" stroke="currentColor" stroke-width="1.8"/>
    <text x="342" y="112" text-anchor="middle" font-size="14" font-weight="600" fill="currentColor">2. 核心机制</text>
    <text x="342" y="138" text-anchor="middle" font-size="11" fill="currentColor" opacity="0.8">%s</text>
    <text x="342" y="160" text-anchor="middle" font-size="10" fill="currentColor" opacity="0.58">因果不变量 · 边界约束</text>
  </g>
  <g data-step="3">
    <line x1="432" y1="126" x2="484" y2="126" stroke="currentColor" stroke-width="1.6" marker-end="url(#arrow)"/>
    <rect x="490" y="84" width="166" height="84" rx="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-dasharray="4 3"/>
    <text x="573" y="118" text-anchor="middle" font-size="13" font-weight="600" fill="currentColor">3. 可验证产出</text>
    <text x="573" y="142" text-anchor="middle" font-size="11" fill="currentColor" opacity="0.72">可回放 · 可复述验证</text>
  </g>
</svg>`, e, t)
}
