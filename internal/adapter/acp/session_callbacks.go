package acp

import (
	"context"

	sdk "github.com/coder/acp-go-sdk"

	"im-xiaoming/internal/kernel/tenant"
)

// sessionCallbacks is the only entry point for requests from an ACP process.
// An idle process and a metadata-only session cannot use any host capability.
type sessionCallbacks struct{ *connClient }

func dispatchSession[R any](c *connClient, id sdk.SessionId, call func() (R, error)) (R, error) {
	c.callbackMu.RLock()
	defer c.callbackMu.RUnlock()
	c.stateMu.RLock()
	active := id != "" && string(id) == c.acpSessionID && c.turn != nil
	c.stateMu.RUnlock()
	if !active {
		var empty R
		return empty, tenant.ErrForbidden
	}
	return call()
}

func (s sessionCallbacks) ReadTextFile(ctx context.Context, req sdk.ReadTextFileRequest) (sdk.ReadTextFileResponse, error) {
	return dispatchSession(s.connClient, req.SessionId, func() (sdk.ReadTextFileResponse, error) { return s.connClient.ReadTextFile(ctx, req) })
}

func (s sessionCallbacks) WriteTextFile(ctx context.Context, req sdk.WriteTextFileRequest) (sdk.WriteTextFileResponse, error) {
	return dispatchSession(s.connClient, req.SessionId, func() (sdk.WriteTextFileResponse, error) { return s.connClient.WriteTextFile(ctx, req) })
}

func (s sessionCallbacks) CreateTerminal(ctx context.Context, req sdk.CreateTerminalRequest) (sdk.CreateTerminalResponse, error) {
	return dispatchSession(s.connClient, req.SessionId, func() (sdk.CreateTerminalResponse, error) { return s.connClient.CreateTerminal(ctx, req) })
}

func (s sessionCallbacks) TerminalOutput(ctx context.Context, req sdk.TerminalOutputRequest) (sdk.TerminalOutputResponse, error) {
	return dispatchSession(s.connClient, req.SessionId, func() (sdk.TerminalOutputResponse, error) { return s.connClient.TerminalOutput(ctx, req) })
}

func (s sessionCallbacks) KillTerminal(ctx context.Context, req sdk.KillTerminalRequest) (sdk.KillTerminalResponse, error) {
	return dispatchSession(s.connClient, req.SessionId, func() (sdk.KillTerminalResponse, error) { return s.connClient.KillTerminal(ctx, req) })
}

func (s sessionCallbacks) ReleaseTerminal(ctx context.Context, req sdk.ReleaseTerminalRequest) (sdk.ReleaseTerminalResponse, error) {
	return dispatchSession(s.connClient, req.SessionId, func() (sdk.ReleaseTerminalResponse, error) { return s.connClient.ReleaseTerminal(ctx, req) })
}

func (s sessionCallbacks) WaitForTerminalExit(ctx context.Context, req sdk.WaitForTerminalExitRequest) (sdk.WaitForTerminalExitResponse, error) {
	return dispatchSession(s.connClient, req.SessionId, func() (sdk.WaitForTerminalExitResponse, error) { return s.connClient.WaitForTerminalExit(ctx, req) })
}

func (s sessionCallbacks) RequestPermission(ctx context.Context, req sdk.RequestPermissionRequest) (sdk.RequestPermissionResponse, error) {
	return dispatchSession(s.connClient, req.SessionId, func() (sdk.RequestPermissionResponse, error) { return s.connClient.RequestPermission(ctx, req) })
}
