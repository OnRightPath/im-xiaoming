package actor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/pkg/runner"
	"im-xiaoming/internal/store"
)

func taskID() string { return strings.ReplaceAll(uuid.NewString(), "-", "") }

func (r *Runtime) RevokeDirectory(tc *tenant.Context, threadID, id string) (uint64, error) {
	if !tc.IsAdmin() || !runner.ValidID(id) {
		return 0, tenant.ErrForbidden
	}
	var seq uint64
	err := r.WithThreadLock(tc.UserID, threadID, func() error {
		state, err := r.proj.StateFor(tc.UserID)
		if err != nil {
			return err
		}
		thread, ok := state.GetThread(threadID)
		if !ok || thread.Directory == nil || thread.Directory.ID != id {
			return tenant.ErrForbidden
		}
		items := []journal.BatchEvent{{Kind: journal.EventThreadUpdated, WorkspaceID: thread.WorkspaceID, ThreadID: threadID, ActorID: tc.Username, Payload: map[string]any{"directory": nil}}}
		for _, item := range thread.Queue {
			if item.AccessID == id {
				items = append(items, journal.BatchEvent{Kind: journal.EventTurnQueuePopped, WorkspaceID: thread.WorkspaceID, ThreadID: threadID, ActorID: tc.Username, Payload: map[string]string{"id": item.ID}})
			}
		}
		events, err := r.journal.AppendBatchForUser(tc.UserID, items)
		if err != nil {
			return err
		}
		seq = events[len(events)-1].Seq
		r.cancelCurrent(tc.UserID, threadID)
		return nil
	})
	return seq, err
}

func (r *Runtime) MergeDirectory(ctx context.Context, tc *tenant.Context, threadID, id, version string) (workspace.ChangePreview, error) {
	var empty workspace.ChangePreview
	if !tc.IsAdmin() || !runner.ValidID(id) {
		return empty, tenant.ErrForbidden
	}
	state, err := r.proj.StateFor(tc.UserID)
	if err != nil {
		return empty, err
	}
	thread, ok := state.GetThread(threadID)
	if !ok || thread.Directory == nil || thread.Directory.ID != id || !runner.ValidID(thread.Directory.Tree) {
		return empty, tenant.ErrForbidden
	}
	access := thread.Directory
	root, err := r.resolveWorkspaceCWD(tc, thread.WorkspaceID)
	if err != nil {
		return empty, err
	}
	ag, err := r.control.GetAgent(access.Agent)
	if err != nil {
		return empty, err
	}
	target, err := r.isolationTarget(ctx, tc, ag)
	if err != nil {
		return empty, err
	}
	log := turnJournal{userID: tc.UserID, actorID: ag.ID, workspaceID: thread.WorkspaceID, threadID: threadID}
	var tree string
	for _, project := range target.Projects {
		if project.Root == root && project.Trees != "" && project.ID == access.Share && directoryBinding(log, target, project, ag) == access.Binding {
			tree = filepath.Join(project.Trees, access.Tree)
		}
	}
	if tree == "" {
		return empty, errIsolationChanged
	}
	unlock, err := r.workspace.ReserveWrites(ctx, root, tree)
	if err != nil {
		return empty, err
	}
	held := true
	defer func() {
		if held {
			unlock()
		}
	}()
	if err = r.workspace.CheckShared(ctx, tc, root, access.RootKey, false); err != nil {
		return empty, err
	}
	if err = r.workspace.CheckShared(ctx, tc, tree, access.DirectoryKey, true); err != nil {
		return empty, err
	}
	plan, err := r.workspace.PlanMerge(ctx, tc, root, tree, access.Tree)
	if err != nil {
		return empty, err
	}
	err = r.WithThreadLock(tc.UserID, threadID, func() error {
		current, ok := state.GetThread(threadID)
		if !ok || current.Directory == nil || *current.Directory != *access {
			return errIsolationChanged
		}
		if version == "" {
			return nil
		}
		if version != plan.Version {
			return tenant.ErrFileChanged
		}
		write := newGuestWrite(log, taskID(), root, "", access)
		write.Key, write.Tree = access.RootKey, ""
		err := r.beginWrite(ctx, tc, write)
		if err == nil && write.Before != plan.Main {
			err = tenant.ErrFileChanged
		}
		if err == nil {
			err = r.workspace.ApplyMerge(ctx, tc, root, access.Tree, version, plan)
		}
		held = false
		return errors.Join(err, r.endWrite(tc, write, unlock))
	})
	return plan.ChangePreview, err
}

func directoryID(thread *projection.ThreadView, targets []string) string {
	if thread.Directory != nil && len(targets) == 1 && targets[0] == thread.Directory.Agent {
		return thread.Directory.ID
	}
	return ""
}

