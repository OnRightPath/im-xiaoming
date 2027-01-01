package actor

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
)

func TestSharedUsageRecovery(t *testing.T) {
	root := t.TempDir()
	j := journal.NewEngine(root)
	_, err := j.LatestSeq(2)
	require.NoError(t, err)
	db, err := sql.Open("sqlite", filepath.Join(root, "tenants", "u2", "journal.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec("CREATE TRIGGER fail_test_usage BEFORE INSERT ON events WHEN NEW.kind='usage.recorded' BEGIN SELECT RAISE(ABORT,'test only'); END")
	require.NoError(t, err)
	log := turnJournal{engine: j, userID: 1, billingUserID: 2, threadID: "th", turnID: "turn", actorID: "a"}
	usage := projection.UsageEntry{InputTokens: 7, OutputTokens: 3, ActorID: "a", ThreadID: "th"}
	require.NoError(t, log.complete("done", usage, 0, 0, nil))
	owner, err := j.Replay(1, 0, 10)
	require.NoError(t, err)
	require.Len(t, owner, 1)
	require.Equal(t, journal.EventTurnCompleted, owner[0].Kind)
	log.userID = 2
	require.ErrorContains(t, log.complete("done", usage, 0, 0, nil), "test only")
	_, err = db.Exec("DROP TRIGGER fail_test_usage")
	require.NoError(t, err)
	j.Close()
	j = journal.NewEngine(root)
	defer j.Close()
	seq, err := j.LatestSeq(2)
	require.NoError(t, err)
	require.Zero(t, seq)

	require.NoError(t, j.RecoverUsage(1))
	require.NoError(t, j.RecoverUsage(1))
	events, err := j.Replay(2, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, journal.EventUsageRecorded, events[0].Kind)
	require.Equal(t, "turn", events[0].TurnID)
	require.True(t, owner[0].Timestamp.Equal(events[0].Timestamp))
	require.Contains(t, string(events[0].Payload), `"inputTokens":7`)
}

func TestSharedUsageAckRetry(t *testing.T) {
	root := t.TempDir()
	j := journal.NewEngine(root)
	defer j.Close()
	_, err := j.LatestSeq(1)
	require.NoError(t, err)
	db, err := sql.Open("sqlite", filepath.Join(root, "tenants", "u1", "journal.db"))
	require.NoError(t, err)
	defer db.Close()
	log := turnJournal{engine: j, userID: 1, billingUserID: 2, threadID: "th", turnID: "turn", actorID: "a"}
	_, err = db.Exec(`CREATE TRIGGER stop_insert BEFORE INSERT ON usage_outbox BEGIN SELECT RAISE(ABORT,'outbox failed'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, log.complete("done", projection.UsageEntry{}, 0, 0, nil), "outbox failed")
	seq, err := j.LatestSeq(1)
	require.NoError(t, err)
	require.Zero(t, seq)
	_, err = db.Exec(`DROP TRIGGER stop_insert; CREATE TRIGGER stop_ack BEFORE DELETE ON usage_outbox BEGIN SELECT RAISE(ABORT,'ack failed'); END`)
	require.NoError(t, err)
	require.NoError(t, log.complete("done", projection.UsageEntry{}, 0, 0, nil))
	_, err = db.Exec("DROP TRIGGER stop_ack")
	require.NoError(t, err)
	j.RetryPendingUsage()
	var count int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM usage_outbox").Scan(&count))
	require.Zero(t, count)
	events, err := j.Replay(2, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
}
