package acp

import (
	"bufio"
	"context"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/tenant"
)

const maxReadTextFileBytes = 4 * 1024 * 1024 // 4 MiB response cap for ACP ReadTextFile

func (c *connClient) emit(ev actor.StreamEvent) {
	c.stateMu.RLock()
	t := c.turn
	c.stateMu.RUnlock()
	if t != nil && t.req.OnEvent != nil {
		t.req.OnEvent(ev)
	}
}

func (c *connClient) emitMessageText(t *turnTrack, txt string) {
	if txt != "" && t != nil && t.req.OnEvent != nil {
		t.req.OnEvent(actor.StreamEvent{Type: "text_delta", Data: map[string]string{"text": txt}})
	}
}

func (c *connClient) SessionUpdate(_ context.Context, n sdk.SessionNotification) error {
	c.callbackMu.RLock()
	defer c.callbackMu.RUnlock()
	u := n.Update
	c.stateMu.RLock()
	curTurn := c.turn
	curSID := c.acpSessionID
	c.stateMu.RUnlock()
	// An agent can send commands before the response to session/new.
	// Stage only those lists, indexed by the as-yet unconfirmed session ID.
	if curSID == "" {
		if n.SessionId == "" || u.AvailableCommandsUpdate == nil {
			return nil
		}
	} else if string(n.SessionId) != curSID {
		return nil
	}
	switch {
	case u.SessionInfoUpdate != nil:
		c.stateMu.Lock()
		c.sessionWork.apply(u.SessionInfoUpdate.Meta)
		curTurn = c.turn
		c.stateMu.Unlock()
		if curTurn != nil {
			curTurn.lifecycle.observe(u.SessionInfoUpdate.Meta)
		}
	case u.AgentMessageChunk != nil && u.AgentMessageChunk.Content.Text != nil:
		txt := u.AgentMessageChunk.Content.Text.Text
		if curTurn == nil {
			return nil
		}
		// agy 1.6 can report a transport failure as a single text chunk
		// followed by end_turn. Do not classify replies quoting the warning.
		if curTurn.req.Agent != nil && curTurn.req.Agent.Backend == "antigravity" && strings.TrimSpace(txt) != "" {
			curTurn.mu.Lock()
			curTurn.agyDenied = !curTurn.agyHasText && strings.TrimSpace(txt) == "⚠ PERMISSION_DENIED (code 403): The caller does not have permission"
			curTurn.agyExpired = !curTurn.agyHasText && strings.TrimSpace(txt) == "⚠ Authentication expired. Please log back in."
			curTurn.agyHasText = true
			curTurn.mu.Unlock()
		}
		if curTurn.codexPlan != nil {
			var entries []sdk.PlanEntry
			txt, entries = curTurn.codexPlan.consume(u.AgentMessageChunk)
			if entries != nil {
				c.publishPlan(curTurn, entries)
			}
		}
		c.emitMessageText(curTurn, txt)
	case u.AgentThoughtChunk != nil && u.AgentThoughtChunk.Content.Text != nil:
		txt := u.AgentThoughtChunk.Content.Text.Text
		if txt != "" {
			c.emit(actor.StreamEvent{Type: "thought_delta", Data: map[string]string{"text": txt}})
		}
	case u.ToolCall != nil:
		c.flushStream()
		tc := u.ToolCall
		title := tc.Title
		c.emitToolPlan(curTurn, string(tc.ToolCallId), title, tc.RawInput)
		c.emit(actor.StreamEvent{Type: "tool_call", Data: map[string]any{
			"toolCallId": string(tc.ToolCallId), "title": title, "kind": string(tc.Kind),
			"status": string(tc.Status), "rawInput": tc.RawInput, "rawOutput": tc.RawOutput,
		}})
	case u.ToolCallUpdate != nil:
		c.flushStream()
		tc := u.ToolCallUpdate
		m := map[string]any{"toolCallId": string(tc.ToolCallId)}
		if tc.RawInput != nil {
			m["rawInput"] = tc.RawInput
		}
		if tc.RawOutput != nil {
			m["rawOutput"] = tc.RawOutput
		}
		if tc.Title != nil {
			title := *tc.Title
			m["title"] = title
			c.emitToolPlan(curTurn, string(tc.ToolCallId), title, tc.RawInput)
		} else {
			c.emitToolPlan(curTurn, string(tc.ToolCallId), "", tc.RawInput)
		}
		if tc.Kind != nil {
			m["kind"] = string(*tc.Kind)
		}
		if tc.Status != nil {
			m["status"] = string(*tc.Status)
		}
		c.emit(actor.StreamEvent{Type: "tool_update", Data: m})
	case u.Plan != nil:
		c.flushStream()
		c.emitPlanEntries(curTurn, u.Plan.Entries)
	case u.PlanUpdate != nil:
		c.flushStream()
		plan := u.PlanUpdate.Plan
		switch {
		case plan.Items != nil:
			c.emitPlanEntries(curTurn, plan.Items.Entries)
		case plan.Markdown != nil:
			c.emitPlanEntries(curTurn, markdownPlanEntries(plan.Markdown.Content))
		default:
			c.emitPlanEntries(curTurn, nil)
		}
	case u.PlanRemoved != nil:
		c.flushStream()
		c.emitPlanEntries(curTurn, nil)
	case u.AvailableCommandsUpdate != nil:
		cmds := make([]actor.SlashCommand, 0, len(u.AvailableCommandsUpdate.AvailableCommands))
		for _, cmd := range u.AvailableCommandsUpdate.AvailableCommands {
			name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
			if !actor.IsSlashCommand("/"+name) || strings.ContainsAny(name, " \t\r\n") {
				continue
			}
			command := actor.SlashCommand{Name: name, Description: cmd.Description}
			if cmd.Input != nil && cmd.Input.Unstructured != nil {
				command.InputHint = cmd.Input.Unstructured.Hint
			}
			cmds = append(cmds, command)
		}
		c.stateMu.Lock()
		if c.acpSessionID == "" && c.pendingCommands != nil && len(c.pendingCommands) < 8 {
			c.pendingCommands[n.SessionId] = cmds
			c.stateMu.Unlock()
			return nil
		}
		if string(n.SessionId) != c.acpSessionID || c.meta == nil {
			c.stateMu.Unlock()
			return nil
		}
		c.meta.Commands = cmds
		if c.commandsReady != nil {
			close(c.commandsReady)
			c.commandsReady = nil
		}
		c.stateMu.Unlock()
	case u.ConfigOptionUpdate != nil:
		updated := extractConfigOptions(u.ConfigOptionUpdate.ConfigOptions)
		c.stateMu.Lock()
		c.applyConfigOptionsLocked(updated)
		c.stateMu.Unlock()
	case u.CurrentModeUpdate != nil:
		c.stateMu.Lock()
		c.meta.CurrentMode = string(u.CurrentModeUpdate.CurrentModeId)
		c.appliedMode = c.meta.CurrentMode
		c.stateMu.Unlock()
	case u.UsageUpdate != nil:
		if curTurn == nil {
			return nil
		}
		used, size := int64(u.UsageUpdate.Used), int64(u.UsageUpdate.Size)
		var newSessionCost *float64
		curTurn.mu.Lock()
		changed := used >= 0 && size >= 0 && (used > 0 || size > 0) &&
			(used != curTurn.contextUsed || size != curTurn.contextSize)
		if changed {
			curTurn.contextUsed, curTurn.contextSize = used, size
		}
		if u.UsageUpdate.Cost != nil {
			curr := strings.TrimSpace(u.UsageUpdate.Cost.Currency)
			amt := u.UsageUpdate.Cost.Amount
			if strings.EqualFold(curr, "USD") && amt >= 0 && !math.IsNaN(amt) && !math.IsInf(amt, 0) {
				curTurn.costUSD = 0
				if curTurn.costBaseMissing || amt < curTurn.costBaseUSD {
					curTurn.costBaseUSD = amt
					curTurn.costBaseMissing = false
					curTurn.costReported = false
				} else {
					curTurn.costReported = true
					curTurn.costUSD = amt - curTurn.costBaseUSD
				}
				v := amt
				newSessionCost = &v
			}
		}
		curTurn.mu.Unlock()
		if newSessionCost != nil {
			c.stateMu.Lock()
			if c.turn == curTurn {
				c.sessionCostUSD = *newSessionCost
				c.sessionCostMissing = false
			}
			c.stateMu.Unlock()
		}
		if changed && curTurn.req.OnEvent != nil {
			curTurn.req.OnEvent(actor.StreamEvent{Type: "context", Data: map[string]int64{
				"contextUsed": used, "contextSize": size,
			}})
		}
	}
	return nil
}

