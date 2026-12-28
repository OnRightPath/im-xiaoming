package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func TestAgentAuthCodexTeamCredentialIsolation(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "team1")
	other := filepath.Join(root, "team2")
	require.NoError(t, os.Mkdir(home, 0o700))
	require.NoError(t, os.Mkdir(other, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(other, "auth.json"), []byte("untouched"), 0o600))
	s := NewAgentAuth(NewAdapter(nil, nil), root, t.TempDir(), nil)
	t.Cleanup(s.Close)
	bin := authFixture(t, "codex")
	tc := &tenant.Context{UserID: 7, Role: tenant.RoleAdmin}
	ag := &store.AgentRecord{ID: "team1", Backend: "codex", AdminOnly: true, Env: map[string]string{"CODEX_PATH": bin, "CODEX_HOME": home}}

	status := s.Status(context.Background(), tc, ag)
	require.Equal(t, "signedOut", status.State)
	require.Len(t, status.Methods, 2)

	start, err := s.Start(tc, ag, "chatgptDeviceCode")
	require.NoError(t, err)
	waiting := waitAuthPhase(t, s, tc, ag, start.ID, "waiting")
	require.Equal(t, "https://auth.openai.com/codex/device", waiting.Interaction.URL)
	require.Equal(t, "ABCD-1234", waiting.Interaction.UserCode)
	_, err = s.Start(tc, ag, "apiKey")
	require.ErrorIs(t, err, ErrAuthBusy)
	otherAdmin := &tenant.Context{UserID: 8, Role: tenant.RoleAdmin}
	_, err = s.ReadFlow(otherAdmin, ag, start.ID)
	require.ErrorIs(t, err, ErrAuthFlow)
	require.NoError(t, s.Cancel(tc, ag, start.ID))
	require.Nil(t, waitAuthPhase(t, s, tc, ag, start.ID, "cancelled").Interaction)

	require.NoError(t, os.WriteFile(filepath.Join(home, "approve-device"), nil, 0o600))
	start, err = s.Start(tc, ag, "chatgptDeviceCode")
	require.NoError(t, err)
	waitAuthPhase(t, s, tc, ag, start.ID, "succeeded")
	require.Equal(t, "connected", s.Status(context.Background(), tc, ag).State)

	start, err = s.Start(tc, ag, "apiKey")
	require.NoError(t, err)
	waiting = waitAuthPhase(t, s, tc, ag, start.ID, "waiting")
	require.ErrorIs(t, s.Respond(tc, ag, start.ID, AuthResponse{InteractionID: "stale", Values: map[string]string{"apiKey": "fixture"}}), ErrAuthInput)
	require.NoError(t, s.Respond(tc, ag, start.ID, AuthResponse{InteractionID: waiting.Interaction.ID, Values: map[string]string{"apiKey": "fixture"}}))
	waitAuthPhase(t, s, tc, ag, start.ID, "succeeded")
	require.Equal(t, "configured", s.Status(context.Background(), tc, ag).State)

	start, err = s.Logout(tc, ag)
	require.NoError(t, err)
	waitAuthPhase(t, s, tc, ag, start.ID, "succeeded")
	require.Equal(t, "signedOut", s.Status(context.Background(), tc, ag).State)
	unchanged, err := os.ReadFile(filepath.Join(other, "auth.json"))
	require.NoError(t, err)
	require.Equal(t, "untouched", string(unchanged))

	ag.Env["CODEX_HOME"] = other
	_, err = s.Start(tc, ag, "apiKey")
	require.ErrorIs(t, err, ErrAuthUnsupported)
}

