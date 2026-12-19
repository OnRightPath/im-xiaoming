package pty

import (
	"io"
	"strings"
	"testing"
	"time"

	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/tenant"
)

func TestInteractivePTY(t *testing.T) {
	root := t.TempDir()
	tc := &tenant.Context{UserID: 2, Username: "alice", Role: tenant.RoleUser, WorkspaceRoot: root + "/ws", RuntimeRoot: root + "/runtime", SkillsRoot: root + "/skills"}
	if err := tc.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	sess, err := Start(&policy.Gate{}, sandbox.NewEngine(sandbox.ModeDisabled, false), tc, tc.WorkspaceRoot, 24, 80)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Resize(30, 90); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write([]byte("echo result=$((6*7)); stty size; exit\r")); err != nil {
		t.Fatal(err)
	}
	output := make(chan string, 1)
	go func() { data, _ := io.ReadAll(sess); output <- string(data) }()
	select {
	case data := <-output:
		if !strings.Contains(data, "result=42") || !strings.Contains(data, "30 90") {
			t.Fatalf("unexpected output %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shell timed out")
	}
}
