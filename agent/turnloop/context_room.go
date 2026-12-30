package turnloop

import (
	"context"
	"crude/agent/provider"
)

// ContextRoom is the accepted input of the request that called the tool.
// CompactAt is the current token boundary, not a forecast of the cost rule.
type ContextRoom struct {
	Used       int    `json:"used_tokens,omitempty"`
	Limit      int    `json:"limit_tokens,omitempty"`
	Estimated  bool   `json:"estimated,omitempty"`
	InputLimit int    `json:"input_limit_tokens,omitempty"`
	Policy     string `json:"policy"`
	CompactAt  *int   `json:"compact_at_tokens,omitempty"`
	Remaining  *int   `json:"remaining_tokens,omitempty"`
}

type roomKey struct{}

// ToolContextRoom returns the native planner reading for this tool batch.
func ToolContextRoom(ctx context.Context) *ContextRoom {
	room, ok := ctx.Value(roomKey{}).(ContextRoom)
	if !ok {
		return nil
	}
	return &room
}

func (p *compactionPlanner) contextRoom(a *Agent, msgs []provider.ChatMessage, window, used int, estimated bool) ContextRoom {
	room := ContextRoom{Used: used, Estimated: estimated, Policy: "adaptive"}
	if a.ContextCompactionPercent == CompactionOff {
		room.Policy = "off"
	} else if a.ContextCompactionPercent > 0 {
		room.Policy = "explicit"
	}
	if window <= 0 {
		return room
	}
	room.Limit, room.InputLimit = window, a.contextInputLimit(window)
	if room.Policy == "off" {
		return room
	}
	at := max(0, p.capacityBoundary(room.InputLimit))
	if explicit := explicitCompactionThreshold(a, room.InputLimit, window); explicit > 0 {
		at = min(at, explicit)
	}
	if p.deferred(msgs, used) {
		at = min(room.InputLimit, max(at, p.deferredUntil))
	}
	room.CompactAt = &at
	if used > 0 {
		remaining := max(0, at-used)
		room.Remaining = &remaining
	}
	return room
}