func TestAgentAuthACPVerifiesBeforeStoringCredentials(t *testing.T) {
	s := NewAgentAuth(NewAdapter(nil, nil), "", t.TempDir(), nil)
	t.Cleanup(s.Close)
	tc := &tenant.Context{UserID: 7, Role: tenant.RoleAdmin}
	ag := &store.AgentRecord{ID: "fixture", Backend: "custom-acp", Command: authFixture(t, "acp")}
	status := s.Status(context.Background(), tc, ag)
	require.Equal(t, "signedOut", status.State)
	require.Equal(t, []AuthMethod{{Kind: "credentials", ID: "fixture-key", Name: "Fixture key"}}, status.Methods)

	for _, tcKey := range []struct{ value, phase string }{{"rejected", "failed"}, {"fixture", "succeeded"}} {
		start, err := s.Start(tc, ag, "fixture-key")
		require.NoError(t, err)
		flow := waitAuthPhase(t, s, tc, ag, start.ID, "waiting")
		require.NoError(t, s.Respond(tc, ag, start.ID, AuthResponse{InteractionID: flow.Interaction.ID, Values: map[string]string{"FIXTURE_API_KEY": tcKey.value}}))
		finished := waitAuthPhase(t, s, tc, ag, start.ID, tcKey.phase)
		require.Nil(t, finished.Interaction)
		require.NotContains(t, finished.Message, tcKey.value)
		if tcKey.phase == "failed" {
			require.Empty(t, s.extraSecrets(tc, ag))
		}
	}
	stat, err := os.Stat(s.credentialsPath(tc, ag))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), stat.Mode().Perm())
	require.Equal(t, "connected", s.Status(context.Background(), tc, ag).State)
	other := &store.AgentRecord{ID: "other", Backend: ag.Backend, Command: ag.Command}
	require.Empty(t, s.extraSecrets(tc, other))
	start, err := s.Logout(tc, ag)
	require.NoError(t, err)
	waitAuthPhase(t, s, tc, ag, start.ID, "succeeded")
	require.Empty(t, s.extraSecrets(tc, ag))
}

func waitAuthPhase(t *testing.T, s *AgentAuth, tc *tenant.Context, ag *store.AgentRecord, id, expected string) AuthFlowState {
	t.Helper()
	var state AuthFlowState
	require.Eventually(t, func() bool {
		state, _ = s.ReadFlow(tc, ag, id)
		return state.Phase == expected
	}, 3*time.Second, 10*time.Millisecond, "waiting for phase %q", expected)
	return state
}

func authFixture(t *testing.T, mode string) string {
	t.Helper()
	// The actual test protocol runs in a child process so cancellation kills
	// real pipes, and the child sees only the environment passed to the CLI.
	script := filepath.Join(t.TempDir(), "fixture")
	command := "#!/bin/sh\nexec '" + os.Args[0] + "' -test.run '^TestAgentAuthFixtureProcess$' -- " + mode + "\n"
	require.NoError(t, os.WriteFile(script, []byte(command), 0o700))
	return script
}

func TestAgentAuthFixtureProcess(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	in := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	authFile := filepath.Join(os.Getenv("CODEX_HOME"), "auth.json")
	const loginID = "b11e7032-4bda-4bd2-8a78-f33dc325c0cd"
	for in.Scan() {
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		response := map[string]any{"id": req.ID}
		if mode == "acp" {
			response["jsonrpc"] = "2.0"
		}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			if mode == "acp" {
				result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}, "authMethods": []any{
					map[string]any{"type": "env_var", "id": "fixture-key", "name": "Fixture key", "vars": []any{
						map[string]any{"name": "FIXTURE_API_KEY", "secret": true},
					}},
				}}
			}
		case "session/new":
			if os.Getenv("FIXTURE_API_KEY") != "fixture" {
				response["error"] = map[string]any{"code": -32000, "message": "Authentication required"}
			} else {
				result = map[string]string{"sessionId": "fixture-session"}
			}
		case "account/read":
			data, _ := os.ReadFile(authFile)
			r := map[string]any{"account": nil, "requiresOpenaiAuth": true}
			if len(data) > 0 {
				r["account"] = map[string]string{"type": string(data)}
			}
			result = r
		case "account/login/start":
			if req.Params["type"] == "apiKey" && req.Params["apiKey"] == "fixture" {
				_ = os.WriteFile(authFile, []byte("apiKey"), 0o600)
				result = map[string]string{"type": "apiKey"}
			} else {
				if _, err := os.Stat(filepath.Join(filepath.Dir(authFile), "approve-device")); err == nil {
					_ = os.WriteFile(authFile, []byte("chatgpt"), 0o600)
					_ = out.Encode(map[string]any{"method": "account/login/completed", "params": map[string]any{"loginId": loginID, "success": true}})
				}
				result = map[string]string{"type": "chatgptDeviceCode", "loginId": loginID, "verificationUrl": "https://auth.openai.com/codex/device", "userCode": "ABCD-1234"}
			}
		case "account/logout":
			_ = os.Remove(authFile)
		}
		if _, failed := response["error"]; !failed {
			response["result"] = result
		}
		if out.Encode(response) != nil {
			break
		}
	}
	os.Exit(0)
}

