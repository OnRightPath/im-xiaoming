package app_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"im-xiaoming/internal/adapter/isolated"
	"im-xiaoming/internal/app"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/tenant"
)

// The fixture is an actual ACP subprocess inside the network-less image. It
// rejects the handshake if any host tools, paths or hidden files are exposed.
const guestAgent = `
const fs=require('fs')
const input=require('readline').createInterface({input:process.stdin})
input.on('line', line=>{
 const {method,id,params:p}=JSON.parse(line)
 const respond=result=>console.log(JSON.stringify({jsonrpc:'2.0',id,result}))
 switch(method){
 case 'initialize':
 if(p.clientInfo||p.clientCapabilities.terminal||p.clientCapabilities.fs?.readTextFile)process.exit(2)
 respond({protocolVersion:1,agentCapabilities:{}});break
 case 'session/new':
 if(p.cwd!=='/workspace'||p.mcpServers.length)process.exit(3)
 respond({sessionId:'inside'});break
 case 'session/prompt':
 const text=p.prompt[0].text
 if(/Native Whiteboard|Agent Collaboration|host-only|private-user|UNRELATED/.test(text))process.exit(5)
 const names=fs.readdirSync('.').sort().join(',')
 let message
 if(text.includes("chat session title generator")) {
   if(names || !text.includes("please edit") || !text.includes("Review my edits."))process.exit(6)
   message="Guest title"
 } else if(text.includes("empty check")) {
   if(names || text.includes("please edit"))process.exit(7)
   message="Empty OK"
 } else if(text.includes("next check")) {
   if(names!=="b.txt" || fs.readFileSync("b.txt","utf8")!=="added" || !text.includes("please edit"))process.exit(8)
   message="Selection OK"
 } else {
   if(names!=="a.txt"||fs.readFileSync('a.txt','utf8')!=='dirty')process.exit(4)
   fs.writeFileSync('a.txt','reviewed')
   fs.writeFileSync('b.txt','added')
   message="Review my edits."
 }
 console.log(JSON.stringify({jsonrpc:'2.0',method:'session/update',params:{sessionId:'inside',update:{sessionUpdate:'agent_message_chunk',content:{type:'text',text:message}}}}))
 respond({stopReason:'end_turn'});break
 }
})`

