package journal

import (
	"sync"
	"sync/atomic"
)

// Subscription receives live strictly-ordered events appended to a tenant's Journal.
// If a consumer cannot keep up, Overflowed() becomes true and Done is closed so
// transport can explicitly signal resync instead of silently dropping events.
type Subscription struct {
	ID         uint64
	UserID     int64
	Ch         chan Event
	Done       chan struct{}
	closeOnce  sync.Once
	overflowed atomic.Bool
}

func (s *Subscription) markOverflow() {
	s.overflowed.Store(true)
	s.closeOnce.Do(func() { close(s.Done) })
}

func (s *Subscription) Close() {
	s.closeOnce.Do(func() { close(s.Done) })
}

func (s *Subscription) Overflowed() bool {
	return s.overflowed.Load()
}

// Subscribe atomically registers a live subscription under the tenant write lock and returns
// the exact snapshotSeq boundary. Every event with seq > snapshotSeq is guaranteed to arrive
// on sub.Ch in order, while afterSeq < seq <= snapshotSeq can be replayed via ReplayRange.
func (e *Engine) Subscribe(userID int64, bufSize int) (*Subscription, uint64, error) {
	tl, err := e.acquireLog(userID)
	if err != nil {
		return nil, 0, err
	}
	defer e.releaseLog(tl)

	if bufSize <= 0 {
		bufSize = 512
	}
	sub := &Subscription{
		ID:     e.nextSubID.Add(1),
		UserID: userID,
		Ch:     make(chan Event, bufSize),
		Done:   make(chan struct{}),
	}

	tl.wmu.Lock()
	snapshotSeq, err := latestSeqLocked(tl.db)
	if err != nil {
		tl.wmu.Unlock()
		return nil, 0, err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		tl.wmu.Unlock()
		return nil, 0, ErrJournalClosed
	}
	if e.subs[userID] == nil {
		e.subs[userID] = make(map[uint64]*Subscription)
	}
	e.subs[userID][sub.ID] = sub
	e.mu.Unlock()
	tl.wmu.Unlock()

	return sub, snapshotSeq, nil
}

func (e *Engine) Unsubscribe(sub *Subscription) {
	if sub == nil {
		return
	}
	sub.Close()
	e.mu.Lock()
	if bucket := e.subs[sub.UserID]; bucket != nil {
		delete(bucket, sub.ID)
		if len(bucket) == 0 {
			delete(e.subs, sub.UserID)
		}
	}
	e.mu.Unlock()
}
