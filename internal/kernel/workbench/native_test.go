package workbench_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/native"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/scheduler"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

func TestNativeToolsWorkspace(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.CreateUser(&store.UserRecord{Username: "admin", PasswordHash: "hash", DisplayName: "Admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}))
	ag := &store.AgentRecord{ID: "a", Name: "Agent", Enabled: true, Command: "/bin/true"}
	require.NoError(t, ctrl.UpsertAgent(ag))
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, nil, nil)
	sched := scheduler.NewService(dir, ctrl, j, p, nil, ws, gate, sb)
	defer sched.Close()
	svc.SetScheduler(sched)
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, Username: "admin", WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventThreadCreated, "", "th", "", "admin", projection.ThreadView{ID: "th", AgentID: ag.ID})
	require.NoError(t, err)
	r := actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "th", Profile: actor.ProfileChat}
	ctx := t.Context()

	_, err = j.Append(tc, journal.EventArtifactUpserted, "", "", "", "admin", projection.ArtifactView{ID: "art"})
	require.NoError(t, err)
	_, err = svc.NativeTool(ctx, r, "canvas_annotate", map[string]string{"artifactId": "art", "quote": "text", "note": "first"})
	require.NoError(t, err)
	annotations := func() []map[string]string {
		result, err := svc.NativeTool(ctx, r, "canvas_annotations", map[string]string{"artifactId": "art"})
		require.NoError(t, err)
		return result.([]map[string]string)
	}
	require.Len(t, annotations(), 1)
	annotationID := annotations()[0]["id"]
	_, err = svc.NativeTool(ctx, r, "canvas_annotation_update", map[string]string{"id": annotationID, "note": "edited"})
	require.NoError(t, err)
	require.Equal(t, "edited", annotations()[0]["note"])
	_, err = svc.NativeTool(ctx, r, "canvas_annotation_delete", map[string]string{"id": annotationID})
	require.NoError(t, err)
	require.Empty(t, annotations())

	_, err = svc.NativeTool(ctx, r, "agenda_create", map[string]string{"title": "meeting", "timezone": "UTC", "start": "2035-02-01T10:00", "reminder": "true"})
	require.NoError(t, err)
	listed, err := svc.NativeTool(ctx, r, "agenda_list", nil)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	event := listed.([]agenda.Item)[0]
	require.Len(t, event.Actions, 1)
	fields := map[string]string{"itemId": event.ID, "version": "1", "start": "2035-02-01T11:00"}
	_, err = svc.NativeTool(ctx, r, "agenda_update", fields)
	require.NoError(t, err)
	_, err = svc.NativeTool(ctx, r, "agenda_delete", fields)
	require.Error(t, err)
	fields["version"] = "2"
	_, err = svc.NativeTool(ctx, r, "agenda_delete", fields)
	require.NoError(t, err)

	// Manually created items (including those with non-reminder automation actions) are visible
	// and editable via MCP for scheduling/organization while preserving automation payloads.
	secretPayload := json.RawMessage(`{"prompt":"secret check","sessionMode":"new_thread"}`)
	manualReceipt, err := sched.AgendaCommand(tc, "agenda.save", agenda.Command{
		RequestID: "manual-item",
		Item: agenda.Item{
			Title:    "周会",
			Priority: 2,
			Tags:     []string{"团队"},
			Schedule: agenda.Schedule{
				Timezone: "Asia/Shanghai",
				Slot:     agenda.Slot{Start: "2035-03-04T10:00", End: "2035-03-04T11:00"},
				Repeat:   "weekly",
				Every:    1,
			},
			Actions: []agenda.Action{{
				Name:              "会前整理",
				Enabled:           true,
				ExecutorKind:      store.ExecutorKindAgentTurn,
				ScheduleKind:      "relative",
				Anchor:            "start",
				OffsetMinutes:     -60,
				Timezone:          "Asia/Shanghai",
				MisfirePolicy:     store.MisfireRunOnce,
				ConcurrencyPolicy: store.ConcurrencyForbid,
				TimeoutSec:        600,
				Payload:           secretPayload,
			}},
		},
	})
	require.NoError(t, err)
	listed, err = svc.NativeTool(ctx, r, "agenda_list", map[string]string{"status": "active", "query": "团队"})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	manual := listed.([]agenda.Item)[0]
	require.Equal(t, manualReceipt.ItemID, manual.ID)
	require.Equal(t, 2, manual.Priority)
	require.Equal(t, []string{"团队"}, manual.Tags)
	require.Len(t, manual.Actions, 1)
	require.Nil(t, manual.Actions[0].Payload)

	// Updating priority/tags/reminder must preserve existing agent_turn action untouched.
	_, err = svc.NativeTool(ctx, r, "agenda_update", map[string]string{
		"itemId":   manual.ID,
		"version":  "1",
		"priority": "high",
		"tags":     "团队,重要",
		"reminder": "true",
	})
	require.NoError(t, err)
	// Occurrence move on recurring item via MCP.
	_, err = svc.NativeTool(ctx, r, "agenda_update", map[string]string{
		"itemId":    manual.ID,
		"version":   "2",
		"operation": "move",
		"position":  "0",
		"start":     "2035-03-06T15:00",
		"end":       "2035-03-06T16:00",
	})
	require.NoError(t, err)
	stCheck, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	agSnap, _ := stCheck.AgendaSnapshot()
	updatedManual := agSnap.Items[manual.ID]
	require.Equal(t, 3, updatedManual.Priority)
	require.Equal(t, []string{"团队", "重要"}, updatedManual.Tags)
	require.Len(t, updatedManual.Actions, 2)
	require.Equal(t, store.ExecutorKindAgentTurn, updatedManual.Actions[0].ExecutorKind)
	require.JSONEq(t, string(secretPayload), string(updatedManual.Actions[0].Payload))
	require.Equal(t, "2035-03-06T15:00", updatedManual.Exceptions[0].Slot.Start)
	// Cannot delete item with non-reminder automation actions via agenda_delete.
	_, err = svc.NativeTool(ctx, r, "agenda_delete", map[string]string{"itemId": manual.ID, "version": "3"})
	require.Error(t, err)

	// Creating child subtask with parentId and deleting leaf item works.
	childRes, err := svc.NativeTool(ctx, r, "agenda_create", map[string]string{
		"title":    "准备PPT",
		"timezone": "Asia/Shanghai",
		"parentId": manual.ID,
		"priority": "low",
		"tags":     "材料",
	})
	require.NoError(t, err)
	childReceipt := childRes.(agenda.Receipt)
	_, err = svc.NativeTool(ctx, r, "agenda_delete", map[string]string{"itemId": childReceipt.ItemID, "version": "1"})
	require.NoError(t, err)
	lookup := native.Call{Name: "knowledge_lookup", Arguments: json.RawMessage(`{"query":"反向传播"}`)}
	tool, args, err := lookup.Parse()
	require.NoError(t, err)
	require.False(t, tool.Write)
	result, err := svc.NativeTool(ctx, r, tool.Name, args)
	require.NoError(t, err)
	course := result.(learning.CourseLookup)
	require.NotNil(t, course.Board)
	body, err := json.Marshal(course.Board)
	require.NoError(t, err)
	rendered, err := actor.BoardText(course.Board.Title, course.Board.Kind, string(body))
	require.NoError(t, err)
	require.Contains(t, rendered, "链式法则")
	for _, input := range []string{`{}`, `{"query":"x","workspaceId":"other"}`, `{"query":"x","confirmed":true}`, `{"query":"x","restore":"0"}`} {
		lookup.Arguments = json.RawMessage(input)
		_, _, err = lookup.Parse()
		require.Error(t, err)
	}
	for _, name := range []string{"learn.graph", "knowledge_history"} {
		_, err = svc.NativeTool(ctx, r, name, nil)
		require.Error(t, err)
	}
	bg := r
	bg.Background = true
	_, err = svc.NativeTool(ctx, bg, tool.Name, args)
	require.Error(t, err)

	_, err = svc.Dispatch(ctx, tc, "thread.update", json.RawMessage(`{"threadId":"th","permissionProfile":"bad"}`))
	require.NoError(t, err)
	_, err = svc.Dispatch(ctx, tc, "thread.update", json.RawMessage(`{"threadId":"th","permissionProfile":"trusted","autoApprove":true}`))
	require.NoError(t, err)
	st, err := p.StateFor(tc.UserID)
	require.NoError(t, err)
	th, _ := st.GetThread("th")
	require.Equal(t, "auto", th.PermissionProfile)
	require.True(t, th.AutoApprove)
	_, err = svc.NativeTool(ctx, r, "scratch_create", map[string]string{"content": "hello"})
	require.NoError(t, err)
	notes, err := svc.NativeTool(ctx, r, "scratch_list", nil)
	require.NoError(t, err)
	require.Len(t, notes, 1)
	id := notes.([]*projection.ScratchView)[0].ID
	_, err = svc.NativeTool(ctx, r, "scratch_update", map[string]string{"id": id, "content": "updated"})
	require.NoError(t, err)
	notes, err = svc.NativeTool(ctx, r, "scratch_list", nil)
	require.NoError(t, err)
	require.Equal(t, "updated", notes.([]*projection.ScratchView)[0].Content)
	_, err = svc.NativeTool(ctx, r, "scratch_delete", map[string]string{"id": id})
	require.NoError(t, err)
	notes, err = svc.NativeTool(ctx, r, "scratch_list", nil)
	require.NoError(t, err)
	require.Empty(t, notes)
	a := map[string]string{"name": "test", "prompt": "check", "cron": "0 17 * * *", "timezone": "Asia/Shanghai"}
	job, err := svc.NativeTool(ctx, r, "schedule_create", a)
	require.NoError(t, err)
	rec := job.(*store.ScheduledJobRecord)
	require.NotNil(t, rec.NextRunAt)
	require.Equal(t, store.ExecutorKindAgentTurn, rec.ExecutorKind)
	a["jobId"] = rec.ID
	a["cron"] = "0 18 * * *"
	a["enabled"] = "false"
	_, err = svc.NativeTool(ctx, r, "schedule_update", a)
	require.NoError(t, err)
	other := r
	other.WorkspaceID = "elsewhere"
	_, err = svc.NativeTool(ctx, other, "schedule_delete", a)
	require.Error(t, err)
	jobs, err := svc.NativeTool(ctx, r, "schedule_list", nil)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	require.Equal(t, false, jobs.([]map[string]any)[0]["enabled"])
	_, err = svc.NativeTool(ctx, r, "schedule_delete", a)
	require.NoError(t, err)

	// Migrated schedules owned by Agenda must remain readable, updatable, and deletable via MCP.
	migratedJob, err := svc.NativeTool(ctx, r, "schedule_create", map[string]string{
		"name": "daily-check", "prompt": "check site", "cron": "0 17 * * *", "timezone": "Asia/Shanghai",
	})
	require.NoError(t, err)
	migratedRec := migratedJob.(*store.ScheduledJobRecord)
	sched.Start(time.Hour)
	require.True(t, ctrl.AgendaOwns(tc.UserID, migratedRec.ID))
	listedJobs, err := svc.NativeTool(ctx, r, "schedule_list", nil)
	require.NoError(t, err)
	require.Len(t, listedJobs, 1)
	require.Equal(t, migratedRec.ID, listedJobs.([]map[string]any)[0]["jobId"])
	require.Equal(t, "0 17 * * *", listedJobs.([]map[string]any)[0]["cron"])
	_, err = svc.NativeTool(ctx, r, "schedule_update", map[string]string{
		"jobId": migratedRec.ID, "name": "daily-check-v2", "prompt": "check site v2", "cron": "0 18 * * *", "timezone": "Asia/Shanghai", "enabled": "false",
	})
	require.NoError(t, err)
	listedJobs, err = svc.NativeTool(ctx, r, "schedule_list", nil)
	require.NoError(t, err)
	require.Len(t, listedJobs, 1)
	require.Equal(t, "daily-check-v2", listedJobs.([]map[string]any)[0]["name"])
	require.Equal(t, "0 18 * * *", listedJobs.([]map[string]any)[0]["cron"])
	require.Equal(t, false, listedJobs.([]map[string]any)[0]["enabled"])
	_, err = svc.NativeTool(ctx, r, "schedule_delete", map[string]string{"jobId": migratedRec.ID})
	require.NoError(t, err)
	listedJobs, err = svc.NativeTool(ctx, r, "schedule_list", nil)
	require.NoError(t, err)
	require.Empty(t, listedJobs)
}

