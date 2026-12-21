package acp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/store"
)

// ProviderTemplate is the public/admin-facing template metadata for a supported ACP backend.
type ProviderTemplate struct {
	SandboxIDs           []string `json:"sandboxIds,omitempty"`
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Icon                 string   `json:"icon"`
	Specialty            string   `json:"specialty"`
	DefaultCommand       string   `json:"defaultCommand"`
	DefaultArgs          []string `json:"defaultArgs"`
	DefaultEffort        string   `json:"defaultEffort"`
	SupportsRelay        bool     `json:"supportsRelay,omitempty"`
	SupportsQuota        bool     `json:"supportsQuota,omitempty"`
	SupportsIsolatedHome bool     `json:"supportsIsolatedHome,omitempty"`
	Hint                 string   `json:"hint,omitempty"`
}

// DiscoveredAgent represents a host CLI detected during live discovery scan.
type DiscoveredAgent struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Backend           string            `json:"backend"`
	Command           string            `json:"command"`
	Args              []string          `json:"args"`
	Env               map[string]string `json:"env,omitempty"`
	Icon              string            `json:"icon"`
	Specialty         string            `json:"specialty"`
	DefaultEffort     string            `json:"defaultEffort"`
	AlreadyRegistered bool              `json:"alreadyRegistered"`
	ExistingAgentID   string            `json:"existingAgentId,omitempty"`
}

// ProviderDescriptor consolidates CLI detection, sandbox read-only mounts,
// shared-ro auth leaf staging, local quick auth checks, and CLI login hooks
// into a single source of truth for each ACP provider.
type ProviderDescriptor struct {
	ID                   string
	Name                 string
	Icon                 string
	Specialty            string
	DefaultCommand       string
	DefaultArgs          []string
	DefaultEffort        string
	Hint                 string
	SeedOnBoot           bool
	SupportsRelay        bool
	SupportsQuota        bool
	SupportsIsolatedHome bool

	Match func(backend, cmdBase, nameLow string, args []string) bool

	// ResolveLaunch probes the host filesystem to find an executable command/args/env pair.
	// forBootSeed is true during initial SeedAgents, false during interactive ScanHostAgents.
	ResolveLaunch func(home string, forBootSeed bool) (cmd string, args []string, env map[string]string, ok bool)

	// Sandbox RO mounts relative to hostHome.
	SandboxRODirs   []string // mounted 1:1 src->src RO
	SandboxROMapped []string // mounted hostHome/<rel> -> tenantHome/<rel> RO

	// Shared-ro leaf files. OAuth refresh tokens stay on the host.
	SharedHomeFiles      []string // hostHome/<rel> -> tenantHome/<rel>
	SharedXDGConfigFiles []string // hostHome/.config/<rel> -> tenantXDGConfig/<rel>
	SharedXDGConfigBoth  []string // staged into BOTH tenantXDGConfig/<rel> and tenantHome/.config/<rel>
	SharedXDGDataFiles   []string // hostHome/.local/share/<rel> -> tenantXDGData/<rel>

	// Fast non-spawning local auth state inspection.
	QuickAuthState      string // "connected" (default) or "configured"
	QuickAuthHomeFiles  []string
	QuickAuthXDGConfig  []string
	QuickAuthXDGData    []string
	QuickAuthSecretYAML []string

	// Optional CLI fallback login methods and allowed OAuth link domains.
	CLILoginMethods     func(ag *store.AgentRecord) []acpLoginMethod
	AllowedLoginDomains []string
}

// LookupProvider returns the matching ProviderDescriptor for an agent record, or nil.
func LookupProvider(ag *store.AgentRecord) *ProviderDescriptor {
	if ag == nil || ag.IsIsolated() {
		return nil
	}
	backend := strings.ToLower(strings.TrimSpace(ag.Backend))
	cmdBase := strings.ToLower(filepath.Base(strings.TrimSpace(ag.Command)))
	nameLow := strings.ToLower(strings.TrimSpace(ag.Name))
	for i := range providerDescriptors {
		d := &providerDescriptors[i]
		if d.Match != nil && d.Match(backend, cmdBase, nameLow, ag.Args) {
			return d
		}
	}
	return nil
}

// LookupProviderByID finds a ProviderDescriptor by its canonical backend ID.
func LookupProviderByID(id string) *ProviderDescriptor {
	key := strings.ToLower(strings.TrimSpace(id))
	if key == "acp" {
		key = "custom-acp"
	}
	for i := range providerDescriptors {
		if providerDescriptors[i].ID == key {
			return &providerDescriptors[i]
		}
	}
	return nil
}

