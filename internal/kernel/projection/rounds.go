package projection

import (
	"iter"
	"slices"
	"strings"

	"im-xiaoming/internal/pkg/grouprouting"
)

// Old messages had no binding. Recover only from the thread at the event's
// sequence. Display names and membership in today's roster prove nothing.
func (th *ThreadView) restoreTargets(ids []string, text string) []string {
	if ids != nil || th == nil || grouprouting.HasMention(text) {
		return ids
	}
	return th.DefaultIsolationTargets(text)
}

// DefaultIsolationTargets uses only journaled IDs. A live user mention instead
// requires the actor to resolve the roster and persist its selection.
func (th *ThreadView) DefaultIsolationTargets(text string) []string {
	recipients := []string{th.AgentID}
	if th.Kind == "group" && len(th.GroupMembers) > 0 {
		recipients = th.GroupMembers
		if th.GroupMode != "free" || grouprouting.IsSlashCommand(text) {
			if th.GroupHostID != "" {
				recipients = []string{th.GroupHostID}
			} else {
				recipients = recipients[:1]
			}
		}
	}
	targets := []string{}
	for _, id := range recipients {
		if strings.HasPrefix(id, "isolated-") {
			targets = append(targets, id)
		}
	}
	return targets
}

// Legacy revisions contain the entire queue, including unchanged items.
// Moving a message after an agent switch must retain its earlier binding.
func (th *ThreadView) restoreQueueTargets(items []QueueItem) {
	prior := make(map[string]QueueItem, len(th.Queue))
	for _, item := range th.Queue {
		prior[item.ID] = item
	}
	for i, item := range items {
		if item.IsolatedTargets != nil {
			continue
		}
		old, found := prior[item.ID]
		if found && (old.Content == item.Content || !RoundTargets(old.IsolatedTargets).Native()) {
			items[i].IsolatedTargets = old.IsolatedTargets
			continue
		}
		items[i].IsolatedTargets = th.restoreTargets(nil, item.Content)
	}
}

type RoundTargets []string

func (r RoundTargets) Native() bool { return r != nil && len(r) == 0 }

// DialogueRounds keeps a user message and all replies on the same side of
// the isolation boundary for retries, titles, history and search.
func DialogueRounds(turns []*TurnView) iter.Seq2[[]*TurnView, RoundTargets] {
	return func(yield func([]*TurnView, RoundTargets) bool) {
		for len(turns) != 0 {
			end := 1
			for end < len(turns) && turns[end].Role != "user" {
				end++
			}
			round := turns[:end:end]
			if !yield(round, roundTargets(round)) {
				return
			}
			turns = turns[end:]
		}
	}
}

func roundTargets(round []*TurnView) RoundTargets {
	targets := slices.Clone(round[0].IsolatedTargets)
	if len(targets) > 0 {
		return targets
	}
	// Legacy mentions have no trustworthy target until a reply establishes it.
	completed := false
	for _, t := range round {
		if t.Role != "assistant" {
			continue
		}
		if strings.HasPrefix(t.ActorID, "isolated-") || slices.ContainsFunc(t.Permissions, func(p PermissionView) bool {
			return p.Kind == "project.export"
		}) {
			if !slices.Contains(targets, t.ActorID) {
				targets = append(targets, t.ActorID)
			}
		} else if t.Status == "done" {
			completed = true
		}
	}
	if targets != nil {
		return targets
	}
	if round[0].Role != "user" || completed && len(grouprouting.IsolatedMentions(round[0].Content)) == 0 {
		return []string{}
	}
	return nil
}

func (s *TenantState) RetryMessage(threadID, id string) (UserMessage, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for round, targets := range DialogueRounds(s.Turns[threadID]) {
		if t := round[0]; t.ID == id && t.Role == "user" {
			return UserMessage{PracticeAgent: t.PracticeAgent, PracticeWorkspace: t.PracticeWorkspace, AccessID: t.AccessID, Content: t.Content, IsolatedTargets: targets}, true
		}
	}
	return UserMessage{}, false
}
