package acp

import (
	"context"
	"slices"
	"sync"

	"im-xiaoming/internal/pkg/runner"
)

type guestSlot struct {
	memory     int
	background bool
	ready      chan struct{}
}

type guestPool struct {
	mu       sync.Mutex
	pressure memoryGate
	waiting  []*guestSlot
	active   int
	used     int
}

func (pool *guestPool) recoverSlot(memory int) func() {
	pool.mu.Lock()
	pool.active++
	pool.used += memory
	pool.mu.Unlock()
	return pool.release(&guestSlot{memory: memory})
}

func (pool *guestPool) admit() {
	for pool.active < 4 && len(pool.waiting) > 0 {
		index := 0
		if pool.used+pool.waiting[0].memory > runner.BudgetMiB {
			index = slices.IndexFunc(pool.waiting, func(slot *guestSlot) bool { return slot.memory == 0 })
			if index < 0 {
				return
			}
		}
		next := pool.waiting[index]
		pool.waiting = slices.Delete(pool.waiting, index, index+1)
		pool.active++
		pool.used += next.memory
		close(next.ready)
	}
}

func (pool *guestPool) acquire(ctx context.Context, memory int, background bool) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slot := &guestSlot{memory: memory, background: background, ready: make(chan struct{})}
	pool.mu.Lock()
	index := len(pool.waiting)
	if !background {
		for index > 0 && pool.waiting[index-1].background {
			index--
		}
	}
	pool.waiting = slices.Insert(pool.waiting, index, slot)
	pool.admit()
	pool.mu.Unlock()
	release := pool.release(slot)
	select {
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-slot.ready:
		return release, nil
	}
}

func (pool *guestPool) release(slot *guestSlot) func() {
	return sync.OnceFunc(func() {
		pool.mu.Lock()
		if index := slices.Index(pool.waiting, slot); index >= 0 {
			pool.waiting = slices.Delete(pool.waiting, index, index+1)
		} else {
			pool.active--
			pool.used -= slot.memory
		}
		pool.admit()
		pool.mu.Unlock()
	})
}
