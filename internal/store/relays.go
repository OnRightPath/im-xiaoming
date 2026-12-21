package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// RelayProfile stores a saved upstream relay endpoint and its secret key (server-side only).
type RelayProfile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	BaseURL   string    `json:"baseUrl"`
	APIKey    string    `json:"-"`
	Provider  string    `json:"provider"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// RelayView is the sanitized DTO returned to admins; raw API keys are never sent back.
type RelayView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	BaseURL  string `json:"baseUrl"`
	KeyMask  string `json:"keyMask"`
	HasKey   bool   `json:"hasKey"`
	Provider string `json:"provider"`
}

func (p *RelayProfile) ToView() RelayView {
	return RelayView{
		ID:       p.ID,
		Name:     p.Name,
		BaseURL:  p.BaseURL,
		KeyMask:  MaskSecret(p.APIKey),
		HasKey:   strings.TrimSpace(p.APIKey) != "",
		Provider: p.Provider,
	}
}

func MaskSecret(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

func (s *ControlStore) UpsertRelayProfile(p *RelayProfile) error {
	if p == nil || strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.BaseURL) == "" {
		return errors.New("relay id and baseUrl required")
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	id := strings.TrimSpace(p.ID)
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = id
	}
	baseURL := strings.TrimSpace(p.BaseURL)
	apiKey := strings.TrimSpace(p.APIKey)
	provider := strings.TrimSpace(p.Provider)
	if provider == "" {
		provider = "codex"
	}
	var existingKey, oldProvider, oldURL string
	err := s.db.QueryRow(`SELECT api_key, provider, base_url FROM relay_profiles WHERE id = ?`, id).Scan(&existingKey, &oldProvider, &oldURL)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && (oldProvider != provider || (oldURL != baseURL && (apiKey == "" || provider == "claude"))) {
		return errors.New("中转协议或地址已变化，请新建中转站")
	}
	if apiKey == "" {
		apiKey = existingKey
	}
	if apiKey == "" {
		return errors.New("中转站需要密钥")
	}
	_, err = s.db.Exec(`
		INSERT INTO relay_profiles (id, name, base_url, api_key, provider)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			base_url = excluded.base_url,
			api_key = CASE WHEN excluded.api_key != '' THEN excluded.api_key ELSE relay_profiles.api_key END,
			provider = excluded.provider,
			updated_at = CURRENT_TIMESTAMP`,
		id, name, baseURL, apiKey, provider,
	)
	if err == nil {
		p.ID = id
		p.Name = name
		p.BaseURL = baseURL
		p.APIKey = apiKey
		p.Provider = provider
	}
	return err
}

func (s *ControlStore) GetRelayProfile(id string) (*RelayProfile, error) {
	p := &RelayProfile{}
	err := s.db.QueryRow(`SELECT id, name, base_url, api_key, provider, created_at, updated_at FROM relay_profiles WHERE id = ?`, strings.TrimSpace(id)).
		Scan(&p.ID, &p.Name, &p.BaseURL, &p.APIKey, &p.Provider, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *ControlStore) ListRelayProfiles() ([]*RelayProfile, error) {
	rows, err := s.db.Query(`SELECT id, name, base_url, api_key, provider, created_at, updated_at FROM relay_profiles ORDER BY created_at ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*RelayProfile
	for rows.Next() {
		p := &RelayProfile{}
		if err := rows.Scan(&p.ID, &p.Name, &p.BaseURL, &p.APIKey, &p.Provider, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *ControlStore) DeleteRelayProfile(id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var used bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM agents WHERE relay_id=?)`, strings.TrimSpace(id)).Scan(&used); err != nil {
		return err
	}
	if used {
		return errors.New("请先为使用此中转站的代理切换连接")
	}
	_, err := s.db.Exec(`DELETE FROM relay_profiles WHERE id = ?`, strings.TrimSpace(id))
	return err
}
