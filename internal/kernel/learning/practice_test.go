package learning

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCounterexamplesAndAssistance(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, tc := range []struct {
		topic                   string
		seed                    int
		answer, judgement, next string
	}{
		{"layout", 1, "2,5", "ambiguous", "layout"},
		{"layout", 0, "3,4", "unaided", ""},
		{"axes", 0, "4 × 4 × 5", "ambiguous", "axes"},
		{"axes", 1, "4,6,5", "demonstration", "axes"},
		{"fields", 0, "3", "unaided", "axes"},
		{"cause", 0, "1", "recognition", "control"},
		{"compose", 1, "4 6 5", "unaided", "boundary"},
		{"boundary", 1, "3,6,5", "unaided", "transfer"},
		{"transfer", 1, "5,3,6", "unaided", ""},
	} {
		r := Record{ID: "one", Topic: tc.topic, Seed: tc.seed, Version: legacyRubric, Created: now}
		ex, err := r.Exercise()
		require.NoError(t, err)
		raw, err := json.Marshal(ex)
		require.NoError(t, err)
		require.NotContains(t, string(raw), ex.Rationale)
		require.NotContains(t, string(raw), ex.Hints[0])
		require.NotContains(t, string(raw), "Key")
		submit := Step{Kind: "submit", ID: "answer", Value: tc.answer, At: now}
		full, err := r.Add(submit)
		require.NoError(t, err)
		v, err := Assess(full)
		require.NoError(t, err)
		require.Equal(t, tc.judgement, v.Judgement)
		require.Equal(t, tc.next, v.Next.Topic)
		if tc.topic == "layout" && tc.seed == 1 {
			next, err := Select("two", v.Next, 999, now)
			require.NoError(t, err)
			paired, _ := next.Exercise()
			require.Contains(t, paired.Context, "3 路")
			require.Equal(t, "[3, 4]", paired.Solution())
		}
		if tc.topic == "transfer" {
			require.NotNil(t, v.Next.ReviewAt)
			require.Equal(t, now.Add(7*24*time.Hour), *v.Next.ReviewAt)
			require.Equal(t, "review", Next([]View{v}, now.Add(7*24*time.Hour)).Strategy)
		}
		for _, action := range []string{"hint", "ask", "reveal"} {
			helped, err := r.Add(Step{Kind: action, ID: "help"})
			require.NoError(t, err)
			helped, err = helped.Add(submit)
			require.NoError(t, err)
			result, err := Assess(helped)
			require.NoError(t, err)
			require.Equal(t, "assisted", result.Judgement)
			require.True(t, result.Steps[1].Assisted)
		}
	}
}

func TestRotateChangesOnlyAxisOrder(t *testing.T) {
	now := time.Now()
	for _, seed := range []int{1, 2, 3, 999998, 999999} {
		r := Record{ID: "axes", Topic: "axes", Seed: seed, Version: rubric, Strategy: "combine", Created: now}
		ex, err := r.Exercise()
		require.NoError(t, err)
		for _, answer := range []string{ex.Solution(), "1,2,3"} {
			full, err := r.Add(Step{ID: "answer", Kind: "submit", Value: answer, At: now})
			require.NoError(t, err)
			v, err := Assess(full)
			require.NoError(t, err)
			d := Next([]View{v, v}, now)
			require.Equal(t, "rotate", d.Strategy)
			second, err := Select("second", d, 73, now)
			require.NoError(t, err)
			other, err := second.Exercise()
			require.NoError(t, err)
			require.Equal(t, ex.Context, other.Context)
			require.NotEqual(t, ex.Question, other.Question)
			a, b := ex.Key, other.Key
			if ex.samplesFirst() {
				a, b = b, a
			}
			require.Equal(t, []int{a[2], a[0], a[1]}, b)
			_, feedback, err := other.Check(ex.Solution())
			require.NoError(t, err)
			require.Equal(t, "conflict", feedback.Result)
		}
	}
}

func TestCorrectThenConflictDoesNotStopOrRewriteFirstAttempt(t *testing.T) {
	now := time.Unix(1000, 0)
	record := Record{ID: "transfer", Topic: "transfer", Seed: 1, Version: rubric, Created: now}
	record, err := record.Add(Step{Kind: "submit", ID: "first", Value: "5,3,6", At: now})
	require.NoError(t, err)
	record, err = record.Add(Step{Kind: "submit", ID: "second", Value: "3,5,6", At: now.Add(time.Hour)})
	require.NoError(t, err)
	view, err := Assess(record)
	require.NoError(t, err)
	require.Equal(t, "unaided", view.Judgement)
	require.Equal(t, "conflict", view.Steps[1].Result)
	require.Equal(t, "retry", view.Next.Strategy)
	require.Equal(t, "transfer", view.Next.Topic)
	record, err = record.Add(Step{Kind: "submit", ID: "third", Value: "5,3,6", At: now.Add(2 * time.Hour)})
	require.NoError(t, err)
	view, err = Assess(record)
	require.NoError(t, err)
	require.Equal(t, now.Add(7*24*time.Hour), *view.Next.ReviewAt)
}

func TestVersionedVariantsDoNotLeakAnswerAndReplayLegacy(t *testing.T) {
	for _, topic := range []string{"compose", "boundary"} {
		var solutions []string
		for _, seed := range []int{2, 3} {
			exercise, err := Build("new", topic, seed, "start", "")
			require.NoError(t, err)
			require.Equal(t, "判断输入形状", exercise.Title)
			solutions = append(solutions, exercise.Solution())
		}
		require.True(t, (solutions[0][1] == '3') != (solutions[1][1] == '3'))
		old := Record{ID: "old", Topic: topic, Seed: 1, Version: legacyRubric}
		exercise, err := old.Exercise()
		require.NoError(t, err)
		if topic == "compose" {
			require.Equal(t, "[4, 6, 5]", exercise.Solution())
		}
		if topic == "boundary" {
			require.Equal(t, "[3, 6, 5]", exercise.Solution())
		}
	}
	first, err := Build("first", "layout", 2, "variant", "")
	require.NoError(t, err)
	second, err := Build("second", "layout", 34, "variant", "")
	require.NoError(t, err)
	require.NotEqual(t, first.Solution(), second.Solution())
	legacy, err := buildVersion("old", "axes", 14, "variant", "", legacyRubric)
	require.NoError(t, err)
	current, err := Build("new", "axes", 14, "variant", "")
	require.NoError(t, err)
	require.Contains(t, current.ComparableFingerprints(), legacy.Fingerprint())
}
