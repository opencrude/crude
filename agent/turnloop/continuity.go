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

// A checkpoint and a fresh turn must stand alone. The command owner keeps
// the results; the transcript keeps the calls. Only outstanding work needs
// its identity, command and cursor repeated in the handoff.
func (a *Agent) commandInventory() ([]commandrun.ContextSnapshot, int) {
	if a.AsyncMgr == nil {
		return []commandrun.ContextSnapshot{}, 0
	}
	jobs := a.AsyncMgr.ContextSnapshot()
	active := slices.DeleteFunc(jobs, commandrun.ContextSnapshot.SettledAndRead)
	slices.SortFunc(active, func(l, r commandrun.ContextSnapshot) int { return strings.Compare(l.Handle, r.Handle) })
	return active, len(jobs) - len(active)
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
		SettledCommands     int                          `json:"settled_commands,omitempty"`
		Children            []SubAgentStatusEntry        `json:"children"`
		FinalReportRequired bool                         `json:"final_report_required"`
	}{
		AsOfMS: time.Now().UnixMilli(), AgentID: a.AgentID, ParentID: a.ParentID,
		RunID: a.RunID, HasOriginShell: a.ControlTarget != nil && a.ControlTarget.Shell != nil,
		TurnGeneration: a.TurnGeneration, WorkDir: a.WorkDir,
		Children:            []SubAgentStatusEntry{},
		FinalReportRequired: a.Depth > 0 && !a.reportPublished,
	}
	state.AsyncCommands, state.SettledCommands = a.commandInventory()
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
	session.HasSettledJobs = state.SettledCommands > 0
	message := provider.NewTextMessage("user", rootprompt.RuntimeContinuity(string(data), compacted, session))
	message.InternalID = provider.NewMessageID()
	message.Origin, message.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
	return message, ctx.Err()
}
