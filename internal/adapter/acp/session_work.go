package acp

// Decode only paired activity signals from session_info_update._meta.
// Extension names identify the wire format even for custom ACP launchers.
// No provider payload or task identifier leaves this adapter.
type sessionWork struct {
	active      map[string]struct{}
	pauseReason string
}

func (w sessionWork) goalSnapshot() sessionWork {
	if _, active := w.active["goal"]; active {
		return sessionWork{active: map[string]struct{}{"goal": {}}}
	}
	return sessionWork{}
}

func (w *sessionWork) set(key string, running bool) {
	if !running {
		delete(w.active, key)
		return
	}
	if w.active == nil {
		w.active = make(map[string]struct{})
	}
	w.active[key] = struct{}{}
}

func (w *sessionWork) apply(meta map[string]any) {
	if goal, present := meta["goal"]; present {
		w.applyGoal(goal)
	}
	if codex, ok := meta["codex"].(map[string]any); ok {
		// A thread can go idle between autonomous turns of the same goal.
		status, _ := codex["threadStatus"].(map[string]any)
		switch status["type"] {
		case "active":
			w.set("codex.thread", true)
		case "idle":
			w.set("codex.thread", false)
		case "systemError", "notLoaded":
			w.set("codex.thread", false)
			w.set("goal", false)
			w.pauseReason = "blocked"
		}
	}
	if pi, ok := meta["piAcp"].(map[string]any); ok {
		if running, ok := pi["running"].(bool); ok {
			w.set("pi", running)
		}
	}
	if dsh, ok := meta["dsh"].(map[string]any); ok && dsh["event"] == "subagent/lifecycle" {
		child, _ := dsh["subagent"].(map[string]any)
		id, _ := child["runId"].(string)
		state, _ := child["state"].(string)
		if id != "" && (state == "started" || state == "finished") {
			w.set("dsh."+id, state == "started")
		}
	}
}

func (w *sessionWork) applyGoal(value any) {
	goal, _ := value.(map[string]any)
	status, _ := goal["status"].(string)
	if value == nil { // Explicit null clears a goal. Malformed snapshots do not.
		status = "complete"
	}
	switch status {
	case "active", "complete":
		w.set("goal", status == "active")
		w.pauseReason = ""
	case "paused", "blocked", "limited":
		w.set("goal", false)
		w.pauseReason = status
	}
}
