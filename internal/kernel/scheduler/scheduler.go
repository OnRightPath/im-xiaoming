package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

const (
	DefaultTickInterval      = 15 * time.Second
	DefaultJobTimeoutSec     = 600
	MinJobTimeoutSec         = 30
	MaxJobTimeoutSec         = 3600
	maxConcurrentRunsPerUser = 4
)

// JobUpsertInput defines the validated command payload for creating or updating a scheduled job.
type JobUpsertInput struct {
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	Description       string          `json:"description"`
	Enabled           bool            `json:"enabled"`
	ScheduleKind      string          `json:"scheduleKind"`
	CronExpr          string          `json:"cronExpr"`
	IntervalSec       int             `json:"intervalSec"`
	RunAt             string          `json:"runAt"`
	Timezone          string          `json:"timezone"`
	ExecutorKind      string          `json:"executorKind"`
	WorkspaceID       string          `json:"workspaceId"`
	Payload           json.RawMessage `json:"payload"`
	MisfirePolicy     string          `json:"misfirePolicy"`
	ConcurrencyPolicy string          `json:"concurrencyPolicy"`
	TimeoutSec        int             `json:"timeoutSec"`
}

// ActiveRunInfo tracks an in-flight scheduled job execution for cancellation and concurrency control.
type activeJobRun struct {
	runID  string
	jobID  string
	userID int64
	cancel context.CancelFunc
	output *boundedBuffer
}

// Service is the kernel-native multi-tenant job scheduler.
type Service struct {
	dataDir   string
	control   *store.ControlStore
	journal   *journal.Engine
	proj      *projection.Engine
	actor     *actor.Runtime
	workspace *workspace.Manager
	policy    *policy.Gate
	sandbox   *sandbox.Engine

	mu           sync.Mutex
	started      bool
	closed       bool
	stopCh       chan struct{}
	doneCh       chan struct{}
	wakeCh       chan struct{}
	baseCtx      context.Context
	baseCancel   context.CancelFunc
	wg           sync.WaitGroup
	activeByRun  map[string]*activeJobRun
	activeByJob  map[string]map[string]*activeJobRun
	activeByUser map[int64]int
}

func NewService(
	dataDir string,
	ctrl *store.ControlStore,
	j *journal.Engine,
	p *projection.Engine,
	rt *actor.Runtime,
	ws *workspace.Manager,
	gate *policy.Gate,
	sb *sandbox.Engine,
) *Service {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Service{
		dataDir:      dataDir,
		control:      ctrl,
		journal:      j,
		proj:         p,
		actor:        rt,
		workspace:    ws,
		policy:       gate,
		sandbox:      sb,
		wakeCh:       make(chan struct{}, 1),
		baseCtx:      baseCtx,
		baseCancel:   baseCancel,
		activeByRun:  make(map[string]*activeJobRun),
		activeByJob:  make(map[string]map[string]*activeJobRun),
		activeByUser: make(map[int64]int),
	}
}

// Start reconciles stale state and starts the background tick loop.
func (s *Service) Start(interval time.Duration) {
	if interval <= 0 {
		interval = DefaultTickInterval
	}
	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	s.stopCh = stopCh
	s.doneCh = doneCh
	s.mu.Unlock()

	now := time.Now().UTC()
	if n, err := s.control.MarkStaleRunningRunsFailed(now); err == nil && n > 0 {
		slog.Info("scheduler reconciled interrupted runs on boot", "count", n)
	}
	s.reconcileMisfiresOnBoot(now)

	go func() {
		defer close(doneCh)
		s.Tick(time.Now().UTC())
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-s.wakeCh:
				s.Tick(time.Now().UTC())
			case now := <-ticker.C:
				s.Tick(now.UTC())
			}
		}
	}()
}

// Close stops the scheduler loop, cancels in-flight runs, and waits for clean exit.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.stopCh = nil
	s.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	s.baseCancel()
	if doneCh != nil {
		<-doneCh
	}
	s.wg.Wait()
}

