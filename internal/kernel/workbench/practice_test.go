package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

func TestPracticeConsentAndReplay(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	service := func() *Service {
		return NewService(config.Default(), nil, j, proj, nil, policy.NewGate(proj), nil, nil)
	}
	s := service()
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	other := &tenant.Context{UserID: 2, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	for _, u := range []*tenant.Context{tc, other} {
		for _, id := range []string{"ws", "other"} {
			_, err := j.Append(u, journal.EventWorkspaceRegistered, id, "", "", "", map[string]string{"id": id, "path": dir})
			require.NoError(t, err)
		}
	}
	call := func(p practiceRequest) map[string]any {
		p.Workspace = "ws"
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		result, err := s.Dispatch(context.Background(), tc, "learn.practice", raw)
		require.NoError(t, err)
		return result
	}
	start := call(practiceRequest{Action: "start", Topic: "axes", Operation: "open"})["practice"].(learning.View)
	data, _ := json.Marshal(start)
	require.NotContains(t, string(data), "[4,4,5]")
	require.NotContains(t, string(data), "Key")
	id := start.Task.ID
	submit := practiceRequest{ID: id, Action: "submit", Value: "4，4，5", Operation: "first"}
	first := call(submit)["practice"].(learning.View)
	require.Equal(t, "ambiguous", first.Judgement)
	require.Len(t, call(submit)["practice"].(learning.View).Steps, 1)
	submit.Value = "6,4,5"
	submit.Workspace = "ws"
	raw, _ := json.Marshal(submit)
	_, err := s.practiceCommand(tc, raw)
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	seq, err := j.LatestSeq(tc.UserID)
	require.NoError(t, err)
	require.EqualValues(t, 2, seq)
	require.Empty(t, call(practiceRequest{Action: "history"})["history"])
	save := practiceRequest{ID: id, Workspace: "ws", Action: "save", Operation: "consent", LastStep: "first"}
	raw, _ = json.Marshal(save)
	_, err = s.practiceCommand(other, raw)
	require.ErrorIs(t, err, policy.ErrNotFound)
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for range 10 {
		wg.Go(func() { _, err := s.practiceCommand(tc, raw); errs <- err })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	seq, err = j.LatestSeq(tc.UserID)
	require.NoError(t, err)
	require.EqualValues(t, 3, seq)
	s = service()
	rows := call(practiceRequest{Action: "history"})["history"].([]learning.View)
	require.Len(t, rows, 1)
	require.Equal(t, "ambiguous", rows[0].Judgement)
	for _, test := range []struct {
		user *tenant.Context
		ws   string
	}{{other, "ws"}, {tc, "other"}} {
		page, err := j.PracticePage(test.user.UserID, test.ws, seq, 0, "", 32)
		require.NoError(t, err)
		require.Empty(t, page)
	}
	next := call(practiceRequest{Action: "start", ID: id, Operation: "next"})["practice"].(learning.View)
	require.Contains(t, next.Task.Context, "6 台设备")
	second := next.Task.ID
	call(practiceRequest{ID: second, Action: "submit", Value: "6,4,5", Operation: "wrong"})
	call(practiceRequest{ID: second, Action: "hint", Operation: "hint"})
	retry := call(practiceRequest{ID: second, Action: "submit", Value: "4,6,5", Operation: "again"})["practice"].(learning.View)
	require.Equal(t, "conflict", retry.Judgement)
	require.True(t, retry.Steps[2].Assisted)
	stale, _ := json.Marshal(practiceRequest{Workspace: "ws", ID: second, Action: "save", Operation: "stale", LastStep: "wrong"})
	_, err = s.practiceCommand(tc, stale)
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	call(practiceRequest{ID: second, Action: "save", Operation: "yes", LastStep: "again"})
	call(practiceRequest{ID: second, Action: "correct", Operation: "assist"})
	corrected := call(practiceRequest{Action: "history"})["history"].([]learning.View)[0]
	require.Equal(t, "conflict", corrected.Judgement)
	require.True(t, corrected.Steps[0].Assisted)
	seen := func() bool {
		through, err := j.LatestSeq(tc.UserID)
		require.NoError(t, err)
		found, err := j.PracticeSeen(tc.UserID, "ws", through, start.Task.Fingerprint())
		require.NoError(t, err)
		return found
	}
	require.True(t, seen())
	call(practiceRequest{ID: id, Action: "withdraw", Operation: "revoke"})
	require.False(t, seen())
	_, err = s.practiceCommand(tc, raw)
	require.ErrorIs(t, err, policy.ErrNotFound)
	s = service()
	require.Len(t, call(practiceRequest{Action: "history"})["history"], 1)
}

func TestPracticeChoiceVariantsStopWhenExhausted(t *testing.T) {
	live := map[string]*temporaryPractice{}
	now := time.Now()
	for _, topic := range []string{"cause", "control"} {
		var basis *learning.View
		for i := range 3 {
			request := practiceRequest{Topic: topic, Operation: fmt.Sprintf("%s-%d", topic, i)}
			res, err := startPractice(live, request, nil, basis, now, [32]byte{}, "", func(learning.Task) (bool, error) { return false, nil })
			require.NoError(t, err)
			if i == 2 {
				require.NotEmpty(t, res["stop"])
				require.Nil(t, res["practice"])
				continue
			}
			v := res["practice"].(learning.View)
			require.False(t, v.Repeat)
			if basis != nil {
				require.NotEqual(t, basis.Task.Context, v.Task.Context)
			}
			basis = &v
		}
	}
}

func TestPracticeReminderRechecksGoalAndAgenda(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	svc := NewService(config.Default(), nil, j, proj, nil, policy.NewGate(proj), nil, nil)
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err := j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "", map[string]string{"id": "ws", "path": dir})
	require.NoError(t, err)
	save := func(id, topic string, when time.Time) {
		record, err := learning.Select(id, learning.Decision{Topic: topic, Strategy: "variant"}, 12, when)
		require.NoError(t, err)
		exercise, err := record.Exercise()
		require.NoError(t, err)
		answer := exercise.Solution()
		if exercise.Task.Format == "choice" {
			answer = strconv.Itoa(exercise.Key[0])
		}
		record, err = record.Add(learning.Step{ID: "answer", Kind: "submit", At: when, Value: answer})
		require.NoError(t, err)
		_, err = j.Append(tc, journal.EventLearnPracticeChanged, "ws", "", "", "", map[string]any{"action": "save", "id": id, "record": record, "fingerprint": exercise.Task.Fingerprint()})
		require.NoError(t, err)
	}
	call := func(request practiceRequest) (map[string]any, error) {
		request.Workspace = "ws"
		raw, err := json.Marshal(request)
		require.NoError(t, err)
		return svc.Dispatch(context.Background(), tc, "learn.practice", raw)
	}
	now := time.Now().UTC()
	save("old", "fields", now.Add(-time.Hour))
	item := agenda.Item{ID: "reminder", Source: &agenda.Source{Kind: "learn", WorkspaceID: "ws", Ref: "goal/v1/old"}}
	_, err = j.Append(tc, journal.EventAgendaItemSaved, "", "", "", "", agenda.Fact{Item: &item})
	require.NoError(t, err)
	result, err := call(practiceRequest{Action: "start", ID: "old", AgendaID: item.ID, Operation: "open"})
	require.NoError(t, err)
	opened := result["practice"].(learning.View)
	require.Equal(t, "axes", opened.Task.Topic)
	childResult, err := call(practiceRequest{Action: "start", ID: opened.Task.ID, Topic: "axes", Operation: "child"})
	require.NoError(t, err)
	child := childResult["practice"].(learning.View)
	save("new", "transfer", now)
	for index := range 35 {
		save(fmt.Sprintf("unrelated-%d", index), "cause", now.Add(time.Duration(index)*time.Second))
	}
	_, err = call(practiceRequest{Action: "submit", ID: opened.Task.ID, Operation: "answer", Value: "4,6,5"})
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	_, err = call(practiceRequest{Action: "submit", ID: child.Task.ID, Operation: "answer", Value: "4,6,5"})
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	result, err = call(practiceRequest{Action: "start", ID: "old", AgendaID: item.ID, Operation: "reopen"})
	require.NoError(t, err)
	require.NotEmpty(t, result["stop"])
	require.Nil(t, result["practice"])
	item.Deleted = true
	_, err = j.Append(tc, journal.EventAgendaItemDeleted, "", "", "", "", agenda.Fact{Item: &item})
	require.NoError(t, err)
	_, err = call(practiceRequest{Action: "start", ID: "old", AgendaID: item.ID, Operation: "deleted"})
	require.ErrorIs(t, err, policy.ErrNotFound)
}

func TestWithdrawnPriorDoesNotAffectTemporaryNextDecision(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	svc := NewService(config.Default(), nil, j, proj, nil, policy.NewGate(proj), nil, nil)
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err := j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "", map[string]string{"id": "ws", "path": dir})
	require.NoError(t, err)
	record, err := learning.Select("earlier", learning.Decision{Topic: "axes", Strategy: "variant"}, 20, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	record, err = record.Add(learning.Step{ID: "wrong", Kind: "submit", At: time.Now().Add(-time.Hour), Value: "1,2,3"})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventLearnPracticeChanged, "ws", "", "", "", map[string]any{"action": "save", "id": record.ID, "record": record})
	require.NoError(t, err)
	call := func(request practiceRequest) map[string]any {
		request.Workspace = "ws"
		raw, err := json.Marshal(request)
		require.NoError(t, err)
		result, err := svc.practiceCommand(tc, raw)
		require.NoError(t, err)
		return result
	}
	opened := call(practiceRequest{Action: "start", ID: record.ID, Operation: "continue"})["practice"].(learning.View)
	call(practiceRequest{Action: "withdraw", ID: record.ID, Operation: "withdraw"})
	view := call(practiceRequest{Action: "submit", ID: opened.Task.ID, Operation: "wrong-again", Value: "1,2,3"})["practice"].(learning.View)
	require.Equal(t, "retry", view.Next.Strategy)
	require.NotContains(t, view.Next.Reason, "两次")
}

