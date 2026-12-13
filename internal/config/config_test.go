package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/config"
)

func TestConfig_ResolveDerivedTracksDataDirUnlessExplicitWorkspaces(t *testing.T) {
	t.Setenv("IM_XIAOMING_DATA_DIR", "")
	t.Setenv("IM_XIAOMING_WORKSPACES", "")

	cfg := config.Default()
	dirA := filepath.Join(t.TempDir(), "inst-a")
	cfg.DataDir = dirA
	cfg.ResolveDerived()
	require.Equal(t, filepath.Join(dirA, "workspaces"), cfg.WorkspaceBaseDir)

	dirB := filepath.Join(t.TempDir(), "inst-b")
	cfg.DataDir = dirB
	cfg.ResolveDerived()
	require.Equal(t, filepath.Join(dirB, "workspaces"), cfg.WorkspaceBaseDir)

	// Explicitly overriding WorkspaceBaseDir in code is preserved.
	customWS := filepath.Join(t.TempDir(), "custom-ws")
	cfg.WorkspaceBaseDir = customWS
	cfg.DataDir = filepath.Join(t.TempDir(), "inst-c")
	cfg.ResolveDerived()
	require.Equal(t, customWS, cfg.WorkspaceBaseDir)
}

func TestConfig_ResolveDerivedPreservesEnvWorkspaces(t *testing.T) {
	explicitWS := filepath.Join(t.TempDir(), "explicit-env-ws")
	t.Setenv("IM_XIAOMING_WORKSPACES", explicitWS)

	cfg := config.Default()
	cfg.DataDir = filepath.Join(t.TempDir(), "inst-override")
	cfg.ResolveDerived()
	require.Equal(t, explicitWS, cfg.WorkspaceBaseDir)
}