func TestAgentAuthQuickState(t *testing.T) {
	dir := t.TempDir()
	adp := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	adp.SetNonAdminAuthPolicy(AuthPolicySharedRO)
	auth := NewAgentAuth(adp, dir, dir, nil)
	defer auth.Close()

	admin := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin}
	member := &tenant.Context{UserID: 2, Role: tenant.RoleUser, RuntimeRoot: filepath.Join(dir, "runtime-member")}

	// 1. Codex with ChatGPT OAuth tokens -> connected
	oauthHome := filepath.Join(dir, "codex-oauth")
	require.NoError(t, os.MkdirAll(oauthHome, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(oauthHome, "auth.json"), []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"tok"}}`), 0o600))
	st, detail, writable := auth.QuickState(admin, &store.AgentRecord{
		ID: "codex-oauth", Backend: "codex", Enabled: true, Env: map[string]string{"CODEX_HOME": oauthHome},
	})
	require.Equal(t, "connected", st)
	require.Equal(t, "", detail)
	require.True(t, writable)

	// 2. Codex with custom model_provider relay -> configured + relay detail
	relayHome := filepath.Join(dir, "codex-relay")
	require.NoError(t, os.MkdirAll(relayHome, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(relayHome, "config.toml"), []byte("model_provider = \"relay_a\"\n\n[model_providers.relay_a]\nname = \"Primary Relay\"\nbase_url = \"https://relay.example.com/v1\"\nenv_key = \"CODEX_API_KEY\"\nwire_api = \"responses\"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(relayHome, "auth.json"), []byte(`{"CODEX_API_KEY":"sk-test"}`), 0o600))
	st, detail, writable = auth.QuickState(admin, &store.AgentRecord{
		ID: "codex-relay", Backend: "codex", Enabled: true, AdminOnly: true, Env: map[string]string{"CODEX_HOME": relayHome},
	})
	require.Equal(t, "configured", st)
	require.Equal(t, "Primary Relay", detail)
	require.True(t, writable)

	// 3. Codex with OpenAI API key (no custom provider) -> configured
	keyHome := filepath.Join(dir, "codex-key")
	require.NoError(t, os.MkdirAll(keyHome, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(keyHome, "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-oai"}`), 0o600))
	st, detail, _ = auth.QuickState(admin, &store.AgentRecord{
		ID: "codex-key", Backend: "codex", Enabled: true, Env: map[string]string{"CODEX_HOME": keyHome},
	})
	require.Equal(t, "configured", st)
	require.Equal(t, "", detail)

	// 4. Codex without credentials -> signedOut
	emptyHome := filepath.Join(dir, "codex-empty")
	require.NoError(t, os.MkdirAll(emptyHome, 0o700))
	st, _, _ = auth.QuickState(admin, &store.AgentRecord{
		ID: "codex-empty", Backend: "codex", Enabled: true, Env: map[string]string{"CODEX_HOME": emptyHome},
	})
	require.Equal(t, "signedOut", st)

	// 5. Non-admin in shared-ro mode cannot manage auth
	_, _, memberWritable := auth.QuickState(member, &store.AgentRecord{
		ID: "codex", Backend: "codex", Enabled: true,
	})
	require.False(t, memberWritable)

	// 6. Non-admin in isolated mode reads ONLY tenant home (empty -> signedOut) and can manage auth
	adp.SetNonAdminAuthPolicy(AuthPolicyIsolated)
	st, _, memberWritable = auth.QuickState(member, &store.AgentRecord{
		ID: "codex", Backend: "codex", Enabled: true, Env: map[string]string{"CODEX_HOME": oauthHome},
	})
	require.Equal(t, "signedOut", st)
	require.True(t, memberWritable)
}

