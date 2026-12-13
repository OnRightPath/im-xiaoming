package workbench_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/privacy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/store"
)

type stubSystemRuntime struct {
	mu          sync.RWMutex
	fuseNER     bool
	authPolicy  string
	idleTTL     time.Duration
	evictCalled int
}

func (r *stubSystemRuntime) PrivacyFUSENER() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.fuseNER
}

func (r *stubSystemRuntime) SetPrivacyFUSENER(enabled bool) {
	r.mu.Lock()
	r.fuseNER = enabled
	r.mu.Unlock()
}

func (r *stubSystemRuntime) NonAdminAuthPolicy() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.authPolicy
}

func (r *stubSystemRuntime) SetNonAdminAuthPolicy(p string) {
	r.mu.Lock()
	r.authPolicy = p
	r.mu.Unlock()
}

func (r *stubSystemRuntime) IdleTTL() time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.idleTTL
}

func (r *stubSystemRuntime) SetIdleTTL(ttl time.Duration) {
	r.mu.Lock()
	r.idleTTL = ttl
	r.mu.Unlock()
}

func (r *stubSystemRuntime) EvictIdleNow() int {
	r.mu.Lock()
	r.evictCalled++
	r.mu.Unlock()
	return 0
}

func (r *stubSystemRuntime) PoolStats() (int, int) { return 0, 0 }

func TestAdminSystemUpdate_ValidatesAllAndRollsBackAtomically(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	j := journal.NewEngine(dir)
	defer j.Close()
	p := projection.NewEngine(j)
	defer p.Close()
	gate := policy.NewGate(p)
	sb := sandbox.NewEngine(sandbox.ModeDisabled, true)
	ws := workspace.NewManager(gate, sb)
	rt := actor.NewRuntime(j, p, ws, gate, ctrl, &spyTransport{})
	defer rt.Close()

	cfg := config.Default()
	cfg.DataDir = dir
	cfg.ACPIdleTTL = 10 * time.Minute
	cfg.ThreadAutoArchiveDays = 15
	cfg.NonAdminAuthPolicy = "isolated"

	guard := privacy.NewGuard(privacy.Config{
		Enabled:    true,
		FailClosed: false,
	})
	defer guard.Close()

	sysRT := &stubSystemRuntime{
		authPolicy: "isolated",
		idleTTL:    10 * time.Minute,
	}

	svc := workbench.NewService(cfg, ctrl, j, p, ws, gate, rt, nil)
	svc.SetPrivacyGuard(guard)
	svc.SetSystemController(sysRT, nil, sb)

	adminTC := &tenant.Context{UserID: 1, Username: "admin", Role: tenant.RoleAdmin, WorkspaceRoot: dir}

	// 1. Mixed valid/invalid payload must reject before touching SQLite or live runtime.
	_, err = svc.Dispatch(context.Background(), adminTC, "admin.system.update", json.RawMessage(`{
		"privacyFailClosed": true,
		"privacyFUSENER": true,
		"acpIdleMinutes": 0
	}`))
	require.ErrorIs(t, err, policy.ErrInvalidInput)
	require.False(t, guard.FailClosed(), "invalid batch must not mutate live privacyFailClosed")
	require.False(t, sysRT.PrivacyFUSENER(), "invalid batch must not mutate live privacyFUSENER")
	saved, err := ctrl.ListSystemSettings()
	require.NoError(t, err)
	require.Empty(t, saved, "invalid batch must not persist partial settings")

	// 2. DB failure mid-transaction must roll back all keys and skip runtime mutations.
	rawDB, err := sql.Open("sqlite", filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer rawDB.Close()
	_, err = rawDB.Exec(`CREATE TRIGGER block_second_setting BEFORE INSERT ON system_settings
		WHEN NEW.key = 'privacy_fail_closed'
		BEGIN SELECT RAISE(ABORT, 'second setting write failed'); END`)
	require.NoError(t, err)

	_, err = svc.Dispatch(context.Background(), adminTC, "admin.system.update", json.RawMessage(`{
		"acpIdleMinutes": 30,
		"privacyFailClosed": true,
		"threadAutoArchiveDays": 7
	}`))
	require.ErrorContains(t, err, "second setting write failed")

	saved, err = ctrl.ListSystemSettings()
	require.NoError(t, err)
	require.Empty(t, saved, "transactional failure must roll back earlier keys in batch")
	require.Equal(t, 10*time.Minute, sysRT.IdleTTL())
	require.Equal(t, 15, svc.ThreadAutoArchiveDays())
	require.False(t, guard.FailClosed())

	// 3. Once DB trigger is removed, batch commits and updates all runtime values together.
	_, err = rawDB.Exec(`DROP TRIGGER block_second_setting`)
	require.NoError(t, err)

	_, err = svc.Dispatch(context.Background(), adminTC, "admin.system.update", json.RawMessage(`{
		"acpIdleMinutes": 30,
		"privacyFailClosed": true,
		"threadAutoArchiveDays": 7
	}`))
	require.NoError(t, err)
	require.Equal(t, 30*time.Minute, sysRT.IdleTTL())
	require.Equal(t, 7, svc.ThreadAutoArchiveDays())
	require.True(t, guard.FailClosed())
}
