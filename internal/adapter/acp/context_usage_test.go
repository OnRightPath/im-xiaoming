package acp

import (
	"context"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/kernel/actor"
)

func TestUsageUpdatesReportChangedReadingsOnly(t *testing.T) {
	var events []actor.StreamEvent
	turn := &turnTrack{req: actor.RunRequest{OnEvent: func(event actor.StreamEvent) {
		events = append(events, event)
	}}}
	client := connClient{acpSessionID: "s", turn: turn}
	for _, usage := range []sdk.SessionUsageUpdate{{Size: 100}, {Size: 100}, {Size: 100, Used: 48}, {}} {
		err := client.SessionUpdate(context.Background(), sdk.SessionNotification{SessionId: "s", Update: sdk.SessionUpdate{UsageUpdate: &usage}})
		require.NoError(t, err)
	}
	require.Len(t, events, 2)
	require.Equal(t, "context", events[0].Type)
	require.Equal(t, map[string]int64{"contextSize": 100, "contextUsed": 48}, events[1].Data)
	require.EqualValues(t, 48, turn.snapshot().ContextUsed)
}