func TestSavedReminderIsReadOnlyAndCanBeWithdrawnAfterSourceRemoval(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	svc := NewService(config.Default(), nil, j, proj, nil, policy.NewGate(proj), nil, nil)
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err := j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "", map[string]string{"id": "ws", "path": dir})
	require.NoError(t, err)
	source, err := learning.Select("source", learning.Decision{Topic: "fields", Strategy: "variant"}, 0, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	source, err = source.Add(learning.Step{ID: "answer", Kind: "submit", Value: "3", At: time.Now().Add(-time.Hour)})
	require.NoError(t, err)
	_, err = j.Append(tc, journal.EventLearnPracticeChanged, "ws", "", "", "", map[string]any{"action": "save", "id": source.ID, "record": source})
	require.NoError(t, err)
	reminder := agenda.Item{ID: "reminder", Source: &agenda.Source{Kind: "learn", WorkspaceID: "ws", Ref: "goal/v1/source"}}
	_, err = j.Append(tc, journal.EventAgendaItemSaved, "", "", "", "", agenda.Fact{Item: &reminder})
	require.NoError(t, err)
	call := func(request practiceRequest) (map[string]any, error) {
		request.Workspace = "ws"
		raw, err := json.Marshal(request)
		require.NoError(t, err)
		return svc.practiceCommand(tc, raw)
	}
	start := practiceRequest{Action: "start", ID: source.ID, AgendaID: reminder.ID, Operation: "open"}
	result, err := call(start)
	require.NoError(t, err)
	instance := result["practice"].(learning.View)
	_, err = call(practiceRequest{Action: "submit", ID: instance.Task.ID, Operation: "submit", Value: "1,2,3"})
	require.NoError(t, err)
	_, err = call(practiceRequest{Action: "save", ID: instance.Task.ID, Operation: "save", LastStep: "submit"})
	require.NoError(t, err)
	result, err = call(start)
	require.NoError(t, err)
	require.True(t, result["practice"].(learning.View).Saved)
	_, err = call(practiceRequest{Action: "submit", ID: instance.Task.ID, Operation: "later", Value: "4,6,5"})
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	_, err = call(practiceRequest{Action: "withdraw", ID: source.ID, Operation: "remove-source"})
	require.NoError(t, err)
	_, err = call(practiceRequest{Action: "withdraw", ID: instance.Task.ID, Operation: "remove-instance"})
	require.NoError(t, err)
	seq, err := j.LatestSeq(tc.UserID)
	require.NoError(t, err)
	rows, err := j.PracticePage(tc.UserID, "ws", seq, 0, instance.Task.ID, 1)
	require.NoError(t, err)
	require.True(t, rows[0].Withdrawn)
}