func TestIsolatedProjectLifecycle(t *testing.T) {
	if os.Getenv("IM_TEST_ISOLATED") == "" {
		t.Skip("requires the isolated Docker image")
	}
	root := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(root, "data")
	cfg.WorkspaceBaseDir = filepath.Join(root, "ws")
	cfg.StudioAgentBin = buildStudioAgent(t)
	cfg.BootstrapPass = "temporary-test-admin"
	require.NoError(t, os.MkdirAll(cfg.DataDir, 0700))
	installed, err := isolated.Load(os.Getenv("IM_TEST_ISOLATED"))
	require.NoError(t, err)
	profile := isolated.Profile{ID: "isolated-test", Name: "Fixture", Command: []string{"node", "-e", guestAgent}, Image: installed["isolated-claude"].Image}
	profiles, err := json.Marshal([]isolated.Profile{profile})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(cfg.DataDir, "isolated-agents.json"), profiles, 0600))
	c, err := app.Build(cfg)
	require.NoError(t, err)
	defer func() { c.Close() }()
	u, err := c.Control.GetUserByUsername(cfg.BootstrapAdmin)
	require.NoError(t, err)
	tc := &tenant.Context{UserID: u.ID, Username: u.Username, Role: tenant.RoleAdmin, WorkspaceRoot: u.WorkspaceRoot, RuntimeRoot: filepath.Join(root, "runtime")}
	require.NoError(t, os.MkdirAll(tc.RuntimeRoot, 0700))
	dir := tc.WorkspaceRoot
	put := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0600))
	}
	get := func(name string) string {
		b, e := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, e)
		return string(b)
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		b, e := cmd.CombinedOutput()
		require.NoError(t, e, "%s", b)
		return string(b)
	}
	git("init", "-q")
	put("a.txt", "staged")
	put(".env", "hidden")
	put("CLAUDE.md", "host-only")
	git("add", "a.txt", ".env", "CLAUDE.md")
	put("a.txt", "dirty")
	put("untracked", "private")
	dispatch := func(name string, payload any) (map[string]any, error) {
		b, err := json.Marshal(payload)
		require.NoError(t, err)
		return c.Workbench.Dispatch(t.Context(), tc, name, b)
	}
	res, err := dispatch("thread.create", map[string]any{"workspaceId": "ws-default", "agentId": "isolated-test", "autoApprove": true, "title": "新对话"})
	require.NoError(t, err)
	thread := res["thread"].(projection.ThreadView).ID
	send := func(text string) *projection.TurnView {
		t.Helper()
		state, e := c.Proj.StateFor(u.ID)
		require.NoError(t, e)
		before, _ := state.ThreadTimeline(thread)
		_, e = dispatch("thread.send", map[string]any{"threadId": thread, "content": text})
		require.NoError(t, e)
		var turn *projection.TurnView
		require.Eventually(t, func() bool {
			turns, _ := state.ThreadTimeline(thread)
			if len(turns) < len(before)+2 {
				return false
			}
			turn = turns[len(before)+1]
			return len(turn.Permissions) > 0 || turn.Status != "streaming"
		}, 10*time.Second, 40*time.Millisecond)
		require.NotEmpty(t, turn.Permissions, turn.Content)
		require.Equal(t, "pending", turn.Permissions[0].Status)
		return turn
	}
	decide := func(turn *projection.TurnView, files []string, history bool) error {
		decision := map[string]any{"requestId": turn.Permissions[0].RequestID, "optionId": "allow_once"}
		if files != nil {
			decision["project"] = map[string]any{"files": files, "history": history}
		}
		_, e := dispatch("thread.permission.decide", decision)
		return e
	}
	completed := func(turn *projection.TurnView) *projection.TurnView {
		t.Helper()
		state, e := c.Proj.StateFor(u.ID)
		require.NoError(t, e)
		require.Eventually(t, func() bool {
			turns, _ := state.ThreadTimeline(thread)
			for _, v := range turns {
				if v.ID == turn.ID && v.Status != "streaming" {
					turn = v
					return true
				}
			}
			return false
		}, 20*time.Second, 40*time.Millisecond)
		return turn
	}
	turn := send("please edit /home/private-user/path")
	require.Equal(t, "dirty", get("a.txt"))
	for _, invalid := range [][]string{nil, {"untracked"}, {".env"}, {"a.txt", "a.txt"}} {
		require.Error(t, decide(turn, invalid, false))
	}
	require.NoError(t, decide(turn, []string{"a.txt"}, false))
	turn = completed(turn)
	require.Equal(t, "done", turn.Status, turn.Content)
	require.NotNil(t, turn.Patch)
	require.Equal(t, "dirty", get("a.txt"))
	state, err := c.Proj.StateFor(u.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		th, _ := state.GetThread(thread)
		return th.Title == "Guest title"
	}, 10*time.Second, 40*time.Millisecond)
	c.Close()
	c, err = app.Build(cfg)
	require.NoError(t, err)
	patch := func(action string) (map[string]any, error) {
		return dispatch("workspace.patch", map[string]any{"workspaceId": "ws-default", "threadId": thread, "turnId": turn.ID, "id": turn.Patch.ID, "digest": turn.Patch.Digest, "action": action})
	}
	res, err = patch("preview")
	require.NoError(t, err)
	require.Len(t, res["edits"], 2)
	put("a.txt", "user")
	_, err = patch("accept")
	require.Error(t, err)
	require.Equal(t, "user", get("a.txt"))
	put("a.txt", "dirty")
	_, err = patch("accept")
	require.NoError(t, err)
	require.Equal(t, "reviewed", get("a.txt"))
	require.Equal(t, "added", get("b.txt"))
	require.Equal(t, "staged", git("show", ":a.txt"))
	_, err = patch("accept")
	require.Error(t, err)
	c.Close()
	c, err = app.Build(cfg)
	require.NoError(t, err)
	next := send("next check")
	require.NoError(t, decide(next, []string{"b.txt"}, true))
	require.Equal(t, "Selection OK", completed(next).Content)
	empty := send("empty check")
	require.NoError(t, decide(empty, []string{}, false))
	require.Equal(t, "Empty OK", completed(empty).Content)
	put("untracked", "keep")
	_, err = patch("rollback")
	require.NoError(t, err)
	require.Equal(t, "dirty", get("a.txt"))
	require.Equal(t, "keep", get("untracked"))
	require.NoFileExists(t, filepath.Join(dir, "b.txt"))
	require.NotEmpty(t, git("for-each-ref", "refs/im-xiaoming/snapshots"))
	stale := send("UNRELATED")
	require.Error(t, decide(stale, []string{"b.txt"}, false))
	profile.Command = []string{"node", "-e", guestAgent + "\n// changed"}
	_, err = dispatch("admin.isolated.profile.update", profile)
	require.NoError(t, err)
	require.NoError(t, decide(stale, []string{}, false))
	require.NotEqual(t, "done", completed(stale).Status)
	rejected := send("UNRELATED")
	_, err = dispatch("thread.permission.decide", map[string]any{"requestId": rejected.Permissions[0].RequestID, "optionId": "reject_once"})
	require.NoError(t, err)
	require.NotEqual(t, "done", completed(rejected).Status)

}
