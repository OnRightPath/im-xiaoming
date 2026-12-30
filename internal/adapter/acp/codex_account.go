package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"im-xiaoming/internal/adapter/account"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

// home owns the rotating login. state holds session history and is also the
// legacy source on first use. Neither an alias nor a quota probe owns a login.
type codexAccount struct {
	home, state string
	personal    bool
}

func configuredCodexHome(ag *store.AgentRecord) string {
	if path := strings.TrimSpace(ag.Env["CODEX_HOME"]); path != "" {
		return canonicalPathWithParent(path)
	}
	// Older custom ACP clones were registered with an isolated HOME only.
	if home := strings.TrimSpace(ag.Env["HOME"]); isManagedAccountPath(home) {
		return canonicalPathWithParent(home)
	}
	home, _ := os.UserHomeDir()
	return canonicalPathWithParent(filepath.Join(home, ".codex"))
}

func personalCodex(tc *tenant.Context, policy string) bool {
	return !tc.IsAdmin() && policy != AuthPolicySharedRO
}

const codexInitialized = ".im-xiaoming-initialized"

func validatePersonalRuntime(tc *tenant.Context) error {
	if tc.UserID <= 0 || !filepath.IsAbs(tc.RuntimeRoot) {
		return ErrAuthUnsupported
	}
	root, err := os.OpenRoot(tc.RuntimeRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrAuthUnsupported
	}
	defer root.Close()
	for _, path := range []string{"home", "home/.codex", "home/.codex/auth.json", "home/.codex/config.toml"} {
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		dir := path == "home" || path == "home/.codex"
		if err != nil || dir && !info.IsDir() || !dir && !info.Mode().IsRegular() {
			return ErrAuthUnsupported
		}
	}
	return nil
}

func (s *AgentAuth) codexAccount(tc *tenant.Context, ag *store.AgentRecord, policy string) (codexAccount, error) {
	state := configuredCodexHome(ag)
	if !tc.IsAdmin() && (ag.AdminOnly || s.HasIsolatedHome(ag) || isManagedAccountPath(state)) {
		return codexAccount{}, ErrAuthUnsupported
	}
	c := codexAccount{home: state, state: state, personal: personalCodex(tc, policy)}
	if !tc.IsAdmin() && !c.personal && s != nil {
		if rel, err := filepath.Rel(canonicalPathWithParent(s.secretsDir), state); err == nil && filepath.IsLocal(rel) {
			return codexAccount{}, ErrAuthUnsupported
		}
	}
	if c.personal || isDefaultCodexHome(state) {
		if s == nil || !filepath.IsAbs(s.secretsDir) {
			return codexAccount{}, ErrAuthUnsupported
		}
		id := "default"
		if c.personal {
			if err := validatePersonalRuntime(tc); err != nil {
				return codexAccount{}, err
			}
			c.state = nonAdminCodexHome(tc)
			id = "user-" + strconv.FormatInt(tc.UserID, 10)
		}
		c.home = filepath.Join(s.secretsDir, "codex", id)
		for _, dir := range []string{filepath.Dir(c.home), c.home} {
			if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
				return codexAccount{}, ErrAuthUnsupported
			}
		}
	}
	if !filepath.IsAbs(c.home) {
		return codexAccount{}, ErrAuthUnsupported
	}
	return c, nil
}

func (c codexAccount) agent(ag *store.AgentRecord) *store.AgentRecord {
	env := map[string]string{"CODEX_HOME": c.home, "CODEX_PATH": ag.Env["CODEX_PATH"]}
	if !c.personal {
		env["CODEX_API_KEY"] = ag.Env["CODEX_API_KEY"]
		env["OPENAI_API_KEY"] = ag.Env["OPENAI_API_KEY"]
	}
	return &store.AgentRecord{ID: ag.ID, Backend: "codex", AdminOnly: ag.AdminOnly, Env: env}
}

func (c codexAccount) binding() string { return "codex:" + c.home }