func SandboxProvider(p isolated.Profile) string {
	if len(p.Command) > 0 {
		if d := LookupProvider(&store.AgentRecord{Command: p.Command[0], Args: p.Command[1:]}); d != nil {
			return d.ID
		}
	}
	return "custom-acp"
}

// ProviderCatalog returns all built-in ACP provider templates for UI dropdowns and quick-add.
func ProviderCatalog(profiles ...isolated.Profile) []ProviderTemplate {
	out := make([]ProviderTemplate, 0, len(providerDescriptors))
	for _, d := range providerDescriptors {
		args := append([]string(nil), d.DefaultArgs...)
		if args == nil {
			args = []string{}
		}
		command := d.DefaultCommand
		if d.SupportsRelay && d.ResolveLaunch != nil {
			home, _ := os.UserHomeDir()
			if cmd, params, _, ok := d.ResolveLaunch(home, false); ok {
				command, args = cmd, params
			} else if d.ID == "claude" {
				// PATH may point at a Codex-specific npx wrapper.
				if info, err := os.Stat("/usr/bin/npx"); err == nil && info.Mode()&0111 != 0 {
					command = "/usr/bin/npx"
				}
			}
		}
		var sandboxIDs []string
		for _, profile := range profiles {
			if SandboxProvider(profile) == d.ID {
				sandboxIDs = append(sandboxIDs, profile.ID)
			}
		}
		out = append(out, ProviderTemplate{
			SandboxIDs:           sandboxIDs,
			ID:                   d.ID,
			Name:                 d.Name,
			Icon:                 d.Icon,
			Specialty:            d.Specialty,
			DefaultCommand:       command,
			DefaultArgs:          args,
			DefaultEffort:        d.DefaultEffort,
			SupportsRelay:        d.SupportsRelay,
			SupportsQuota:        d.SupportsQuota,
			SupportsIsolatedHome: d.SupportsIsolatedHome,
			Hint:                 d.Hint,
		})
	}
	return out
}

// ScanHostAgents scans the host environment for installed ACP-compatible CLIs and cross-references
// them against already-registered agents in ctrl.
func ScanHostAgents(ctrl *store.ControlStore) []DiscoveredAgent {
	home, _ := os.UserHomeDir()
	var existing []*store.AgentRecord
	if ctrl != nil {
		existing, _ = ctrl.ListAgents()
	}

	matchExisting := func(d *ProviderDescriptor, cmd string) (bool, string) {
		cleanCmd := filepath.Clean(strings.TrimSpace(cmd))
		baseCmd := strings.ToLower(filepath.Base(cleanCmd))
		for _, ag := range existing {
			if ag == nil {
				continue
			}
			if strings.EqualFold(ag.ID, d.ID) || strings.EqualFold(ag.Backend, d.ID) {
				return true, ag.ID
			}
			if d.Match != nil && d.Match(
				strings.ToLower(strings.TrimSpace(ag.Backend)),
				strings.ToLower(filepath.Base(strings.TrimSpace(ag.Command))),
				strings.ToLower(strings.TrimSpace(ag.Name)),
				ag.Args,
			) {
				return true, ag.ID
			}
			if cleanCmd != "" && filepath.Clean(strings.TrimSpace(ag.Command)) == cleanCmd && baseCmd != "npx" {
				return true, ag.ID
			}
		}
		return false, ""
	}

	out := make([]DiscoveredAgent, 0, len(providerDescriptors))
	for i := range providerDescriptors {
		d := &providerDescriptors[i]
		if d.ResolveLaunch == nil {
			continue
		}
		cmd, args, env, ok := d.ResolveLaunch(home, false)
		if !ok || strings.TrimSpace(cmd) == "" {
			continue
		}
		if args == nil {
			args = []string{}
		}
		registered, existingID := matchExisting(d, cmd)
		out = append(out, DiscoveredAgent{
			ID:                d.ID,
			Name:              d.Name,
			Backend:           d.ID,
			Command:           cmd,
			Args:              args,
			Env:               env,
			Icon:              d.Icon,
			Specialty:         d.Specialty,
			DefaultEffort:     d.DefaultEffort,
			AlreadyRegistered: registered,
			ExistingAgentID:   existingID,
		})
	}
	return out
}

// ResolveExecutable checks whether an agent's command is executable on the host.
// Returns (resolvedPath, true) when found.
func ResolveExecutable(command string) (string, bool) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", false
	}
	if strings.ContainsRune(cmd, os.PathSeparator) {
		st, err := os.Stat(cmd)
		if err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
			return "", false
		}
		return cmd, true
	}
	resolved, err := exec.LookPath(cmd)
	if err != nil {
		return "", false
	}
	return resolved, true
}
