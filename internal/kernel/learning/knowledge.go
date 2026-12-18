package learning

import (
	"errors"
	"sort"
	"strings"
)

type KnowledgeMention struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Statement string `json:"statement"`
	Source    string `json:"source"`
	Condition string `json:"condition,omitempty"`
}

type KnowledgeRelation struct {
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

type KnowledgeChange struct {
	Action   string             `json:"action"`
	ID       string             `json:"id"`
	Mention  *KnowledgeMention  `json:"mention,omitempty"`
	Relation *KnowledgeRelation `json:"relation,omitempty"`
	Mapping  *KnowledgeMapping  `json:"mapping,omitempty"`
}

type KnowledgeGraph struct {
	Mentions  map[string]KnowledgeMention  `json:"mentions"`
	Relations map[string]KnowledgeRelation `json:"relations"`
	Mappings  map[string]KnowledgeMapping  `json:"mappings"`
	Revoked   map[string]bool              `json:"revoked"`
}

func NewKnowledgeGraph() *KnowledgeGraph {
	return &KnowledgeGraph{Mentions: map[string]KnowledgeMention{}, Relations: map[string]KnowledgeRelation{}, Mappings: map[string]KnowledgeMapping{}, Revoked: map[string]bool{}}
}

func (graph *KnowledgeGraph) Apply(change KnowledgeChange) error {
	invalid := errors.New("知识关系无效或依据已撤回")
	if strings.TrimSpace(change.ID) == "" {
		return invalid
	}
	_, mentionExists := graph.Mentions[change.ID]
	_, relationExists := graph.Relations[change.ID]
	_, mappingExists := graph.Mappings[change.ID]
	switch change.Action {
	case "mention":
		value := change.Mention
		if value == nil || value.ID != change.ID || mentionExists || relationExists || mappingExists || strings.TrimSpace(value.Name) == "" || strings.TrimSpace(value.Statement) == "" || strings.TrimSpace(value.Source) == "" {
			return invalid
		}
		graph.Mentions[change.ID] = *value
	case "relation":
		value := change.Relation
		if value == nil || value.ID != change.ID || mentionExists || relationExists || mappingExists || !graph.available(value.From) || !graph.available(value.To) || strings.TrimSpace(value.Kind) == "" || strings.TrimSpace(value.Source) == "" {
			return invalid
		}
		graph.Relations[change.ID] = *value
	case "mapping":
		value := change.Mapping
		if value == nil || value.ID != change.ID || mentionExists || relationExists || mappingExists || value.Left == value.Right || !graph.available(value.Left) || !graph.available(value.Right) || strings.TrimSpace(value.Reason) == "" {
			return invalid
		}
		graph.Mappings[change.ID] = *value
	case "withdraw":
		if !mentionExists && !relationExists && !mappingExists {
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
