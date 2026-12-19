package learning

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEpisodeMetricsKeepFirstOpportunityAndMissingEvidence(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a := Episode{ID: "a", Origin: TaskAnchor{ThreadID: "first"}, Topic: "shape", Method: "guide", Report: "self",
		First: &Attempt{Seq: 1, At: at, Result: "match"}, Rule: &AxisChange{Order: []string{"B", "T"}, Axis: "B", Size: 6}}
	b := Episode{ID: "b", Origin: TaskAnchor{ThreadID: "next"}, Topic: a.Topic, Previous: a.ID, Created: at.Add(24 * time.Hour), Report: "self",
		First: &Attempt{Seq: 2, At: at.Add(24 * time.Hour), Result: "mismatch"}, Rule: &AxisChange{Order: []string{"B", "T"}, Axis: "T", Size: 9}}
	c := b
	c.ID = "c"
	c.First = &Attempt{Seq: 3, At: at.Add(25 * time.Hour), Result: "match"}
	now := at.Add(31 * 24 * time.Hour)
	want := EpisodeMetrics{Saved: 4, First: EditCounts{Total: 3, Unaided: 2, Conflict: 1},
		Delayed: EditCounts{Total: 1, Conflict: 1}, OtherThread: 1, Pending: 2}
	// Saving a hypothesis or retrying successfully cannot erase the miss.
	note := Episode{ID: "note", Hypothesis: &Hypothesis{}}
	require.Equal(t, want, MeasureEpisodes([]Episode{note, c, b, a}, now))
	require.Equal(t, want, MeasureEpisodes([]Episode{a, b, c, note}, now))
	require.Equal(t, 1, MeasureEpisodes([]Episode{a}, now).Missing)
	require.Zero(t, MeasureEpisodes(nil, now))
	b.First.Uncertain = true
	require.Equal(t, EditCounts{Total: 1, Unknown: 1}, MeasureEpisodes([]Episode{a, b, c}, now).Delayed)
	b.Report = "help"
	require.Equal(t, EditCounts{Total: 1, Assisted: 1}, MeasureEpisodes([]Episode{a, b, c}, now).Delayed)
	b.Rule = nil
	require.Equal(t, 1, MeasureEpisodes([]Episode{a, b, c}, now).Excluded)
	require.Empty(t, EpisodeComparisons(a.Topic, []Episode{a, b, c}))
	c.Created = at.Add(30 * 24 * time.Hour)
	require.Equal(t, 1, MeasureEpisodes([]Episode{a, c}, now).Delayed.Unaided)
	for _, change := range []func(*Episode){
		func(e *Episode) { e.Created = e.Created.Add(time.Second) },
		func(e *Episode) { e.Created = at.Add(23 * time.Hour) },
		func(e *Episode) { e.Topic = "other" },
		func(e *Episode) { e.Rule = &AxisChange{Order: a.Rule.Order, Axis: a.Rule.Axis, Size: 8} },
		func(e *Episode) { e.Rule = &AxisChange{Order: []string{"X", "Y"}, Axis: "X", Size: 8} },
	} {
		changed := c
		change(&changed)
		got := MeasureEpisodes([]Episode{a, changed}, now)
		require.Equal(t, 1, got.Excluded)
		require.Zero(t, got.Delayed)
	}
}

func TestLearningDirectionDecisions(t *testing.T) {
	for _, s := range []struct {
		name  string
		input LearningContext
		want  string
	}{
		{"read-on", LearningContext{Intent: "quick", Prior: "conflict"}, "solve"},
		{"derive-next-step", LearningContext{Intent: "derive", Prior: "assisted"}, "guide"},
		{"test-explanations", LearningContext{Intent: "explore"}, "explore"},
		{"verify-source-before-lesson", LearningContext{Intent: "derive", MaterialInDoubt: true}, "clarify"},
		{"stop-even-with-open-question", LearningContext{Intent: "stop", MaterialInDoubt: true}, "none"},
		{"resume-when-unblocked", LearningContext{Intent: "derive", CanContinue: true}, "return"},
		{"uncertain-is-not-mastery", LearningContext{Intent: "apply", Prior: "unknown"}, "return"},
		{"check-conflict", LearningContext{Intent: "apply", Prior: "conflict"}, "probe"},
		{"reduce-help", LearningContext{Intent: "apply", Prior: "assisted"}, "guide"},
		{"vary-condition", LearningContext{Intent: "apply", Prior: "unaided"}, "review"},
	} {
		t.Run(s.name, func(t *testing.T) { require.Equal(t, s.want, Decide(s.input).Action) })
	}
}
