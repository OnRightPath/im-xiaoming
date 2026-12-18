package actor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projectbroker"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/pkg/runner"
)

type guestWrite struct {
	MemoryMiB                                  int
	release                                    func()
	ID, Root, Remote, Key, Share, Tree, Before string
	Scope                                      projectbroker.Scope
	stopped                                    atomic.Bool
}

func (write *guestWrite) releaseBudget() {
	if write.release != nil {
		write.release()
		write.release = nil
	}
}

func newGuestWrite(log turnJournal, id, root, remote string, grant *projection.DirectoryGrant) *guestWrite {
	return &guestWrite{ID: id, Root: root, Remote: remote, Key: grant.DirectoryKey, Share: grant.Share, Tree: grant.Tree,
		Scope: projectbroker.Scope{User: log.userID, Workspace: log.workspaceID, Thread: log.threadID, Turn: log.turnID, Agent: log.actorID}}
}

func (r *Runtime) writeDir() string { return filepath.Join(r.patchDir, "guest-writes") }

func (r *Runtime) beginWrite(ctx context.Context, tc *tenant.Context, write *guestWrite) error {
	if r.patchDir == "" || write.Before != "" {
		return tenant.ErrForbidden
	}
	tree, err := r.workspace.CaptureTree(ctx, tc, write.Root)
	if err != nil {
		return err
	}
	if tree == nil || tree.TreeOID == "" {
		return errors.New("无法建立直写恢复点")
	}
	if err = r.workspace.PinBaseline(ctx, tc, write.Root, write.ID, tree.TreeOID); err != nil {
		return err
	}
	write.Before = tree.TreeOID
	dir := r.writeDir()
	data, err := json.Marshal(write)
	if err == nil {
		err = os.MkdirAll(dir, 0700)
	}
	if err == nil {
		err = tenant.AtomicWriteFileInRoot(dir, write.ID, data, 0600)
	}
	if err == nil {
		var folder *os.File
		folder, err = os.Open(dir)
		if err == nil {
			err = folder.Sync()
			folder.Close()
		}
	}
	if err == nil && write.Remote != "" {
		scope := write.Scope
		_, err = r.journal.Append(tc, journal.EventThreadUpdated, scope.Workspace, scope.Thread, scope.Turn, scope.Agent, map[string]string{"pendingWrite": write.ID})
	}
	if err != nil {
		write.stopped.Store(true)
		return fmt.Errorf("保存直写恢复点失败: %w", err)
	}
	return ctx.Err()
}

type guestCleaner interface {
	ConfirmGuestStopped(context.Context, string, string, string) error
}

