package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"im-xiaoming/internal/adapter/acp"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

func (s *Service) adminRelayUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		BaseURL  string `json:"baseUrl"`
		APIKey   string `json:"apiKey"`
		Provider string `json:"provider"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}
	normURL, err := acp.NormalizeProviderRelay(strings.TrimSpace(p.Provider), p.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", policy.ErrInvalidInput, err.Error())
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		id = "relay-" + uuid.NewString()[:8]
	} else {
		validID, err := validateIdent(id)
		if err != nil {
			return nil, err
		}
		id = validID
	}
	key := strings.TrimSpace(p.APIKey)
	if key == "" {
		existing, err := s.control.GetRelayProfile(id)
		if err != nil || strings.TrimSpace(existing.APIKey) == "" {
			return nil, fmt.Errorf("%w: API 密钥不能为空", policy.ErrInvalidInput)
		}
	} else if len(key) > 4096 || strings.ContainsAny(key, "\x00\r\n") {
		return nil, fmt.Errorf("%w: API 密钥格式无效", policy.ErrInvalidInput)
	}
	rec := &store.RelayProfile{
		ID:       id,
		Name:     strings.TrimSpace(p.Name),
		BaseURL:  normURL,
		APIKey:   key,
		Provider: strings.TrimSpace(p.Provider),
	}
	if err := s.control.UpsertRelayProfile(rec); err != nil {
		return nil, err
	}
	if rec.Provider == "claude" && p.ID != "" && key != "" {
		agents, err := s.control.ListAgents()
		if err != nil {
			return nil, err
		}
		for _, ag := range agents {
			if ag.RelayID == rec.ID {
				s.evictAgentRuntime(ag.ID, true)
			}
		}
	}
	return map[string]any{"ok": true, "relay": rec.ToView(), "relays": s.ListRelayViews()}, nil
}

func (s *Service) adminRelayDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, fmt.Errorf("%w: relay id required", policy.ErrInvalidInput)
	}
	if err := s.control.DeleteRelayProfile(p.ID); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "relays": s.ListRelayViews()}, nil
}

func (s *Service) ListRelayViews() []store.RelayView {
	list, err := s.control.ListRelayProfiles()
	if err != nil || len(list) == 0 {
		return []store.RelayView{}
	}
	out := make([]store.RelayView, 0, len(list))
	for _, item := range list {
		out = append(out, item.ToView())
	}
	return out
}

func (s *Service) adminPricingUpsert(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p store.PricingRecord
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ModelPattern) == "" {
		return nil, fmt.Errorf("%w: modelPattern required", policy.ErrInvalidInput)
	}
	if err := s.control.UpsertPricing(&p); err != nil {
		return nil, err
	}
	return map[string]any{"pricing": p}, nil
}

func (s *Service) adminPricingDelete(tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		ModelPattern string `json:"modelPattern"`
	}
	if err := decodePayload(raw, &p); err != nil || strings.TrimSpace(p.ModelPattern) == "" {
		return nil, fmt.Errorf("%w: modelPattern required", policy.ErrInvalidInput)
	}
	if err := s.control.DeletePricing(p.ModelPattern); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *Service) adminPricingSync(ctx context.Context, tc *tenant.Context) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	if s.pricing == nil {
		return nil, fmt.Errorf("pricing syncer unavailable")
	}
	st, syncErr := s.pricing.SyncNow(ctx)
	res := map[string]any{"status": st}
	if syncErr != nil {
		res["warning"] = syncErr.Error()
	}
	return res, nil
}
