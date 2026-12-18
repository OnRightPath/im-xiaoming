package projection

import (
	"context"
	"fmt"
	"strings"

	"im-xiaoming/internal/kernel/journal"
)

// Only the current block grows. After restoring a streaming checkpoint the
// first new delta seeds a fresh writer from the saved prefix.
func (t *TurnView) appendDelta(kind string, seq uint64, delta string) {
	n := len(t.Blocks)
	if n == 0 || t.Blocks[n-1].Kind != kind {
		block := TurnBlock{Kind: kind, FirstSeq: seq}
		for i := n - 1; i >= 0; i-- {
			if t.Blocks[i].Kind == kind {
				block.Gap = len(phaseSeparator(t.Blocks[i].Text, delta))
				break
			}
		}
		t.Blocks = append(t.Blocks, block)
		t.writer = nil
	}
	block := &t.Blocks[len(t.Blocks)-1]
	if t.writer == nil {
		t.writer = new(strings.Builder)
		t.writer.WriteString(block.Text)
	}
	t.writer.WriteString(delta)
	block.Text = t.writer.String()
	block.TextBytes = len(block.Text)
	if kind == "thought" && !t.HasThinking && strings.TrimSpace(delta) != "" {
		t.HasThinking = true
	}
}

func (t *TurnView) textSize(kind string) int {
	size := 0
	for _, b := range t.Blocks {
		if b.Kind == kind {
			size += max(len(b.Text), b.TextBytes) + b.Gap
		}
	}
	return size
}

// Most replies have just one text block. Share its string with the flat API
// field; allocate a combined string only for a multi-phase reply.
func (t *TurnView) joinedText(kind string) string {
	var out strings.Builder
	for _, b := range t.Blocks {
		if b.Kind != kind || b.Text == "" {
			continue
		}
		if out.Len() == 0 {
			size := t.textSize(kind)
			if size == len(b.Text) {
				return b.Text
			}
			out.Grow(size)
		}
		out.WriteString("\n\n"[:b.Gap])
		out.WriteString(b.Text)
	}
	return out.String()
}

type textHistory struct {
	journal *journal.Engine
	userID  int64
}

func (s *TenantState) releaseTurnText(turn *TurnView) {
	turn.writer = nil
	if s.history.journal != nil {
		for i := range turn.Blocks {
			if turn.Blocks[i].FirstSeq != 0 {
				turn.Blocks[i].Text = ""
			}
		}
	}
}

// Refill only the requested blocks on private copies. A missing fragment
// must fail the read rather than quietly changing a fork or an agent prompt.
func (h textHistory) read(ctx context.Context, turns []*TurnView, through uint64, kind string) error {
	event := journal.EventTurnTextDelta
	if kind == "thought" {
		event = journal.EventTurnThoughtDelta
	}
	type cursor struct {
		thread string
		blocks []*TurnBlock
		buf    strings.Builder
	}
	// A search batch can contain both a parent and several branches at
	// different cutoffs of the same stream. Read each source only once.
	pending := make(map[string][]*cursor)
	var ids []string
	for _, t := range turns {
		var c *cursor
		for i := range t.Blocks {
			b := &t.Blocks[i]
			if b.Kind != kind || b.FirstSeq == 0 || b.Omitted || b.Text != "" {
				continue
			}
			if c == nil {
				id, thread := t.ID, t.ThreadID
				if t.TextSource.TurnID != "" {
					id, thread = t.TextSource.TurnID, t.TextSource.ThreadID
				}
				if len(pending[id]) == 0 {
					ids = append(ids, id)
				}
				c = &cursor{thread: thread}
				pending[id] = append(pending[id], c)
			}
			c.blocks = append(c.blocks, b)
		}
	}
	if len(ids) != 0 {
		if h.journal == nil {
			return fmt.Errorf("history unavailable for %s blocks", kind)
		}
		err := h.journal.TextDeltas(ctx, h.userID, ids, event, through, func(thread, id string, seq uint64, delta string) error {
			for _, c := range pending[id] {
				if thread != c.thread || len(c.blocks) == 0 || seq < c.blocks[0].FirstSeq {
					continue
				}
				block := c.blocks[0]
				if c.buf.Len() == 0 {
					if seq != block.FirstSeq {
						return fmt.Errorf("missing start of %s block at %d", kind, block.FirstSeq)
					}
					if len(delta) == block.TextBytes {
						block.Text = delta
						c.blocks = c.blocks[1:]
						continue
					}
					c.buf.Grow(block.TextBytes)
				}
				c.buf.WriteString(delta)
				if c.buf.Len() == block.TextBytes {
					block.Text = c.buf.String()
					c.buf.Reset()
					c.blocks = c.blocks[1:]
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, cursors := range pending {
			for _, c := range cursors {
				if len(c.blocks) != 0 {
					return fmt.Errorf("incomplete %s block at %d", kind, c.blocks[0].FirstSeq)
				}
			}
		}
	}
	for _, t := range turns {
		if t.Role != "assistant" || len(t.Blocks) == 0 {
			continue
		}
		if kind == "text" && t.Content == "" {
			t.Content = t.joinedText(kind)
		} else if kind == "thought" && !t.ThinkingOmitted {
			t.Thinking = t.joinedText(kind)
		}
	}
	return nil
}
