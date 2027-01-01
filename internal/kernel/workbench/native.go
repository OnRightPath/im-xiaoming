package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/scheduler"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

// NativeTool receives the live turn from ACP, never an agent-supplied principal.
func (s *Service) NativeTool(ctx context.Context, r actor.RunRequest, name string, a map[string]string) (any, error) {
	if r.Tenant == nil || r.Agent == nil || r.Agent.IsIsolated() || r.Profile != actor.ProfileChat || r.Background {
		return nil, policy.ErrInvalidInput
	}
	if err := s.policy.AuthorizeTurn(r.Tenant, r.Agent.ID, r.Model); err != nil {
		return nil, err
	}
	ownerUserID := r.OwnerUserID
	if ownerUserID <= 0 {
		ownerUserID = r.Tenant.UserID
	}
	st, err := s.proj.StateFor(ownerUserID)
	if err != nil {
		return nil, err
	}
	th, ok := st.GetThread(r.ThreadID)
	if !ok || th.WorkspaceID != r.WorkspaceID {
		return nil, policy.ErrNotFound
	}
	if name == "memory_recent" || name == "workspace_context" {
		return s.actor.NativeContext(ctx, r, th, st, name == "workspace_context")
	}

	isShared := r.SharedThread || ownerUserID != r.Tenant.UserID ||
		(s.shares != nil && s.shares.HasCollaborators(ownerUserID, th.ID, th.WorkspaceID, th.CreatedSeq))
	if isRemoteTool(name) && (isShared || !r.Tenant.IsAdmin() || ownerUserID != r.Tenant.UserID) {
		return nil, tenant.ErrForbidden
	}
	if isShared {
		switch name {
		case "scratch_list", "scratch_create", "scratch_update", "scratch_delete",
			"agenda_list", "agenda_create", "agenda_update", "agenda_delete",
			"schedule_list", "schedule_run", "schedule_delete", "schedule_create", "schedule_update":
			return nil, tenant.ErrForbidden
		case "canvas_list", "canvas_annotate", "canvas_annotations", "canvas_annotation_update", "canvas_annotation_delete":
			if ownerUserID != r.Tenant.UserID && !r.SharedWorkspaceWritable {
				return nil, tenant.ErrForbidden
			}
		}
	}

	if isRemoteTool(name) {
		return s.nativeRemote(ctx, r, name, a)
	}
	switch name {
	case "scratch_list":
		return st.WorkspaceNotes(th.WorkspaceID), nil
	case "scratch_update", "scratch_delete":
		for _, note := range st.WorkspaceNotes(th.WorkspaceID) {
			if note.ID != a["id"] {
				continue
			}
			version, err := strconv.ParseUint(a["version"], 10, 64)
			if err != nil || version == 0 {
				return nil, policy.ErrInvalidInput
			}
			patch := map[string]any{"id": note.ID, "version": version}
			for _, key := range []string{"title", "content", "status"} {
				if value, ok := a[key]; ok {
					patch[key] = value
				}
			}
			b, err := json.Marshal(patch)
			if err != nil {
				return nil, err
			}
			if name == "scratch_delete" {
				return s.scratchDelete(r.Tenant, b)
			}
			switch a["status"] {
			case "open", "archived", "promoted", "":
			default:
				return nil, policy.ErrInvalidInput
			}
			if len(patch) < 3 {
				return nil, policy.ErrInvalidInput
			}
			return s.scratchUpdate(r.Tenant, b)
		}
		return nil, policy.ErrNotFound
	case "scratch_create":
		b, _ := json.Marshal(projection.ScratchView{WorkspaceID: th.WorkspaceID, Title: a["title"], Content: a["content"], SourceKind: "thread", SourceRef: th.ID})
		return s.scratchCreate(r.Tenant, b)
	case "canvas_annotation_update", "canvas_annotation_delete":
		anchor, ok := st.GetAnchor(a["id"])
		if !ok {
			return nil, policy.ErrNotFound
		}
		for _, art := range st.WorkspaceArtifacts(th.WorkspaceID) {
			if art.ID != anchor.ArtifactID {
				continue
			}
			if name == "canvas_annotation_delete" {
				b, _ := json.Marshal(map[string]string{"id": anchor.ID})
				return s.anchorDelete(ownerUserID, r.Tenant, b)
			}
			b, _ := json.Marshal(map[string]string{"id": anchor.ID, "note": a["note"], "status": anchor.Status})
			return s.anchorUpdate(ownerUserID, r.Tenant, b)
		}
		return nil, policy.ErrNotFound
	case "canvas_list", "canvas_annotate", "canvas_annotations":
		arts := st.WorkspaceArtifacts(th.WorkspaceID)
		if name == "canvas_list" {
			return arts, nil
		}
		for _, art := range arts {
			if art.ID == a["artifactId"] {
				if name == "canvas_annotations" {
					return st.WorkspaceAnnotations(th.WorkspaceID, art.ID), nil
				}
				b, _ := json.Marshal(projection.AnchorView{ArtifactID: art.ID, Quote: a["quote"], Note: a["note"]})
				return s.anchorCreate(ownerUserID, r.Tenant, b)
			}
		}
		return nil, policy.ErrNotFound
	case "agenda_list", "agenda_create", "agenda_update", "agenda_delete":
		state, _ := st.AgendaSnapshot()
		return s.nativeAgenda(r, state, name, a)
	case "schedule_list", "schedule_run", "schedule_delete", "schedule_create", "schedule_update":
		state, _ := st.AgendaSnapshot()
		return s.nativeSchedule(r, state, name, a)
	}
	return nil, policy.ErrInvalidInput
}

