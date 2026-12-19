package workbench

import (
	"context"
	"encoding/json"
	"errors"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/learning"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/scheduler"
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
	st, err := s.proj.StateFor(r.Tenant.UserID)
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
	switch name {
	case "knowledge_lookup":
		return learning.LookupCourse(a["query"]), nil
	case "scratch_list":
		return st.WorkspaceNotes(th.WorkspaceID), nil
	case "scratch_create":
		b, _ := json.Marshal(projection.ScratchView{WorkspaceID: th.WorkspaceID, Title: a["title"], Content: a["content"], SourceKind: "thread", SourceRef: th.ID})
		return s.scratchCreate(r.Tenant, b)
	case "canvas_list", "canvas_annotate":
		arts := st.WorkspaceArtifacts(th.WorkspaceID)
		if name == "canvas_list" {
			return arts, nil
		}
		for _, art := range arts {
			if art.ID == a["artifactId"] {
				b, _ := json.Marshal(projection.AnchorView{ArtifactID: art.ID, Quote: a["quote"], Note: a["note"]})
				return s.anchorCreate(r.Tenant, b)
			}
		}
		return nil, policy.ErrNotFound
	case "schedule_list", "schedule_run", "schedule_delete", "schedule_create", "schedule_update":
		return s.nativeSchedule(r, name, a)
	}
	return nil, policy.ErrInvalidInput
}

func (s *Service) nativeSchedule(r actor.RunRequest, name string, a map[string]string) (any, error) {
	if s.scheduler == nil {
		return nil, errors.New("scheduler unavailable")
	}
	id := a["jobId"]
	if name != "schedule_create" {
		jobs, err := s.scheduler.ListJobs(r.Tenant)
		if err != nil {
			return nil, err
		}
		allowed := false
		visible := []map[string]any{}
		for _, j := range jobs {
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
		switch name {
		case "schedule_run":
			return s.scheduler.TriggerManualRun(r.Tenant, id)
		case "schedule_delete":
			return "deleted", s.scheduler.DeleteJob(r.Tenant, id)
		}
	} else {
		id = ""
	}
	payload, _ := json.Marshal(store.AgentTurnPayload{AgentID: r.Agent.ID, Prompt: a["prompt"]})
	return s.scheduler.UpsertJob(r.Tenant, scheduler.JobUpsertInput{ID: id, Name: a["name"], Enabled: true, ScheduleKind: "cron", CronExpr: a["cron"], Timezone: a["timezone"], WorkspaceID: r.WorkspaceID, ExecutorKind: store.ExecutorKindAgentTurn, Payload: payload})
}

// NativeAvailable reports host readiness, not whether an external agent accepts MCP.
func (s *Service) NativeAvailable() bool {
	host, ok := s.sysRuntime.(interface{ NativeAvailable() bool })
	return ok && host.NativeAvailable()
}
