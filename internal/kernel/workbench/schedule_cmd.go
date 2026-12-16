package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/scheduler"
	"im-xiaoming/internal/kernel/tenant"
)

func (s *Service) SetScheduler(sched *scheduler.Service) {
	s.scheduler = sched
}

func (s *Service) scheduleUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if s.scheduler == nil {
		return nil, errors.New("scheduler unavailable")
	}
	var in scheduler.JobUpsertInput
	if err := decodePayload(raw, &in); err != nil {
		return nil, err
	}
	job, err := s.scheduler.UpsertJob(tc, in)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "job": job}, nil
}

func (s *Service) scheduleToggle(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if s.scheduler == nil {
		return nil, errors.New("scheduler unavailable")
	}
	var p struct {
		JobID   string `json:"jobId"`
		Enabled bool   `json:"enabled"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.JobID) == "" {
		return nil, fmt.Errorf("%w: jobId required", policy.ErrInvalidInput)
	}
	job, err := s.scheduler.ToggleJob(tc, p.JobID, p.Enabled)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "job": job}, nil
}

func (s *Service) scheduleDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if s.scheduler == nil {
		return nil, errors.New("scheduler unavailable")
	}
	var p struct {
		JobID string `json:"jobId"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.JobID) == "" {
		return nil, fmt.Errorf("%w: jobId required", policy.ErrInvalidInput)
	}
	if err := s.scheduler.DeleteJob(tc, p.JobID); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *Service) scheduleRunNow(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if s.scheduler == nil {
		return nil, errors.New("scheduler unavailable")
	}
	var p struct {
		JobID string `json:"jobId"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.JobID) == "" {
		return nil, fmt.Errorf("%w: jobId required", policy.ErrInvalidInput)
	}
	run, err := s.scheduler.TriggerManualRun(tc, p.JobID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "run": run}, nil
}

func (s *Service) scheduleRunCancel(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if s.scheduler == nil {
		return nil, errors.New("scheduler unavailable")
	}
	var p struct {
		RunID string `json:"runId"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.RunID) == "" {
		return nil, fmt.Errorf("%w: runId required", policy.ErrInvalidInput)
	}
	cancelled := s.scheduler.CancelRun(tc, p.RunID)
	return map[string]any{"ok": true, "cancelled": cancelled}, nil
}
