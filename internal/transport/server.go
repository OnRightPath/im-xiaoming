package transport

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/adapter/preview"
	"im-xiaoming/internal/adapter/pricing"
	"im-xiaoming/internal/adapter/quota"
	"im-xiaoming/internal/adapter/sysmon"
	"im-xiaoming/internal/config"
	"im-xiaoming/internal/kernel/actor"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/projection"
	"im-xiaoming/internal/kernel/sandbox"
	"im-xiaoming/internal/kernel/scheduler"
	"im-xiaoming/internal/kernel/share"
	"im-xiaoming/internal/kernel/workbench"
	"im-xiaoming/internal/kernel/workspace"
	"im-xiaoming/internal/remote"
	"im-xiaoming/internal/store"
	"im-xiaoming/internal/webui"
)

type Server struct {
	streams    sync.Map // *websocket.Conn -> user ID
	ptyStreams sync.Map // *websocket.Conn -> ptyStreamMeta
	searchBusy sync.Map
	cfg        config.Config
	auth       *AuthService
	agentAuth  *acp.AgentAuth
	control    *store.ControlStore
	journal    *journal.Engine
	proj       *projection.Engine
	workspace  *workspace.Manager
	policy     *policy.Gate
	sandbox    *sandbox.Engine
	actor      *actor.Runtime
	workbench  *workbench.Service
	scheduler  *scheduler.Service
	pricing    *pricing.Syncer
	quota      *quota.Reader
	shares     *share.Index
	shareHub   *ShareHub
	remoteHub  *remote.Hub
	btwMu      sync.Mutex
	btwActive  map[int64]int
	sysmon     *sysmon.Collector
	preview    *preview.Converter
	mux        *http.ServeMux
}

func NewServer(
	cfg config.Config,
	auth *AuthService,
	ctrl *store.ControlStore,
	j *journal.Engine,
	p *projection.Engine,
	ws *workspace.Manager,
	gate *policy.Gate,
	sb *sandbox.Engine,
	rt *actor.Runtime,
	wb *workbench.Service,
	pr *pricing.Syncer,
	qr *quota.Reader,
) *Server {
	s := &Server{
		cfg:       cfg,
		auth:      auth,
		control:   ctrl,
		journal:   j,
		proj:      p,
		workspace: ws,
		policy:    gate,
		sandbox:   sb,
		actor:     rt,
		workbench: wb,
		pricing:   pr,
		quota:     qr,
		remoteHub: remote.NewHub(),
		sysmon:    sysmon.NewCollector(),
		preview:   preview.NewConverter(filepath.Join(cfg.DataDir, "runtime", "preview-cache")),
		mux:       http.NewServeMux(),
	}
	if wb != nil {
		wb.SetRemoteTools(s.remoteHub)
	}
	s.registerRoutes()
	return s
}

func (s *Server) InitShareHub(idx *share.Index) *ShareHub {
	s.shares = idx
	if idx == nil {
		return nil
	}
	hub := NewShareHub(s, idx, s.journal, s.proj)
	s.shareHub = hub
	if s.workbench != nil {
		s.workbench.SetShareControl(idx, hub)
	}
	return hub
}

func (s *Server) CloseShareHub() {
	if s.shareHub != nil {
		s.shareHub.Close()
	}
}

