package learning

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func lessonAnswer(t *testing.T, topic, id, answer string, seed int, helped bool) View {
	t.Helper()
	r := Record{ID: id, Topic: topic, Version: rubric, Seed: seed}
	r, err := r.Add(Step{ID: "attempt-" + id, Kind: "submit", Value: answer, External: helped, At: time.Unix(123, 0)})
	require.NoError(t, err)
	v, err := Assess(r)
	require.NoError(t, err)
	return v
}

func TestLessonAttributionAndPracticeShareTheActualSubmission(t *testing.T) {
	g := CourseGraph()
	for _, tc := range []struct {
		answer, focus, action, next string
		helped                      bool
	}{
		{"6,4,5", "axes", "locate", "axes", false},
		{"4,5,6", "axes", "locate", "axes", false},
		{"3,6,5", "fields", "locate", "fields", false},
		{"4,5,5", "compose", "check", "compose", false},
		{"4,6,5", "compose", "vary", "boundary", false},
		{"4,6,5", "compose", "probe", "compose", true},
	} {
		v := lessonAnswer(t, "compose", "local", tc.answer, 0, tc.helped)
		plan := g.PlanLesson("base:compose", nil, &v)
		require.Equal(t, tc.action, plan.Action)
		require.Equal(t, tc.focus, plan.Focus)
		require.Equal(t, tc.next, v.Next.Topic)
		require.Equal(t, "unknown", plan.Steps[0].State)
		require.Equal(t, "unknown", plan.Steps[1].State)
		basis := plan.Steps[2].Basis[0]
		require.Equal(t, tc.helped, basis.Assisted)
		require.Equal(t, "attempt-local", basis.Step)
		require.True(t, basis.Current)
		require.NotContains(t, plan.Instruction, v.Task.ID)
		require.NotContains(t, plan.Instruction, v.Steps[0].Answer)
	}
	ambiguous := lessonAnswer(t, "axes", "same", "4,4,5", 0, false)
	require.Equal(t, "probe", g.PlanLesson("base:axes", nil, &ambiguous).Action)
	require.Nil(t, g.PlanLesson("base:compose", nil, &ambiguous))
}

func TestLessonOnlyRecomputesTheDependentStep(t *testing.T) {
	g := CourseGraph()
	plan := func(h ...View) *LessonPlan { return g.PlanLesson("base:compose", h, nil) }
	empty := plan()
	require.Equal(t, "example", empty.Action)
	fields := lessonAnswer(t, "fields", "fields", "3", 0, false)
	require.Equal(t, empty, plan(fields))
	fields.Saved = true
	p := plan(fields)
	require.Equal(t, "axes", p.Focus)
	require.Equal(t, "expand", p.Action)
	require.Equal(t, empty.Steps[1:], p.Steps[1:])
	other := lessonAnswer(t, "layout", "layout", "3,4", 0, false)
	other.Saved = true
	retired := fields
	retired.Task.ID = "old"
	retired.Task.Version = legacyRubric
	require.Equal(t, empty, plan(other, retired))
	require.Equal(t, p, plan(other, fields, fields))
	conflict := lessonAnswer(t, "fields", "contrary", "1", 0, false)
	conflict.Saved = true
	mixed := plan(conflict, fields)
	require.Equal(t, "mixed", mixed.Steps[0].State)
	require.Len(t, mixed.Steps[0].Basis, 2)
	require.Equal(t, mixed, plan(fields, conflict))
	require.Equal(t, "check", mixed.Action)
	require.Equal(t, p.Steps[1:], mixed.Steps[1:])
	g.Relations["cycle"] = KnowledgeRelation{ID: "cycle", From: "base:axes", To: "base:compose", Kind: "需要先理解"}
	g.Relations["other"] = KnowledgeRelation{ID: "other", From: "base:compose", To: "base:layout", Kind: "可能相关"}
	require.Equal(t, p, plan(other, fields))
	g.Relations["issue"] = KnowledgeRelation{ID: "issue", From: "base:axes", To: "base:layout", Kind: "有分歧"}
	held := plan(fields)
	require.Equal(t, "verify", held.Action)
	require.Equal(t, "disputed", held.Steps[1].State)
	require.Equal(t, p.Steps[0], held.Steps[0])
	g.Revoked["issue"] = true
	require.Equal(t, p, plan(fields))
	require.Nil(t, g.PlanLesson(FirstPoint, []View{fields}, nil))
}

func TestLessonDoesNotUpgradeRetries(t *testing.T) {
	g := CourseGraph()
	for _, tc := range []struct{ first, second, state string }{
		{"3", "1", "mixed"}, {"1", "3", "conflict"},
	} {
		r := Record{ID: "q", Topic: "fields", Version: rubric, Steps: []Step{
			{ID: "a", Kind: "submit", Value: tc.first}, {ID: "b", Kind: "submit", Value: tc.second},
		}}
		v, err := Assess(r)
		require.NoError(t, err)
		p := g.PlanLesson("base:fields", nil, &v)
		require.Equal(t, tc.state, p.Steps[0].State)
		require.Equal(t, "a", p.Steps[0].Basis[0].Step)
		require.Equal(t, "check", p.Action)
	}
}

func TestLessonDirectUnconditionalPremiseCanAdjustAnUngradedExplanation(t *testing.T) {
	g := CourseGraph()
	v := lessonAnswer(t, "fields", "source", "3", 0, false)
	v.Saved = true
	g.Mentions["custom"] = KnowledgeMention{ID: "custom", Name: "字段数量"}
	plan := func() *LessonPlan { return g.PlanLesson("custom", []View{v}, nil) }
	require.Nil(t, plan())
	link := KnowledgeRelation{ID: "r", From: "custom", To: "base:fields", Kind: "需要先理解"}
	g.Relations["r"] = link
	p := plan()
	require.Equal(t, "expand", p.Action)
	require.Equal(t, "r", p.Steps[0].Relation)
	require.Equal(t, "unknown", p.Steps[1].State)
	for _, r := range []KnowledgeRelation{
		{From: "custom", To: "base:fields", Kind: "需要先理解", Network: "path"},
		{From: "custom", To: "base:fields", Kind: "需要先理解", Condition: "仅在特定场景"},
		{From: "custom", To: "base:fields", Kind: "可以类比"},
		{From: "base:fields", To: "custom", Kind: "需要先理解"},
	} {
		g.Relations["r"] = r
		require.Nil(t, plan())
	}
	g.Relations["r"] = link
	g.Mappings["same"] = KnowledgeMapping{ID: "same", Left: "custom", Right: "base:fields"}
	require.Nil(t, plan())
}

func TestLessonReplaysTheFeedbackActuallyShown(t *testing.T) {
	r, err := Select("id", Decision{Topic: "compose"}, 0, time.Now())
	require.NoError(t, err)
	r, err = r.Add(Step{Kind: "submit", ID: "s", Value: "6,4,5"})
	require.NoError(t, err)
	v, err := Assess(r)
	require.NoError(t, err)
	require.Contains(t, v.Steps[0].Text, "轴名")
	r.TeacherVersion = teacherVersion
	old, err := Assess(r)
	require.NoError(t, err)
	require.NotEqual(t, v.Steps[0].Text, old.Steps[0].Text)
	require.Equal(t, "axes", old.Steps[0].Focus)
	require.Equal(t, v.Judgement, old.Judgement)
}