func (s *Service) wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// reconcileMisfiresOnBoot skips missed schedules whose misfire_policy == 'skip'
// so restarts never trigger a thundering herd of stale runs.
func (s *Service) reconcileMisfiresOnBoot(now time.Time) {
	due, err := s.control.ListDueScheduledJobs(now, -1)
	if err != nil {
		return
	}
	for _, job := range due {
		if job.MisfirePolicy == store.MisfireRunOnce {
			continue
		}
		if job.ScheduleKind == store.ScheduleKindOnce {
			_ = s.control.UpdateScheduledJobState(job.ID, false, nil)
			continue
		}
		next, err := ComputeNextRun(job.ScheduleKind, job.CronExpr, job.IntervalSec, job.RunAt, job.Timezone, now)
		if err != nil {
			continue
		}
		_ = s.control.UpdateScheduledJobState(job.ID, job.Enabled, next)
	}
}

// Tick evaluates all due jobs at `now` and dispatches claimed executions asynchronously.
func (s *Service) Tick(now time.Time) int {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	due, err := s.control.ListDueScheduledJobs(now, 64)
	if err != nil {
		slog.Warn("scheduler failed to query due jobs", "err", err)
		return 0
	}
	dispatched := 0
	for _, job := range due {
		if job == nil || job.NextRunAt == nil {
			continue
		}
		expected := *job.NextRunAt
		var next *time.Time
		disable := false
		if job.ScheduleKind == store.ScheduleKindOnce {
			disable = true
		} else {
			computed, err := ComputeNextRun(job.ScheduleKind, job.CronExpr, job.IntervalSec, job.RunAt, job.Timezone, now)
			if err != nil {
				slog.Warn("scheduler failed to compute next run", "jobId", job.ID, "err", err)
				continue
			}
			next = computed
		}

		claimed, err := s.control.ClaimScheduledJob(job.ID, expected, next, disable)
		if err != nil || !claimed {
			continue
		}
		if _, err := s.dispatchJobRun(job, store.RunTriggerScheduled); err != nil {
			slog.Warn("scheduler skipped/failed dispatch", "jobId", job.ID, "err", err)
			continue
		}
		dispatched++
	}
	return dispatched
}

func (s *Service) buildTenantContext(userID int64) (*tenant.Context, error) {
	u, err := s.control.GetUserByID(userID)
	if err != nil {
		return nil, err
	}
	if u.Disabled {
		return nil, fmt.Errorf("%w: user disabled", tenant.ErrForbidden)
	}
	return &tenant.Context{
		UserID:        u.ID,
		Username:      u.Username,
		DisplayName:   u.DisplayName,
		Role:          u.Role,
		WorkspaceRoot: u.WorkspaceRoot,
		SkillsRoot:    u.SkillsRoot,
		RuntimeRoot:   filepath.Join(s.dataDir, "runtime", u.Username),
		AllowedAgents: append([]string(nil), u.AllowedAgents...),
		AllowedModels: append([]string(nil), u.AllowedModels...),
		QuotaLimit2h:  u.QuotaLimit2h,
		QuotaLimitDay: u.QuotaLimitDay,
	}, nil
}

