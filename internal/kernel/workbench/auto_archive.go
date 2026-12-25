package workbench

import (
	"log/slog"
	"time"

	"im-xiaoming/internal/kernel/journal"
)

const (
	DefaultThreadAutoArchiveInterval = time.Hour
)

// ThreadAutoArchiveDays returns the configured inactivity threshold in days (0 disables auto-archive).
func (s *Service) ThreadAutoArchiveDays() int {
	if s == nil {
		return 0
	}
	days := int(s.autoArchiveDays.Load())
	if days <= 0 {
		return 0
	}
	return days
}

// SetThreadAutoArchiveDays hot-updates the inactivity auto-archive threshold in days (0 disables).
func (s *Service) SetThreadAutoArchiveDays(days int) {
	if s == nil {
		return
	}
	if days < 0 {
		days = 0
	}
	s.autoArchiveDays.Store(int32(days))
	if days > 0 {
		s.archiveMu.Lock()
		if s.archiveStarted {
			s.startAutoArchiveLocked(s.archiveInterval)
		}
		s.archiveMu.Unlock()
	}
}

// ThreadAutoArchiveTTL returns the inactivity duration after which active threads are auto-archived.
func (s *Service) ThreadAutoArchiveTTL() time.Duration {
	days := s.ThreadAutoArchiveDays()
	if days <= 0 {
		return 0
	}
	return time.Duration(days) * 24 * time.Hour
}

// AutoArchiveStaleThreadsForUser archives any non-archived, non-running threads for userID
// whose last activity timestamp is at or older than the configured TTL (default 15 days).
// It preserves each thread's original UpdatedAt timestamp so archived lists display true last activity.
func (s *Service) AutoArchiveStaleThreadsForUser(userID int64, now time.Time) (int, error) {
	ttl := s.ThreadAutoArchiveTTL()
	if ttl <= 0 || userID <= 0 {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	st, err := s.proj.StateFor(userID)
	if err != nil {
		return 0, err
	}
	cutoff := now.Add(-ttl)
	stale := st.FindStaleThreads(cutoff)
	if len(stale) == 0 {
		return 0, nil
	}

	archived := 0
	for _, ref := range stale {
		didArchive := false
		archiveOne := func() error {
			curSt, stErr := s.proj.StateFor(userID)
			if stErr != nil {
				return stErr
			}
			cur, ok := curSt.GetThread(ref.ID)
			if !ok || cur.Archived || cur.Running || len(cur.Queue) > 0 {
				return nil
			}
			if s.actor != nil && s.actor.IsThreadActive(userID, ref.ID) {
				return nil
			}
			lastActive := cur.UpdatedAt
			if lastActive.IsZero() {
				lastActive = cur.CreatedAt
			}
			if lastActive.IsZero() || lastActive.After(cutoff) {
				return nil
			}
			_, err := s.journal.AppendBatchForUser(userID, []journal.BatchEvent{{
				Kind:        journal.EventThreadUpdated,
				WorkspaceID: cur.WorkspaceID,
				ThreadID:    cur.ID,
				ActorID:     "system",
				Payload: map[string]any{
					"archived":          true,
					"autoArchived":      true,
					"preserveUpdatedAt": true,
				},
				Timestamp: now,
			}})
			if err != nil {
				return err
			}
			didArchive = true
			return nil
		}
		var lockErr error
		if s.actor != nil {
			lockErr = s.actor.WithThreadLock(userID, ref.ID, archiveOne)
		} else {
			lockErr = archiveOne()
		}
		if lockErr != nil {
			return archived, lockErr
		}
		if didArchive {
			archived++
		}
	}
	return archived, nil
}

// AutoArchiveSweepAll scans every tenant user and auto-archives stale threads.
func (s *Service) AutoArchiveSweepAll(now time.Time) int {
	if s.ThreadAutoArchiveTTL() <= 0 || s.control == nil {
		return 0
	}
	users, err := s.control.ListUsers()
	if err != nil {
		slog.Warn("auto-archive sweep failed to list users", "err", err)
		return 0
	}
	total := 0
	for _, u := range users {
		if u == nil {
			continue
		}
		n, err := s.AutoArchiveStaleThreadsForUser(u.ID, now)
		if err != nil {
			slog.Warn("auto-archive sweep failed for user", "userId", u.ID, "err", err)
			continue
		}
		total += n
	}
	if total > 0 {
		slog.Info("auto-archived stale threads", "count", total, "days", s.ThreadAutoArchiveDays())
	}
	return total
}

// StartAutoArchive starts the periodic background sweeper (with an immediate initial pass).
func (s *Service) StartAutoArchive(interval time.Duration) {
	if interval <= 0 {
		interval = DefaultThreadAutoArchiveInterval
	}
	s.archiveMu.Lock()
	s.archiveStarted = true
	s.archiveInterval = interval
	s.startAutoArchiveLocked(interval)
	s.archiveMu.Unlock()
}

func (s *Service) startAutoArchiveLocked(interval time.Duration) {
	if s.ThreadAutoArchiveTTL() <= 0 || s.archiveStop != nil {
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	s.archiveStop = stopCh
	s.archiveDone = doneCh

	go func() {
		defer close(doneCh)
		s.AutoArchiveSweepAll(time.Now().UTC())
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case now := <-ticker.C:
				s.AutoArchiveSweepAll(now.UTC())
			}
		}
	}()
}

// CloseAutoArchive stops the background auto-archive sweeper and async share-summary workers.
func (s *Service) CloseAutoArchive() {
	s.archiveMu.Lock()
	s.archiveStarted = false
	stopCh := s.archiveStop
	doneCh := s.archiveDone
	s.archiveStop = nil
	// Concurrent closers wait for the same worker. Only an explicit Start
	// may replace its done channel after shutdown.
	s.archiveMu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}

	s.summaryMu.Lock()
	var sumStop chan struct{}
	if !s.summaryStopped {
		s.summaryStopped = true
		sumStop = s.summaryStop
	}
	s.summaryMu.Unlock()
	if sumStop != nil {
		close(sumStop)
	}
	s.summaryWG.Wait()
}