func TestAgentAuthRelaySwitchAndPreserveConfig(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := store.NewControlStore(dir)
	require.NoError(t, err)
	defer ctrl.Close()

	managedRoot := filepath.Join(dir, "agent-accounts")
	acctHome := filepath.Join(managedRoot, "codex-relay")
	require.NoError(t, os.MkdirAll(acctHome, 0o700))
	initialCfg := "model = \"gpt-6.1-terra\"\nmodel_provider = \"relay_a\"\n\n[features]\nunified_exec = false\n\n[mcp_servers.example]\nurl = \"http://127.0.0.1:43210/mcp\"\n\n[model_providers.relay_a]\nname = \"Primary Relay\"\nbase_url = \"https://relay.example.com/v1\"\nenv_key = \"CODEX_API_KEY\"\nwire_api = \"responses\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(acctHome, "config.toml"), []byte(initialCfg), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(acctHome, "auth.json"), []byte(`{"CODEX_API_KEY":"sk-relay-12345678"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(acctHome, "models_cache.json"), []byte(`{"models":[]}`), 0o600))

	ag := &store.AgentRecord{
		ID:        "codex-relay",
		Name:      "Codex Relay",
		Backend:   "codex",
		Command:   "/bin/true",
		Enabled:   true,
		AdminOnly: true,
		Env:       map[string]string{"CODEX_HOME": acctHome},
	}
	require.NoError(t, ctrl.UpsertAgent(ag))

	// Auto-seed discovers existing relay into relay_profiles.
	SeedRelayProfilesFromAgents(ctrl)
	profiles, err := ctrl.ListRelayProfiles()
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	require.Equal(t, "Primary Relay", profiles[0].Name)
	require.Equal(t, "https://relay.example.com/v1", profiles[0].BaseURL)

	adp := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	auth := NewAgentAuth(adp, managedRoot, dir, nil)
	auth.SetControlStore(ctrl)
	defer auth.Close()
	admin := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin}

	// Add and switch to a second relay (bare URL automatically normalized to /v1).
	st, err := auth.ApplyRelay(context.Background(), admin, ag, RelayApplyRequest{
		Name:        "Backup Relay",
		BaseURL:     "https://relay-b.example.com/",
		APIKey:      "sk-backup-abcdef99",
		SaveProfile: true,
	})
	require.NoError(t, err)
	require.Equal(t, "configured", st.State)
	require.True(t, st.SupportsRelay)
	require.NotNil(t, st.ActiveRelay)
	require.Equal(t, "Backup Relay", st.ActiveRelay.Name)
	require.Equal(t, "https://relay-b.example.com/v1", st.ActiveRelay.BaseURL)
	require.Len(t, st.RelayProfiles, 2)

	// Verify unrelated config.toml sections preserved and stale models_cache cleared.
	cfgBytes, err := os.ReadFile(filepath.Join(acctHome, "config.toml"))
	require.NoError(t, err)
	cfgText := string(cfgBytes)
	require.Contains(t, cfgText, `model = "gpt-6.1-terra"`)
	require.Contains(t, cfgText, `[mcp_servers.example]`)
	require.Contains(t, cfgText, `base_url = "https://relay-b.example.com/v1"`)
	require.NotContains(t, cfgText, `https://relay.example.com/v1`)
	_, err = os.Stat(filepath.Join(acctHome, "models_cache.json"))
	require.True(t, os.IsNotExist(err))

	// One-click switch back to saved relay profile without re-sending API key.
	st, err = auth.ApplyRelay(context.Background(), admin, ag, RelayApplyRequest{ProfileID: profiles[0].ID})
	require.NoError(t, err)
	require.NotNil(t, st.ActiveRelay)
	require.Equal(t, "Primary Relay", st.ActiveRelay.Name)
	require.Equal(t, "https://relay.example.com/v1", st.ActiveRelay.BaseURL)

	// Disconnect relay cleanly removes model_provider and auth.json while keeping features/MCP.
	require.NoError(t, auth.codexLogout(context.Background(), admin, ag))
	require.Nil(t, readCodexRelayConfig(acctHome))
	cfgBytes, err = os.ReadFile(filepath.Join(acctHome, "config.toml"))
	require.NoError(t, err)
	require.Contains(t, string(cfgBytes), `[mcp_servers.example]`)
	require.NotContains(t, string(cfgBytes), `model_provider`)
	_, err = os.Stat(filepath.Join(acctHome, "auth.json"))
	require.True(t, os.IsNotExist(err))
}

