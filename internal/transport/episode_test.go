package transport

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"im-xiaoming/internal/kernel/journal"
	"testing"
)

func TestEpisodeIsOnlyAnInvalidationInPublicHistoryAndStream(t *testing.T) {
	ev := journal.Event{Seq: 99, Kind: journal.EventLearnEpisodeChanged, WorkspaceID: "ws", ThreadID: "thread", TurnID: "turn", ActorID: "a", Payload: json.RawMessage(`{"topic":"private","path":"paper.pdf"}`)}
	for _, public := range []journal.Event{publicEvent(ev), slimStreamEvent(ev)} {
		require.Equal(t, journal.Event{Seq: 99, Kind: ev.Kind, WorkspaceID: "ws", Payload: json.RawMessage("{}")}, public)
	}
}
