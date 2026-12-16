package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"log/slog"
	"os"
	"path/filepath"
)

// Affected deployments can list the exact completion and usage event IDs
// audited before upgrading ACP. Never infer corruption from zero input alone.
// The raw append-only journal remains available for later reconciliation.
type legacyContext struct {
	ids    map[string]bool
	digest uint32
}

func loadLegacyContext(dir string) legacyContext {
	raw, err := os.ReadFile(filepath.Join(dir, "legacy-context-events.json"))
	if errors.Is(err, os.ErrNotExist) {
		return legacyContext{}
	}
	var ids []string
	if err == nil {
		err = json.Unmarshal(raw, &ids)
	}
	if err != nil {
		slog.Error("legacy context corrections unavailable", "err", err)
		return legacyContext{}
	}
	c := legacyContext{ids: make(map[string]bool, len(ids)), digest: crc32.ChecksumIEEE(raw)}
	for _, id := range ids {
		if id != "" {
			c.ids[id] = true
		}
	}
	return c
}

// Adding, changing or removing the list must invalidate derived totals.
func (c legacyContext) version(schema int) int {
	if len(c.ids) == 0 {
		return schema
	}
	return int(((uint32(schema) ^ c.digest) & 0x3fffffff) | 0x40000000)
}

func (c legacyContext) correct(ev *Event) error {
	if (ev.Kind != EventTurnCompleted && ev.Kind != EventUsageRecorded) || !c.ids[ev.ID] {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(ev.Payload, &fields); err != nil {
		return fmt.Errorf("legacy usage %s: %w", ev.ID, err)
	}
	if string(fields["inputTokens"]) != "0" || len(fields["outputTokens"]) == 0 {
		return nil
	}
	if ev.Kind == EventTurnCompleted && fields["contextUsed"] == nil {
		fields["contextUsed"] = fields["outputTokens"]
	}
	// Missing counts are unknown. Retain duration, turn count and context.
	delete(fields, "inputTokens")
	delete(fields, "outputTokens")
	delete(fields, "costUsd")
	fields["usageUnavailable"] = json.RawMessage("true")
	payload, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	ev.Payload = payload
	return nil
}