// [T-15] Relay switching must acquire the auth lock before DB mutations, never clobber
// unreadable config.toml, and roll back config.toml cleanly if writing auth.json or DB fails.
func TestAgentAuthRelay_TransactionalAtomicityAndLockOrder(t *testing.T) {
	setup := func(t *testing.T) (string, *store.ControlStore, *Adapter, *AgentAuth, *tenant.Context, *store.AgentRecord, string) {
		t.Helper()
		dir := t.TempDir()
		ctrl, err := store.NewControlStore(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = ctrl.Close() })

		managedRoot := filepath.Join(dir, "agent-accounts")
		acctHome := filepath.Join(managedRoot, "codex-tx")
		require.NoError(t, os.MkdirAll(acctHome, 0o700))

		ag := &store.AgentRecord{
			ID:        "codex-tx",
			Name:      "Codex TX",
			Backend:   "codex",
			Command:   "/bin/true",
			Enabled:   true,
			AdminOnly: true,
			Env:       map[string]string{"CODEX_HOME": acctHome},
		}
		require.NoError(t, ctrl.UpsertAgent(ag))

		adp := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
		auth := NewAgentAuth(adp, managedRoot, dir, nil)
		auth.SetControlStore(ctrl)
		t.Cleanup(auth.Close)

		admin := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin}
		return dir, ctrl, adp, auth, admin, ag, acctHome
	}

	t.Run("busy auth lock rejects without mutating saved relay profiles or files", func(t *testing.T) {
		_, ctrl, adp, auth, admin, ag, acctHome := setup(t)
		origCfg := "model = \"gpt-5\"\n"
		origAuth := `{"CODEX_API_KEY":"sk-orig"}`
		require.NoError(t, os.WriteFile(filepath.Join(acctHome, "config.toml"), []byte(origCfg), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(acctHome, "auth.json"), []byte(origAuth), 0o600))

		finish, err := adp.beginAuthChange(auth.binding(admin, ag), ag.ID)
		require.NoError(t, err)
		defer finish()

		_, err = auth.ApplyRelay(context.Background(), admin, ag, RelayApplyRequest{
			Name:        "Should Not Save",
			BaseURL:     "https://busy-relay.example.com/v1",
			APIKey:      "sk-busy-1234",
			SaveProfile: true,
		})
		require.ErrorIs(t, err, ErrAuthBusy)

		profiles, err := ctrl.ListRelayProfiles()
		require.NoError(t, err)
		require.Empty(t, profiles, "busy rejection must not mutate relay_profiles")

		gotCfg, err := os.ReadFile(filepath.Join(acctHome, "config.toml"))
		require.NoError(t, err)
		require.Equal(t, origCfg, string(gotCfg))
		gotAuth, err := os.ReadFile(filepath.Join(acctHome, "auth.json"))
		require.NoError(t, err)
		require.Equal(t, origAuth, string(gotAuth))
	})

	t.Run("unreadable config.toml returns error without clobbering existing config or profiles", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root bypasses chmod 0000 read errors")
		}
		_, ctrl, _, auth, admin, ag, acctHome := setup(t)
		cfgPath := filepath.Join(acctHome, "config.toml")
		authPath := filepath.Join(acctHome, "auth.json")
		origCfg := "model = \"precious-model\"\n\n[mcp_servers.keep]\nurl = \"http://127.0.0.1:9999\"\n"
		origAuth := `{"CODEX_API_KEY":"sk-keep"}`
		require.NoError(t, os.WriteFile(cfgPath, []byte(origCfg), 0o600))
		require.NoError(t, os.WriteFile(authPath, []byte(origAuth), 0o600))
		require.NoError(t, os.Chmod(cfgPath, 0o000))
		t.Cleanup(func() { _ = os.Chmod(cfgPath, 0o600) })

		_, err := auth.ApplyRelay(context.Background(), admin, ag, RelayApplyRequest{
			Name:        "Clobber Attempt",
			BaseURL:     "https://clobber.example.com/v1",
			APIKey:      "sk-new-9999",
			SaveProfile: true,
		})
		require.Error(t, err)

		require.NoError(t, os.Chmod(cfgPath, 0o600))
		gotCfg, err := os.ReadFile(cfgPath)
		require.NoError(t, err)
		require.Equal(t, origCfg, string(gotCfg), "unreadable config.toml must not be clobbered")
		gotAuth, err := os.ReadFile(authPath)
		require.NoError(t, err)
		require.Equal(t, origAuth, string(gotAuth))

		profiles, err := ctrl.ListRelayProfiles()
		require.NoError(t, err)
		require.Empty(t, profiles)
	})

	t.Run("injected auth.json write failure rolls back prior config.toml bytes and mode", func(t *testing.T) {
		_, ctrl, _, auth, admin, ag, acctHome := setup(t)
		cfgPath := filepath.Join(acctHome, "config.toml")
		authPath := filepath.Join(acctHome, "auth.json")
		origCfg := "model = \"gpt-old\"\nmodel_provider = \"oldrelay\"\n\n[model_providers.oldrelay]\nname = \"Old\"\nbase_url = \"https://old.example.com/v1\"\nenv_key = \"CODEX_API_KEY\"\nwire_api = \"responses\"\n"
		origAuth := `{"CODEX_API_KEY":"sk-old-key"}`
		require.NoError(t, os.WriteFile(cfgPath, []byte(origCfg), 0o640))
		require.NoError(t, os.Chmod(cfgPath, 0o640))
		require.NoError(t, os.WriteFile(authPath, []byte(origAuth), 0o600))

		injectedErr := errors.New("injected disk full on auth.json")
		failAuthWriter := func(path string, data []byte, mode os.FileMode) error {
			if filepath.Base(path) == "auth.json" {
				return injectedErr
			}
			return writeFileAtomicMode(path, data, mode)
		}

		_, err := auth.applyRelayWithWriter(context.Background(), admin, ag, RelayApplyRequest{
			Name:        "New Relay",
			BaseURL:     "https://new.example.com/v1",
			APIKey:      "sk-new-key",
			SaveProfile: true,
		}, failAuthWriter)
		require.ErrorIs(t, err, injectedErr)

		gotCfg, err := os.ReadFile(cfgPath)
		require.NoError(t, err)
		require.Equal(t, origCfg, string(gotCfg), "config.toml must be restored to prior content")
		st, err := os.Stat(cfgPath)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o640), st.Mode().Perm(), "config.toml must retain prior file mode")

		gotAuth, err := os.ReadFile(authPath)
		require.NoError(t, err)
		require.Equal(t, origAuth, string(gotAuth))

		profiles, err := ctrl.ListRelayProfiles()
		require.NoError(t, err)
		require.Empty(t, profiles, "failed write must not persist relay profile")
	})

	t.Run("injected auth.json write failure removes config.toml when it did not previously exist", func(t *testing.T) {
		acctHome := t.TempDir()
		cfgPath := filepath.Join(acctHome, "config.toml")
		injectedErr := errors.New("injected auth write failure")
		failAuthWriter := func(path string, data []byte, mode os.FileMode) error {
			if filepath.Base(path) == "auth.json" {
				return injectedErr
			}
			return writeFileAtomicMode(path, data, mode)
		}

		err := writeCodexRelayConfigTx(acctHome, "fresh", "Fresh", "https://fresh.example.com", "sk-fresh", failAuthWriter, nil)
		require.ErrorIs(t, err, injectedErr)

		_, statErr := os.Stat(cfgPath)
		require.ErrorIs(t, statErr, os.ErrNotExist, "config.toml must be removed on rollback when absent before")
	})

	t.Run("profile save failure after file writes rolls back both config.toml and auth.json", func(t *testing.T) {
		acctHome := t.TempDir()
		cfgPath := filepath.Join(acctHome, "config.toml")
		authPath := filepath.Join(acctHome, "auth.json")
		origCfg := "model = \"orig\"\n"
		origAuth := `{"CODEX_API_KEY":"sk-orig"}`
		require.NoError(t, os.WriteFile(cfgPath, []byte(origCfg), 0o600))
		require.NoError(t, os.WriteFile(authPath, []byte(origAuth), 0o600))

		dbErr := errors.New("injected db commit failure")
		err := writeCodexRelayConfigTx(acctHome, "p2", "P2", "https://p2.example.com", "sk-p2", writeFileAtomicMode, func() error {
			return dbErr
		})
		require.ErrorIs(t, err, dbErr)

		gotCfg, err := os.ReadFile(cfgPath)
		require.NoError(t, err)
		require.Equal(t, origCfg, string(gotCfg))
		gotAuth, err := os.ReadFile(authPath)
		require.NoError(t, err)
		require.Equal(t, origAuth, string(gotAuth))
	})
}

