package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/tenant"
)

func TestAdminSystemSettings_HotUpdateAndPersistAcrossRestart(t *testing.T) {
	t.Setenv("IM_XIAOMING_PRIVACY_CONTAINER_MANAGE", "false")
	t.Setenv("IM_XIAOMING_PRIVACY_ENABLED", "true")

	dataDir := t.TempDir()
	buildCfg := func() config.Config {
		cfg := config.Default()
		cfg.DataDir = dataDir
		cfg.WorkspaceBaseDir = dataDir + "/workspaces"
		cfg.StudioAgentBin = "/bin/true"
		cfg.BootstrapAdmin = "admin"
		cfg.BootstrapPass = "secret123"
		cfg.PrivacyEnabled = true
		cfg.ACPIdleTTL = 10 * time.Minute
		cfg.ThreadAutoArchiveDays = 15
		cfg.NonAdminAuthPolicy = "isolated"
		return cfg
	}

	c1, err := Build(buildCfg())
	if err != nil {
		t.Fatalf("Build #1 failed: %v", err)
	}
	defer c1.Close()

	adminRec, err := c1.Control.GetUserByUsername("admin")
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}
	adminTC := &tenant.Context{
		UserID:        adminRec.ID,
		Username:      adminRec.Username,
		Role:          tenant.RoleAdmin,
		WorkspaceRoot: adminRec.WorkspaceRoot,
		SkillsRoot:    adminRec.SkillsRoot,
		AllowedAgents: []string{"*"},
	}
	memberTC := &tenant.Context{
		UserID:        99,
		Username:      "member",
		Role:          tenant.RoleUser,
		WorkspaceRoot: dataDir + "/workspaces/member",
		SkillsRoot:    dataDir + "/skills/member",
		AllowedAgents: []string{"*"},
	}

	// Non-admin must be rejected.
	if _, err := c1.Workbench.Dispatch(context.Background(), memberTC, "admin.system.update", json.RawMessage(`{"privacyEnabled":false}`)); err == nil {
		t.Fatalf("expected non-admin admin.system.update to fail")
	}

	// Admin updates all system settings.
	res, err := c1.Workbench.Dispatch(context.Background(), adminTC, "admin.system.update", json.RawMessage(`{
		"privacyEnabled": false,
		"privacyFailClosed": true,
		"privacyFUSENER": true,
		"acpIdleMinutes": 5,
		"threadAutoArchiveDays": 7,
		"nonAdminAuthPolicy": "shared-ro"
	}`))
	if err != nil {
		t.Fatalf("admin.system.update failed: %v", err)
	}

	if c1.Privacy.Enabled() {
		t.Fatalf("expected Privacy.Enabled() == false after hot update")
	}
	if !c1.Privacy.FailClosed() {
		t.Fatalf("expected Privacy.FailClosed() == true after hot update")
	}
	if !c1.ACP.PrivacyFUSENER() {
		t.Fatalf("expected ACP.PrivacyFUSENER() == true after hot update")
	}
	if c1.ACP.IdleTTL() != 5*time.Minute {
		t.Fatalf("expected ACP.IdleTTL() == 5m, got %v", c1.ACP.IdleTTL())
	}
	if c1.Workbench.ThreadAutoArchiveDays() != 7 {
		t.Fatalf("expected ThreadAutoArchiveDays() == 7, got %d", c1.Workbench.ThreadAutoArchiveDays())
	}
	if c1.ACP.NonAdminAuthPolicy() != "shared-ro" {
		t.Fatalf("expected NonAdminAuthPolicy() == shared-ro, got %s", c1.ACP.NonAdminAuthPolicy())
	}

	sysMap, _ := res["system"].(map[string]any)
	if sysMap["privacyEnabled"] != false || sysMap["acpIdleMinutes"] != 5 || sysMap["threadAutoArchiveDays"] != 7 {
		t.Fatalf("unexpected system snapshot: %+v", sysMap)
	}

	// Reclaim command works for admin.
	if _, err := c1.Workbench.Dispatch(context.Background(), adminTC, "admin.system.reclaim", nil); err != nil {
		t.Fatalf("admin.system.reclaim failed: %v", err)
	}

	c1.Close()

	// Rebuild container against same DataDir; persisted settings must override env defaults.
	c2, err := Build(buildCfg())
	if err != nil {
		t.Fatalf("Build #2 failed: %v", err)
	}
	defer c2.Close()

	if c2.Privacy.Enabled() {
		t.Fatalf("expected persisted privacyEnabled=false after restart")
	}
	if !c2.Privacy.FailClosed() {
		t.Fatalf("expected persisted privacyFailClosed=true after restart")
	}
	if !c2.ACP.PrivacyFUSENER() {
		t.Fatalf("expected persisted privacyFUSENER=true after restart")
	}
	if c2.ACP.IdleTTL() != 5*time.Minute {
		t.Fatalf("expected persisted acpIdleTTL=5m after restart, got %v", c2.ACP.IdleTTL())
	}
	if c2.Workbench.ThreadAutoArchiveDays() != 7 {
		t.Fatalf("expected persisted threadAutoArchiveDays=7 after restart, got %d", c2.Workbench.ThreadAutoArchiveDays())
	}
	if c2.ACP.NonAdminAuthPolicy() != "shared-ro" {
		t.Fatalf("expected persisted nonAdminAuthPolicy=shared-ro after restart, got %s", c2.ACP.NonAdminAuthPolicy())
	}

	// Re-enable global privacy live without restart.
	if _, err := c2.Workbench.Dispatch(context.Background(), adminTC, "admin.system.update", json.RawMessage(`{"privacyEnabled":true}`)); err != nil {
		t.Fatalf("re-enable privacy failed: %v", err)
	}
	if !c2.Privacy.Enabled() {
		t.Fatalf("expected Privacy.Enabled() == true after re-enable")
	}
}