func (c *connClient) RequestPermission(ctx context.Context, req sdk.RequestPermissionRequest) (sdk.RequestPermissionResponse, error) {
	c.stateMu.RLock()
	t := c.turn
	c.stateMu.RUnlock()
	if c.noHostTools || (c.agent.IsIsolated() && (t == nil || t.req.Profile != actor.ProfileChat)) {
		return sdk.RequestPermissionResponse{Outcome: sdk.RequestPermissionOutcome{Cancelled: &sdk.RequestPermissionOutcomeCancelled{}}}, nil
	}
	if t != nil && t.req.Profile == actor.ProfileChat {
		var always sdk.PermissionOptionId
		for _, opt := range req.Options {
			if opt.Kind == sdk.PermissionOptionKindAllowAlways {
				always = opt.OptionId
			}
			if opt.Kind == sdk.PermissionOptionKindAllowOnce && opt.OptionId != "" {
				return sdk.RequestPermissionResponse{
					Outcome: sdk.RequestPermissionOutcome{Selected: &sdk.RequestPermissionOutcomeSelected{OptionId: opt.OptionId}},
				}, nil
			}
		}
		if always != "" {
			return sdk.RequestPermissionResponse{Outcome: sdk.RequestPermissionOutcome{Selected: &sdk.RequestPermissionOutcomeSelected{OptionId: always}}}, nil
		}
		return sdk.RequestPermissionResponse{Outcome: sdk.RequestPermissionOutcome{Cancelled: &sdk.RequestPermissionOutcomeCancelled{}}}, nil
	}

	reqID := uuid.NewString()
	ch := c.adapter.policy.RegisterActorApproval(reqID, c.policyUserID(), c.tc.UserID, c.threadID)
	defer c.adapter.policy.UnregisterApproval(reqID)

	opts := make([]map[string]any, 0, len(req.Options))
	for _, opt := range req.Options {
		opts = append(opts, map[string]any{"optionId": string(opt.OptionId), "name": opt.Name, "kind": string(opt.Kind)})
	}
	payload := map[string]any{
		"requestId":  reqID,
		"toolCallId": string(req.ToolCall.ToolCallId),
		"rawInput":   req.ToolCall.RawInput,
		"options":    opts,
	}
	if req.ToolCall.Title != nil {
		payload["title"] = *req.ToolCall.Title
	}
	if req.ToolCall.Kind != nil {
		payload["kind"] = string(*req.ToolCall.Kind)
	}
	c.emit(actor.StreamEvent{Type: "permission_request", Data: payload})

	select {
	case optID := <-ch:
		if optID == "" {
			return sdk.RequestPermissionResponse{Outcome: sdk.RequestPermissionOutcome{Cancelled: &sdk.RequestPermissionOutcomeCancelled{}}}, nil
		}
		return sdk.RequestPermissionResponse{Outcome: sdk.RequestPermissionOutcome{Selected: &sdk.RequestPermissionOutcomeSelected{OptionId: sdk.PermissionOptionId(optID)}}}, nil
	case <-ctx.Done():
		return sdk.RequestPermissionResponse{Outcome: sdk.RequestPermissionOutcome{Cancelled: &sdk.RequestPermissionOutcomeCancelled{}}}, nil
	}
}

