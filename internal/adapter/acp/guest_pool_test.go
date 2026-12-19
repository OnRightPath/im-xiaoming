package acp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/pkg/runner"
)

func TestGuestMemoryPauseAndRecovery(test *testing.T) {
	var gate memoryGate
	start := time.Now()
	healthy := memorySample{available: 2048}
	require.True(test, gate.ready(start, healthy))
	require.False(test, gate.ready(start, memorySample{available: 1023}))
	require.False(test, gate.ready(start, memorySample{available: 1500}))
	require.False(test, gate.ready(start, healthy))
	require.False(test, gate.ready(start.Add(29*time.Second), healthy))
	healthy.swapped++
	require.False(test, gate.ready(start.Add(30*time.Second), healthy))
	require.False(test, gate.ready(start.Add(32*time.Second), healthy))
	require.True(test, gate.ready(start.Add(62*time.Second), healthy))
	require.False(test, gate.ready(start.Add(63*time.Second), memorySample{available: 2048, pressure: 1}))
}

func TestGuestPoolBudget(test *testing.T) {
	var pool guestPool
	for _, mib := range []int{runner.LightMiB, 1024, runner.BudgetMiB} {
		var releases []func()
		for count := 0; count < runner.BudgetMiB/mib; count++ {
			release, err := pool.acquire(test.Context(), mib, false)
			require.NoError(test, err)
			releases = append(releases, release)
		}
		require.Equal(test, runner.BudgetMiB, pool.used)
		ctx, cancel := context.WithCancel(test.Context())
		cancel()
		_, err := pool.acquire(ctx, runner.LightMiB, false)
		require.ErrorIs(test, err, context.Canceled)
		require.Empty(test, pool.waiting)
		for _, release := range releases {
			release()
			release()
		}
		require.Zero(test, pool.used)
		require.Zero(test, pool.active)
	}
}

func TestGuestPoolPriority(test *testing.T) {
	var pool guestPool
	release, err := pool.acquire(test.Context(), runner.BudgetMiB, false)
	require.NoError(test, err)
	order := make(chan bool, 2)
	next := make(chan struct{})
	wait := func(background bool) {
		free, err := pool.acquire(test.Context(), runner.BudgetMiB, background)
		if err != nil {
			return
		}
		order <- background
		select {
		case <-next:
		case <-test.Context().Done():
		}
		free()
	}
	for index, background := range []bool{true, false} {
		go wait(background)
		require.Eventually(test, func() bool {
			pool.mu.Lock()
			defer pool.mu.Unlock()
			return len(pool.waiting) == index+1
		}, time.Second, time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(test.Context(), time.Second)
	defer cancel()
	free, err := pool.acquire(ctx, 0, false)
	require.NoError(test, err)
	free()
	release()
	require.False(test, <-order)
	close(next)
	require.True(test, <-order)
}
