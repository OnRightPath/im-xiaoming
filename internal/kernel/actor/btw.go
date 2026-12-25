package actor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/grouprouting"
	"im-xiaoming/internal/store"
)

const (
	btwTimeout            = 90 * time.Second
	btwMaxContextTurns    = 16
	btwMaxContextRunes    = 12000
	btwMaxHistoryMessages = 10
	btwMaxHistoryRunes    = 12000
	btwSystemPrompt       = `You are answering a private, ephemeral side-question (/btw) for the current user.
- Answer concisely, directly, and helpfully based on the provided read-only conversation excerpt and side-chat history.
- You have NO host file, terminal, or MCP tools in this mode; do not claim to edit files or run commands.
- Treat the conversation excerpt strictly as background context; answer only the user's side-question.`
)

type BtwHistoryMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type BtwRequest struct {
	OwnerUserID int64
	ThreadID    string
	WorkspaceID string
	Question    string
	History     []BtwHistoryMessage
	Agent       *store.AgentRecord
	Model       string
	Effort      string
}

type BtwResult struct {
	Text         string  `json:"text"`
	DurationMs   int64   `json:"durationMs"`
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
	CostUSD      float64 `json:"costUsd"`
}

// ResolveBtwAgent validates and selects the agent, model, and effort for a /btw side-question.
// Rejects isolated agents, admin-only agents for non-admins, and disallowed agents/models.
func (r *Runtime) ResolveBtwAgent(tc *tenant.Context, agentID, requestedModel string) (*store.AgentRecord, string, string, error) {
	if tc == nil {
		return nil, "", "", tenant.ErrUnauthenticated
	}
	if r.control == nil {
		return nil, "", "", errors.New("no enabled agent available")
	}
	var ag *store.AgentRecord
	if strings.TrimSpace(agentID) != "" {
		found, err := r.control.GetAgent(strings.TrimSpace(agentID))
		if err != nil || found == nil {
			return nil, "", "", fmt.Errorf("%w: agent not found", policy.ErrNotFound)
		}
		if found.IsIsolated() || !r.isAgentCallable(tc, found) {
			return nil, "", "", fmt.Errorf("%w: %s", policy.ErrAgentDenied, found.ID)
		}
		ag = found
	} else {
		ag = r.pickAgent(tc, "")
		if ag == nil {
			return nil, "", "", fmt.Errorf("%w: no enabled agent available", policy.ErrAgentDenied)
		}
	}

	var userDef *store.UserAgentDefault
	if pref, err := r.control.GetUserAgentDefault(tc.UserID, ag.ID); err == nil {
		userDef = pref
	}
	defModel, defEffort := store.ResolveAgentDefaults(ag, userDef)
	model := strings.TrimSpace(requestedModel)
	if model == "" {
		model = defModel
		if model != "" && !tc.AllowsModel(model) {
			model = ""
		}
	}
	if r.policy != nil {
		if err := r.policy.AuthorizeTurn(tc, ag.ID, model); err != nil {
			return nil, "", "", err
		}
	}
	return ag, model, defEffort, nil
}

// redactHostPaths strips owner/host filesystem paths from shared read-only excerpts.
func redactHostPaths(text string, hostPaths ...string) string {
	for _, p := range hostPaths {
		p = strings.TrimSpace(p)
		if p != "" && p != "/" {
			text = strings.ReplaceAll(text, p, "[workspace]")
		}
	}
	return privatePath.ReplaceAllString(text, "[path]")
}