func (s *Service) dispatchJobRun(job *store.ScheduledJobRecord, triggerKind string) (*store.ScheduledRunRecord, error) {
	now := time.Now().UTC()
	runID := "srun-" + uuid.NewString()[:12]

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("scheduler closed")
	}
	if job.ConcurrencyPolicy != store.ConcurrencyAllow && len(s.activeByJob[job.ID]) > 0 {
		s.mu.Unlock()
		skipped := &store.ScheduledRunRecord{
			ID:            runID,
			JobID:         job.ID,
			UserID:        job.UserID,
			TriggerKind:   triggerKind,
			Status:        store.RunStatusSkipped,
			StartedAt:     now,
			FinishedAt:    &now,
			OutputSummary: "上一次运行尚未结束，已按防重叠策略跳过",
		}
		_ = s.control.CreateScheduledRun(skipped)
		s.emitScheduleSignal(job.UserID, job.ID, runID, store.RunStatusSkipped)
		return skipped, nil
	}
	if s.activeByUser[job.UserID] >= maxConcurrentRunsPerUser {
		s.mu.Unlock()
		skipped := &store.ScheduledRunRecord{
			ID:            runID,
			JobID:         job.ID,
			UserID:        job.UserID,
			TriggerKind:   triggerKind,
			Status:        store.RunStatusSkipped,
			StartedAt:     now,
			FinishedAt:    &now,
			OutputSummary: fmt.Sprintf("同时运行中的定时任务已达上限（%d），本次已跳过", maxConcurrentRunsPerUser),
		}
		_ = s.control.CreateScheduledRun(skipped)
		s.emitScheduleSignal(job.UserID, job.ID, runID, store.RunStatusSkipped)
		return skipped, nil
	}

	timeoutSec := job.TimeoutSec
	if timeoutSec < MinJobTimeoutSec {
		timeoutSec = DefaultJobTimeoutSec
	}
	runCtx, cancel := context.WithTimeout(s.baseCtx, time.Duration(timeoutSec)*time.Second)
	active := &activeJobRun{
		runID:  runID,
		jobID:  job.ID,
		userID: job.UserID,
		cancel: cancel,
		output: &boundedBuffer{limit: maxCommandCaptureBytes},
	}
	s.activeByRun[runID] = active
	if s.activeByJob[job.ID] == nil {
		s.activeByJob[job.ID] = make(map[string]*activeJobRun)
	}
	s.activeByJob[job.ID][runID] = active
	s.activeByUser[job.UserID]++
	s.wg.Add(1)
	s.mu.Unlock()

	runRec := &store.ScheduledRunRecord{
		ID:          runID,
		JobID:       job.ID,
		UserID:      job.UserID,
		TriggerKind: triggerKind,
		Status:      store.RunStatusRunning,
		StartedAt:   now,
	}
	if err := s.control.CreateScheduledRun(runRec); err != nil {
		s.releaseActiveRun(active)
		s.wg.Done()
		cancel()
		return nil, err
	}
	_ = s.control.UpdateScheduledJobLastRun(job.ID, runID, store.RunStatusRunning, "", now)
	s.emitScheduleSignal(job.UserID, job.ID, runID, store.RunStatusRunning)

	jobCopy := *job
	runCopy := *runRec // The response can be serialized concurrently with execution.
	go s.executeRunWorker(runCtx, cancel, active, &jobCopy, &runCopy)
	return runRec, nil
}

func (s *Service) releaseActiveRun(active *activeJobRun) {
	s.mu.Lock()
	delete(s.activeByRun, active.runID)
	if bucket := s.activeByJob[active.jobID]; bucket != nil {
		delete(bucket, active.runID)
		if len(bucket) == 0 {
			delete(s.activeByJob, active.jobID)
		}
	}
	if s.activeByUser[active.userID] > 1 {
		s.activeByUser[active.userID]--
	} else {
		delete(s.activeByUser, active.userID)
	}
	s.mu.Unlock()
}

func (s *Service) executeRunWorker(
	ctx context.Context,
	cancel context.CancelFunc,
	active *activeJobRun,
	job *store.ScheduledJobRecord,
	runRec *store.ScheduledRunRecord,
) {
	defer cancel()
	defer s.wg.Done()

	startedAt := runRec.StartedAt
	tc, err := s.buildTenantContext(job.UserID)
	var outcome execOutcome
	if err != nil {
		outcome = execOutcome{status: store.RunStatusFailed, errText: err.Error()}
	} else {
		switch job.ExecutorKind {
		case store.ExecutorKindAgentTurn:
			outcome = s.executeAgentTurn(ctx, tc, job, runRec.ID, startedAt)
		case store.ExecutorKindCommand:
			outcome = s.executeCommand(ctx, tc, job, active, startedAt)
		default:
			outcome = execOutcome{status: store.RunStatusFailed, errText: fmt.Sprintf("unsupported executorKind %q", job.ExecutorKind)}
		}
	}

	finishedAt := time.Now().UTC()
	durationMs := finishedAt.Sub(startedAt).Milliseconds()
	if durationMs < 0 {
		durationMs = 0
	}

	runRec.Status = outcome.status
	runRec.ThreadID = outcome.threadID
	runRec.FinishedAt = &finishedAt
	runRec.DurationMs = durationMs
	runRec.ExitCode = outcome.exitCode
	runRec.OutputSummary = truncateRunText(outcome.summary, 1200)
	runRec.ErrorText = truncateRunText(outcome.errText, 800)

	_ = s.control.FinishScheduledRun(runRec)
	_ = s.control.UpdateScheduledJobLastRun(job.ID, runRec.ID, runRec.Status, runRec.ErrorText, finishedAt)
	s.releaseActiveRun(active)
	s.emitScheduleSignal(job.UserID, job.ID, runRec.ID, runRec.Status)
}

