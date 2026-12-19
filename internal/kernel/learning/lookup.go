package learning

import "strings"

// CourseLookup is intentionally built from the embedded curriculum. The MCP
// handler never needs to load a workspace graph, learner history or assessments.
type CourseLookup struct {
	Catalog string             `json:"catalog"`
	Matches []KnowledgeMention `json:"matches"`
	Board   *CourseBoard       `json:"board,omitempty"`
}

type CourseBoard struct {
	Kind  string              `json:"kind"`
	Title string              `json:"title"`
	Nodes []KnowledgeMention  `json:"nodes"`
	Edges []KnowledgeRelation `json:"edges"`
}

// LookupCourse returns candidates in curriculum order. Only an unambiguous
// match yields a diagram, limited to one hop and the inline board budget.
func LookupCourse(query string) CourseLookup {
	result := CourseLookup{Catalog: CatalogID(), Matches: []KnowledgeMention{}}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return result
	}
	var exact []KnowledgeMention
	for _, n := range curriculum.Nodes {
		if n.ID == q {
			exact = []KnowledgeMention{n}
			break
		}
		if strings.EqualFold(n.Name, q) {
			exact = append(exact, n)
		}
		if strings.Contains(strings.ToLower(strings.Join([]string{n.ID, n.Name, n.Subject, n.Chapter}, " ")), q) {
			result.Matches = append(result.Matches, n)
		}
	}
	if len(exact) > 0 {
		result.Matches = exact
	}
	if len(result.Matches) != 1 {
		return result
	}
	point := result.Matches[0]
	board := &CourseBoard{Kind: "graph", Title: point.Name, Nodes: []KnowledgeMention{point}}
	included := map[string]bool{point.ID: true}
	for _, edge := range curriculum.Edges {
		if edge.From != point.ID && edge.To != point.ID {
			continue
		}
		other := edge.From
		if other == point.ID {
			other = edge.To
		}
		if len(board.Edges) == 32 {
			break
		}
		if !included[other] && len(included) >= 16 {
			continue
		}
		included[other] = true
		board.Edges = append(board.Edges, edge)
	}
	if len(board.Edges) > 0 {
		for _, n := range curriculum.Nodes {
			if n.ID != point.ID && included[n.ID] {
				board.Nodes = append(board.Nodes, n)
			}
		}
		result.Board = board
	}
	return result
}