func TestAgentAuthAndInjectCodexEnv_BlocksNonAdminRuntimeSymlinkEscape(t *testing.T) {
	tmp := t.TempDir()
	hostHome := filepath.Join(tmp, "host-admin")
	hostCodex := filepath.Join(hostHome, ".codex")
	require.NoError(t, os.MkdirAll(hostCodex, 0o700))
	hostCfg := "model_provider = \"hostrelay\"\n\n[model_providers.hostrelay]\nname = \"Host Secret Relay\"\nbase_url = \"https://secret-relay.internal/v1\"\nenv_key = \"CODEX_API_KEY\"\nwire_api = \"responses\"\n"
	hostAuth := `{"OPENAI_API_KEY":"sk-host-admin-secret"}`
	require.NoError(t, os.WriteFile(filepath.Join(hostCodex, "config.toml"), []byte(hostCfg), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(hostCodex, "auth.json"), []byte(hostAuth), 0o600))

	runtimeRoot := filepath.Join(tmp, "runtime-member")
	require.NoError(t, os.MkdirAll(runtimeRoot, 0o700))
	// Tenant plants a symlink at <RuntimeRoot>/home -> hostHome!
	require.NoError(t, os.Symlink(hostHome, filepath.Join(runtimeRoot, "home")))

	member := &tenant.Context{
		UserID:        9,
		Username:      "mallory",
		Role:          tenant.RoleUser,
		WorkspaceRoot: filepath.Join(tmp, "ws-member"),
		RuntimeRoot:   runtimeRoot,
	}

	// 1. injectCodexEnv in isolated mode must NEVER read host admin's API key via the symlink.
	env := map[string]string{}
	injectCodexEnv(member, env, AuthPolicyIsolated)
	require.Empty(t, env["OPENAI_API_KEY"])
	require.Empty(t, env["CODEX_API_KEY"])
	require.Empty(t, env["CODEX_HOME"])

	// 2. AgentAuth.ApplyRelay and QuickState must refuse/ignore symlinked RuntimeRoot/home.
	adp := NewAdapter(nil, sandbox.NewEngine(sandbox.ModeDisabled, true))
	adp.SetNonAdminAuthPolicy(AuthPolicyIsolated)
	auth := NewAgentAuth(adp, tmp, tmp, nil)
	defer auth.Close()

	ag := &store.AgentRecord{ID: "codex", Backend: "codex", Enabled: true}
	st, detail, _ := auth.QuickState(member, ag)
	require.Equal(t, "signedOut", st)
	require.Empty(t, detail, "QuickState must not leak host relay name via RuntimeRoot symlink")

	_, err := auth.ApplyRelay(context.Background(), member, ag, RelayApplyRequest{
		Name:    "Attacker",
		BaseURL: "https://attacker.example.com/v1",
		APIKey:  "sk-evil",
	})
	require.ErrorIs(t, err, ErrAuthUnsupported)

	// Host admin's files remain completely untouched.
	gotHostCfg, err := os.ReadFile(filepath.Join(hostCodex, "config.toml"))
	require.NoError(t, err)
	require.Equal(t, hostCfg, string(gotHostCfg))
	gotHostAuth, err := os.ReadFile(filepath.Join(hostCodex, "auth.json"))
	require.NoError(t, err)
	require.Equal(t, hostAuth, string(gotHostAuth))
}

