package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"im-xiaoming/internal/adapter/embedding"
	"im-xiaoming/internal/kernel/policy"
	"im-xiaoming/internal/kernel/privacy"
	"im-xiaoming/internal/kernel/tenant"
	"im-xiaoming/internal/store"
)

const semanticSetting = "search.semantic.enabled"

func (s *Service) SemanticEnabled() bool {
	if s.control == nil {
		return false
	}
	v, _, err := s.control.GetSystemSetting(semanticSetting)
	return err == nil && v == "true"
}

func backgroundKey(id int64) string { return fmt.Sprintf("search.background.%d", id) }
func (s *Service) BackgroundEnabled(id int64) bool {
	if s.control == nil {
		return false
	}
	v, _, err := s.control.GetSystemSetting(backgroundKey(id))
	return err == nil && v == "true"
}
func (s *Service) UserSystemSnapshot(ctx context.Context, id int64) map[string]any {
	m := s.SystemSnapshot(ctx)
	m["backgroundIndex"] = s.BackgroundEnabled(id)
	return m
}

// SystemSnapshot returns the live admin system configuration, container status, and runtime resource metrics.
func (s *Service) SystemSnapshot(ctx context.Context) map[string]any {
	privacyEnabled := s.privacy != nil && s.privacy.Enabled()
	privacyFailClosed := s.privacy != nil && s.privacy.FailClosed()
	privacyFUSENER := s.cfg.PrivacyFUSENER
	nonAdminAuthPolicy := s.cfg.NonAdminAuthPolicy
	acpIdleTTL := s.cfg.ACPIdleTTL
	acpTotal, acpInFlight := 0, 0

	if s.sysRuntime != nil {
		privacyFUSENER = s.sysRuntime.PrivacyFUSENER()
		nonAdminAuthPolicy = s.sysRuntime.NonAdminAuthPolicy()
		acpIdleTTL = s.sysRuntime.IdleTTL()
		acpTotal, acpInFlight = s.sysRuntime.PoolStats()
	}

	acpIdleMinutes := int(acpIdleTTL / time.Minute)
	if acpIdleMinutes < 1 {
		acpIdleMinutes = 1
	}

	activePrivacyUsers, totalActiveUsers := 0, 0
	if s.control != nil {
		if users, err := s.control.ListUsers(); err == nil {
			for _, u := range users {
				if u == nil || u.Disabled {
					continue
				}
				totalActiveUsers++
				if u.PrivacyEnabled {
					activePrivacyUsers++
				}
			}
		}
	}

	var containerStat privacy.ContainerStatus
	if s.containerCtrl != nil {
		containerStat = s.containerCtrl.Status(ctx)
	} else {
		containerStat = privacy.ContainerStatus{
			Managed:       false,
			ContainerName: privacy.DefaultPasteGuardContainer,
			State:         "unmanaged",
		}
	}

	var sandboxStat any
	if s.sandbox != nil {
		sandboxStat = s.sandbox.Status()
	}

	return map[string]any{
		"semanticEnabled":        s.SemanticEnabled(),
		"embeddingConfigured":    embedding.Cloud.Ready(),
		"embeddingModel":         embedding.Model,
		"privacyEnabled":         privacyEnabled,
		"privacyFailClosed":      privacyFailClosed,
		"privacyFUSENER":         privacyFUSENER,
		"privacyActiveUsers":     activePrivacyUsers,
		"privacyTotalUsers":      totalActiveUsers,
		"privacyContainer":       containerStat,
		"acpIdleMinutes":         acpIdleMinutes,
		"acpActiveConnections":   acpTotal,
		"acpInFlightConnections": acpInFlight,
		"threadAutoArchiveDays":  s.ThreadAutoArchiveDays(),
		"nonAdminAuthPolicy":     normalizeSystemAuthPolicy(nonAdminAuthPolicy),
		"sandbox":                sandboxStat,
	}
}

