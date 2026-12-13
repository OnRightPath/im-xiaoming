package workbench

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestArchiveHotUpdateCannotRestartClosedSweeper(t *testing.T) {
	s := &Service{}
	s.StartAutoArchive(time.Hour)
	defer s.CloseAutoArchive()
	s.SetThreadAutoArchiveDays(2)
	require.NotNil(t, s.archiveStop)
	done := s.archiveDone
	s.CloseAutoArchive()
	s.SetThreadAutoArchiveDays(1)
	require.Nil(t, s.archiveStop)
	select {
	case <-done:
	default:
		t.Fatal("old sweeper still running")
	}
	s.StartAutoArchive(time.Hour)
	require.NotNil(t, s.archiveStop)
	require.NotEqual(t, done, s.archiveDone)
}
