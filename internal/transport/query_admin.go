package transport

import (
	"net/http"
	"time"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/kernel/usage"
	"im-xiaoming/internal/store"
)

func (s *Server) HandleQueryAdminOverview(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	w.Header().Set("Cache-Control", "no-store")
	if s.policy == nil {
		writeErr(w, http.StatusForbidden, "仅管理员可查看系统概览")
		return
	}
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		writeDomainErr(w, err)
		return
	}
	users, _ := s.control.ListUsers()
	adminAgents, _ := s.workbench.ListAdminAgentViews(tc)
	if adminAgents == nil {
		adminAgents = []store.AdminAgentView{}
	}
	isolatedProfiles := s.workbench.ListIsolatedProfiles()
	pricing, _ := s.control.ListPricing()
	var pricingSync any
	if s.pricing != nil {
		pricingSync = s.pricing.Status()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":            users,
		"agents":           adminAgents,
		"isolatedProfiles": isolatedProfiles,
		"mcpServers":       s.workbench.ListAdminMCPViews(),
		"relays":           s.workbench.ListRelayViews(),
		"providerCatalog":  acp.ProviderCatalog(isolatedProfiles...),
		"pricing":          pricing,
		"pricingSync":      pricingSync,
		"sandbox":          s.sandbox.Status(),
		"system":           s.workbench.UserSystemSnapshot(r.Context(), tc.UserID),
	})
}

// HandleQueryAdminUsage aggregates immutable usage.recorded facts across every
// tenant journal for administrators. The response carries only counts, costs,
// agent and model identifiers — never prompts, messages or workspace content.
func (s *Server) HandleQueryAdminUsage(w http.ResponseWriter, r *http.Request, tc *tenant.Context) {
	if s.policy == nil {
		writeErr(w, http.StatusForbidden, "仅管理员可查看用量统计")
		return
	}
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		writeDomainErr(w, err)
		return
	}
	rng, ok := usage.ParseRange(r.URL.Query().Get("range"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid range")
		return
	}
	users, err := s.control.ListUsers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	agents, _ := s.control.ListAgents()
	names := make(map[string]string, len(agents))
	for _, a := range agents {
		if a != nil {
			names[a.ID] = a.Name
		}
	}
	rep := usage.Build(s.journal, users, names, rng, time.Now().UTC())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, rep)
}
