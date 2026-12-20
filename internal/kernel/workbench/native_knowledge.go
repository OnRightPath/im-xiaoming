package workbench

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
)

func (s *Service) nativeKnowledge(r actor.RunRequest, name string, a map[string]string) (any, error) {
	req := graphRequest{Workspace: r.WorkspaceID}
	raw, _ := json.Marshal(req)
	data, err := s.graphCommand(r.Tenant, raw)
	if err != nil {
		return nil, err
	}
	points := data["graph"].(*learning.KnowledgeGraph).Mentions
	req.Revision = data["revision"].(uint64)
	revision := strconv.FormatUint(req.Revision, 10)
	if name == "knowledge_list" {
		q := strings.ToLower(strings.TrimSpace(a["query"]))
		ids := []string{}
		for id, p := range points {
			if !p.Domain && id > a["after"] && strings.Contains(strings.ToLower(id+" "+p.Name+" "+p.Statement), q) {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		items := []map[string]string{}
		result := map[string]any{"revision": revision}
		for i, id := range ids {
			if i == 20 {
				result["next"] = ids[i-1]
				break
			}
			p := points[id]
			items = append(items, map[string]string{"id": id, "name": p.Name, "content": p.Statement, "source": p.Source})
		}
		result["items"] = items
		return result, nil
	}
	if a["revision"] != revision {
		return nil, policy.ErrInvalidInput
	}
	p, ok := points[a["id"]]
	change := learning.KnowledgeChange{}
	if name == "knowledge_create" {
		p = learning.KnowledgeMention{ID: uuid.NewString(), Source: "对话"}
		change.Action = "mention"
	} else {
		if !ok || p.Domain {
			return nil, policy.ErrNotFound
		}
		change.Action = "revise"
	}
	change.ID = p.ID
	if name == "knowledge_delete" {
		change.Action = "withdraw"
	} else {
		for k, dst := range map[string]*string{"name": &p.Name, "content": &p.Statement, "source": &p.Source} {
			if v, present := a[k]; present {
				*dst = v
			}
		}
		if name == "knowledge_update" && p == points[p.ID] {
			return nil, policy.ErrInvalidInput
		}
		change.Mention = &p
	}
	// Only the scoped edit from the active chat reaches the journal.
	req.Change = &change
	req.Confirmed = true
	raw, _ = json.Marshal(req)
	saved, err := s.graphCommand(r.Tenant, raw)
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": p.ID, "revision": strconv.FormatUint(saved["revision"].(uint64), 10)}, nil
}