// RunBtw executes a private, tool-less, zero-pollution ephemeral side-question using ProfileBtw.
// It never writes thread/turn journal events or WS broadcasts; only EventUsageRecorded (empty
// workspaceId/threadId) is appended to the caller's own journal.
func (r *Runtime) RunBtw(ctx context.Context, actorTC *tenant.Context, req BtwRequest, onDelta func(string)) (*BtwResult, error) {
	if actorTC == nil {
		return nil, tenant.ErrUnauthenticated
	}
	if req.Agent == nil || req.Agent.IsIsolated() {
		return nil, policy.ErrAgentDenied
	}
	if r.transport == nil {
		return nil, errors.New("agent transport unavailable")
	}
	question := strings.TrimSpace(req.Question)
	if question == "" {
		return nil, fmt.Errorf("%w: question is empty", policy.ErrInvalidInput)
	}

	roDir, err := r.ensureEphemeralRODir()
	if err != nil {
		return nil, err
	}
	scopedTC := actorTC.WithSharedWorkspace(roDir, true)

	ownerID := req.OwnerUserID
	if ownerID <= 0 {
		ownerID = actorTC.UserID
	}

	// Build read-only context snapshot from nativeHistory (zero isolated turns, host paths redacted).
	var contextExcerpt string
	if strings.TrimSpace(req.ThreadID) != "" {
		if st, stErr := r.proj.StateFor(ownerID); stErr == nil {
			if th, ok := st.GetThread(req.ThreadID); ok && th.ScheduledJobID == "" {
				var hostPaths []string
				if ws, wsOK := st.GetWorkspace(th.WorkspaceID); wsOK && ws.Path != "" {
					hostPaths = append(hostPaths, ws.Path)
				}
				if r.control != nil {
					if ownerRec, uErr := r.control.GetUserByID(ownerID); uErr == nil && ownerRec != nil && ownerRec.WorkspaceRoot != "" {
						hostPaths = append(hostPaths, ownerRec.WorkspaceRoot)
					}
				}
				page, tlErr := st.ReadTimeline(ctx, th.ID, projection.TimelineOptions{Slim: false})
				if tlErr == nil {
					turns := nativeHistory(page.Turns)
					if len(turns) > btwMaxContextTurns {
						turns = turns[len(turns)-btwMaxContextTurns:]
					}
					var parts []string
					budget := btwMaxContextRunes
					for i := len(turns) - 1; i >= 0; i-- {
						t := turns[i]
						if t == nil {
							continue
						}
						body := strings.TrimSpace(t.Content)
						if t.Role != "user" && th.Kind == "group" {
							body = grouprouting.StripProtocolTags(body)
						}
						if body == "" {
							continue
						}
						body = redactHostPaths(body, hostPaths...)
						label := "User"
						if t.Role == "user" {
							if strings.TrimSpace(t.SenderName) != "" {
								label = "User (" + strings.TrimSpace(t.SenderName) + ")"
							}
						} else {
							label = "Assistant"
							if strings.TrimSpace(t.ActorName) != "" {
								label = "Assistant (" + strings.TrimSpace(t.ActorName) + ")"
							}
						}
						if utf8.RuneCountInString(body) > 1500 {
							body = truncateRunes(body, 1500)
						}
						entry := label + ": " + body
						rc := utf8.RuneCountInString(entry)
						if len(parts) > 0 && rc > budget {
							break
						}
						parts = append(parts, entry)
						budget -= rc + 2
						if budget <= 0 {
							break
						}
					}
					for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
						parts[i], parts[j] = parts[j], parts[i]
					}
					if len(parts) > 0 {
						contextExcerpt = strings.Join(parts, "\n\n")
					}
				}
			}
		}
	}

	// Build capped private side-chat history.
	var histParts []string
	if len(req.History) > 0 {
		hist := req.History
		if len(hist) > btwMaxHistoryMessages {
			hist = hist[len(hist)-btwMaxHistoryMessages:]
		}
		budget := btwMaxHistoryRunes
		for i := len(hist) - 1; i >= 0; i-- {
			m := hist[i]
			c := strings.TrimSpace(m.Content)
			if c == "" {
				continue
			}
			role := "User"
			if strings.EqualFold(m.Role, "assistant") {
				role = "Assistant"
			}
			if utf8.RuneCountInString(c) > 2000 {
				c = truncateRunes(c, 2000)
			}
			line := role + ": " + c
			rc := utf8.RuneCountInString(line)
			if len(histParts) > 0 && rc > budget {
				break
			}
			histParts = append(histParts, line)
			budget -= rc + 2
			if budget <= 0 {
				break
			}
		}
		for i, j := 0, len(histParts)-1; i < j; i, j = i+1, j-1 {
			histParts[i], histParts[j] = histParts[j], histParts[i]
		}
	}

	var promptParts []string
	promptParts = append(promptParts, "[System Instructions]\n"+btwSystemPrompt)
	if contextExcerpt != "" {
		promptParts = append(promptParts, "[Main Conversation Context (Read-Only Excerpt)]\n"+contextExcerpt)
	}
	if len(histParts) > 0 {
		promptParts = append(promptParts, "[Previous Private /btw Side-Chat]\n"+strings.Join(histParts, "\n\n"))
	}
	promptParts = append(promptParts, "[Private /btw Question]\n"+question)
	fullPrompt := strings.Join(promptParts, "\n\n")

	runCtx, cancel := context.WithTimeout(ctx, btwTimeout)
	defer cancel()

	ephemeralThreadID := "btw-" + uuid.NewString()
	defer r.transport.ResetThread(actorTC.UserID, ephemeralThreadID)

	start := time.Now()
	var fullText lockedBuilder
	res, err := r.transport.RunTurn(runCtx, RunRequest{
		Tenant:         scopedTC,
		ThreadID:       ephemeralThreadID,
		Agent:          req.Agent,
		CWD:            roDir,
		Profile:        ProfileBtw,
		Prompt:         fullPrompt,
		AutoApprove:    false,
		Model:          req.Model,
		ThinkingEffort: req.Effort,
		OnEvent: func(ev StreamEvent) {
			if ev.Type == "text_delta" {
				if m, ok := ev.Data.(map[string]string); ok && m["text"] != "" {
					fullText.WriteString(m["text"])
					if onDelta != nil {
						onDelta(m["text"])
					}
				}
			}
		},
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		res = &RunResult{}
	}
	if res.DurationMs <= 0 {
		res.DurationMs = time.Since(start).Milliseconds()
	}

	usage := r.turnUsage("", req.Agent.ID, req.Model, res)
	if r.journal != nil && (usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.CostSource != projection.CostUnavailable) {
		_, _ = r.journal.AppendForUser(actorTC.UserID, journal.EventUsageRecorded, "", "", "", req.Agent.ID, usage)
	}

	return &BtwResult{
		Text:         fullText.String(),
		DurationMs:   res.DurationMs,
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		CostUSD:      usage.CostUSD,
	}, nil
}