func (s *Service) emitScheduleSignal(userID int64, jobID, runID, status string) {
	if s.journal == nil || userID <= 0 {
		return
	}
	_, _ = s.journal.AppendForUser(userID, journal.EventScheduleUpdated, "", "", "", "scheduler", map[string]string{
		"jobId":  jobID,
		"runId":  runID,
		"status": status,
	})
}

// --- Tenant-facing CRUD & Runtime Controls ---

func (s *Service) UpsertJob(tc *tenant.Context, in JobUpsertInput) (*store.ScheduledJobRecord, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: job name required", policy.ErrInvalidInput)
	}
	scheduleKind := strings.ToLower(strings.TrimSpace(in.ScheduleKind))
	if scheduleKind == "" {
		scheduleKind = store.ScheduleKindCron
	}
	_, tzName, err := LoadTimezone(in.Timezone)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}

	var runAt *time.Time
	if strings.TrimSpace(in.RunAt) != "" {
		parsed, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(in.RunAt))
		if parseErr != nil {
			return nil, fmt.Errorf("%w: invalid runAt RFC3339 timestamp", policy.ErrInvalidInput)
		}
		u := parsed.UTC()
		runAt = &u
	}

	now := time.Now().UTC()
	nextRun, err := ComputeNextRun(scheduleKind, in.CronExpr, in.IntervalSec, runAt, tzName, now)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
	}
	if in.Enabled && nextRun == nil {
		return nil, fmt.Errorf("%w: runAt must be in the future", policy.ErrInvalidInput)
	}
	if !in.Enabled {
		nextRun = nil
	}

	wsID := strings.TrimSpace(in.WorkspaceID)
	if wsID != "" {
		if _, _, err := s.resolveWorkspaceDir(tc, wsID); err != nil {
			return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
		}
	}

	execKind := strings.ToLower(strings.TrimSpace(in.ExecutorKind))
	if execKind == "" {
		execKind = store.ExecutorKindAgentTurn
	}
	var normalizedPayload json.RawMessage
	switch execKind {
	case store.ExecutorKindAgentTurn:
		var p store.AgentTurnPayload
		if err := json.Unmarshal(in.Payload, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid agent payload: %v", policy.ErrInvalidInput, err)
		}
		p.Prompt = strings.TrimSpace(p.Prompt)
		if p.Prompt == "" {
			return nil, fmt.Errorf("%w: prompt required for agent_turn job", policy.ErrInvalidInput)
		}
		if p.SessionMode == "" {
			p.SessionMode = store.SessionModeNewThread
		}
		if p.SessionMode != store.SessionModeNewThread && p.SessionMode != store.SessionModeReuse {
			return nil, fmt.Errorf("%w: invalid sessionMode %q", policy.ErrInvalidInput, p.SessionMode)
		}
		if p.SessionMode == store.SessionModeReuse && in.ConcurrencyPolicy == store.ConcurrencyAllow {
			return nil, fmt.Errorf("%w: concurrent runs cannot share a thread", policy.ErrInvalidInput)
		}
		if p.KeepRecentThreads < 0 {
			p.KeepRecentThreads = 0
		}
		if p.KeepRecentThreads > 49 {
			p.KeepRecentThreads = 49
		}
		if _, _, _, err := s.resolveAgentConfig(tc, p.AgentID, p.Model, p.ThinkingEffort); err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(p)
		normalizedPayload = raw

	case store.ExecutorKindCommand:
		var p store.CommandPayload
		if err := json.Unmarshal(in.Payload, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid command payload: %v", policy.ErrInvalidInput, err)
		}
		p.Mode = strings.ToLower(strings.TrimSpace(p.Mode))
		if p.Mode == "" {
			p.Mode = store.CommandModeShell
		}
		switch p.Mode {
		case store.CommandModeShell:
			p.Command = strings.TrimSpace(p.Command)
			if p.Command == "" {
				return nil, fmt.Errorf("%w: command required for shell job", policy.ErrInvalidInput)
			}
		case store.CommandModeWorkspaceSnapshot:
			p.SnapshotLabel = strings.TrimSpace(p.SnapshotLabel)
		default:
			return nil, fmt.Errorf("%w: unsupported command mode %q", policy.ErrInvalidInput, p.Mode)
		}
		raw, _ := json.Marshal(p)
		normalizedPayload = raw

	default:
		return nil, fmt.Errorf("%w: unsupported executorKind %q", policy.ErrInvalidInput, in.ExecutorKind)
	}

	misfire := strings.ToLower(strings.TrimSpace(in.MisfirePolicy))
	if misfire == "" {
		misfire = store.MisfireSkip
	}
	if misfire != store.MisfireSkip && misfire != store.MisfireRunOnce {
		return nil, fmt.Errorf("%w: invalid misfirePolicy %q", policy.ErrInvalidInput, in.MisfirePolicy)
	}

	concurrency := strings.ToLower(strings.TrimSpace(in.ConcurrencyPolicy))
	if concurrency == "" {
		concurrency = store.ConcurrencyForbid
	}
	if concurrency != store.ConcurrencyForbid && concurrency != store.ConcurrencyAllow {
		return nil, fmt.Errorf("%w: invalid concurrencyPolicy %q", policy.ErrInvalidInput, in.ConcurrencyPolicy)
	}

	timeoutSec := in.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = DefaultJobTimeoutSec
	}
	if timeoutSec < MinJobTimeoutSec {
		timeoutSec = MinJobTimeoutSec
	}
	if timeoutSec > MaxJobTimeoutSec {
		timeoutSec = MaxJobTimeoutSec
	}

	id := strings.TrimSpace(in.ID)
	if id != "" {
		if _, err := s.control.GetScheduledJobForUser(tc.UserID, id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, fmt.Errorf("%w: scheduled job not found", policy.ErrNotFound)
			}
			return nil, err
		}
	} else {
		id = "sjob-" + uuid.NewString()[:12]
	}

	rec := &store.ScheduledJobRecord{
		ID:                id,
		UserID:            tc.UserID,
		Name:              name,
		Description:       strings.TrimSpace(in.Description),
		Enabled:           in.Enabled,
		ScheduleKind:      scheduleKind,
		CronExpr:          strings.TrimSpace(in.CronExpr),
		IntervalSec:       in.IntervalSec,
		RunAt:             runAt,
		Timezone:          tzName,
		ExecutorKind:      execKind,
		WorkspaceID:       wsID,
		PayloadJSON:       normalizedPayload,
		MisfirePolicy:     misfire,
		ConcurrencyPolicy: concurrency,
		TimeoutSec:        timeoutSec,
		NextRunAt:         nextRun,
	}
	if err := s.control.UpsertScheduledJob(rec); err != nil {
		return nil, err
	}
	saved, err := s.control.GetScheduledJobForUser(tc.UserID, id)
	if err != nil {
		return nil, err
	}
	s.emitScheduleSignal(tc.UserID, id, "", "updated")
	s.wake()
	return saved, nil
}