func TestNativeKnowledge(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()
	require.NoError(t, ctrl.CreateUser(&store.UserRecord{Username: "admin", PasswordHash: "hash", DisplayName: "Admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}))
	ag := &store.AgentRecord{ID: "a", Name: "Agent", Enabled: true, Command: "/bin/true"}
	require.NoError(t, ctrl.UpsertAgent(ag))
	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	svc := workbench.NewService(config.Default(), ctrl, j, p, ws, gate, nil, nil)
	tc := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, Username: "admin", WorkspaceRoot: dir}
	_, err = j.Append(tc, journal.EventThreadCreated, "", "th", "", "admin", projection.ThreadView{ID: "th", AgentID: ag.ID})
	require.NoError(t, err)
	r := actor.RunRequest{Tenant: tc, Agent: ag, ThreadID: "th", Profile: actor.ProfileChat}
	ctx := t.Context()
	for _, wsID := range []string{"one", "two"} {
		_, err = j.Append(tc, journal.EventWorkspaceRegistered, wsID, "", "", "admin", map[string]string{"id": wsID, "path": dir})
		require.NoError(t, err)
		_, err = j.Append(tc, journal.EventThreadCreated, wsID, wsID, "", "admin", projection.ThreadView{ID: wsID, WorkspaceID: wsID, AgentID: ag.ID})
		require.NoError(t, err)
	}
	knowledge := func(wsID, name string, args map[string]string) (any, error) {
		request := r
		request.ThreadID = wsID
		request.WorkspaceID = wsID
		return svc.NativeTool(ctx, request, "knowledge_"+name, args)
	}
	list := func(wsID string) map[string]any {
		data, err := knowledge(wsID, "list", map[string]string{"query": "梯度"})
		require.NoError(t, err)
		return data.(map[string]any)
	}
	created, err := knowledge("one", "create", map[string]string{"revision": list("one")["revision"].(string), "name": "梯度", "content": "v1"})
	require.NoError(t, err)
	edit := created.(map[string]string)
	require.Len(t, list("one")["items"], 1)
	require.Empty(t, list("two")["items"])
	_, err = knowledge("two", "delete", map[string]string{"id": edit["id"], "revision": list("two")["revision"].(string)})
	require.Error(t, err)
	edit["content"] = "v2"
	updated, err := knowledge("one", "update", edit)
	require.NoError(t, err)
	require.Equal(t, "v2", list("one")["items"].([]map[string]string)[0]["content"])
	delete(edit, "content")
	_, err = knowledge("one", "delete", edit)
	require.Error(t, err)
	_, err = knowledge("one", "delete", updated.(map[string]string))
	require.NoError(t, err)
	require.Empty(t, list("one")["items"])

}