func (c *connClient) ReadTextFile(ctx context.Context, req sdk.ReadTextFileRequest) (sdk.ReadTextFileResponse, error) {
	if !c.hostToolsEnabled() {
		return sdk.ReadTextFileResponse{}, tenant.ErrForbidden
	}
	target := req.Path
	if !filepath.IsAbs(target) {
		target = filepath.Join(c.cwd, target)
	}
	safePath, err := c.tc.ResolveWorkspacePath(target)
	if err != nil {
		return sdk.ReadTextFileResponse{}, err
	}
	var content string
	if !c.tc.IsAdmin() || strings.TrimSpace(c.tc.ScopedWorkspaceRoot) != "" {
		wsRoot, rel, relErr := resolveTenantWorkspaceRel(c.tc, safePath)
		if relErr != nil {
			return sdk.ReadTextFileResponse{}, relErr
		}
		content, err = readBoundedTextLinesInRoot(wsRoot, rel, req.Line, req.Limit, maxReadTextFileBytes)
	} else {
		content, err = readBoundedTextLines(safePath, req.Line, req.Limit, maxReadTextFileBytes)
	}
	if err != nil {
		return sdk.ReadTextFileResponse{}, err
	}
	return sdk.ReadTextFileResponse{Content: content}, nil
}

func resolveTenantWorkspaceRel(tc *tenant.Context, safePath string) (string, string, error) {
	if tc == nil {
		return "", "", tenant.ErrPathEscape
	}
	baseRoot := strings.TrimSpace(tc.WorkspaceRoot)
	if strings.TrimSpace(tc.ScopedWorkspaceRoot) != "" {
		baseRoot = strings.TrimSpace(tc.ScopedWorkspaceRoot)
	}
	if baseRoot == "" {
		return "", "", tenant.ErrPathEscape
	}
	wsRoot, err := tenant.ResolveInside(baseRoot, ".")
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(wsRoot, safePath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", "", tenant.ErrPathEscape
	}
	return wsRoot, rel, nil
}

