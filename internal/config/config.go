package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const Version = "1.1.0"

type Config struct {
	Host                     string
	Port                     int
	DataDir                  string
	WorkspaceBaseDir         string
	WebDistDir               string
	StudioAgentBin           string
	BootstrapAdmin           string
	BootstrapPass            string // If empty on first boot, a cryptographic random password is generated and logged once.
	CookieSecure             bool
	AllowedOrigins           []string
	SandboxMode              string // auto | strict | disabled
	AllowUnsandboxedNonAdmin bool
	NonAdminAuthPolicy       string // isolated (default) | shared-ro
	AdminProjectsDir         string // Optional host directory of admin projects to auto-mount & default-create under
	ManagedCodexAccountsDir  string // Optional host directory containing admin-only managed Codex account subdirs
	PrivacyEnabled           bool
	PrivacyEndpoint          string
	PrivacyFailClosed        bool
	PrivacyFUSENER           bool
	ACPIdleTTL               time.Duration
	JournalIdleTTL           time.Duration
	ThreadAutoArchiveDays    int
	Version                  string

	workspaceBaseExplicit bool
	defaultWorkspaceBase  string
}

func Default() Config {
	home, _ := os.UserHomeDir()
	dataDir := envOr("IM_XIAOMING_DATA_DIR", filepath.Join(home, ".im-xiaoming"))
	explicitWS := envOr("IM_XIAOMING_WORKSPACES", "")
	wsBase := explicitWS
	if wsBase == "" {
		wsBase = filepath.Join(dataDir, "workspaces")
	}
	var origins []string
	if raw := strings.TrimSpace(envOr("IM_XIAOMING_ALLOWED_ORIGINS", "")); raw != "" {
		for _, o := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(o); t != "" {
				origins = append(origins, t)
			}
		}
	}
	return Config{
		Host:                     envOr("IM_XIAOMING_HOST", "127.0.0.1"),
		Port:                     envInt("IM_XIAOMING_PORT", 20204),
		DataDir:                  dataDir,
		WorkspaceBaseDir:         wsBase,
		WebDistDir:               envOr("IM_XIAOMING_WEB_DIST", ""),
		StudioAgentBin:           envOr("IM_XIAOMING_STUDIO_AGENT", ""),
		BootstrapAdmin:           envOr("IM_XIAOMING_ADMIN_USER", "admin"),
		BootstrapPass:            strings.TrimSpace(envOr("IM_XIAOMING_ADMIN_PASS", "")),
		CookieSecure:             strings.EqualFold(envOr("IM_XIAOMING_COOKIE_SECURE", ""), "true"),
		AllowedOrigins:           origins,
		SandboxMode:              strings.ToLower(envOr("IM_XIAOMING_SANDBOX", "auto")),
		AllowUnsandboxedNonAdmin: strings.EqualFold(envOr("IM_XIAOMING_ALLOW_UNSANDBOXED_NON_ADMIN", ""), "true"),
		NonAdminAuthPolicy:       strings.ToLower(envOr("IM_XIAOMING_NON_ADMIN_AUTH_POLICY", "isolated")),
		AdminProjectsDir:         envOr("IM_XIAOMING_ADMIN_PROJECTS_DIR", ""),
		ManagedCodexAccountsDir:  envOr("IM_XIAOMING_MANAGED_CODEX_ACCOUNTS_DIR", ""),
		PrivacyEnabled:           envBoolDefault("IM_XIAOMING_PRIVACY_ENABLED", true),
		PrivacyEndpoint:          envOr("IM_XIAOMING_PRIVACY_URL", "http://127.0.0.1:20205"),
		PrivacyFailClosed:        strings.EqualFold(envOr("IM_XIAOMING_PRIVACY_FAIL_CLOSED", ""), "true"),
		PrivacyFUSENER:           envBoolDefault("IM_XIAOMING_PRIVACY_FUSE_NER", false),
		ACPIdleTTL:               time.Duration(envInt("IM_XIAOMING_ACP_IDLE_SEC", 600)) * time.Second,
		JournalIdleTTL:           time.Duration(envInt("IM_XIAOMING_JOURNAL_IDLE_SEC", 900)) * time.Second,
		ThreadAutoArchiveDays:    envIntAllowZero("IM_XIAOMING_THREAD_AUTO_ARCHIVE_DAYS", 15),
		Version:                  Version,
		workspaceBaseExplicit:    explicitWS != "",
		defaultWorkspaceBase:     wsBase,
	}
}

// ResolveDerived updates derived paths (such as WorkspaceBaseDir) after CLI or
// programmatic overrides to DataDir, while preserving explicitly configured paths.
func (c *Config) ResolveDerived() {
	if c == nil || strings.TrimSpace(c.DataDir) == "" {
		return
	}
	if c.workspaceBaseExplicit {
		return
	}
	if strings.TrimSpace(c.WorkspaceBaseDir) == "" || c.WorkspaceBaseDir == c.defaultWorkspaceBase {
		c.WorkspaceBaseDir = filepath.Join(c.DataDir, "workspaces")
		c.defaultWorkspaceBase = c.WorkspaceBaseDir
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return n
	}
	return fallback
}

func envIntAllowZero(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return n
	}
	return fallback
}

func envBoolDefault(key string, fallback bool) bool {
	switch strings.TrimSpace(strings.ToLower(os.Getenv(key))) {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	}
	return fallback
}