func TestFixedContrastCannotBecomeUnaidedAfterRevealAndRestart(t *testing.T) {
	dir := t.TempDir()
	j := journal.NewEngine(dir)
	defer j.Close()
	proj := projection.NewEngine(j)
	defer proj.Close()
	newService := func() *Service {
		return NewService(config.Default(), nil, j, proj, nil, policy.NewGate(proj), nil, nil)
	}
	svc := newService()
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, WorkspaceRoot: dir}
	_, err := j.Append(tc, journal.EventWorkspaceRegistered, "ws", "", "", "", map[string]string{"id": "ws", "path": dir})
	require.NoError(t, err)
	call := func(request practiceRequest) map[string]any {
		request.Workspace = "ws"
		raw, err := json.Marshal(request)
		require.NoError(t, err)
		result, err := svc.practiceCommand(tc, raw)
		require.NoError(t, err)
		return result
	}
	run := func(prefix string, reveal bool) learning.View {
		first := call(practiceRequest{Action: "start", Topic: "axes", Operation: prefix + "start"})["practice"].(learning.View)
		call(practiceRequest{Action: "submit", ID: first.Task.ID, Operation: prefix + "answer", Value: "4,4,5"})
		second := call(practiceRequest{Action: "start", ID: first.Task.ID, Operation: prefix + "contrast"})["practice"].(learning.View)
		if reveal {
			call(practiceRequest{Action: "reveal", ID: second.Task.ID, Operation: prefix + "reveal"})
			call(practiceRequest{Action: "discard", IDs: []string{first.Task.ID, second.Task.ID}, Operation: prefix + "discard"})
			return second
		}
		return call(practiceRequest{Action: "submit", ID: second.Task.ID, Operation: prefix + "known", Value: "4,6,5"})["practice"].(learning.View)
	}
	run("first", true)
	svc = newService()
	known := run("again", false)
	require.Equal(t, "demonstration", known.Judgement)
	require.False(t, known.Steps[0].Assisted)
	require.Equal(t, "rotate", known.Next.Strategy)
}

