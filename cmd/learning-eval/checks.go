package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Pin the scenarios, not just a regex. Removal, renaming and skipping must
// not turn a missing check into a green report.
var checks = map[string][]string{
	"decision": {
		"TestLearningDirectionDecisions/read-on",
		"TestLearningDirectionDecisions/derive-next-step",
		"TestLearningDirectionDecisions/test-explanations",
		"TestLearningDirectionDecisions/verify-source-before-lesson",
		"TestLearningDirectionDecisions/stop-even-with-open-question",
		"TestLearningDirectionDecisions/resume-when-unblocked",
		"TestLearningDirectionDecisions/uncertain-is-not-mastery",
		"TestLearningDirectionDecisions/check-conflict",
		"TestLearningDirectionDecisions/reduce-help",
		"TestLearningDirectionDecisions/vary-condition",
	},
	"privacy_and_replay": {
		"TestPracticeConsentAndReplay", "TestEpisodeIsOnlyAnInvalidationInPublicHistoryAndStream",
		"TestEpisodeRetellNeedsVisibleReplyAndSeparateConsent", "TestWithdrawnPriorDoesNotAffectTemporaryNextDecision",
		"TestSavedReminderIsReadOnlyAndCanBeWithdrawnAfterSourceRemoval",
	},
	"attribution": {
		"TestCounterexamplesAndAssistance", "TestVersionedVariantsDoNotLeakAnswerAndReplayLegacy",
		"TestCorrectThenConflictDoesNotStopOrRewriteFirstAttempt", "TestFixedContrastCannotBecomeUnaidedAfterRevealAndRestart",
		"TestSingleAxisCheckRejectsAmbiguityAndUnrelatedEdits",
	},
	"follow_up": {
		"TestEpisodeRealEditAndDelayedReplay", "TestEpisodeMetricsKeepFirstOpportunityAndMissingEvidence",
		"TestEpisodeComparisonsUseFirstLinkedNewCondition", "TestTeacherChangesRecommendationAfterDelayedOutcomes",
	},
	"knowledge": {"TestKnowledgeGraphPreservesMentionsAndReversibleMappings", "TestKnowledgeRoutePersistsAndReversesWithoutGrantingEvidence"},
	"agent":     {"TestPracticeTextAvoidsDrawingGuideAndPinsRecipient"},
}

type checkResult struct {
	Passed   int      `json:"passed"`
	Required int      `json:"required"`
	Unmet    []string `json:"unmet,omitempty"`
}

func runChecks() (map[string]checkResult, bool) {
	var names []string
	for _, group := range checks {
		for _, test := range group {
			name, _, _ := strings.Cut(test, "/")
			names = append(names, name)
		}
	}
	cmd := exec.Command("go", "test", "-json", "-count=1", "-run", "^("+strings.Join(names, "|")+")$",
		"./internal/kernel/learning", "./internal/kernel/workbench", "./internal/kernel/actor", "./internal/transport")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	passed := map[string]bool{}
	for line := range bytes.Lines(out) {
		var ev struct{ Action, Test, Output string }
		if json.Unmarshal(line, &ev) != nil {
			fmt.Fprintln(os.Stderr, string(line))
			return nil, false
		}
		if err != nil && ev.Output != "" {
			fmt.Fprint(os.Stderr, ev.Output)
		}
		if ev.Action == "pass" {
			passed[ev.Test] = true
		}
	}
	result := map[string]checkResult{}
	ok := err == nil
	for key, group := range checks {
		row := checkResult{Required: len(group)}
		for _, name := range group {
			if passed[name] {
				row.Passed++
			} else {
				row.Unmet = append(row.Unmet, name)
				ok = false
			}
		}
		result[key] = row
	}
	return result, ok
}
