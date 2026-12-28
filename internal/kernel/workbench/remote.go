package workbench

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/remote"
)

func isRemoteTool(name string) bool {
	switch name {
	case "remote_nodes", "remote_exec", "remote_task", "remote_read", "remote_write":
		return true
	default:
		return false
	}
}

func remoteInt(args map[string]string, key string, fallback, min, max int) (int, error) {
	raw := strings.TrimSpace(args[key])
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < min || value > max {
		return 0, fmt.Errorf("%w: %s must be an integer from %d to %d", policy.ErrInvalidInput, key, min, max)
	}
	return value, nil
}

const remoteApprovalTimeout = 5 * time.Minute

func remoteRequestTimeout(waitSeconds int) time.Duration {
	return time.Duration(waitSeconds+15) * time.Second
}

func (s *Service) nativeRemote(ctx context.Context, r actor.RunRequest, name string, args map[string]string) (any, error) {
	if s.remoteTools == nil {
		return nil, errors.New("remote device service unavailable")
	}
	userID := r.Tenant.UserID
	if name == "remote_nodes" {
		return s.remoteTools.List(userID), nil
	}
	nodeID := strings.TrimSpace(args["nodeId"])
	if nodeID == "" {
		return nil, policy.ErrInvalidInput
	}
	switch name {
	case "remote_exec":
		wait, err := remoteInt(args, "wait", remote.DefaultExecWait, 0, 60)
		if err != nil {
			return nil, err
		}
		timeout, err := remoteInt(args, "timeout", remote.DefaultTimeoutSec, 1, remote.MaxTimeoutSec)
		if err != nil {
			return nil, err
		}
		req := remote.ExecRequest{Command: args["command"], Cwd: strings.TrimSpace(args["cwd"]), TimeoutSeconds: timeout}
		requestCtx, cancel := context.WithTimeout(ctx, remoteApprovalTimeout)
		defer cancel()
		var snapshot remote.TaskSnapshot
		if err := s.remoteTools.Request(requestCtx, userID, nodeID, remote.MethodExecStart, req, &snapshot); err != nil {
			return nil, err
		}
		if wait > 0 && snapshot.Status == "running" {
			waitCtx, waitCancel := context.WithTimeout(ctx, remoteRequestTimeout(wait))
			defer waitCancel()
			err := s.remoteTools.Request(waitCtx, userID, nodeID, remote.MethodTask, remote.TaskRequest{TaskID: snapshot.TaskID, Action: "wait", WaitSeconds: wait}, &snapshot)
			if err != nil {
				snapshot.Status = "unknown"
				snapshot.Error = "task continues on the remote computer; poll with remote_task: " + err.Error()
			}
		}
		return snapshot, nil
	case "remote_task":
		action := strings.TrimSpace(args["action"])
		if action == "" {
			action = "status"
		}
		if action != "status" && action != "wait" && action != "kill" {
			return nil, policy.ErrInvalidInput
		}
		wait, err := remoteInt(args, "wait", remote.DefaultExecWait, 0, 60)
		if err != nil {
			return nil, err
		}
		timeout := remoteRequestTimeout(wait)
		if action == "kill" {
			timeout = remoteApprovalTimeout
		}
		requestCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		var snapshot remote.TaskSnapshot
		err = s.remoteTools.Request(requestCtx, userID, nodeID, remote.MethodTask, remote.TaskRequest{TaskID: args["taskId"], Action: action, WaitSeconds: wait}, &snapshot)
		return snapshot, err
	case "remote_read":
		requestCtx, cancel := context.WithTimeout(ctx, remoteApprovalTimeout)
		defer cancel()
		var result remote.ReadResult
		err := s.remoteTools.Request(requestCtx, userID, nodeID, remote.MethodRead, remote.ReadRequest{Path: args["path"]}, &result)
		return result, err
	case "remote_write":
		content, ok := args["content"]
		if !ok {
			return nil, fmt.Errorf("%w: content required", policy.ErrInvalidInput)
		}
		appendMode := false
		if raw := strings.TrimSpace(args["append"]); raw != "" {
			value, err := strconv.ParseBool(raw)
			if err != nil {
				return nil, policy.ErrInvalidInput
			}
			appendMode = value
		}
		requestCtx, cancel := context.WithTimeout(ctx, remoteApprovalTimeout)
		defer cancel()
		var result remote.WriteResult
		err := s.remoteTools.Request(requestCtx, userID, nodeID, remote.MethodWrite, remote.WriteRequest{Path: args["path"], Content: content, Append: appendMode}, &result)
		return result, err
	default:
		return nil, policy.ErrInvalidInput
	}
}
