package learning

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestSingleAxisCheckRejectsAmbiguityAndUnrelatedEdits(t *testing.T) {
	rule := AxisChange{Order: []string{"B", "T", "C"}, Axis: "T", Size: 7}
	before := "weights = [1, 2, 3]\nshape = (4, 4, 5)\n"
	check, err := PrepareAxisCheck(before, 2, rule)
	require.NoError(t, err)
	for input, want := range map[string]string{
		"weights = [1, 2, 3]\nshape = (4,7,5)\n":       "match",
		"weights = [1, 2, 3]\nshape = (7, 4, 5)\n":     "mismatch",
		"weights = [1, 2, 3]\nshape = (4, seven, 5)\n": "unknown",
		"weights = [1, 2, 3]\nshape = [4, 7, 5]\n":     "unknown",
		"weights = [7, 2, 3]\nshape = (4, 7, 5)\n":     "unknown",
		before: "unknown",
	} {
		require.Equal(t, want, check.Verify(input), input)
	}
	for _, input := range []string{"a=(4,4,5); b=[4,4,5]", "shape=(4,7,5)", "shape = [4,4]", "shape = [B,T,2]"} {
		_, err := PrepareAxisCheck(input, 1, rule)
		require.Error(t, err)
	}
}

func TestEpisodeComparisonsUseFirstLinkedNewCondition(t *testing.T) {
	at := time.Now()
	a := Episode{ID: "one", Topic: "shape", Report: "self", Method: "guide", First: &Attempt{Seq: 10, At: at, Result: "match"}, Rule: &AxisChange{Order: []string{"X", "Y"}, Axis: "X", Size: 4}}
	b := Episode{ID: "two", Previous: "one", Topic: a.Topic, Created: at.Add(25 * time.Hour), Report: "self", First: &Attempt{Seq: 12, Result: "mismatch"}, Rule: &AxisChange{Order: []string{"X", "Y"}, Axis: "Y", Size: 6}}
	c := b
	c.ID = "three"
	c.First = &Attempt{Seq: 13, Result: "match"}
	require.Equal(t, []Comparison{{Method: "guide", Trials: 1}}, EpisodeComparisons(a.Topic, []Episode{c, b, a}))
	require.Equal(t, []Comparison{{Method: "guide", Trials: 1, Independent: 1}}, EpisodeComparisons(a.Topic, []Episode{c, a}))
	for _, omit := range []func(*Episode){
		func(e *Episode) { e.Created = at.Add(23 * time.Hour) },
		func(e *Episode) { e.Report = "help" },
		func(e *Episode) { e.Rule = &AxisChange{Order: a.Rule.Order, Axis: "X", Size: 10} },
		func(e *Episode) { e.Rule = &AxisChange{Order: []string{"I", "J"}, Axis: "J", Size: 6} },
	} {
		changed := c
		omit(&changed)
		require.Empty(t, EpisodeComparisons(a.Topic, []Episode{changed, a}))
	}
}
