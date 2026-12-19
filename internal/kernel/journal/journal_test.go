package journal_test

import (
	"compress/gzip"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
)

func TestJournal_StrictMonotonicOrderUnderConcurrency(t *testing.T) {
	eng := journal.NewEngine(t.TempDir())
	defer eng.Close()

	var mu sync.Mutex
	var seen []uint64
	eng.OnAppend(func(_ int64, ev journal.Event) {
		mu.Lock()
		seen = append(seen, ev.Seq)
		mu.Unlock()
	})

	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				_, err := eng.AppendForUser(1, journal.EventTurnTextDelta, "ws", "th", "turn", "a", map[string]string{
					"text": fmt.Sprintf("%d-%d", id, i),
				})
				require.NoError(t, err)
			}
		}(w)
	}
	wg.Wait()

	require.Len(t, seen, workers*perWorker)
	for i := 1; i < len(seen); i++ {
		require.Equal(t, seen[i-1]+1, seen[i], "listener must observe strictly monotonic seq without reordering")
	}
}

func TestAppendAtSeqRejectsStaleForkWithoutPublishing(t *testing.T) {
	eng := journal.NewEngine(t.TempDir())
	defer eng.Close()
	sub, seq, err := eng.Subscribe(1, 2)
	require.NoError(t, err)
	defer eng.Unsubscribe(sub)

	deleted, err := eng.AppendForUser(1, journal.EventTurnDeleted, "ws", "src", "a", "u", nil)
	require.NoError(t, err)
	item := journal.BatchEvent{Kind: journal.EventThreadForked, ThreadID: "fork"}
	_, err = eng.AppendAtSeq(1, seq, item)
	require.ErrorIs(t, err, journal.ErrSequenceChanged)
	fork, err := eng.AppendAtSeq(1, deleted.Seq, item)
	require.NoError(t, err)
	require.Equal(t, deleted.Seq+1, fork.Seq)
	require.False(t, sub.Overflowed())
	require.Len(t, sub.Ch, 2)
	require.Equal(t, deleted, <-sub.Ch)
	require.Equal(t, fork, <-sub.Ch)
}

func TestJournal_SlowConsumerMarksOverflowInsteadOfSilentDrop(t *testing.T) {
	eng := journal.NewEngine(t.TempDir())
	defer eng.Close()

	sub, snapSeq, err := eng.Subscribe(1, 2)
	require.NoError(t, err)
	require.Equal(t, uint64(0), snapSeq)
	defer eng.Unsubscribe(sub)

	for i := 0; i < 5; i++ {
		_, err := eng.AppendForUser(1, journal.EventTurnTextDelta, "ws", "th", "t", "a", map[string]int{"i": i})
		require.NoError(t, err)
	}

	require.True(t, sub.Overflowed(), "slow consumer must trigger explicit overflow")
	select {
	case <-sub.Done:
	default:
		t.Fatal("sub.Done should be closed on overflow")
	}
}