func readBoundedTextLinesInRoot(rootDir, relPath string, linePtr, limitPtr *int, maxBytes int) (string, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", err
	}
	defer root.Close()

	f, err := root.OpenFile(relPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return readBoundedTextLinesFromFile(f, linePtr, limitPtr, maxBytes)
}

func readBoundedTextLines(path string, linePtr, limitPtr *int, maxBytes int) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return readBoundedTextLinesFromFile(f, linePtr, limitPtr, maxBytes)
}

func readBoundedTextLinesFromFile(f *os.File, linePtr, limitPtr *int, maxBytes int) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", tenant.ErrNotRegularFile
	}

	startLine := 1
	if linePtr != nil && *linePtr > 1 {
		startLine = *linePtr
	}
	hasLimit := false
	limit := 0
	if limitPtr != nil {
		hasLimit = true
		limit = *limitPtr
		if limit <= 0 {
			return "", nil
		}
	}

	r := bufio.NewReaderSize(f, 64*1024)
	curLine := 1
	for curLine < startLine {
		_, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		curLine++
	}

	var out strings.Builder
	linesRead := 0
	truncatedByCap := false
	for {
		if hasLimit && linesRead >= limit {
			break
		}
		if maxBytes > 0 && out.Len() >= maxBytes {
			truncatedByCap = true
			break
		}
		lineHasData := false
		reachedEOF := false
		hitCap := false
		for {
			chunk, err := r.ReadSlice('\n')
			if len(chunk) > 0 {
				lineHasData = true
				if maxBytes > 0 {
					remaining := maxBytes - out.Len()
					if remaining <= 0 {
						hitCap = true
						break
					}
					if len(chunk) > remaining {
						chunk = trimUTF8End(chunk[:remaining])
						hitCap = true
					}
					out.Write(chunk)
				} else {
					out.Write(chunk)
				}
			}
			if hitCap {
				break
			}
			if err == bufio.ErrBufferFull {
				if maxBytes > 0 && out.Len() >= maxBytes {
					hitCap = true
					break
				}
				continue
			}
			if err == io.EOF {
				reachedEOF = true
				break
			}
			if err != nil {
				return "", err
			}
			break
		}
		if lineHasData {
			linesRead++
		}
		if hitCap {
			truncatedByCap = true
			break
		}
		if reachedEOF {
			break
		}
	}
	res := out.String()
	if truncatedByCap {
		res = string(trimUTF8End([]byte(res)))
	}
	return res, nil
}

func (c *connClient) WriteTextFile(_ context.Context, req sdk.WriteTextFileRequest) (sdk.WriteTextFileResponse, error) {
	if !c.hostToolsEnabled() || (c.tc != nil && c.tc.ScopedWorkspaceReadOnly) {
		return sdk.WriteTextFileResponse{}, tenant.ErrForbidden
	}
	target := req.Path
	content := req.Content
	if !filepath.IsAbs(target) {
		target = filepath.Join(c.cwd, target)
	}
	safePath, err := c.tc.ResolveWorkspacePath(target)
	if err != nil {
		return sdk.WriteTextFileResponse{}, err
	}
	if !c.tc.IsAdmin() || strings.TrimSpace(c.tc.ScopedWorkspaceRoot) != "" {
		wsRoot, rel, relErr := resolveTenantWorkspaceRel(c.tc, safePath)
		if relErr != nil {
			return sdk.WriteTextFileResponse{}, relErr
		}
		return sdk.WriteTextFileResponse{}, tenant.AtomicWriteFileInRoot(wsRoot, rel, []byte(content), 0o644)
	}
	if err := os.MkdirAll(filepath.Dir(safePath), 0o755); err != nil {
		return sdk.WriteTextFileResponse{}, err
	}
	return sdk.WriteTextFileResponse{}, os.WriteFile(safePath, []byte(content), 0o644)
}
