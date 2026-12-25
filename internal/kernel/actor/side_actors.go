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
