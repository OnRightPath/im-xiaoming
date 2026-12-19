package actor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

type directoryTransport struct {
	queueTestTransport
	project          IsolationProject
	offline, changed atomic.Bool
	calls            atomic.Int32
	budget           atomic.Int32
}

func (transport *directoryTransport) RecoverGuestBudget(memory int) func() {
	transport.budget.Add(int32(memory))
	return func() { transport.budget.Add(-int32(memory)) }
}

func (transport *directoryTransport) IsolationTarget(context.Context, *tenant.Context, *store.AgentRecord) (IsolationTarget, error) {
	rev := "initial"
	if transport.changed.Load() {
		rev = "new"
	}
	return IsolationTarget{Revision: rev, ProfileKey: rev, Remote: "im-kvm", MemoryMiB: 512, Image: "local", Projects: []IsolationProject{transport.project}}, nil
}

func (transport *directoryTransport) ConfirmGuestStopped(context.Context, string, string, string) error {
	if transport.offline.Load() {
		return errors.New("disconnected")
	}
	return nil
}

type directoryFixture struct {
	engine    *Runtime
	state     *projection.TenantState
	user      *tenant.Context
	transport *directoryTransport
}

func newDirectoryFixture(test *testing.T) *directoryFixture {
	test.Helper()
	root := test.TempDir()
	transport := &directoryTransport{project: IsolationProject{ID: "demo", Root: root, Trees: test.TempDir()}}
	engine, book, projectionEngine, user, data := newQueueTestEnv(test, transport)
	user.DisplayName = "Test"
	engine.workspace = workspace.NewManager(engine.policy, sandbox.NewEngine("none", false))
	engine.SetPatchDir(filepath.Join(data, "patches"))
	require.NoError(test, engine.workspace.InitGit(test.Context(), user, root))
	require.NoError(test, os.WriteFile(filepath.Join(root, "main"), []byte("initial"), 0644))
	preview, err := engine.workspace.PreviewChanges(test.Context(), user, root, "", "")
	require.NoError(test, err)
	_, err = engine.workspace.GitCommit(test.Context(), user, root, "initial", preview.Version)
	require.NoError(test, err)
	agent := &store.AgentRecord{ID: "isolated-test", Name: "Fixture", Backend: "isolated", AdminOnly: true, Enabled: true, Command: "isolated:isolated-test"}
	require.NoError(test, engine.control.UpsertAgent(agent))
	_, err = book.Append(user, journal.EventWorkspaceRegistered, "ws", "", "", "sys", map[string]string{"id": "ws", "name": "sample", "path": root})
	require.NoError(test, err)
	_, err = book.Append(user, journal.EventThreadUpdated, "ws", "th", "", "sys", map[string]any{"agentId": agent.ID, "autoApprove": true})
	require.NoError(test, err)
	state, err := projectionEngine.StateFor(user.UserID)
	require.NoError(test, err)
	transport.run = func(ctx context.Context, req RunRequest) (*RunResult, error) {
		guest := req.Guest
		if req.CWD != runner.Workdir || req.Files != nil || guest == nil || guest.Launch.Access != runner.Shared || guest.ReadFiles != nil || !runner.ValidID(guest.Launch.ID) {
			return nil, errors.New("unexpected guest invocation")
		}
		for {
			wait, err := guest.Reserve(ctx)
			if err != nil {
				return nil, err
			}
			if wait == nil {
				break
			}
			select {
			case <-wait:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		guest.RetainBudget(transport.RecoverGuestBudget(guest.Launch.MemoryMiB))
		if err := guest.Check(ctx); err != nil {
			return nil, err
		}
		if err := guest.Check(ctx); err != nil {
			return nil, err
		}
		working := root
		if guest.Launch.Tree != "" {
			working = filepath.Join(transport.project.Trees, guest.Launch.Tree)
		}
		if _, err := os.Stat(filepath.Join(engine.writeDir(), guest.Launch.ID)); err != nil {
			return nil, err
		}
		transport.calls.Add(1)
		if err := os.WriteFile(filepath.Join(working, "main"), []byte("edited"), 0644); err != nil {
			return nil, err
		}
		if transport.offline.Load() {
			return nil, errors.New("lost SSH")
		}
		guest.Stopped()
		return &RunResult{StopReason: "end_turn"}, nil
	}
	return &directoryFixture{engine: engine, state: state, user: user, transport: transport}
}

func (fixture *directoryFixture) send(test *testing.T) {
	test.Helper()
	require.NoError(test, fixture.engine.SendMessage(fixture.user, "th", "edit", false))
}

func (fixture *directoryFixture) decide(test *testing.T, kind, answer string) {
	test.Helper()
	var id string
	require.Eventually(test, func() bool {
		turns := fixture.state.ThreadSnapshot("th").Turns
		if len(turns) == 0 {
			return false
		}
		for _, permission := range turns[len(turns)-1].Permissions {
			if permission.Kind == kind && permission.Status == "pending" {
				id = permission.RequestID
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond)
	reservation, ok := fixture.engine.policy.ReserveApproval(fixture.user.UserID, id)
	require.True(test, ok)
	var selection *policy.ProjectSelection
	if kind == "project.export" {
		selection = &policy.ProjectSelection{Files: []string{"main"}}
	} else {
		require.Error(test, reservation.SelectProject("allow_once", nil))
	}
	require.NoError(test, reservation.SelectProject(answer, selection))
	_, err := fixture.engine.journal.Append(fixture.user, journal.EventTurnPermissionDecided, "ws", "th", reservation.TurnID, "sys", map[string]any{"requestId": id, "optionId": answer, "project": selection})
	require.NoError(test, err)
	require.True(test, fixture.engine.policy.CommitApproval(reservation, answer))
}

func (fixture *directoryFixture) wait(test *testing.T) *projection.TurnView {
	test.Helper()
	require.Eventually(test, func() bool { return !fixture.engine.IsThreadActive(fixture.user.UserID, "th") }, 5*time.Second, 10*time.Millisecond)
	turns := fixture.state.ThreadSnapshot("th").Turns
	return turns[len(turns)-1]
}

func TestGuestConfirmQueueAndResumeTree(test *testing.T) {
	fixture := newDirectoryFixture(test)
	run := fixture.transport.run
	prompts := make(chan string, 3)
	fixture.transport.run = func(ctx context.Context, req RunRequest) (*RunResult, error) {
		prompts <- req.Prompt
		return run(ctx, req)
	}
	fixture.send(test)
	require.NoError(test, fixture.engine.SendMessage(fixture.user, "th", "second", false))
	fixture.decide(test, "project.access", "worktree+history")
	require.Equal(test, "done", fixture.wait(test).Status)
	thread, _ := fixture.state.GetThread("th")
	require.Len(test, thread.Queue, 1)
	require.Len(test, prompts, 1)
	require.NotContains(test, <-prompts, "User: edit")
	grant := thread.Directory
	item := thread.Queue[0]
	confirm := func(content string) error {
		_, err := fixture.engine.ConfirmQueuedDirectory(fixture.user, "th", grant.ID, item.ID, content)
		return err
	}
	require.Error(test, confirm("changed"))
	require.NoError(test, confirm(item.Content))
	require.Equal(test, "done", fixture.wait(test).Status)
	require.Len(test, prompts, 1)
	require.Contains(test, <-prompts, "User: edit")
	require.Error(test, confirm(item.Content))
	_, err := fixture.engine.RevokeDirectory(fixture.user, "th", grant.ID)
	require.NoError(test, err)
	_, err = fixture.engine.MergeDirectory(test.Context(), fixture.user, "th", grant.ID, "")
	require.Error(test, err)
	fixture.send(test)
	fixture.decide(test, "project.access", "resume-"+grant.Tree+"+history")
	require.Equal(test, "done", fixture.wait(test).Status)
	require.Len(test, prompts, 1)
	require.NotContains(test, <-prompts, "User: second")
	current, _ := fixture.state.GetThread("th")
	require.Equal(test, grant.Tree, current.Directory.Tree)
	require.NotEqual(test, grant.ID, current.Directory.ID)
	require.Empty(test, current.SavedTrees)
}

func TestGuestBuildDuringTurn(test *testing.T) {
	fixture := newDirectoryFixture(test)
	run := fixture.transport.run
	fixture.transport.run = func(ctx context.Context, req RunRequest) (*RunResult, error) {
		result, err := run(ctx, req)
		if err != nil {
			return nil, err
		}
		dist := filepath.Join(fixture.transport.project.Root, "dist")
		if err = os.MkdirAll(dist, 0755); err != nil {
			return nil, err
		}
		return result, os.WriteFile(filepath.Join(dist, "index"), []byte("build"), 0644)
	}
	fixture.send(test)
	fixture.decide(test, "project.access", "direct")
	first := fixture.wait(test)
	require.Equal(test, "done", first.Status)
	require.Equal(test, []string{"main"}, first.Snapshot.ChangedFiles)
	thread, _ := fixture.state.GetThread("th")
	require.Empty(test, thread.PendingWrite)
	fixture.send(test)
	require.Equal(test, "done", fixture.wait(test).Status)
}

func TestGuestDirectoryDirect(test *testing.T) {
	fixture := newDirectoryFixture(test)
	fixture.send(test)
	fixture.decide(test, "project.access", "direct")
	reply := fixture.wait(test)
	require.Equal(test, "done", reply.Status, reply.Content)
	require.NotNil(test, reply.Snapshot)
	snap := reply.Snapshot
	require.Equal(test, []string{"main"}, snap.ChangedFiles)
	require.NotEmpty(test, snap.DirectoryKey)
	thread, _ := fixture.state.GetThread("th")
	require.NotNil(test, thread.Directory)
	require.Zero(test, fixture.transport.budget.Load())
	require.Empty(test, thread.PendingWrite)
	turns, _ := fixture.state.ThreadTimeline("th")
	require.Len(test, approvedExchanges(turns, "isolated-test", reply.ID), 2)
	root := fixture.transport.project.Root
	require.NoError(test, fixture.engine.workspace.UndoDirectoryChanges(test.Context(), fixture.user, root, snap.BeforeOID, snap.AfterOID, snap.DirectoryKey, false, "main"))
	data, err := os.ReadFile(filepath.Join(root, "main"))
	require.NoError(test, err)
	require.Equal(test, "initial", string(data))
	fixture.send(test)
	require.Equal(test, "done", fixture.wait(test).Status)
	require.EqualValues(test, 2, fixture.transport.calls.Load())
	fixture.transport.changed.Store(true)
	fixture.send(test)
	require.Equal(test, "error", fixture.wait(test).Status)
	require.EqualValues(test, 2, fixture.transport.calls.Load())
	_, err = fixture.engine.RevokeDirectory(fixture.user, "th", thread.Directory.ID)
	require.NoError(test, err)
	updated, _ := fixture.state.GetThread("th")
	require.Nil(test, updated.Directory)
	stale := projection.QueueItem{IsolatedTargets: []string{"isolated-test"}, AccessID: thread.Directory.ID}
	require.ErrorIs(test, fixture.engine.ReviseQueueItem(fixture.user, updated, &stale, "again"), errIsolationChanged)
}

func TestGuestWorktreeMerge(test *testing.T) {
	fixture := newDirectoryFixture(test)
	main := filepath.Join(fixture.transport.project.Root, "main")
	fixture.send(test)
	fixture.decide(test, "project.access", "worktree")
	reply := fixture.wait(test)
	require.Equal(test, "done", reply.Status, reply.Content)
	require.NotNil(test, reply.Snapshot)
	thread, _ := fixture.state.GetThread("th")
	require.Equal(test, reply.Snapshot.TreeID, thread.Directory.Tree)
	data, err := os.ReadFile(main)
	require.NoError(test, err)
	require.Equal(test, "initial", string(data))
	merge := func(version string) (workspace.ChangePreview, error) {
		return fixture.engine.MergeDirectory(test.Context(), fixture.user, "th", thread.Directory.ID, version)
	}
	preview, err := merge("")
	require.NoError(test, err)
	require.Contains(test, preview.Diff, "edited")
	require.NoError(test, os.WriteFile(main, []byte("manual"), 0644))
	_, err = merge(preview.Version)
	require.ErrorIs(test, err, tenant.ErrFileChanged)
	conflict, err := merge("")
	require.NoError(test, err)
	_, err = merge(conflict.Version)
	require.ErrorIs(test, err, tenant.ErrFileChanged)
	require.NoError(test, os.WriteFile(main, []byte("initial"), 0644))
	_, err = merge(preview.Version)
	require.NoError(test, err)
	data, err = os.ReadFile(main)
	require.NoError(test, err)
	require.Equal(test, "edited", string(data))
	preview, err = merge("")
	require.NoError(test, err)
	require.Empty(test, preview.Files)
}

func TestGuestLostConnection(test *testing.T) {
	fixture := newDirectoryFixture(test)
	fixture.transport.offline.Store(true)
	fixture.send(test)
	fixture.decide(test, "project.access", "direct")
	reply := fixture.wait(test)
	require.Equal(test, "error", reply.Status)
	require.Nil(test, reply.Snapshot)
	require.EqualValues(test, 512, fixture.transport.budget.Load())
	ctx, cancel := context.WithTimeout(test.Context(), 30*time.Millisecond)
	defer cancel()
	_, err := fixture.engine.workspace.ReserveWrites(ctx, fixture.transport.project.Root)
	require.ErrorIs(test, err, context.DeadlineExceeded)
	fixture.transport.offline.Store(false)
	require.Eventually(test, func() bool { return fixture.state.ThreadSnapshot("th").Turns[1].Snapshot != nil }, 4*time.Second, 10*time.Millisecond)
	require.EqualValues(test, 1, fixture.transport.calls.Load())
	require.Zero(test, fixture.transport.budget.Load())
}

func TestGuestRecoveryAfterRestart(test *testing.T) {
	fixture := newDirectoryFixture(test)
	engine := fixture.engine
	account := &store.UserRecord{Username: "test", DisplayName: "Test", Role: tenant.RoleAdmin, WorkspaceRoot: fixture.user.WorkspaceRoot}
	require.NoError(test, engine.control.CreateUser(account))
	require.Equal(test, fixture.user.UserID, account.ID)
	fixture.transport.offline.Store(true)
	fixture.send(test)
	fixture.decide(test, "project.access", "direct")
	require.Equal(test, "error", fixture.wait(test).Status)
	thread, _ := fixture.state.GetThread("th")
	require.NotEmpty(test, thread.PendingWrite)
	engine.Close()
	require.Zero(test, fixture.transport.budget.Load())
	next := NewRuntime(engine.journal, engine.proj, engine.workspace, engine.policy, engine.control, fixture.transport)
	test.Cleanup(next.Close)
	next.SetPatchDir(engine.patchDir)
	account.Disabled = true
	require.NoError(test, engine.control.UpdateUser(account))
	require.NoError(test, next.RecoverGuestWrites())
	require.EqualValues(test, 512, fixture.transport.budget.Load())
	fixture.transport.offline.Store(false)
	require.Eventually(test, func() bool { return fixture.transport.budget.Load() == 0 }, 3*time.Second, 10*time.Millisecond)
	require.False(test, fixture.state.HasSnapshot(thread.PendingWrite))
	account.Disabled = false
	require.NoError(test, engine.control.UpdateUser(account))
	require.Eventually(test, func() bool {
		current, _ := fixture.state.GetThread("th")
		return current.PendingWrite == "" && fixture.state.HasSnapshot(thread.PendingWrite)
	}, 5*time.Second, 10*time.Millisecond)
	require.Zero(test, fixture.transport.budget.Load())
	require.EqualValues(test, 1, fixture.transport.calls.Load())
}

func TestGuestDirectoryRejectAndReplacement(test *testing.T) {
	fixture := newDirectoryFixture(test)
	fixture.send(test)
	fixture.decide(test, "project.access", "reject_once")
	require.Equal(test, "cancelled", fixture.wait(test).Status)
	require.Zero(test, fixture.transport.calls.Load())
	fixture.send(test)
	fixture.decide(test, "project.access", "direct")
	require.Equal(test, "done", fixture.wait(test).Status)
	root := fixture.transport.project.Root
	require.NoError(test, os.Rename(root, filepath.Join(test.TempDir(), "old")))
	require.NoError(test, os.Mkdir(root, 0755))
	require.NoError(test, fixture.engine.workspace.InitGit(test.Context(), fixture.user, root))
	fixture.send(test)
	require.Equal(test, "error", fixture.wait(test).Status)
	require.EqualValues(test, 1, fixture.transport.calls.Load())
}

func TestGuestCopyAndEmpty(test *testing.T) {
	for _, mode := range []runner.Access{runner.Copy, runner.Empty} {
		test.Run(string(mode), func(test *testing.T) {
			fixture := newDirectoryFixture(test)
			fixture.transport.run = func(ctx context.Context, req RunRequest) (*RunResult, error) {
				if req.Files != nil || req.Guest == nil || req.Guest.Launch.Access != mode || req.Guest.Launch.Share != "" {
					return nil, errors.New("unexpected file access")
				}
				if err := req.Guest.Check(ctx); err != nil {
					return nil, err
				}
				if mode == runner.Copy {
					files, err := req.Guest.ReadFiles(ctx)
					if err != nil {
						return nil, err
					}
					if len(files) != 1 || files["main"].Text != "initial" {
						return nil, errors.New("wrong selection")
					}
				} else if req.Guest.ReadFiles != nil {
					return nil, errors.New("unexpected file reader")
				}
				return &RunResult{StopReason: "end_turn"}, nil
			}
			fixture.send(test)
			fixture.decide(test, "project.access", string(mode))
			if mode == runner.Copy {
				fixture.decide(test, "project.export", "allow_once")
			}
			reply := fixture.wait(test)
			require.Equal(test, "done", reply.Status, reply.Content)
			thread, _ := fixture.state.GetThread("th")
			require.Nil(test, thread.Directory)
		})
	}
}