func TestJournal_RangeReplayStreamsAndToolEventsStayAddressable(t *testing.T) {
	dir := t.TempDir()
	eng := journal.NewEngine(dir)
	defer eng.Close()
	for _, item := range []struct {
		kind    journal.EventKind
		turn    string
		payload any
	}{
		{journal.EventTurnStarted, "turn-1", map[string]string{"actorName": "Agent"}},
		{journal.EventTurnToolEvent, "turn-1", map[string]any{"toolCallId": "tool-1", "title": "run", "rawInput": map[string]string{"cmd": "go test"}}},
		{journal.EventTurnToolEvent, "turn-1", map[string]any{"toolCallId": "tool-1", "status": "completed", "rawOutput": "complete output"}},
		{journal.EventTurnToolEvent, "turn-1", map[string]any{"toolCallId": "other", "rawOutput": "unrelated"}},
		{journal.EventTurnCompleted, "turn-1", map[string]string{"status": "done"}},
		{journal.EventTurnToolEvent, "turn-2", map[string]any{"toolCallId": "tool-1", "title": "later turn"}},
	} {
		_, err := eng.AppendForUser(1, item.kind, "ws", "th", item.turn, "agent", item.payload)
		require.NoError(t, err)
	}

	var seqs []uint64
	err := eng.ReplayRangeEach(1, 1, 4, func(ev journal.Event) error {
		seqs = append(seqs, ev.Seq)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []uint64{2, 3, 4}, seqs)

	payloads, err := eng.ToolEvents(1, "th", "turn-1", "tool-1")
	require.NoError(t, err)
	require.Len(t, payloads, 2)
	require.JSONEq(t, `{"toolCallId":"tool-1","title":"run","rawInput":{"cmd":"go test"}}`, string(payloads[0]))
	require.JSONEq(t, `{"toolCallId":"tool-1","status":"completed","rawOutput":"complete output"}`, string(payloads[1]))
	firstInThread, err := eng.ToolEvents(1, "th", "", "tool-1")
	require.NoError(t, err)
	require.Len(t, firstInThread, 2, "a thread-only lookup selects the earliest matching turn")

	db, err := sql.Open("sqlite", filepath.Join(dir, "tenants", "u1", "journal.db"))
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(`EXPLAIN QUERY PLAN SELECT payload_json FROM events WHERE kind = 'turn.tool' AND turn_id = ? AND json_extract(payload_json, '$.toolCallId') = ? ORDER BY seq ASC`, "turn-1", "tool-1")
	require.NoError(t, err)
	defer rows.Close()
	var usesToolIndex bool
	for rows.Next() {
		var id, parent int
		var notUsed int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
		usesToolIndex = usesToolIndex || strings.Contains(detail, "idx_tool_events_turn")
	}
	require.NoError(t, rows.Err())
	require.True(t, usesToolIndex, "turn detail lookup should use the partial tool-event index")

	wrongThread, err := eng.ToolEvents(1, "other-thread", "turn-1", "tool-1")
	require.NoError(t, err)
	require.Empty(t, wrongThread)
}

func TestJournal_CheckpointPersistenceAndVersionCheck(t *testing.T) {
	eng := journal.NewEngine(t.TempDir())
	defer eng.Close()

	require.NoError(t, eng.SaveCheckpoint(7, 2, 42, []byte(`{"lastSeq":42}`)))

	seq, raw, ok, err := eng.LoadCheckpoint(7, 2)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, uint64(42), seq)
	require.Equal(t, `{"lastSeq":42}`, string(raw))

	// Mismatched schema version must be ignored safely.
	_, _, ok, err = eng.LoadCheckpoint(7, 99)
	require.NoError(t, err)
	require.False(t, ok)

	// Older seq must not overwrite newer checkpoint of the same schema version.
	require.NoError(t, eng.SaveCheckpoint(7, 2, 10, []byte(`{"lastSeq":10}`)))
	seq, raw, ok, err = eng.LoadCheckpoint(7, 2)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, uint64(42), seq)
	require.Equal(t, `{"lastSeq":42}`, string(raw))
}

func TestBatchRejectsInvalidPayloadBeforePublishing(t *testing.T) {
	eng := journal.NewEngine(t.TempDir())
	defer eng.Close()
	var published []journal.Event
	eng.OnAppend(func(_ int64, ev journal.Event) { published = append(published, ev) })
	_, err := eng.AppendBatchForUser(1, []journal.BatchEvent{
		{Kind: journal.EventTurnCompleted, Payload: map[string]string{"status": "done"}},
		{Kind: journal.EventUsageRecorded, Payload: make(chan int)},
	})
	require.Error(t, err)
	require.Empty(t, published)
	seq, err := eng.LatestSeq(1)
	require.NoError(t, err)
	require.Zero(t, seq)
}