func (r *Runtime) finishWrite(ctx context.Context, tc *tenant.Context, write *guestWrite) error {
	scope := write.Scope
	if write.Remote != "" && !write.stopped.Load() {
		cleaner, ok := r.transport.(guestCleaner)
		if !ok {
			return tenant.ErrForbidden
		}
		if err := cleaner.ConfirmGuestStopped(ctx, scope.Agent, write.Remote, write.ID); err != nil {
			return err
		}
		write.stopped.Store(true)
	}
	write.releaseBudget()
	fresh, err := r.refreshTenantContext(tc)
	if err != nil || !fresh.IsAdmin() {
		return tenant.ErrForbidden
	}
	tc = fresh
	if key, err := r.workspace.DirectoryKey(tc, write.Root, write.Tree != ""); err != nil || key != write.Key {
		return workspace.ErrDirectoryChanged
	}
	state, err := r.proj.StateFor(scope.User)
	if err != nil {
		return err
	}
	if !state.HasSnapshot(write.ID) {
		after, err := r.workspace.CaptureTree(ctx, tc, write.Root)
		if err != nil {
			return err
		}
		if after == nil || after.TreeOID == "" {
			return errors.New("缺少结束快照")
		}
		if after.TreeOID != write.Before {
			snap, err := r.workspace.FinalizeTurnSnapshot(ctx, tc, write.Root, write.Before, after.TreeOID, "before-"+write.ID, "after-"+write.ID)
			if err != nil {
				return err
			}
			if snap == nil {
				return errors.New("未能保存直写变更")
			}
			label := "直写原项目"
			if write.Tree != "" {
				label = "独立工作树 · " + write.Tree[:8]
			} else if write.Remote == "" {
				label = "合入主项目"
			}
			view := projection.SnapshotView{ID: write.ID, WorkspaceID: scope.Workspace, ThreadID: scope.Thread, TurnID: scope.Turn, Branch: snap.Branch, ChangedFiles: snap.ChangedFiles, BeforeOID: snap.BeforeOID, AfterOID: snap.AfterOID, Label: label, Agent: scope.Agent, DirectoryKey: write.Key, TreeID: write.Tree, Share: write.Share}
			if _, err = r.journal.Append(tc, journal.EventSnapshotCreated, scope.Workspace, scope.Thread, scope.Turn, scope.Agent, view); err != nil {
				return err
			}
		}
	}
	if write.Remote != "" {
		if _, err := r.journal.Append(tc, journal.EventThreadUpdated, scope.Workspace, scope.Thread, scope.Turn, scope.Agent, map[string]string{"finishedWrite": write.ID}); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(r.writeDir(), write.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := r.workspace.ReleaseBaseline(ctx, tc, write.Root, write.ID, write.Before); err != nil {
		slog.Warn("unused guest recovery ref retained", "id", write.ID)
	}
	return nil
}

func (r *Runtime) endWrite(tc *tenant.Context, write *guestWrite, unlock func()) error {
	if write.Before == "" {
		write.releaseBudget()
		unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := r.finishWrite(ctx, tc, write); err != nil {
		r.retryWrite(tc, write, unlock)
		return fmt.Errorf("直写任务待恢复，已暂停该目录的后续写入: %w", err)
	}
	unlock()
	return nil
}

func (r *Runtime) retryWrite(tc *tenant.Context, write *guestWrite, unlock func()) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer unlock()
		defer write.releaseBudget()
		var previous string
		for delay := time.Second; ; delay = min(delay*2, time.Minute) {
			select {
			case <-r.closeCtx.Done():
				return
			case <-time.After(delay):
			}
			ctx, cancel := context.WithTimeout(r.closeCtx, 75*time.Second)
			err := r.finishWrite(ctx, tc, write)
			cancel()
			if err == nil {
				return
			}
			reason := "结束快照未完成，正在自动重试"
			switch {
			case write.Remote != "" && !write.stopped.Load():
				reason = "正在确认容器停止，请检查原客机连接和部署配置"
			case errors.Is(err, tenant.ErrForbidden):
				reason = "原管理员权限不可用，已暂停快照恢复"
			case errors.Is(err, workspace.ErrDirectoryChanged):
				reason = "项目目录身份已变化，请检查原目录"
			}
			if previous != reason && write.Remote != "" {
				scope := write.Scope
				_, noticeErr := r.journal.AppendBatchForUser(scope.User, []journal.BatchEvent{{Kind: journal.EventThreadUpdated, WorkspaceID: scope.Workspace, ThreadID: scope.Thread, TurnID: scope.Turn, ActorID: scope.Agent, Payload: map[string]string{"recoveringWrite": write.ID, "reason": reason}}})
				if noticeErr == nil {
					previous = reason
				}
			}
			slog.Warn("guest write recovery pending", "id", write.ID, "reason", reason)
		}
	}()
}

func (r *Runtime) RecoverGuestWrites() error {
	dir := r.writeDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !runner.ValidID(entry.Name()) {
			continue
		}
		data, _, err := tenant.ReadRegularFileInRoot(dir, entry.Name(), 16384)
		if err != nil {
			return err
		}
		var write guestWrite
		if json.Unmarshal(data, &write) != nil || write.ID != entry.Name() || write.Before == "" || write.Tree != "" && !runner.ValidID(write.Tree) || !filepath.IsAbs(write.Root) {
			return errors.New("invalid guest recovery record")
		}
		tc := &tenant.Context{UserID: write.Scope.User, RuntimeRoot: dir}
		if write.Remote != "" {
			if !runner.ValidMemory(write.MemoryMiB) {
				return errors.New("invalid guest recovery memory")
			}
			if pool, ok := r.transport.(interface{ RecoverGuestBudget(int) func() }); ok {
				write.release = pool.RecoverGuestBudget(write.MemoryMiB)
			}
		}
		unlock, err := r.workspace.ReserveWrites(r.closeCtx, write.Root)
		if err != nil {
			return err
		}
		r.retryWrite(tc, &write, unlock)
	}
	return nil
}