func TestTemporaryPracticeRetainsPreviousAttemptsForDecision(t *testing.T) {
	live := map[string]*temporaryPractice{}
	now := time.Now().UTC()
	neverSeen := func(learning.Task) (bool, error) { return false, nil }
	firstRecord, err := learning.Select("first", learning.Decision{Topic: "axes", Strategy: "variant"}, 20, now)
	require.NoError(t, err)
	firstRecord, err = firstRecord.Add(learning.Step{ID: "one", Kind: "submit", At: now, Value: "1,2,3"})
	require.NoError(t, err)
	firstView, err := learning.Assess(firstRecord)
	require.NoError(t, err)
	live[firstRecord.ID] = &temporaryPractice{record: firstRecord, expires: now.Add(time.Hour)}
	response, err := startPractice(live, practiceRequest{ID: "first", Operation: "second"}, nil, &firstView, now, [32]byte{}, "", neverSeen)
	require.NoError(t, err)
	second := response["practice"].(learning.View)
	item := live[second.Task.ID]
	item.record, err = item.record.Add(learning.Step{ID: "two", Kind: "submit", At: now.Add(time.Minute), Value: "1,2,3"})
	require.NoError(t, err)
	response, err = practiceResponse(item)
	require.NoError(t, err)
	second = response["practice"].(learning.View)
	require.Equal(t, "rotate", second.Next.Strategy)
	response, err = startPractice(live, practiceRequest{ID: second.Task.ID, Operation: "third"}, nil, &second, now.Add(time.Minute), [32]byte{}, "", neverSeen)
	require.NoError(t, err)
	require.Equal(t, "rotate", response["practice"].(learning.View).Task.Strategy)
}
