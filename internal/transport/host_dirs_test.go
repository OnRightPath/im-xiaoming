package transport_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
)

func TestTransport_HostDirsBrowseAndTenantContainment(t *testing.T) {
	tmp := t.TempDir()
	projectsDir := filepath.Join(tmp, "host-projects")
	require.NoError(t, os.MkdirAll(filepath.Join(projectsDir, "alpha", ".git"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(projectsDir, "beta", "nested"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(projectsDir, ".hidden"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(projectsDir, "_archives"), 0o755))

	outsideDir := filepath.Join(tmp, "outside-secret")
	require.NoError(t, os.MkdirAll(outsideDir, 0o755))

	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.WorkspaceBaseDir = filepath.Join(tmp, "workspaces")
	cfg.AdminProjectsDir = projectsDir
	cfg.BootstrapPass = "test-admin-pass-123"
	cfg.SandboxMode = "strict"

	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer c.Close()

	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	login := func(username, password string) string {
		body, _ := json.Marshal(map[string]string{"username": username, "password": password})
		resp, err := http.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out struct {
			Token string `json:"token"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		require.NotEmpty(t, out.Token)
		return out.Token
	}

	adminToken := login(cfg.BootstrapAdmin, cfg.BootstrapPass)

	// Create a non-admin member via admin.user.create.
	createUserBody, _ := json.Marshal(map[string]any{
		"type": "admin.user.create",
		"payload": map[string]any{
			"username":      "alice",
			"displayName":   "Alice",
			"password":      "alice-pass-123",
			"role":          "user",
			"quotaLimitDay": 5,
		},
	})
	createReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cmd", bytes.NewReader(createUserBody))
	createReq.Header.Set("Authorization", "Bearer "+adminToken)
	createReq.Header.Set("Content-Type", "application/json")
	createResp, err := http.DefaultClient.Do(createReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, createResp.StatusCode)
	_ = createResp.Body.Close()

	aliceToken := login("alice", "alice-pass-123")
	aliceRoot := filepath.Join(cfg.WorkspaceBaseDir, "alice")
	require.NoError(t, os.MkdirAll(filepath.Join(aliceRoot, "notes", "2026"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(aliceRoot, "repo", ".git"), 0o755))
	require.NoError(t, os.Symlink(outsideDir, filepath.Join(aliceRoot, "escape-link")))

	queryDirs := func(token, rawPath string) (int, struct {
		Base   string `json:"base"`
		Parent string `json:"parent"`
		Root   string `json:"root"`
		Dirs   []struct {
			Name  string `json:"name"`
			Path  string `json:"path"`
			IsGit bool   `json:"isGit"`
		} `json:"dirs"`
		Error string `json:"error"`
	}) {
		endpoint := srv.URL + "/api/query/host-dirs"
		if rawPath != "" {
			endpoint += "?path=" + url.QueryEscape(rawPath)
		}
		req, _ := http.NewRequest(http.MethodGet, endpoint, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var out struct {
			Base   string `json:"base"`
			Parent string `json:"parent"`
			Root   string `json:"root"`
			Dirs   []struct {
				Name  string `json:"name"`
				Path  string `json:"path"`
				IsGit bool   `json:"isGit"`
			} `json:"dirs"`
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 1. Admin default root lists AdminProjectsDir, filtering dotdirs and _archives, detecting .git.
	code, adminRes := queryDirs(adminToken, "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, projectsDir, adminRes.Base)
	require.Equal(t, filepath.Dir(projectsDir), adminRes.Parent)
	require.Equal(t, "", adminRes.Root)
	require.Len(t, adminRes.Dirs, 2)
	require.Equal(t, "alpha", adminRes.Dirs[0].Name)
	require.True(t, adminRes.Dirs[0].IsGit)
	require.Equal(t, "beta", adminRes.Dirs[1].Name)
	require.False(t, adminRes.Dirs[1].IsGit)

	// 2. Admin can drill down into subdirectories.
	code, adminSub := queryDirs(adminToken, filepath.Join(projectsDir, "beta"))
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, projectsDir, adminSub.Parent)
	require.Len(t, adminSub.Dirs, 1)
	require.Equal(t, "nested", adminSub.Dirs[0].Name)

	// 3. Non-admin default root is strictly contained inside alice's WorkspaceRoot, parent is empty, escape symlink skipped.
	code, aliceRes := queryDirs(aliceToken, "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, aliceRoot, aliceRes.Base)
	require.Equal(t, aliceRoot, aliceRes.Root)
	require.Equal(t, "", aliceRes.Parent)
	require.Len(t, aliceRes.Dirs, 2)
	require.Equal(t, "notes", aliceRes.Dirs[0].Name)
	require.Equal(t, "repo", aliceRes.Dirs[1].Name)
	require.True(t, aliceRes.Dirs[1].IsGit)

	// 4. Non-admin can drill into subdirectories inside WorkspaceRoot and get parent back to WorkspaceRoot.
	code, aliceSub := queryDirs(aliceToken, "notes")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, filepath.Join(aliceRoot, "notes"), aliceSub.Base)
	require.Equal(t, aliceRoot, aliceSub.Parent)
	require.Len(t, aliceSub.Dirs, 1)
	require.Equal(t, "2026", aliceSub.Dirs[0].Name)

	// 5. Non-admin cannot escape WorkspaceRoot via traversal, absolute path, or symlink.
	for _, attempt := range []string{"..", "../admin", projectsDir, outsideDir, "escape-link"} {
		cStatus, _ := queryDirs(aliceToken, attempt)
		require.Equal(t, http.StatusForbidden, cStatus, "attempt=%q should be forbidden", attempt)
	}
}
