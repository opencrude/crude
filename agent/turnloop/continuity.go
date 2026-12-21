package turnloop

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/workspace/commandrun"
)

const fullInventoryPrefix = "command-inventory-"

// Refer only to a full inventory still in the accepted prefix. Never chain
// deltas or take a baseline from an archive, summary, tool or user message.
func (a *Agent) retainedCommands() map[string]bool {
	for _, m := range slices.Backward(a.FrozenPrefix) {
		if m.Role != "user" || m.Origin != provider.OriginRuntimeContext || m.Visibility != provider.VisibilityContextOnly ||
			!strings.HasPrefix(m.InternalID, fullInventoryPrefix) {
			continue
		}
		var previous struct {
			AgentID       AgentID           `json:"agent_id"`
			AsyncCommands []json.RawMessage `json:"async_commands"`
		}
		data := rootprompt.ReadLiveState(m.ContentString())
		if json.Unmarshal([]byte(data), &previous) != nil || previous.AgentID != a.AgentID {
			return nil
		}
		seen := make(map[string]bool, len(previous.AsyncCommands))
		for _, raw := range previous.AsyncCommands {
			seen[string(raw)] = true
		}
		return seen
	}
	return nil
}

func (a *Agent) commandInventory(compacted bool) ([]commandrun.ContextSnapshot, []string) {
	if a.AsyncMgr == nil {
		return []commandrun.ContextSnapshot{}, nil
	}
	jobs := a.AsyncMgr.ContextSnapshot()
	slices.SortFunc(jobs, func(l, r commandrun.ContextSnapshot) int { return strings.Compare(l.Handle, r.Handle) })
	if compacted || len(jobs) == 0 {
		return jobs, nil
	}
	seen := a.retainedCommands()
	if len(seen) == 0 {
		return jobs, nil
	}
	full := jobs[:0]
	var unchanged []string
	for _, job := range jobs {
		if job.Status != commandrun.AsyncRunning && job.ReadCursor != nil &&
			max(*job.ReadCursor, job.NoticeOutputBytes) >= job.OutputBytes {
			// Compare every field, including lifetime, exit and cursor.
			if raw, err := json.Marshal(job); err == nil && seen[string(raw)] {
				unchanged = append(unchanged, job.Handle)
				continue
			}
		}
		full = append(full, job)
	}
	return full, unchanged
}

func (a *Agent) continuityMessage(ctx context.Context, compacted bool) (provider.ChatMessage, error) {
	if err := ctx.Err(); err != nil {
		return provider.ChatMessage{}, err
	}
	state := struct {
		AsOfMS              int64                        `json:"as_of_unix_ms"`
		RunID               string                       `json:"run_id,omitempty"`
		HasOriginShell      bool                         `json:"has_origin_shell"`
		AgentID             AgentID                      `json:"agent_id"`
		ParentID            AgentID                      `json:"parent_id,omitempty"`
		TurnGeneration      uint64                       `json:"turn_generation"`
		WorkDir             string                       `json:"working_directory"`
		AsyncCommands       []commandrun.ContextSnapshot `json:"async_commands"`
		UnchangedSettled    []string                     `json:"unchanged_settled_handles,omitempty"`
		Children            []SubAgentStatusEntry        `json:"children"`
		FinalReportRequired bool                         `json:"final_report_required"`
	}{
		AsOfMS: time.Now().UnixMilli(), AgentID: a.AgentID, ParentID: a.ParentID,
		RunID: a.RunID, HasOriginShell: a.ControlTarget != nil && a.ControlTarget.Shell != nil,
		TurnGeneration: a.TurnGeneration, WorkDir: a.WorkDir,
		Children:            []SubAgentStatusEntry{},
		FinalReportRequired: a.Depth > 0 && !a.reportPublished,
	}
	state.AsyncCommands, state.UnchangedSettled = a.commandInventory(compacted)
	if a.SubAgentMgr != nil {
		state.Children = a.SubAgentMgr.ListStatus(true)
		slices.SortFunc(state.Children, func(left, right SubAgentStatusEntry) int {
			return strings.Compare(string(left.AgentID), string(right.AgentID))
		})
	}
	data, err := json.Marshal(state)
	if err != nil {
		return provider.ChatMessage{}, fmt.Errorf("encode authoritative runtime state: %w", err)
	}
	var session rootprompt.SessionContinuityData
	if a.ContinuationContext != nil {
		session, err = a.ContinuationContext(ctx)
		if err != nil {
			return provider.ChatMessage{}, fmt.Errorf("read authoritative session continuity: %w", err)
		}
	}
	session.HasUnchangedJobs = len(state.UnchangedSettled) > 0
	message := provider.NewTextMessage("user", rootprompt.RuntimeContinuity(string(data), compacted, session))
	message.InternalID = provider.NewMessageID()
	if !session.HasUnchangedJobs {
		message.InternalID = fullInventoryPrefix + message.InternalID
	}
	message.Origin, message.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
	return message, ctx.Err()
}
