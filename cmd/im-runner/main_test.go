package main

import (
	"strings"
	"testing"
)

func TestChildEnvironmentDropsImageCredentialsAndForcesEgressProxy(t *testing.T) {
	env := childEnvironment([]string{
		"PATH=/usr/bin",
		"HOME=/tmp/home",
		"ANTHROPIC_API_KEY=baked-key",
		"CLAUDE_CODE_OAUTH_TOKEN=baked-token",
		"AWS_ACCESS_KEY_ID=baked-id",
		"AWS_SECRET_ACCESS_KEY=baked-secret",
		"HTTP_PROXY=http://untrusted-proxy",
		"NO_PROXY=*",
	}, map[string]string{"ANTHROPIC_API_KEY": "approved-key"}, "http://127.0.0.1:12345")
	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{"baked-key", "baked-token", "baked-id", "baked-secret", "untrusted-proxy", "NO_PROXY=*"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("inherited environment contains %q: %s", forbidden, joined)
		}
	}
	for _, required := range []string{"ANTHROPIC_API_KEY=approved-key", "HTTP_PROXY=http://127.0.0.1:12345", "HTTPS_PROXY=http://127.0.0.1:12345", "NO_PROXY=localhost,127.0.0.1", "PATH=/usr/bin", "HOME=/tmp/home"} {
		if !strings.Contains(joined, required) {
			t.Fatalf("required environment entry %q missing: %s", required, joined)
		}
	}
}
