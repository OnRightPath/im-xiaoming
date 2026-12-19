package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTransferSeparatesObservationFromAttrition(t *testing.T) {
	report, err := readStudy("testdata/simulated-d7.json")
	require.NoError(t, err)
	require.Equal(t, "simulated", report.Sample)
	newTasks := report.Outcomes["transfer"]
	a := newTasks.Groups["A"]
	// A's observed scores are 1/1 and 0/2. Pooling answers would give 1/3.
	require.Equal(t, 0.5, *a.Rate)
	require.Equal(t, 1, a.Assisted)
	require.Equal(t, 1, a.InvalidBasis)
	require.Equal(t, [2]float64{0.25, 0.5}, a.Bounds)
	require.Equal(t, 1, newTasks.Groups["C"].Lost)
	cb := newTasks.Contrasts["C-B"]
	require.Equal(t, 0.5, *cb.Difference)
	require.Equal(t, [2]float64{0, 0.5}, cb.Bounds)
	require.Negative(t, cb.Interval[0])
	limits := report.Outcomes["counterexample"]
	require.Nil(t, limits.Groups["C"].Rate)
	require.Nil(t, limits.Contrasts["C-B"].Difference)
	require.Equal(t, 1, limits.Groups["C"].Unknown)
}

func TestScheduleSeparatesRetentionAndRejectsExtraResults(t *testing.T) {
	s := Study{Sample: "simulated", Stage: "schedule_d30",
		Tasks:   []Task{{"repeat", "retention"}, {"new", "transfer"}},
		Roster:  []Person{{"p", "personalized"}, {"f", "fixed"}, {"i", "immediate"}},
		Results: []Result{{"p", "repeat", "independent_valid"}, {"p", "new", "wrong"}, {"f", "repeat", "wrong"}, {"f", "new", "independent_valid"}}}
	report, err := s.summarize()
	require.NoError(t, err)
	require.Equal(t, 1.0, *report.Outcomes["retention"].Contrasts["personalized-fixed"].Difference)
	require.Equal(t, -1.0, *report.Outcomes["transfer"].Contrasts["personalized-fixed"].Difference)
	for _, r := range []Result{{"p", "new", "independent_valid"}, {"outsider", "new", "wrong"}, {"i", "extra", "wrong"}, {"i", "repeat", ""}} {
		bad := s
		bad.Results = append(bad.Results, r)
		_, err = bad.summarize()
		require.Error(t, err)
	}
	s.Roster = append(s.Roster, Person{"p", "fixed"})
	_, err = s.summarize()
	require.Error(t, err)
}
