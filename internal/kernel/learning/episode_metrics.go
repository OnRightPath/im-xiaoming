package learning

import "time"

const followUpWindow = 30 * 24 * time.Hour

// Keep assistance and uncertain edits in the opportunity denominator. An empty
// denominator is missing evidence, never a zero (or perfect) success rate.
type EditCounts struct {
	Total    int `json:"total"`
	Unaided  int `json:"unaided"`
	Conflict int `json:"conflict"`
	Assisted int `json:"assisted"`
	Unknown  int `json:"unknown"`
}

func (c *EditCounts) observe(e Episode) {
	c.Total++
	switch e.Attribution() {
	case "unaided":
		c.Unaided++
	case "conflict":
		c.Conflict++
	case "assisted":
		c.Assisted++
	default:
		c.Unknown++
	}
}

type EpisodeMetrics struct {
	Saved       int        `json:"saved"`
	First       EditCounts `json:"first"`
	Delayed     EditCounts `json:"delayed"`
	OtherThread int        `json:"otherThread"`
	Pending     int        `json:"pending"`
	Missing     int        `json:"missing"`
	Excluded    int        `json:"excluded"`
}

// Select before filtering on timing, changed conditions or results. Retrying
// after a miss, a hint or a repeat cannot replace the first linked edit.
func firstLinkedEdits(records []Episode) map[string]Episode {
	first := make(map[string]Episode)
	for _, e := range records {
		if e.Previous == "" || e.First == nil {
			continue
		}
		if prev, ok := first[e.Previous]; !ok || e.First.Seq < prev.First.Seq {
			first[e.Previous] = e
		}
	}
	return first
}

func delayedVariant(a, b Episode) bool {
	return a.First != nil && b.First != nil && a.Rule != nil && b.Rule != nil &&
		b.Previous == a.ID && b.Topic == a.Topic && b.First.Seq > a.First.Seq &&
		b.Created.Sub(a.First.At) >= 24*time.Hour && differentAxisTask(*a.Rule, *b.Rule)
}

// MeasureEpisodes reads one scoped snapshot of active, corrected saves. Each
// checked edit is a possible starting point, regardless of its original result.
func MeasureEpisodes(records []Episode, now time.Time) EpisodeMetrics {
	m := EpisodeMetrics{Saved: len(records)}
	next := firstLinkedEdits(records)
	for _, a := range records {
		if a.Rule == nil || a.First == nil {
			continue
		}
		m.First.observe(a)
		b, ok := next[a.ID]
		switch {
		case !ok && now.Sub(a.First.At) <= followUpWindow:
			m.Pending++
		case !ok:
			m.Missing++
		case !delayedVariant(a, b) || b.Created.Sub(a.First.At) > followUpWindow:
			m.Excluded++
		default:
			m.Delayed.observe(b)
			if a.Origin.ThreadID != "" && b.Origin.ThreadID != "" && a.Origin.ThreadID != b.Origin.ThreadID {
				m.OtherThread++
			}
		}
	}
	return m
}