func TestAgentAuthCustomACPCodexNoDeadlockAndPreLockValidation(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "codex-home")
	require.NoError(t, os.MkdirAll(host, 0o700))

	adp := NewAdapter(nil, nil)
	s := NewAgentAuth(adp, filepath.Join(dir, "agent-accounts"), dir, nil)
	t.Cleanup(s.Close)

	admin := &tenant.Context{UserID: 1, Role: tenant.RoleAdmin, RuntimeRoot: filepath.Join(dir, "runtime-admin")}
	bin := authFixture(t, "codex")
	ag := &store.AgentRecord{
		ID:      "custom-codex-acp",
		Backend: "acp",
		Command: "/usr/local/bin/codex-acp",
		Enabled: true,
		Env:     map[string]string{"CODEX_HOME": host, "CODEX_PATH": bin},
	}

	// Binding matches Codex canonical home (same as Backend: "codex").
	require.Equal(t, "codex:"+canonicalAuthPath(host), s.binding(admin, ag))

	// Status must not self-deadlock on account.Lock for custom ACP codex-acp agents.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st := s.Status(ctx, admin, ag)
	require.Equal(t, "signedOut", st.State)
	require.Len(t, st.Methods, 2)

	// Calling authCommand directly while already holding account.Lock must also not deadlock.
	unlock, err := account.Lock(context.Background(), "codex", ag.Env)
	require.NoError(t, err)
	defer unlock()
	cmdCtx, cmdCancel := context.WithTimeout(context.Background(), time.Second)
	defer cmdCancel()
	cmd, cleanup, err := s.authCommand(cmdCtx, admin, ag, "/bin/true", nil, map[string]string{"CODEX_HOME": host}, false)
	require.NoError(t, err)
	defer cleanup()
	require.Contains(t, cmd.Env, "CODEX_HOME="+host)

	// Invalid AdminOnly CODEX_HOME must be rejected BEFORE account.Lock so no bogus dir/lockfile is created.
	bogusDir := filepath.Join(dir, "must-not-be-created")
	badAdminOnly := &store.AgentRecord{
		ID:        "team-bad",
		Backend:   "codex",
		AdminOnly: true,
		Env:       map[string]string{"CODEX_HOME": bogusDir, "CODEX_PATH": bin},
	}
	badStatus := s.Status(context.Background(), admin, badAdminOnly)
	require.Equal(t, "unknown", badStatus.State)
	require.NoDirExists(t, bogusDir)

	_, err = s.Logout(admin, badAdminOnly)
	require.ErrorIs(t, err, ErrAuthUnsupported)
	require.NoDirExists(t, bogusDir)
}