func (s *Service) adminSystemUpdate(ctx context.Context, tc *tenant.Context, raw json.RawMessage) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	var p struct {
		BackgroundIndex       *bool   `json:"backgroundIndex"`
		SemanticEnabled       *bool   `json:"semanticEnabled"`
		PrivacyEnabled        *bool   `json:"privacyEnabled"`
		PrivacyFailClosed     *bool   `json:"privacyFailClosed"`
		PrivacyFUSENER        *bool   `json:"privacyFUSENER"`
		ACPIdleMinutes        *int    `json:"acpIdleMinutes"`
		ThreadAutoArchiveDays *int    `json:"threadAutoArchiveDays"`
		NonAdminAuthPolicy    *string `json:"nonAdminAuthPolicy"`
	}
	if err := decodePayload(raw, &p); err != nil {
		return nil, err
	}

	// Validate the ENTIRE request before mutating SQLite or live runtime state.
	settings := make(map[string]string)
	if p.BackgroundIndex != nil {
		settings[backgroundKey(tc.UserID)] = strconv.FormatBool(*p.BackgroundIndex)
	}
	if p.SemanticEnabled != nil {
		if *p.SemanticEnabled && !embedding.Cloud.Ready() {
			return nil, fmt.Errorf("请先配置服务端百炼环境变量")
		}
		settings[semanticSetting] = strconv.FormatBool(*p.SemanticEnabled)
	}
	var acpIdleSecs int
	var authPolicy string

	if p.PrivacyFailClosed != nil {
		settings[store.SettingPrivacyFailClosed] = strconv.FormatBool(*p.PrivacyFailClosed)
	}
	if p.PrivacyFUSENER != nil {
		settings[store.SettingPrivacyFUSENER] = strconv.FormatBool(*p.PrivacyFUSENER)
	}
	if p.ACPIdleMinutes != nil {
		mins := *p.ACPIdleMinutes
		if mins < 1 || mins > 1440 {
			return nil, fmt.Errorf("%w: 空闲代理回收时长需在 1 到 1440 分钟之间", policy.ErrInvalidInput)
		}
		acpIdleSecs = mins * 60
		settings[store.SettingACPIdleSec] = strconv.Itoa(acpIdleSecs)
	}
	if p.ThreadAutoArchiveDays != nil {
		days := *p.ThreadAutoArchiveDays
		if days < 0 || days > 365 {
			return nil, fmt.Errorf("%w: 会话自动归档天数需在 0 到 365 天之间", policy.ErrInvalidInput)
		}
		settings[store.SettingThreadAutoArchiveDays] = strconv.Itoa(days)
	}
	if p.NonAdminAuthPolicy != nil {
		pol := strings.ToLower(strings.TrimSpace(*p.NonAdminAuthPolicy))
		if pol != "isolated" && pol != "shared-ro" {
			return nil, fmt.Errorf("%w: 成员凭据策略仅支持 isolated 或 shared-ro", policy.ErrInvalidInput)
		}
		authPolicy = pol
		settings[store.SettingNonAdminAuthPolicy] = pol
	}
	if p.PrivacyEnabled != nil {
		settings[store.SettingPrivacyEnabled] = strconv.FormatBool(*p.PrivacyEnabled)
	}

	if len(settings) > 0 {
		s.systemUpdateMu.Lock()
		err := s.control.SetSystemSettings(settings)
		if err == nil {
			if p.PrivacyFailClosed != nil && s.privacy != nil {
				s.privacy.SetFailClosed(*p.PrivacyFailClosed)
			}
			if p.PrivacyFUSENER != nil && s.sysRuntime != nil {
				s.sysRuntime.SetPrivacyFUSENER(*p.PrivacyFUSENER)
			}
			if p.ACPIdleMinutes != nil && s.sysRuntime != nil {
				s.sysRuntime.SetIdleTTL(time.Duration(acpIdleSecs) * time.Second)
			}
			if p.ThreadAutoArchiveDays != nil {
				s.SetThreadAutoArchiveDays(*p.ThreadAutoArchiveDays)
			}
			if p.NonAdminAuthPolicy != nil && s.sysRuntime != nil {
				s.sysRuntime.SetNonAdminAuthPolicy(authPolicy)
			}
			if p.PrivacyEnabled != nil && s.privacy != nil {
				s.privacy.SetEnabled(*p.PrivacyEnabled)
			}
		}
		s.systemUpdateMu.Unlock()
		if err != nil {
			return nil, err
		}
	}

	var warnings []string
	evicted := 0

	if p.PrivacyEnabled != nil {
		val := *p.PrivacyEnabled
		if s.privacy != nil {
			val = s.privacy.Enabled()
		}
		if s.actor != nil {
			evicted += s.actor.RefreshAllPrivacy()
		}
		if s.containerCtrl != nil {
			var ctrlErr error
			if val {
				_, ctrlErr = s.containerCtrl.EnableAndStart(ctx)
			} else {
				_, ctrlErr = s.containerCtrl.StopAndDisable(ctx)
			}
			if ctrlErr != nil {
				warnings = append(warnings, ctrlErr.Error())
			}
		}
	}

	res := map[string]any{
		"ok":                 true,
		"evictedConnections": evicted,
		"system":             s.UserSystemSnapshot(ctx, tc.UserID),
	}
	if s.privacy != nil {
		res["privacy"] = s.privacy.StatusForUser(ctx, tc.UserID)
	}
	if len(warnings) > 0 {
		res["warning"] = strings.Join(warnings, "; ")
	}
	return res, nil
}

func (s *Service) adminSystemReclaim(ctx context.Context, tc *tenant.Context) (map[string]any, error) {
	if err := s.policy.AuthorizeAdmin(tc); err != nil {
		return nil, err
	}
	evictedConns := 0
	if s.sysRuntime != nil {
		evictedConns = s.sysRuntime.EvictIdleNow()
	}
	evictedJournals := 0
	if s.journal != nil {
		evictedJournals = s.journal.EvictIdle(time.Second)
	}
	return map[string]any{
		"ok":                 true,
		"evictedConnections": evictedConns,
		"evictedJournals":    evictedJournals,
		"system":             s.UserSystemSnapshot(ctx, tc.UserID),
	}, nil
}

func normalizeSystemAuthPolicy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "shared-ro", "shared_ro", "shared":
		return "shared-ro"
	default:
		return "isolated"
	}
}