func TestMessageReceiptSurvivesRestartWithoutRepublishing(t *testing.T) {
	dir := t.TempDir()
	batch := []journal.BatchEvent{
		{Kind: journal.EventTurnQueued, ThreadID: "th", Payload: map[string]string{"id": "q", "content": "queued"}},
		{Kind: journal.EventTurnQueuePrioritized, ThreadID: "th", Payload: map[string]string{"id": "q"}},
	}
	first := journal.NewEngine(dir)
	previous, err := first.AppendMessage(1, "q", batch)
	require.NoError(t, err)
	require.Nil(t, previous)
	first.Close()

	second := journal.NewEngine(dir)
	defer second.Close()
	var published int
	second.OnAppend(func(_ int64, _ journal.Event) { published++ })
	previous, err = second.AppendMessage(1, "q", []journal.BatchEvent{{Kind: journal.EventTurnUserMessage, TurnID: "q"}})
	require.NoError(t, err)
	require.NotNil(t, previous)
	require.Equal(t, journal.EventTurnQueued, previous.Kind)
	require.Equal(t, "th", previous.ThreadID)
	require.Equal(t, 0, published)
	seq, err := second.LatestSeq(1)
	require.NoError(t, err)
	require.EqualValues(t, 2, seq)

	previous, err = second.AppendMessage(2, "q", batch)
	require.NoError(t, err)
	require.Nil(t, previous)
	require.Equal(t, 2, published)
}

func writeRawCheckpointSidecar(t *testing.T, dir string, userID int64, ver uint32, hdrSeq uint64, jsonBody []byte, corruptGzip bool) string {
	t.Helper()
	p := filepath.Join(dir, "tenants", fmt.Sprintf("u%d", userID), "checkpoint.bin")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	f, err := os.Create(p)
	require.NoError(t, err)
	var hdr [16]byte
	copy(hdr[0:4], "CBCP")
	binary.BigEndian.PutUint32(hdr[4:8], ver)
	binary.BigEndian.PutUint64(hdr[8:16], hdrSeq)
	_, err = f.Write(hdr[:])
	require.NoError(t, err)
	if corruptGzip {
		_, err = f.Write([]byte("not-a-valid-gzip-stream"))
		require.NoError(t, err)
	} else {
		gz := gzip.NewWriter(f)
		_, err = gz.Write(jsonBody)
		require.NoError(t, err)
		require.NoError(t, gz.Close())
	}
	require.NoError(t, f.Close())
	return p
}

func TestJournal_CorruptOrMismatchedCheckpointIsQuarantinedAndReplaced(t *testing.T) {
	dir := t.TempDir()
	eng := journal.NewEngine(dir)
	defer eng.Close()

	// 1. Mismatched header seq (110) vs JSON lastSeq (100) must be rejected & quarantined.
	cpPath := writeRawCheckpointSidecar(t, dir, 9, 5, 110, []byte(`{"lastSeq":100}`), false)
	_, _, ok, err := eng.LoadCheckpoint(9, 5)
	require.NoError(t, err)
	require.False(t, ok)
	_, statErr := os.Stat(cpPath)
	require.True(t, os.IsNotExist(statErr), "mismatched sidecar must be quarantined")

	// 2. Corrupt high-seq header must not block SaveCheckpoint with a lower valid seq.
	writeRawCheckpointSidecar(t, dir, 9, 5, 999999, nil, true)
	require.NoError(t, eng.SaveCheckpoint(9, 5, 12, []byte(`{"lastSeq":12}`)))
	seq, raw, ok, err := eng.LoadCheckpoint(9, 5)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, uint64(12), seq)
	require.Equal(t, `{"lastSeq":12}`, string(raw))
}

func TestJournal_QuarantineCheckpointPropagatesAcquireErrorWhenClosed(t *testing.T) {
	dir := t.TempDir()
	eng := journal.NewEngine(dir)
	require.NoError(t, eng.Close())

	err := eng.QuarantineCheckpoint(1)
	require.ErrorIs(t, err, journal.ErrJournalClosed)
}

func TestJournalValidatesAndCopiesRawPayload(t *testing.T) {
	j := journal.NewEngine(t.TempDir())
	defer j.Close()
	appendRaw := func(raw json.RawMessage) (journal.Event, error) {
		return j.AppendForUser(1, journal.EventTurnTextDelta, "ws", "th", "t", "a", raw)
	}
	_, err := appendRaw(json.RawMessage(`{"text":`))
	require.Error(t, err)
	buf := json.RawMessage(`{"text":"ok"}`)
	ev, err := appendRaw(buf)
	require.NoError(t, err)
	require.Equal(t, uint64(1), ev.Seq)
	buf[0] = '!'
	require.JSONEq(t, `{"text":"ok"}`, string(ev.Payload))
}