func (s *Service) ToggleJob(tc *tenant.Context, jobID string, enabled bool) (*store.ScheduledJobRecord, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	job, err := s.control.GetScheduledJobForUser(tc.UserID, jobID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: scheduled job not found", policy.ErrNotFound)
		}
		return nil, err
	}
	var nextRun *time.Time
	if enabled {
		next, err := ComputeNextRun(job.ScheduleKind, job.CronExpr, job.IntervalSec, job.RunAt, job.Timezone, time.Now().UTC())
		if err != nil {
			return nil, fmt.Errorf("%w: %v", policy.ErrInvalidInput, err)
		}
		if next == nil {
			return nil, fmt.Errorf("%w: runAt must be in the future", policy.ErrInvalidInput)
		}
		nextRun = next
	}
	if err := s.control.UpdateScheduledJobState(job.ID, enabled, nextRun); err != nil {
		return nil, err
	}
	updated, err := s.control.GetScheduledJobForUser(tc.UserID, job.ID)
	if err != nil {
		return nil, err
	}
	s.emitScheduleSignal(tc.UserID, job.ID, "", "toggled")
	if enabled {
		s.wake()
	}
	return updated, nil
}

func (s *Service) DeleteJob(tc *tenant.Context, jobID string) error {
	if tc == nil {
		return tenant.ErrUnauthenticated
	}
	if _, err := s.control.GetScheduledJobForUser(tc.UserID, jobID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: scheduled job not found", policy.ErrNotFound)
		}
		return err
	}
	s.cancelJobRuns(tc.UserID, jobID)
	if err := s.control.DeleteScheduledJobForUser(tc.UserID, jobID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: scheduled job not found", policy.ErrNotFound)
		}
		return err
	}
	s.emitScheduleSignal(tc.UserID, jobID, "", "deleted")
	return nil
}