func directoryBinding(log turnJournal, target IsolationTarget, project IsolationProject, ag *store.AgentRecord) string {
	data, _ := json.Marshal([]any{log.userID, log.workspaceID, log.threadID, ag.ID, ag.SystemPrompt, target, target.ProfileKey, project})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (r *Runtime) checkGuest(ctx context.Context, tc *tenant.Context, log turnJournal, dir string, ag *store.AgentRecord, model string, target IsolationTarget, access *projection.DirectoryGrant) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fresh, err := r.refreshTenantContext(tc)
	if err != nil || !fresh.IsAdmin() {
		return tenant.ErrForbidden
	}
	if err = r.policy.AuthorizeTurn(fresh, ag.ID, model); err != nil {
		return err
	}
	root, err := r.resolveWorkspaceCWD(fresh, log.workspaceID)
	if err != nil || root != dir {
		return tenant.ErrForbidden
	}
	current, err := r.isolationTarget(ctx, fresh, ag)
	if err != nil || current.Revision != target.Revision {
		return errIsolationChanged
	}
	state, err := r.proj.StateFor(tc.UserID)
	if err != nil {
		return err
	}
	thread, ok := state.GetThread(log.threadID)
	if !ok || thread.WorkspaceID != log.workspaceID {
		return errIsolationChanged
	}
	if access != nil {
		if thread.AgentID != ag.ID || thread.Directory == nil || *thread.Directory != *access {
			return errIsolationChanged
		}
	} else if directoryID(thread, []string{ag.ID}) != "" {
		return errIsolationChanged
	}
	return ctx.Err()
}

func (r *Runtime) chooseDirectory(ctx context.Context, tc *tenant.Context, log turnJournal, target IsolationTarget, project IsolationProject, name string, saved []projection.DirectoryGrant) (string, error) {
	id := uuid.NewString()
	ask := projection.PermissionView{RequestID: id, Kind: "project.access", Title: name + " · 选择项目访问范围", RawInput: map[string]any{"agent": name, "target": target, "root": project.Root, "share": project.ID, "trees": project.Trees != ""}}
	var ids []string
	add := func(option, label string) {
		ids = append(ids, option)
		if option == "direct" || option == "worktree" || strings.HasPrefix(option, "resume-") {
			ids = append(ids, option+"+history")
		}
		ask.Options = append(ask.Options, map[string]any{"optionId": option, "name": label, "kind": option})
	}
	add("copy", "本轮副本审阅")
	add("empty", "本轮不挂载项目")
	add("direct", "本对话直写原项目")
	if project.Trees != "" {
		add("worktree", "本对话独立工作树")
		for _, tree := range saved {
			add("resume-"+tree.Tree, "重新授权工作树 "+tree.Tree[:8])
		}
	}
	add("reject_once", "取消")
	answers := r.policy.RegisterDirectoryApproval(id, tc.UserID, log.threadID, ids)
	defer r.policy.UnregisterApproval(id)
	r.policy.AttachApprovalTurn(id, tc.UserID, log.workspaceID, log.threadID, log.turnID)
	if err := log.append(journal.EventTurnPermissionAsked, ask); err != nil {
		return "", err
	}
	timer := time.NewTimer(10 * time.Minute)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
		_ = log.append(journal.EventTurnPermissionDecided, map[string]string{"requestId": id, "optionId": "reject_expired"})
		return "", errors.New("项目授权已过期")
	case answer := <-answers:
		if answer != "reject_once" && slices.Contains(ids, answer) {
			return answer, nil
		}
		return "", context.Canceled
	}
}

