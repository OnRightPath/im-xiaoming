package learning

import (
	"errors"
	"sort"
	"strings"
)

type KnowledgeMention struct {
	Scale     string `json:"scale,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Chapter   string `json:"chapter,omitempty"`
	Question  string `json:"question,omitempty"`
	Answer    string `json:"answer,omitempty"`
	Domain    bool   `json:"domain,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Statement string `json:"statement"`
	Source    string `json:"source"`
	Condition string `json:"condition,omitempty"`
}

type KnowledgeRelation struct {
	Network   string `json:"network,omitempty"`
	Domain    bool   `json:"domain,omitempty"`
	ID        string `json:"id"`
	From      string `json:"from"`
	To        string `json:"to"`
	Kind      string `json:"kind"`
	Condition string `json:"condition,omitempty"`
	Source    string `json:"source"`
}

type KnowledgeMapping struct {
	ID     string `json:"id"`
	Left   string `json:"left"`
	Right  string `json:"right"`
	Reason string `json:"reason"`
}

// A learner's statement references a point. It is not a new concept,
// a domain fact, or a scored observation.
type KnowledgeNote struct {
	Experiences []string `json:"experiences,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	Also        []string `json:"also,omitempty"`
	Edge        string   `json:"edge,omitempty"`
	Method      string   `json:"method,omitempty"`
	Ref         string   `json:"ref,omitempty"`
	Reuse       bool     `json:"reuse,omitempty"`
	Explain     bool     `json:"explain,omitempty"`
	Result      string   `json:"result,omitempty"` // resolved for the owner at read time only

	ID     string `json:"id"`
	Point  string `json:"point"`
	Text   string `json:"text"`
	Source string `json:"source"`
}

type KnowledgeChange struct {
	Allow    *bool              `json:"allow,omitempty"`
	Note     *KnowledgeNote     `json:"note,omitempty"`
	Action   string             `json:"action"`
	ID       string             `json:"id"`
	Mention  *KnowledgeMention  `json:"mention,omitempty"`
	Relation *KnowledgeRelation `json:"relation,omitempty"`
	Mapping  *KnowledgeMapping  `json:"mapping,omitempty"`
}

type KnowledgeGraph struct {
	Notes     map[string]KnowledgeNote     `json:"notes,omitempty"`
	Mentions  map[string]KnowledgeMention  `json:"mentions"`
	Relations map[string]KnowledgeRelation `json:"relations"`
	Mappings  map[string]KnowledgeMapping  `json:"mappings"`
	Revoked   map[string]bool              `json:"revoked"`
}

func NewKnowledgeGraph() *KnowledgeGraph {
	return &KnowledgeGraph{Notes: map[string]KnowledgeNote{}, Mentions: map[string]KnowledgeMention{}, Relations: map[string]KnowledgeRelation{}, Mappings: map[string]KnowledgeMapping{}, Revoked: map[string]bool{}}
}

// Check endpoints again after withdrawal, including both ends of a cited relation.
func (g *KnowledgeGraph) NoteVisible(n KnowledgeNote) bool {
	if g.Revoked[n.ID] || !g.available(n.Point) {
		return false
	}
	seen := map[string]bool{n.Point: true}
	for _, id := range n.Also {
		if !g.available(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	if n.Edge != "" {
		r, ok := g.Relations[n.Edge]
		if !ok || g.Revoked[n.Edge] || !seen[r.From] || !seen[r.To] {
			return false
		}
	}
	return true
}

// Experience links are chosen explicitly. A shared topic alone is insufficient.
func (g *KnowledgeGraph) HasExperience(id string) bool {
	n, ok := g.Notes[id]
	if !ok || !g.NoteVisible(n) {
		return false
	}
	switch n.Kind {
	case "practice", "episode", "task", "teaching":
		return true
	}
	return false
}

func (graph *KnowledgeGraph) Apply(change KnowledgeChange) error {
	invalid := errors.New("知识关系无效或依据已撤回")
	if strings.TrimSpace(change.ID) == "" {
		return invalid
	}
	_, mentionExists := graph.Mentions[change.ID]
	_, relationExists := graph.Relations[change.ID]
	_, mappingExists := graph.Mappings[change.ID]
	_, noteExists := graph.Notes[change.ID]
	occupied := mentionExists || relationExists || mappingExists || noteExists
	if change.Action == "reuse" || change.Action == "explain" {
		n, ok := graph.Notes[change.ID]
		if !ok || n.Kind != "practice" || !graph.NoteVisible(n) || change.Allow == nil {
			return invalid
		}
		permission := &n.Reuse
		if change.Action == "explain" {
			permission = &n.Explain
		}
		if *permission == *change.Allow {
			return invalid
		}
		*permission = *change.Allow
		graph.Notes[change.ID] = n
		return nil
	}
	if change.Action == "revise" {
		if !occupied || graph.Revoked[change.ID] || strings.HasPrefix(change.ID, BasePrefix) {
			return invalid
		}
		switch {
		case mentionExists && change.Mention != nil && change.Mention.Domain == graph.Mentions[change.ID].Domain:
			change.Action = "mention"
		case noteExists && change.Note != nil && graph.Notes[change.ID].Ref == "" && change.Note.Ref == "":
			change.Action = "note"
		case relationExists && change.Relation != nil:
			r := graph.Relations[change.ID]
			if r.Domain != change.Relation.Domain || r.From != change.Relation.From || r.To != change.Relation.To {
				return invalid
			}
			change.Action = "relation"
		default:
			return invalid
		}
	} else if change.Action != "withdraw" && occupied {
		return invalid
	}
	switch change.Action {
	case "note":
		n := change.Note
		if n == nil || n.ID != change.ID || !graph.NoteVisible(*n) || n.Result != "" || n.Explain || len(n.Also) > 32 {
			return invalid
		}
		if len(n.Experiences) > 0 {
			if len(n.Experiences) > 32 || n.Kind != "" && n.Kind != "understanding" && n.Kind != "reflection" {
				return invalid
			}
			seen := map[string]bool{}
			for _, id := range n.Experiences {
				if id == n.ID || seen[id] || !graph.HasExperience(id) {
					return invalid
				}
				seen[id] = true
			}
		}
		switch n.Kind {
		case "practice", "episode":
			if n.Ref == "" || n.Method != "" || n.Text != "" || n.Source != "" || n.Reuse && n.Kind != "practice" {
				return invalid
			}
			for _, old := range graph.Notes {
				if old.Ref == n.Ref && old.Kind == n.Kind && graph.NoteVisible(old) {
					return invalid
				}
			}
		case "", "understanding", "reflection", "teaching", "task":
			if n.Reuse || n.Ref != "" || strings.TrimSpace(n.Text) == "" || strings.TrimSpace(n.Source) == "" ||
				(n.Kind == "teaching") != (strings.TrimSpace(n.Method) != "") {
				return invalid
			}
		default:
			return invalid
		}
		graph.Notes[n.ID] = *n
	case "mention":
		value := change.Mention
		if value == nil || value.ID != change.ID || strings.TrimSpace(value.Name) == "" || strings.TrimSpace(value.Statement) == "" || strings.TrimSpace(value.Source) == "" {
			return invalid
		}
		switch value.Scale {
		case "", "component", "schema", "model":
		default:
			return invalid
		}
		graph.Mentions[change.ID] = *value
	case "relation":
		value := change.Relation
		if value == nil || value.ID != change.ID || !graph.available(value.From) || !graph.available(value.To) || strings.TrimSpace(value.Kind) == "" || strings.TrimSpace(value.Source) == "" {
			return invalid
		}
		if value.Domain && (!graph.Mentions[value.From].Domain || !graph.Mentions[value.To].Domain) {
			return invalid
		}
		switch value.Network {
		case "", "structure":
		case "path":
			if value.Domain {
				return invalid
			}
		default:
			return invalid
		}
		graph.Relations[change.ID] = *value
	case "mapping":
		value := change.Mapping
		if value == nil || value.ID != change.ID || value.Left == value.Right || !graph.available(value.Left) || !graph.available(value.Right) || strings.TrimSpace(value.Reason) == "" {
			return invalid
		}
		graph.Mappings[change.ID] = *value
	case "withdraw":
		if !occupied || graph.Revoked[change.ID] || strings.HasPrefix(change.ID, BasePrefix) {
			return invalid
		}
		graph.Revoked[change.ID] = true
	default:
		return invalid
	}
	return nil
}

func (graph *KnowledgeGraph) available(id string) bool {
	_, ok := graph.Mentions[id]
	return ok && !graph.Revoked[id]
}

func (graph *KnowledgeGraph) Equivalents(id string) []string {
	if !graph.available(id) {
		return nil
	}
	visited := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for key, mapping := range graph.Mappings {
			if graph.Revoked[key] || !graph.available(mapping.Left) || !graph.available(mapping.Right) {
				continue
			}
			next := ""
			if mapping.Left == current {
				next = mapping.Right
			}
			if mapping.Right == current {
				next = mapping.Left
			}
			if next != "" && !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	result := make([]string, 0, len(visited))
	for name := range visited {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

func (graph *KnowledgeGraph) Related(id string) []KnowledgeRelation {
	members := graph.Equivalents(id)
	if len(members) == 0 {
		return nil
	}
	member := map[string]bool{}
	for _, entry := range members {
		member[entry] = true
	}
	var result []KnowledgeRelation
	for key, relation := range graph.Relations {
		if !graph.Revoked[key] && graph.available(relation.From) && graph.available(relation.To) && (member[relation.From] || member[relation.To]) {
			result = append(result, relation)
		}
	}
	sort.Slice(result, func(left, right int) bool { return result[left].ID < result[right].ID })
	return result
}