func (s *Service) TriggerManualRun(tc *tenant.Context, jobID string) (*store.ScheduledRunRecord, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	job, err := s.control.GetScheduledJobForUser(tc.UserID, jobID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: scheduled job not found", policy.ErrNotFound)
		}
		return nil, err
	}
	return s.dispatchJobRun(job, store.RunTriggerManual)
}

func (s *Service) CancelRun(tc *tenant.Context, runID string) bool {
	if tc == nil {
		return false
	}
	s.mu.Lock()
	active := s.activeByRun[strings.TrimSpace(runID)]
	if active != nil && active.userID != tc.UserID {
		active = nil
	}
	s.mu.Unlock()
	if active == nil {
		return false
	}
	active.cancel()
	return true
}

func (s *Service) cancelJobRuns(userID int64, jobID string) {
	s.mu.Lock()
	var cancels []context.CancelFunc
	for _, r := range s.activeByJob[jobID] {
		if r.userID == userID {
			cancels = append(cancels, r.cancel)
		}
	}
	s.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (s *Service) ListJobs(tc *tenant.Context) ([]*store.ScheduledJobRecord, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	jobs, err := s.control.ListScheduledJobsForUser(tc.UserID)
	if err != nil {
		return nil, err
	}
	if jobs == nil {
		return []*store.ScheduledJobRecord{}, nil
	}
	return jobs, nil
}

func (s *Service) ListRuns(tc *tenant.Context, jobID string, limit int) ([]*store.ScheduledRunRecord, error) {
	if tc == nil {
		return nil, tenant.ErrUnauthenticated
	}
	var (
		runs []*store.ScheduledRunRecord
		err  error
	)
	if strings.TrimSpace(jobID) != "" {
		runs, err = s.control.ListScheduledRunsForJob(tc.UserID, jobID, limit)
	} else {
		runs, err = s.control.ListRecentScheduledRunsForUser(tc.UserID, limit)
	}
	if err != nil {
		return nil, err
	}
	if runs == nil {
		return []*store.ScheduledRunRecord{}, nil
	}
	// Attach bounded live output on read, without journaling each stdout write.
	for _, run := range runs {
		if run.Status != store.RunStatusRunning {
			continue
		}
		s.mu.Lock()
		active := s.activeByRun[run.ID]
		s.mu.Unlock()
		if active != nil && active.userID == tc.UserID {
			run.OutputSummary = truncateRunText(active.output.String(), 1200)
		}
	}
	return runs, nil
}

func (s *Service) ActiveJobIDs(userID int64) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for jobID, runs := range s.activeByJob {
		for _, r := range runs {
			if r.userID == userID {
				out = append(out, jobID)
				break
			}
		}
	}
	return out
}

func truncateRunText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}