func (r *Runtime) directoryGrant(ctx context.Context, tc *tenant.Context, log turnJournal, dir string, ag *store.AgentRecord, model, prompt string, target IsolationTarget, thread *projection.ThreadView) (*projectGrant, error) {
	access := thread.Directory
	var project IsolationProject
	for _, candidate := range target.Projects {
		if candidate.Root == dir {
			project = candidate
			break
		}
	}
	if project.ID == "" {
		if access != nil {
			return nil, errIsolationChanged
		}
		return nil, nil
	}
	if !runner.ValidShare(project.ID) || !runner.ValidMemory(target.MemoryMiB) || target.Remote == "" {
		return nil, tenant.ErrForbidden
	}
	check := func(current context.Context) error {
		return r.checkGuest(current, tc, log, dir, ag, model, target, access)
	}
	binding := directoryBinding(log, target, project, ag)
	key, keyErr := r.workspace.DirectoryKey(tc, dir, false)
	if access == nil {
		saved := slices.DeleteFunc(thread.SavedTrees, func(tree projection.DirectoryGrant) bool {
			return tree.Binding != binding || tree.RootKey != key || tree.Agent != ag.ID || tree.Share != project.ID || !runner.ValidID(tree.Tree)
		})
		answer, err := r.chooseDirectory(ctx, tc, log, target, project, ag.Name, saved)
		answer, history := strings.CutSuffix(answer, "+history")
		if err != nil {
			return nil, err
		}
		if err = check(ctx); err != nil {
			return nil, err
		}
		switch answer {
		case "copy":
			return nil, nil
		case "empty":
			return &projectGrant{revision: target.Revision, guest: &GuestRequest{Launch: runner.Launch{MemoryMiB: runner.LightMiB, Resource: runner.Resource{Access: runner.Empty}}, Check: check},
				prompts: projectPrompt(ag, nil, dir, prompt, "No project is mounted. Do not claim to have edited project files.")}, nil
		}
		if keyErr != nil {
			return nil, keyErr
		}
		next := &projection.DirectoryGrant{History: history, ID: taskID(), Agent: ag.ID, Share: project.ID, Binding: binding, RootKey: key, DirectoryKey: key}
		if id, resume := strings.CutPrefix(answer, "resume-"); resume {
			index := slices.IndexFunc(saved, func(tree projection.DirectoryGrant) bool { return tree.Tree == id })
			if index < 0 {
				return nil, errIsolationChanged
			}
			next.Tree = id
			next.DirectoryKey = saved[index].DirectoryKey
			actual, err := r.workspace.DirectoryKey(tc, filepath.Join(project.Trees, id), true)
			if err != nil || actual != next.DirectoryKey {
				return nil, workspace.ErrDirectoryChanged
			}
		} else if answer == "worktree" {
			next.Tree = taskID()
			if err := r.workspace.CreateWorktree(ctx, tc, dir, project.Trees, next.Tree, key); err != nil {
				return nil, err
			}
			next.DirectoryKey, err = r.workspace.DirectoryKey(tc, filepath.Join(project.Trees, next.Tree), true)
			if err != nil {
				return nil, err
			}
		}
		err = r.WithThreadLock(tc.UserID, log.threadID, func() error {
			if err := check(ctx); err != nil {
				return err
			}
			return log.append(journal.EventThreadUpdated, map[string]any{"directory": next})
		})
		if err != nil {
			return nil, err
		}
		access = next
	}
	if keyErr != nil || key != access.RootKey || access.Binding != binding || access.Agent != ag.ID || access.Share != project.ID {
		return nil, errIsolationChanged
	}
	return r.openDirectory(ctx, tc, log, project, access, target, prompt, ag, check)
}

func (r *Runtime) openDirectory(ctx context.Context, tc *tenant.Context, log turnJournal, project IsolationProject, access *projection.DirectoryGrant, target IsolationTarget, prompt string, ag *store.AgentRecord, check func(context.Context) error) (*projectGrant, error) {
	root, proofDir := project.Root, filepath.Join(project.Root, ".git")
	if access.Tree != "" {
		if !runner.ValidID(access.Tree) || project.Trees == "" {
			return nil, tenant.ErrForbidden
		}
		root, proofDir = filepath.Join(project.Trees, access.Tree), project.Trees
	}
	var unlock func()
	var deferProof bool
	id := taskID()
	proofPath := filepath.Join(proofDir, "im-ready-"+id)
	write := newGuestWrite(log, id, root, target.Remote, access)
	write.MemoryMiB = target.MemoryMiB
	guest := &GuestRequest{Launch: runner.Launch{ID: id, MemoryMiB: target.MemoryMiB, Resource: runner.Resource{Access: runner.Shared, Share: project.ID, Tree: access.Tree}}}
	guest.Reserve = func(current context.Context) (<-chan struct{}, error) {
		var wait <-chan struct{}
		unlock, wait = r.workspace.TryReserveWrites(root)
		if wait != nil {
			return wait, nil
		}
		if err := check(current); err != nil {
			return nil, err
		}
		if err := r.workspace.CheckShared(current, tc, root, access.DirectoryKey, access.Tree != ""); err != nil {
			return nil, err
		}
		proof, err := os.OpenFile(proofPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		deferProof = true
		return nil, proof.Close()
	}
	guest.Check = func(current context.Context) error {
		if unlock == nil || !deferProof {
			return tenant.ErrForbidden
		}
		if err := check(current); err != nil {
			return err
		}
		if key, err := r.workspace.DirectoryKey(tc, root, access.Tree != ""); err != nil || key != access.DirectoryKey {
			return workspace.ErrDirectoryChanged
		}
		if write.Before == "" {
			return r.beginWrite(current, tc, write)
		}
		return current.Err()
	}
	guest.Stopped = func() { write.stopped.Store(true) }
	guest.RetainBudget = func(free func()) { write.release = free }
	var history []*projection.TurnView
	if access.History && !IsSlashCommand(prompt) {
		state, err := r.proj.StateFor(tc.UserID)
		if err != nil {
			return nil, err
		}
		turns, _ := state.ThreadTimeline(log.threadID)
		pairs := approvedExchanges(turns, ag.ID, "")
		for len(pairs) >= 2 {
			if pairs[0].AccessID == access.ID {
				history = append(history, pairs[:2]...)
			}
			pairs = pairs[2:]
		}
	}
	return &projectGrant{guest: guest, revision: target.Revision,
		prompts: projectPrompt(ag, history, project.Root, prompt, "Work only in /workspace. Saves and deletions take effect immediately. Recheck files each turn. Git metadata is unavailable."),
		finish: func() error {
			if unlock == nil {
				return nil
			}
			if deferProof {
				_ = os.Remove(proofPath)
			}
			return r.endWrite(tc, write, unlock)
		}}, nil
}