func (s *Server) CloseRemoteHub() {
	if s.remoteHub != nil {
		s.remoteHub.Close()
	}
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": s.cfg.Version})
	})

	// Auth
	s.mux.HandleFunc("/api/auth/login", s.auth.HandleLogin)
	s.mux.HandleFunc("/api/auth/logout", s.auth.HandleLogout)
	s.mux.HandleFunc("/api/auth/me", s.auth.HandleMe)

	// Single Typed Command Bus, File Upload, & Ephemeral /btw SSE
	s.mux.HandleFunc("/api/cmd", s.auth.RequireAuth(s.HandleCommand))
	s.mux.HandleFunc("/api/workspace/text", s.auth.RequireAuth(s.HandleSaveText))
	s.mux.HandleFunc("/api/workspace/upload", s.auth.RequireAuth(s.HandleWorkspaceUpload))
	s.mux.HandleFunc("/api/remote/manage", s.auth.RequireAuth(s.manageRemote))
	s.mux.HandleFunc("/api/remote/exchange", s.exchangeRemote)
	s.mux.HandleFunc("/api/remote/ws", s.handleRemoteWS)
	s.mux.HandleFunc("/api/btw/ask", s.auth.RequireAuth(s.HandleBtwAsk))

	// Family Sharing Directory & Projections
	s.mux.HandleFunc("/api/contacts", s.auth.RequireAuth(s.HandleContacts))
	s.mux.HandleFunc("/api/family/members", s.auth.RequireAuth(s.HandleFamilyMembers))
	s.mux.HandleFunc("/api/query/shared", s.auth.RequireAuth(s.HandleQueryShared))

	// Read-only Projections & Workspace Queries
	s.mux.HandleFunc("/api/query/bootstrap", s.auth.RequireAuth(s.HandleQueryBootstrap))
	s.mux.HandleFunc("/api/query/search", s.auth.RequireAuth(s.HandleSearch))
	s.mux.HandleFunc("/api/query/thread", s.auth.RequireAuth(s.HandleQueryThread))
	s.mux.HandleFunc("/api/query/thread/tool", s.auth.RequireAuth(s.HandleQueryThreadTool))
	s.mux.HandleFunc("/api/query/thread/thinking", s.auth.RequireAuth(s.HandleQueryThreadThinking))
	s.mux.HandleFunc("/api/query/events", s.auth.RequireAuth(s.HandleQueryEvents))
	s.mux.HandleFunc("/api/query/files", s.auth.RequireAuth(s.HandleQueryFiles))
	s.mux.HandleFunc("/api/query/file", s.auth.RequireAuth(s.HandleQueryFile))
	s.mux.HandleFunc("/api/query/file/raw", s.auth.RequireAuth(s.HandleQueryFileRaw))
	s.mux.HandleFunc("/api/query/file/preview", s.auth.RequireAuth(s.HandleQueryFilePreview))
	s.mux.HandleFunc("/api/query/git/status", s.auth.RequireAuth(s.HandleQueryGitStatus))
	s.mux.HandleFunc("/api/query/git/diff", s.auth.RequireAuth(s.HandleQueryGitDiff))
	s.mux.HandleFunc("/api/query/skills", s.auth.RequireAuth(s.HandleQuerySkills))
	s.mux.HandleFunc("/api/query/agent/meta", s.auth.RequireAuth(s.HandleQueryAgentMeta))
	s.mux.HandleFunc("/api/query/account-quota", s.auth.RequireAuth(s.HandleQueryAccountQuota))
	s.mux.HandleFunc("/api/account-quota/reset-card/consume", s.auth.RequireAuth(s.HandleConsumeAccountQuotaResetCard))
	s.mux.HandleFunc("/api/query/host-metrics", s.auth.RequireAuth(s.HandleQueryHostMetrics))
	s.mux.HandleFunc("/api/query/host-dirs", s.auth.RequireAuth(s.HandleQueryHostDirs))
	s.mux.HandleFunc("/api/query/agenda", s.auth.RequireAuth(s.HandleQueryAgenda))
	s.mux.HandleFunc("/api/query/agenda/history", s.auth.RequireAuth(s.HandleAgendaHistory))
	s.mux.HandleFunc("/api/query/agenda/result", s.auth.RequireAuth(s.HandleAgendaResult))
	s.mux.HandleFunc("/api/query/schedules", s.auth.RequireAuth(s.HandleQuerySchedules))
	s.mux.HandleFunc("/api/query/schedule/runs", s.auth.RequireAuth(s.HandleQueryScheduleRuns))
	s.mux.HandleFunc("/api/query/schedule/preview", s.auth.RequireAuth(s.HandleQuerySchedulePreview))
	s.mux.HandleFunc("/api/query/admin/overview", s.auth.RequireAuth(s.HandleQueryAdminOverview))
	s.mux.HandleFunc("/api/query/admin/usage", s.auth.RequireAuth(s.HandleQueryAdminUsage))

	// Monotonic Seq WebSocket Event Stream & Sandboxed PTY
	s.mux.HandleFunc("/api/stream", s.auth.RequireAuth(s.HandleEventStream))
	s.mux.HandleFunc("/api/pty", s.auth.RequireAuth(s.HandlePTYStream))

	// Embedded or Disk SPA Frontend
	s.mux.Handle("/", webui.Handler(s.cfg.WebDistDir))
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.URL.Path == "/whiteboard-sandbox.html" || r.URL.Path == "/preview-sandbox.html" {
		// Dedicated opaque-origin sandbox host for interactive whiteboards & V4 static web previews:
		// allows inline <script>/<style> inside sandbox="allow-scripts" iframe
		// while blocking all network requests and cross-site framing.
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; connect-src 'none'; object-src 'none'; form-action 'none'; frame-ancestors 'self'; base-uri 'none'")
	} else if r.URL.Path == "/api/query/file/raw" || r.URL.Path == "/api/query/file/preview" {
		// Same-origin file & rendered PDF streaming: allows same-origin embedding (e.g. PDF fallback/new-tab viewer)
		// while still blocking cross-site framing and script execution.
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'self'; frame-ancestors 'self'; base-uri 'none'")
	} else {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; worker-src 'self' blob:; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; media-src 'self' blob:; connect-src 'self' ws: wss:; object-src 'none'; frame-ancestors 'none'; base-uri 'self'")
	}
	s.mux.ServeHTTP(w, r)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg, "code": code})
}