// Logout already holds the account lock. Clear the caller's copies now,
// even if they never start another turn or request quota again.
func (s *AgentAuth) clearCodexProjections(tc *tenant.Context, ag *store.AgentRecord) error {
	c, err := s.codexAccount(tc, ag, AuthPolicyIsolated)
	if err != nil {
		return err
	}
	d := LookupProviderByID("codex")
	chat := sharedDir(d, ag)
	if c.personal {
		chat = ""
	}
	remove := func(dir, base string) error {
		if dir == "" {
			return nil
		}
		root, err := os.OpenRoot(dir)
		if err == nil {
			err = root.Remove(filepath.Join(base, "home", ".codex", "auth.json"))
			root.Close()
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if errors.Join(remove(tc.RuntimeRoot, chat),
		remove(tc.RuntimeRoot, filepath.Join("scoped", chat)),
		remove(filepath.Join(s.secretsDir, "quota"), sharedDir(d, c.agent(ag)))) != nil {
		return errors.New("已退出 Codex，但清理本地凭据副本失败")
	}
	return nil
}

func (c codexAccount) lock(ctx context.Context, tc *tenant.Context) (func(), error) {
	unlock, err := account.Lock(ctx, "codex", map[string]string{"CODEX_HOME": c.home})
	if err != nil {
		return nil, err
	}
	if c.home != c.state {
		if err := c.initialize(tc); err != nil {
			unlock()
			return nil, err
		}
	}
	return unlock, nil
}

// Run once under the destination account lock. Never copy the terminal's
// rotating OAuth chain. A personal login already belongs to this service:
// move it out of the writable runtime before launching any more clients.
// The marker prevents logout from resurrecting a legacy login.
func (c codexAccount) initialize(tc *tenant.Context) error {
	if _, err := os.Lstat(filepath.Join(c.home, codexInitialized)); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, name := range []string{"config.toml", "auth.json"} {
		root, rel := c.state, name
		if c.personal {
			root, rel = tc.RuntimeRoot, filepath.Join("home", ".codex", name)
		}
		raw, _, err := tenant.ReadRegularFileInRoot(root, rel, 4<<20)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return ErrAuthUnsupported
		}
		if name == "auth.json" && !c.personal {
			key := parseCodexAuthKey(raw)
			if key == "" {
				continue
			}
			raw, _ = json.Marshal(map[string]string{"auth_mode": "apikey", "OPENAI_API_KEY": key})
		}
		if name == "config.toml" && opaqueRefresh.Match(stripHashComments(raw)) {
			return ErrAuthUnsupported
		}
		if _, err := os.Lstat(filepath.Join(c.home, name)); errors.Is(err, os.ErrNotExist) {
			if err := tenant.AtomicWriteFileInRoot(c.home, name, raw, 0600); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if c.personal && name == "auth.json" {
			// An interrupted import can be retried without replacing the private copy.
			if err := tenant.SaveVersionInRoot(root, rel, []byte("{}"), tenant.FileVersion(raw)); err != nil {
				return err
			}
		}
	}
	return tenant.AtomicWriteFileInRoot(c.home, codexInitialized, nil, 0600)
}

// Only native sign-in/status/logout and relay management use the real home.
// Shared members can inspect status but never run an owner command.
func (s *AgentAuth) lockAuth(ctx context.Context, tc *tenant.Context, ag *store.AgentRecord) (func(), error) {
	if isCodexAgent(ag) {
		if !tc.IsAdmin() && s.adapter.NonAdminAuthPolicy() != AuthPolicyIsolated {
			return nil, ErrAuthUnsupported
		}
		c, err := s.codexAccount(tc, ag, AuthPolicyIsolated)
		if err != nil {
			return nil, err
		}
		return c.lock(ctx, tc)
	}
	if d := LookupProvider(ag); tc.IsAdmin() && d != nil {
		return account.Lock(ctx, d.ID, ag.Env)
	}
	return func() {}, nil
}
