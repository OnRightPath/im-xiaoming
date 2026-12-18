package search

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
)

func lexicalFixture(test testing.TB, batch []journal.BatchEvent) (*Index, *journal.Engine) {
	test.Helper()
	root := test.TempDir()
	log := journal.NewEngine(root)
	test.Cleanup(func() { log.Close() })
	proj := projection.NewEngine(log)
	test.Cleanup(proj.Close)
	_, err := log.AppendBatchForUser(1, batch)
	require.NoError(test, err)
	state, err := proj.StateFor(1)
	require.NoError(test, err)
	index, err := Open(test.Context(), root, 1, state)
	require.NoError(test, err)
	test.Cleanup(index.Close)
	return index, log
}

func TestLexicalThreadsReturnsFirstValidMatchInScope(t *testing.T) {
	var batch []journal.BatchEvent
	for _, thread := range []string{"a", "b", "c", "d"} {
		batch = append(batch, journal.BatchEvent{Kind: journal.EventThreadCreated, ThreadID: thread, Payload: projection.ThreadView{ID: thread}})
		for index, content := range []string{"no", "示例 Docker", "示例 other"} {
			batch = append(batch, journal.BatchEvent{Kind: journal.EventTurnUserMessage, ThreadID: thread, TurnID: fmt.Sprint(thread, index), Payload: projection.UserMessage{Content: content}})
		}
	}
	index, log := lexicalFixture(t, batch)
	_, err := log.AppendForUser(1, journal.EventThreadDeleted, "", "b", "", "", struct{}{})
	require.NoError(t, err)
	inScope := func(thread string) bool { return thread != "a" }
	hits, err := index.LexicalThreads(t.Context(), "示例", inScope, 100)
	require.NoError(t, err)
	require.Len(t, hits, 2)
	require.Equal(t, "c1", hits[0].Turn)
	require.Equal(t, "d1", hits[1].Turn)
	hits, err = index.LexicalThreads(t.Context(), "示例 dockER", inScope, 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "c1", hits[0].Turn)
	require.Equal(t, "示例 Docker", hits[0].Snippet)
}

func TestSnippetKeepsUnicodeBoundaries(t *testing.T) {
	text := strings.Repeat("前", 5000) + "🎨\n  例" + strings.Repeat("后", 5000)
	require.Equal(t, strings.Repeat("前", 32)+"🎨 例"+strings.Repeat("后", 103), snippet(text, 5000))
	require.Equal(t, "文 A", snippet(" 文\t A", 0))
}

func BenchmarkRepeatedThreadSearch(bench *testing.B) {
	batch := []journal.BatchEvent{{Kind: journal.EventThreadCreated, ThreadID: "th", Payload: projection.ThreadView{ID: "th"}}}
	answer := journal.TextDelta{Text: "示例内容" + strings.Repeat("a", 8180)}
	for index := range 1000 {
		id := fmt.Sprint(index)
		batch = append(batch,
			journal.BatchEvent{Kind: journal.EventTurnUserMessage, ThreadID: "th", TurnID: "u" + id, Payload: projection.UserMessage{Content: "question " + id}},
			journal.BatchEvent{Kind: journal.EventTurnStarted, ThreadID: "th", TurnID: "a" + id, ActorID: "a1", Payload: struct{}{}},
			journal.BatchEvent{Kind: journal.EventTurnTextDelta, ThreadID: "th", TurnID: "a" + id, Payload: answer},
			journal.BatchEvent{Kind: journal.EventTurnCompleted, ThreadID: "th", TurnID: "a" + id, Payload: map[string]string{"status": "done"}},
		)
	}
	index, _ := lexicalFixture(bench, batch)
	for _, mode := range []string{"all", "threads"} {
		bench.Run(mode, func(bench *testing.B) {
			ctx := bench.Context()
			bench.ReportAllocs()
			for bench.Loop() {
				var hits []Hit
				var err error
				if mode == "all" {
					hits, err = index.Lexical(ctx, "示例")
				} else {
					hits, err = index.LexicalThreads(ctx, "示例", nil, 100)
				}
				if err != nil || len(hits) == 0 {
					bench.Fatal("missing search results", err)
				}
			}
		})
	}
}
