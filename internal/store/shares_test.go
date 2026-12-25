package store

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestControlStore_SharesAndSummariesLifecycle(t *testing.T) {
	dir := t.TempDir()
	cs, err := NewControlStore(dir)
	require.NoError(t, err)
	defer cs.Close()

	alice := &UserRecord{Username: "alice", PasswordHash: "x", DisplayName: "Alice", Role: "admin"}
	bob := &UserRecord{Username: "bob", PasswordHash: "x", DisplayName: "Bob", Role: "user"}
	carol := &UserRecord{Username: "carol", PasswordHash: "x", DisplayName: "Carol", Role: "user", Disabled: true}
	require.NoError(t, cs.CreateUser(alice))
	require.NoError(t, cs.CreateUser(bob))
	require.NoError(t, cs.CreateUser(carol))

	// ListActiveUsers excludes disabled users.
	active, err := cs.ListActiveUsers()
	require.NoError(t, err)
	require.Len(t, active, 2)
	require.Equal(t, "alice", active[0].Username)
	require.Equal(t, "bob", active[1].Username)

	// Self-share rejected by validation / CHECK constraint.
	_, _, err = cs.UpsertThreadShare(alice.ID, "th-1", alice.ID, SharePermissionView)
	require.Error(t, err)
	_, _, err = cs.UpsertWorkspaceShare(alice.ID, "ws-1", alice.ID, SharePermissionView, false, 10)
	require.Error(t, err)

	// Thread share upsert & update.
	created, tsRec, err := cs.UpsertThreadShare(alice.ID, "th-1", bob.ID, SharePermissionView)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, SharePermissionView, tsRec.Permission)

	created, tsRec, err = cs.UpsertThreadShare(alice.ID, "th-1", bob.ID, SharePermissionCollaborate)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, SharePermissionCollaborate, tsRec.Permission)

	// Workspace share preserves shared_since_seq on ON CONFLICT DO UPDATE.
	wsCreated, wsRec, err := cs.UpsertWorkspaceShare(alice.ID, "ws-proj", bob.ID, SharePermissionView, false, 42)
	require.NoError(t, err)
	require.True(t, wsCreated)
	require.Equal(t, uint64(42), wsRec.SharedSinceSeq)
	require.False(t, wsRec.IncludeExistingThreads)

	wsCreated, wsRec, err = cs.UpsertWorkspaceShare(alice.ID, "ws-proj", bob.ID, SharePermissionCollaborate, true, 999)
	require.NoError(t, err)
	require.False(t, wsCreated)
	require.Equal(t, SharePermissionCollaborate, wsRec.Permission)
	require.True(t, wsRec.IncludeExistingThreads)
	require.Equal(t, uint64(42), wsRec.SharedSinceSeq, "shared_since_seq must be preserved across updates")

	// Share summaries: generating -> commit -> stale-write guard -> user edit locks out async overwrite -> force regenerate.
	shouldGen, sumRec, err := cs.BeginShareSummaryGeneration(alice.ID, ShareTargetThread, "th-1", 10, false)
	require.NoError(t, err)
	require.True(t, shouldGen)
	require.Equal(t, ShareSummaryStatusGenerating, sumRec.Status)

	// Already generating -> does not trigger duplicate generation when force=false.
	shouldGen2, _, err := cs.BeginShareSummaryGeneration(alice.ID, ShareTargetThread, "th-1", 11, false)
	require.NoError(t, err)
	require.False(t, shouldGen2)

	// Commit with matching seq succeeds.
	committed, sumRec, err := cs.CommitGeneratedShareSummary(alice.ID, ShareTargetThread, "th-1", 10, ShareSummaryStatusReady, "AI 摘要", []string{"要点 A", "要点 B"})
	require.NoError(t, err)
	require.True(t, committed)
	require.Equal(t, "AI 摘要", sumRec.Summary)
	require.Equal(t, []string{"要点 A", "要点 B"}, sumRec.Highlights)
	require.False(t, sumRec.EditedByUser)

	// Owner manual edit sets edited_by_user = true.
	editedRec, err := cs.UpdateShareSummaryByUser(alice.ID, ShareTargetThread, "th-1", 12, "人工精修摘要", []string{"手工要点"})
	require.NoError(t, err)
	require.True(t, editedRec.EditedByUser)
	require.Equal(t, "人工精修摘要", editedRec.Summary)

	// Async commit after user edit is aborted by stale-write guard.
	committed, _, err = cs.CommitGeneratedShareSummary(alice.ID, ShareTargetThread, "th-1", 20, ShareSummaryStatusReady, "覆盖尝试", []string{})
	require.NoError(t, err)
	require.False(t, committed)
	gotSum, err := cs.GetShareSummary(alice.ID, ShareTargetThread, "th-1")
	require.NoError(t, err)
	require.Equal(t, "人工精修摘要", gotSum.Summary)

	// Force regenerate resets edited_by_user = 0 and bumps source_seq to 25.
	shouldGen3, sumRec, err := cs.BeginShareSummaryGeneration(alice.ID, ShareTargetThread, "th-1", 25, true)
	require.NoError(t, err)
	require.True(t, shouldGen3)
	require.False(t, sumRec.EditedByUser)
	require.Equal(t, uint64(25), sumRec.SourceSeq)

	// Older seq=20 write is rejected by stale-write guard.
	committed, _, err = cs.CommitGeneratedShareSummary(alice.ID, ShareTargetThread, "th-1", 20, ShareSummaryStatusReady, "陈旧写入", []string{})
	require.NoError(t, err)
	require.False(t, committed)

	// Current seq=25 write commits cleanly.
	committed, sumRec, err = cs.CommitGeneratedShareSummary(alice.ID, ShareTargetThread, "th-1", 25, ShareSummaryStatusReady, "最新生成摘要", []string{"最新要点"})
	require.NoError(t, err)
	require.True(t, committed)
	require.Equal(t, "最新生成摘要", sumRec.Summary)

	// FK cascade: deleting bob removes all thread_shares and workspace_shares targeting bob.
	require.NoError(t, cs.DeleteMember(bob.ID))
	thShares, err := cs.ListAllThreadShares()
	require.NoError(t, err)
	require.Empty(t, thShares)
	wsShares, err := cs.ListAllWorkspaceShares()
	require.NoError(t, err)
	require.Empty(t, wsShares)
}
