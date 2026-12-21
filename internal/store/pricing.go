package store

import "strings"

type PricingRecord struct {
	ModelPattern string  `json:"modelPattern"`
	InputPerM    float64 `json:"inputPerMUsd"`
	OutputPerM   float64 `json:"outputPerMUsd"`
	CachePerM    float64 `json:"cachePerMUsd"`
	PerTurn      float64 `json:"perTurnUsd"`
}

func (s *ControlStore) UpsertPricing(p *PricingRecord) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO model_pricing (model_pattern, input_per_m_usd, output_per_m_usd, cache_per_m_usd, per_turn_usd)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(model_pattern) DO UPDATE SET
			input_per_m_usd=excluded.input_per_m_usd, output_per_m_usd=excluded.output_per_m_usd,
			cache_per_m_usd=excluded.cache_per_m_usd, per_turn_usd=excluded.per_turn_usd, updated_at=CURRENT_TIMESTAMP`,
		p.ModelPattern, p.InputPerM, p.OutputPerM, p.CachePerM, p.PerTurn,
	)
	return err
}

func (s *ControlStore) UpsertPricingBatch(list []*PricingRecord) error {
	if len(list) == 0 {
		return nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`
		INSERT INTO model_pricing (model_pattern, input_per_m_usd, output_per_m_usd, cache_per_m_usd, per_turn_usd)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(model_pattern) DO UPDATE SET
			input_per_m_usd=excluded.input_per_m_usd, output_per_m_usd=excluded.output_per_m_usd,
			cache_per_m_usd=excluded.cache_per_m_usd, per_turn_usd=excluded.per_turn_usd, updated_at=CURRENT_TIMESTAMP`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, p := range list {
		if p == nil || strings.TrimSpace(p.ModelPattern) == "" {
			continue
		}
		if _, err := stmt.Exec(strings.TrimSpace(p.ModelPattern), p.InputPerM, p.OutputPerM, p.CachePerM, p.PerTurn); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *ControlStore) DeletePricing(modelPattern string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.db.Exec(`DELETE FROM model_pricing WHERE model_pattern = ?`, strings.TrimSpace(modelPattern))
	return err
}

func (s *ControlStore) ListPricing() ([]*PricingRecord, error) {
	rows, err := s.db.Query(`SELECT model_pattern, input_per_m_usd, output_per_m_usd, cache_per_m_usd, per_turn_usd FROM model_pricing ORDER BY model_pattern ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*PricingRecord
	for rows.Next() {
		p := &PricingRecord{}
		if err := rows.Scan(&p.ModelPattern, &p.InputPerM, &p.OutputPerM, &p.CachePerM, &p.PerTurn); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func normalizeModelIDForPricing(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, ".", "-")
	s = strings.ReplaceAll(s, "_", "-")
	return s
}

// MatchPricing finds the best matching pricing rule for a model name using exact,
// normalized (`.`/`_` -> `-` and provider/model suffix), wildcard prefix, substring, or `*` fallback.
func MatchPricing(model string, rules []*PricingRecord) *PricingRecord {
	if len(rules) == 0 {
		return nil
	}
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	normModel := normalizeModelIDForPricing(model)
	shortNormModel := normModel
	if slash := strings.LastIndexByte(normModel, '/'); slash >= 0 {
		shortNormModel = normModel[slash+1:]
	}
	var wildcardRule *PricingRecord
	var bestMatch *PricingRecord
	bestLen := 0

	for _, r := range rules {
		if r == nil {
			continue
		}
		pat := strings.ToLower(strings.TrimSpace(r.ModelPattern))
		if pat == "" {
			continue
		}
		if pat == "*" {
			wildcardRule = r
			continue
		}
		if strings.HasSuffix(pat, "*") {
			prefix := strings.TrimSuffix(pat, "*")
			normPrefix := normalizeModelIDForPricing(prefix)
			if lowerModel != "" && (strings.HasPrefix(lowerModel, prefix) || strings.HasPrefix(normModel, normPrefix) || strings.HasPrefix(shortNormModel, normPrefix)) && len(normPrefix) > bestLen {
				bestMatch = r
				bestLen = len(normPrefix)
			}
			continue
		}
		normPat := normalizeModelIDForPricing(pat)
		if lowerModel != "" && (pat == lowerModel || normPat == normModel || normPat == shortNormModel) {
			return r
		}
		if normModel != "" && (strings.Contains(lowerModel, pat) || strings.Contains(normModel, normPat)) && len(normPat) > bestLen {
			bestMatch = r
			bestLen = len(normPat)
		}
	}
	if bestMatch != nil {
		return bestMatch
	}
	return wildcardRule
}

// EstimateCostUSD computes turn cost from model_pricing rules.
func (s *ControlStore) EstimateCostUSD(model string, inputTokens, outputTokens int64) float64 {
	return s.EstimateCostWithCacheUSD(model, inputTokens, outputTokens, 0)
}

// EstimateCostWithCacheUSD computes turn cost accounting for cached input tokens.
func (s *ControlStore) EstimateCostWithCacheUSD(model string, inputTokens, outputTokens, cachedReadTokens int64) float64 {
	cost, _ := s.QuoteUsageUSD(model, inputTokens, outputTokens, cachedReadTokens)
	return cost
}

// QuoteUsageUSD distinguishes unpriced usage from an explicitly free price.
func (s *ControlStore) QuoteUsageUSD(model string, inputTokens, outputTokens, cachedReadTokens int64) (float64, bool) {
	if strings.TrimSpace(model) == "" || inputTokens < 0 || outputTokens < 0 || (inputTokens == 0 && outputTokens == 0) {
		return 0, false
	}
	rules, err := s.ListPricing()
	if err != nil {
		return 0, false
	}
	matched := MatchPricing(model, rules)
	if matched == nil {
		return 0, false
	}
	cachedReadTokens = min(inputTokens, max(0, cachedReadTokens))
	uncachedInput := inputTokens - cachedReadTokens
	cacheRate := matched.CachePerM
	if cacheRate <= 0 && matched.InputPerM > 0 {
		cacheRate = matched.InputPerM * 0.1
	}
	return matched.PerTurn +
		(float64(uncachedInput)*matched.InputPerM+
			float64(outputTokens)*matched.OutputPerM+
			float64(cachedReadTokens)*cacheRate)/1_000_000.0, true
}
