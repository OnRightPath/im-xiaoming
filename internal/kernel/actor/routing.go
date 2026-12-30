package actor

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/pkg/grouprouting"
	"im-xiaoming/internal/store"
)

func (r *Runtime) isAgentCallable(tc *tenant.Context, ag *store.AgentRecord) bool {
	return ag != nil && ag.Enabled && tc.AllowsAgent(ag.ID) && (!ag.AdminOnly || tc.IsAdmin())
}

func (r *Runtime) callableAgentsForThread(tc *tenant.Context, th *projection.ThreadView) ([]*store.AgentRecord, error) {
	if r.control == nil {
		return nil, nil
	}
	all, err := r.control.ListAgents()
	if err != nil {
		return nil, err
	}
	return r.agentRoster(tc, th, all, false), nil
}

// Keep group members first when aliases overlap. During mention parsing retain
// disabled isolated aliases so they can be denied instead of falling through.
func (r *Runtime) agentRoster(tc *tenant.Context, th *projection.ThreadView, all []*store.AgentRecord, mentions bool) []*store.AgentRecord {
	var out []*store.AgentRecord
	byID := make(map[string]*store.AgentRecord, len(all))
	for _, ag := range all {
		if r.isAgentCallable(tc, ag) || mentions && ag.IsIsolated() {
			byID[ag.ID] = ag
		}
	}
	if th != nil && th.Kind == "group" {
		for _, id := range th.GroupMembers {
			if ag := byID[id]; ag != nil {
				out = append(out, ag)
				delete(byID, id)
			}
		}
	}
	for _, ag := range all {
		if byID[ag.ID] != nil {
			out = append(out, ag)
		}
	}
	return out
}

// Collaborators can chat without invoking an agent. Owners keep their default
// routing, including group selection, while shared execution excludes isolated agents.
func (r *Runtime) sharedTargets(ownerID int64, tc *tenant.Context, th *projection.ThreadView, prompt string) ([]*store.AgentRecord, error) {
	targets, err := r.resolveSharedMentions(tc, th, prompt)
	if err != nil || len(targets) > 0 || ownerID != tc.UserID {
		return targets, err
	}
	targets, err = r.resolveTargetAgents(tc, th, prompt)
	for _, ag := range targets {
		if ag.IsIsolated() {
			return nil, policy.ErrAgentDenied
		}
	}
	return targets, err
}

// resolveSharedMentions parses explicit @agent mentions in a shared thread against ALL
// enabled agents (plus isolated aliases), rejecting any isolated or disallowed/adminOnly
// mention with policy.ErrAgentDenied BEFORE persisting the message.
func (r *Runtime) resolveSharedMentions(actorTC *tenant.Context, th *projection.ThreadView, prompt string) ([]*store.AgentRecord, error) {
	if IsSlashCommand(prompt) || !strings.ContainsAny(prompt, "@＠") {
		return nil, nil
	}
	if len(grouprouting.IsolatedMentions(prompt)) > 0 {
		return nil, policy.ErrAgentDenied
	}
	if r.control == nil {
		return nil, nil
	}
	all, err := r.control.ListAgents()
	if err != nil {
		return nil, err
	}
	// Include ALL enabled agents and ALL isolated agents so disallowed/adminOnly/isolated
	// mentions are caught and rejected with 403 rather than silently falling back to human-only.
	var candidates []*store.AgentRecord
	byID := make(map[string]*store.AgentRecord, len(all))
	for _, ag := range all {
		if ag != nil && (ag.Enabled || ag.IsIsolated()) {
			byID[ag.ID] = ag
		}
	}
	if th != nil && th.Kind == "group" {
		for _, id := range th.GroupMembers {
			if ag := byID[id]; ag != nil {
				candidates = append(candidates, ag)
				delete(byID, id)
			}
		}
	}
	for _, ag := range all {
		if ag != nil && byID[ag.ID] != nil {
			candidates = append(candidates, ag)
		}
	}
	matched := matchMentionedAgents(prompt, candidates)
	for _, ag := range matched {
		if ag.IsIsolated() {
			return nil, fmt.Errorf("%w: isolated agent cannot run in shared thread", policy.ErrAgentDenied)
		}
		if !r.isAgentCallable(actorTC, ag) {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, ag.ID)
		}
	}
	return matched, nil
}

func (r *Runtime) resolveTargetAgents(tc *tenant.Context, th *projection.ThreadView, prompt string) ([]*store.AgentRecord, error) {
	targets, err := r.selectAgents(tc, th, prompt)
	if err != nil {
		return nil, err
	}
	for _, ag := range targets {
		if ag.IsIsolated() != targets[0].IsIsolated() {
			return nil, errors.New("请分开发送给隔离代理和普通代理")
		}
	}
	return targets, nil
}