func (s *Service) nativeSchedule(r actor.RunRequest, state agenda.State, name string, a map[string]string) (any, error) {
	if s.scheduler == nil {
		return nil, errors.New("scheduler unavailable")
	}
	id := a["jobId"]
	var migratedTarget *agenda.Item
	if name != "schedule_create" {
		jobs, err := s.scheduler.ListJobs(r.Tenant)
		if err != nil {
			return nil, err
		}
		allowed := false
		visible := []map[string]any{}
		for _, j := range jobs {
			if s.control != nil && s.control.AgendaOwns(r.Tenant.UserID, j.ID) {
				item := state.Items["item-"+j.ID]
				if item == nil || item.Deleted || len(item.Actions) != 1 {
					continue
				}
				act := item.Actions[0]
				var p store.AgentTurnPayload
				if act.WorkspaceID != r.WorkspaceID || act.ExecutorKind != store.ExecutorKindAgentTurn || json.Unmarshal(act.Payload, &p) != nil || p.AgentID != r.Agent.ID || p.AutoApprove || p.SessionMode == store.SessionModeReuse {
					continue
				}
				entry := map[string]any{
					"jobId":     j.ID,
					"name":      item.Title,
					"prompt":    p.Prompt,
					"cron":      act.CronExpr,
					"timezone":  act.Timezone,
					"enabled":   act.Enabled && !item.Done,
					"nextRunAt": act.NextAt,
				}
				if runs := state.Runs[item.ID]; len(runs) > 0 {
					entry["lastRunAt"] = runs[0].StartedAt
					entry["lastStatus"] = runs[0].Status
				}
				visible = append(visible, entry)
				if j.ID == id {
					allowed = true
					migratedTarget = item
				}
				continue
			}
			var p store.AgentTurnPayload
			if j.WorkspaceID != r.WorkspaceID || j.ExecutorKind != store.ExecutorKindAgentTurn || json.Unmarshal(j.PayloadJSON, &p) != nil || p.AgentID != r.Agent.ID || p.AutoApprove || p.SessionMode == store.SessionModeReuse {
				continue
			}
			visible = append(visible, map[string]any{"jobId": j.ID, "name": j.Name, "prompt": p.Prompt, "cron": j.CronExpr, "timezone": j.Timezone, "enabled": j.Enabled, "nextRunAt": j.NextRunAt})
			if j.ID == id {
				allowed = true
			}
		}
		if name == "schedule_list" {
			return visible, nil
		}
		if !allowed {
			return nil, policy.ErrNotFound
		}
		if migratedTarget != nil {
			act := migratedTarget.Actions[0]
			switch name {
			case "schedule_run":
				return s.scheduler.AgendaCommand(r.Tenant, "agenda.run", agenda.Command{
					RequestID: uuid.NewString(),
					ItemID:    migratedTarget.ID,
					Version:   migratedTarget.Version,
					ActionID:  act.ID,
				})
			case "schedule_delete":
				_, err := s.scheduler.AgendaCommand(r.Tenant, "agenda.delete", agenda.Command{
					RequestID: uuid.NewString(),
					ItemID:    migratedTarget.ID,
					Version:   migratedTarget.Version,
				})
				return "deleted", err
			case "schedule_update":
				if v := a["enabled"]; v != "" && v != "true" && v != "false" {
					return nil, policy.ErrInvalidInput
				}
				payload, _ := json.Marshal(store.AgentTurnPayload{AgentID: r.Agent.ID, Prompt: a["prompt"]})
				updated := migratedTarget.Copy()
				updated.Title = a["name"]
				updated.Schedule.Timezone = a["timezone"]
				updated.Actions[0].Name = a["name"]
				updated.Actions[0].Enabled = a["enabled"] != "false"
				updated.Actions[0].ScheduleKind = store.ScheduleKindCron
				updated.Actions[0].CronExpr = a["cron"]
				updated.Actions[0].Timezone = a["timezone"]
				updated.Actions[0].Payload = payload
				return s.scheduler.AgendaCommand(r.Tenant, "agenda.save", agenda.Command{
					RequestID: uuid.NewString(),
					ItemID:    migratedTarget.ID,
					Version:   migratedTarget.Version,
					Item:      updated,
				})
			}
		}
		switch name {
		case "schedule_run":
			return s.scheduler.TriggerManualRun(r.Tenant, id)
		case "schedule_delete":
			return "deleted", s.scheduler.DeleteJob(r.Tenant, id)
		}
	} else {
		id = ""
	}
	if v := a["enabled"]; v != "" && v != "true" && v != "false" {
		return nil, policy.ErrInvalidInput
	}
	payload, _ := json.Marshal(store.AgentTurnPayload{AgentID: r.Agent.ID, Prompt: a["prompt"]})
	return s.scheduler.UpsertJob(r.Tenant, scheduler.JobUpsertInput{ID: id, Name: a["name"], Enabled: a["enabled"] != "false", ScheduleKind: "cron", CronExpr: a["cron"], Timezone: a["timezone"], WorkspaceID: r.WorkspaceID, ExecutorKind: store.ExecutorKindAgentTurn, Payload: payload})
}

// NativeAvailable reports host readiness, not whether an external agent accepts MCP.
func (s *Service) NativeAvailable() bool {
	host, ok := s.sysRuntime.(interface{ NativeAvailable() bool })
	return ok && host.NativeAvailable()
}