func (r *Runtime) selectAgents(tc *tenant.Context, th *projection.ThreadView, prompt string) ([]*store.AgentRecord, error) {
	var out []*store.AgentRecord
	command := IsSlashCommand(prompt)
	if r.control == nil {
		return nil, errors.New("no enabled agent available")
	}
	if !command && strings.ContainsAny(prompt, "@＠") {
		all, err := r.control.ListAgents()
		if err != nil {
			return nil, err
		}
		matched := matchMentionedAgents(prompt, r.agentRoster(tc, th, all, true))
		for _, ag := range matched {
			if !r.isAgentCallable(tc, ag) {
				return nil, policy.ErrAgentDenied
			}
		}
		// Reserved IDs must match an actual isolated recipient, even after removal.
		for _, id := range grouprouting.IsolatedMentions(prompt) {
			if !slices.ContainsFunc(matched, func(ag *store.AgentRecord) bool {
				return ag.IsIsolated() && (strings.EqualFold(ag.ID, id) || strings.EqualFold(ag.ID, strings.TrimRight(id, ".")))
			}) {
				return nil, policy.ErrAgentDenied
			}
		}
		if len(matched) > 0 {
			return matched, nil
		}
	}

	if th.Kind != "group" || len(th.GroupMembers) == 0 {
		if th.AgentID != "" {
			if !tc.AllowsAgent(th.AgentID) {
				return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, th.AgentID)
			}
			if r.control != nil {
				if ag, err := r.control.GetAgent(th.AgentID); err == nil && ag != nil && ag.AdminOnly && !tc.IsAdmin() {
					return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, th.AgentID)
				}
			}
		}
		if ag := r.pickAgent(tc, th.AgentID); ag != nil && (!command || th.AgentID == "" || ag.ID == th.AgentID) {
			return []*store.AgentRecord{ag}, nil
		}
		return nil, errors.New("no enabled agent available")
	}

	if th.GroupMode == "free" && !command {
		for _, id := range th.GroupMembers {
			if ag, err := r.control.GetAgent(id); err == nil && r.isAgentCallable(tc, ag) {
				out = append(out, ag)
			} else if strings.HasPrefix(id, "isolated-") {
				return nil, policy.ErrAgentDenied
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("%w: no authorized group member available", policy.ErrAgentDenied)
		}
		return out, nil
	}

	hostID := groupHostID(th)
	if hostID != "" && !tc.AllowsAgent(hostID) {
		return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, hostID)
	}
	if ag, err := r.control.GetAgent(hostID); err == nil && r.isAgentCallable(tc, ag) {
		out = append(out, ag)
		return out, nil
	}
	if hostID != "" && r.control != nil {
		if ag, err := r.control.GetAgent(hostID); err == nil && ag != nil && ag.AdminOnly && !tc.IsAdmin() {
			return nil, fmt.Errorf("%w: %s", policy.ErrAgentDenied, hostID)
		}
	}
	return nil, errors.New("no enabled agent available")
}

type mentionAlias struct {
	text  string
	runes []rune
	agent *store.AgentRecord
	tier  int // 0 = exact agent ID, 1 = single-token display name, 2 = multi-word display name
	rank  int
}

func isASCIIIdentRune(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '_' || r == '-'
}

func isASCIIAlphaNum(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9')
}

// matchMentionedAgents finds unique callable agents mentioned via '@' or full-width '＠'
// in order of appearance, skipping fenced/inline code blocks (including unclosed fences)
// and email-like prefixes.
// Exact Agent IDs always take priority over display names so picking "@codex" followed by
// prose like "qq 登录是什么问题" never gets hijacked by another agent named "Codex qq".
func matchMentionedAgents(text string, candidates []*store.AgentRecord) []*store.AgentRecord {
	if len(candidates) == 0 || !strings.ContainsAny(text, "@＠") {
		return nil
	}
	stripped := grouprouting.MentionText(text)
	if !strings.ContainsAny(stripped, "@＠") {
		return nil
	}

	aliases := make([]mentionAlias, 0, len(candidates)*2)
	for rank, ag := range candidates {
		if ag == nil {
			continue
		}
		id := strings.TrimSpace(ag.ID)
		if id != "" {
			aliases = append(aliases, mentionAlias{text: id, runes: []rune(id), agent: ag, tier: 0, rank: rank})
		}
		name := strings.TrimSpace(ag.Name)
		if name != "" && !strings.EqualFold(name, id) {
			tier := 1
			if strings.ContainsAny(name, " \t") {
				tier = 2
			}
			aliases = append(aliases, mentionAlias{text: name, runes: []rune(name), agent: ag, tier: tier, rank: rank})
		}
	}
	if len(aliases) == 0 {
		return nil
	}
	sort.SliceStable(aliases, func(i, j int) bool {
		if aliases[i].tier != aliases[j].tier {
			return aliases[i].tier < aliases[j].tier
		}
		if len(aliases[i].runes) != len(aliases[j].runes) {
			return len(aliases[i].runes) > len(aliases[j].runes)
		}
		return aliases[i].rank < aliases[j].rank
	})

	runes := []rune(stripped)
	var out []*store.AgentRecord
	picked := map[string]bool{}

	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' && runes[i] != '＠' {
			continue
		}
		if i > 0 && grouprouting.DisallowedBeforeMention(runes[i-1]) {
			continue
		}
		rest := runes[i+1:]
		if len(rest) == 0 {
			break
		}
		for _, al := range aliases {
			n := len(al.runes)
			if len(rest) < n {
				continue
			}
			if !strings.EqualFold(string(rest[:n]), al.text) {
				continue
			}
			if n < len(rest) {
				next := rest[n]
				if next == '@' || next == '＠' {
					continue
				}
				lastAlias := al.runes[n-1]
				if isASCIIIdentRune(lastAlias) {
					if isASCIIIdentRune(next) {
						continue
					}
					if next == '.' && n+1 < len(rest) && isASCIIAlphaNum(rest[n+1]) {
						continue
					}
				}
			}
			if !picked[al.agent.ID] {
				picked[al.agent.ID] = true
				out = append(out, al.agent)
			}
			i += n
			break
		}
	}
	return out
}
