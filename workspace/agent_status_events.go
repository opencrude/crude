package workspace

import (
	"fmt"
	"time"

	"crude/agent/tools"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
	"crude/workspace/workstatus"
)

// StoppingStatus is the one presentation of an agent whose Stop is in
// progress, shared by the core reducer and a shell's optimistic Stop.
func StoppingStatus(status statuscenter.AgentStatusSnapshot) statuscenter.AgentStatusSnapshot {
	status.Phase, status.Detail, status.NeedsAction = statuscenter.AgentCancelling, "Stopping", false
	return status
}

// ApplyAgentStatusEvent reduces an accepted agent event into workspace status.
// Call after applying the event to the owning agent state; ingress owns identity
// and stale-upload rejection. Like AgentManager, it requires serialized admission.
func (w *Workspace) ApplyAgentStatusEvent(evt agentstate.Event) {
	if w == nil || w.Status == nil || w.AgentMgr == nil || evt.AgentID == "" {
		return
	}
	center := w.Status
	node := w.AgentMgr.Node(evt.AgentID)
	if node == nil {
		return
	}
	previous, _ := center.Agent(evt.AgentID)
	snapshot := previous
	snapshot.Ref = statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: evt.AgentID}
	if session := w.SessionForAgent(evt.AgentID); session != nil {
		snapshot.Ref.SessionID = session.SessionID
	}
	snapshot.Label = w.agentIdentityLabel(node)
	snapshot.ModelID = node.Model
	if node.Parent != nil {
		snapshot.Ref.ParentID = node.Parent.ID
	}
	if node.State != nil {
		snapshot.TurnGeneration = node.State.TurnIdentity.Generation
		snapshot.ReadOnly = node.State.Completed
		if node.State.IsActive() && node.State.TurnIdentity.ModelID != "" {
			identity := node.State.TurnIdentity
			snapshot.ModelID, snapshot.ProviderID, snapshot.AccountID = identity.ModelID, identity.ProviderID, identity.AccountID
		}
	}
	snapshot.UpdatedAt = time.Now()
	// Background checkpoint preparation outlives runs and never changes the
	// agent's lifecycle phase.
	if evt.Type == "context_precompaction" {
		id := agentstate.EventString(evt.Data, "request_id")
		phase := agentstate.EventString(evt.Data, "phase")
		if id == "" {
			return
		}
		if phase != "started" && (id != snapshot.CheckpointRequestID || snapshot.Checkpoint == "") {
			return
		}
		switch phase {
		case "started":
			if id == snapshot.CheckpointRequestID {
				return
			}
			snapshot.CheckpointRequestID = id
			snapshot.Checkpoint = "preparing"
			snapshot.CheckpointDetail = "Preparing a context summary. Agents keep working."
		case "progress":
			if snapshot.Checkpoint != "preparing" {
				return
			}
			if stage := agentstate.EventString(evt.Data, "stage_label"); stage != "" {
				snapshot.CheckpointDetail = "Preparing a context summary: " + stage + ". Agents keep working."
			}
		case "ready":
			snapshot.Checkpoint = "ready"
			snapshot.CheckpointDetail = "Context summary ready for the next compaction."
		case "failed", "cancelled", "discarded":
			snapshot.Checkpoint = ""
			snapshot.CheckpointDetail = ""
		default:
			return
		}
		center.SetAgent(snapshot)
		return
	}
	// Retained semantic evidence is not a new lifecycle transition. Inactive
	// AgentState accepts late tokens/tool results for history, but it must never
	// reactivate status before a later inventory repaint repairs it.
	if state := node.State; state != nil && evt.Type != "done" && evt.Type != "error" &&
		evt.Type != "sub_agent_completed" && evt.Type != "safety_alert" && evt.Type != "recovery" &&
		!state.AllowsStatusProgress(evt) {
		if state.Cancelling {
			center.SetAgent(StoppingStatus(snapshot))
		}
		return
	}

	switch evt.Type {
	case "sub_agent_started":
		snapshot.Phase, snapshot.Detail = statuscenter.AgentOpening, "Opening"
		snapshot.StartedAt = snapshot.UpdatedAt
	case "sub_agent_completed":
		// A child owns its preparation slot only for this assignment. Unlike a
		// root between human turns, it cannot adopt a retained summary later.
		snapshot.Checkpoint, snapshot.CheckpointDetail = "", ""
		result := "completed"
		if values, ok := evt.Data.(map[string]string); ok {
			result = values["status"]
		}
		snapshot.ReadOnly, snapshot.NeedsAction = true, false
		snapshot.Phase, snapshot.Detail = agentTerminalPhase(result)
	case "connection_changed":
		if identity, ok := evt.Data.(conversation.TurnIdentity); ok && identity.Generation == snapshot.TurnGeneration {
			snapshot.ProviderID, snapshot.ModelID = identity.ProviderID, identity.ModelID
			snapshot.AccountID = identity.AccountID
			if snapshot.Phase == statuscenter.AgentRetrying {
				center.FinishOperation(snapshot.RequestID, statuscenter.OperationCancelled, "")
				snapshot.Phase, snapshot.Detail = statuscenter.AgentPreparing, "Preparing context"
				snapshot.RetryAt, snapshot.RequestID = time.Time{}, ""
				snapshot.Progress = 0
				snapshot.UploadedBytes, snapshot.TotalBytes, snapshot.ProgressKnown = 0, 0, false
			}
		}
	case "turn_started":
		snapshot.Phase, snapshot.Detail, snapshot.NeedsAction = statuscenter.AgentPreparing, "Preparing context", false
		snapshot.RequestID = ""
		snapshot.StartedAt = snapshot.UpdatedAt
		snapshot.UploadedBytes, snapshot.TotalBytes, snapshot.ProgressKnown = 0, 0, false
		if identity, ok := evt.Data.(conversation.TurnIdentity); ok {
			snapshot.TurnGeneration = identity.Generation
			snapshot.ProviderID, snapshot.ModelID = identity.ProviderID, identity.ModelID
			snapshot.AccountID = identity.AccountID
		}
	case "phase":
		phase, ok := agentstate.ParseAgentPhase(evt.Data)
		if !ok {
			return
		}
		if data, ok := evt.Data.(map[string]any); ok {
			if requestID, _ := data["request_id"].(string); requestID != "" && requestID != snapshot.RequestID {
				snapshot.UploadedBytes, snapshot.TotalBytes, snapshot.ProgressKnown = 0, 0, false
				snapshot.RequestID = requestID
			}
		}
		snapshot.ProviderID, snapshot.Progress = phase.Provider, phase.Progress
		if phase.TotalBytes > 0 {
			snapshot.UploadedBytes, snapshot.TotalBytes = phase.UploadedBytes, phase.TotalBytes
			snapshot.ProgressKnown = true
		}
		if phase.Phase == "waiting_provider" {
			snapshot.Phase, snapshot.Detail = statuscenter.AgentWaiting, "Waiting for provider"
			if phase.Provider != "" {
				snapshot.Detail = "Waiting for " + phase.Provider
			}
		} else if phase.Progress > 0 || phase.UploadedBytes > 0 {
			snapshot.Phase, snapshot.Detail = statuscenter.AgentUploading, "Uploading context"
		} else {
			snapshot.Phase, snapshot.Detail = statuscenter.AgentPreparing, "Preparing context"
		}
		center.SetOperation(agentRequestOperation(snapshot))
	case "thinking":
		snapshot.Phase, snapshot.Detail = statuscenter.AgentThinking, "Reasoning"
	case "stream_token":
		snapshot.Phase, snapshot.Detail = statuscenter.AgentResponding, "Receiving response"
	case "tool_call_streaming", "tool_call", "tool_update", "tool_result":
		// A reply is text for the user, not work. A tool that runs beside it
		// keeps the status.
		if agentstate.EventString(evt.Data, "name") == "reply" {
			return
		}
		snapshot.Phase, snapshot.Detail = statuscenter.AgentTool, AgentToolDetail(evt.Data)
		if evt.Type == "tool_call" && agentstate.EventString(evt.Data, "name") == "wait" {
			snapshot.Detail = "Resting"
		}
	case "blocking", "confirmation":
		operation := agentstate.EventString(evt.Data, "operation")
		needsPerson := agentstate.Prompt{Operation: operation, PersonDecides: agentstate.EventString(evt.Data, "person_decides") == "true"}.NeedsPerson()
		if operation == "question" || operation == "questions" {
			snapshot.Phase, snapshot.Detail, snapshot.NeedsAction = statuscenter.AgentQuestion, "Needs answer", true
		} else if needsPerson || !w.YoloForAgent(evt.AgentID) {
			snapshot.Phase, snapshot.Detail, snapshot.NeedsAction = statuscenter.AgentApproval, "Needs approval", true
		} else {
			snapshot.Phase, snapshot.Detail, snapshot.NeedsAction = statuscenter.AgentTool, "Working", false
		}
	case "blocking_auto", "permission_resolved", "blocking_complete":
		snapshot.Phase, snapshot.Detail, snapshot.NeedsAction = statuscenter.AgentTool, "Working", false
	case "question":
		snapshot.Phase, snapshot.Detail, snapshot.NeedsAction = statuscenter.AgentQuestion, "Needs answer", true
	case "safety_alert":
		detail := "Command safety warning"
		severity := statuscenter.SeverityWarning
		if values, ok := evt.Data.(map[string]any); ok {
			if reason, _ := values["reason"].(string); reason != "" {
				detail = reason
			}
			if risk, _ := values["risk"].(string); risk == "blocked" {
				severity = statuscenter.SeverityCritical
			}
		}
		// This event records a command assessment, not a pending decision or
		// an agent phase. Permission prompts own NeedsAction; Notices retains
		// the warning without replacing subsequent work or terminal status.
		center.Notify(statuscenter.NotificationRecord{DedupKey: "safety:" + evt.AgentID, Owner: snapshot.Ref, Severity: severity, Source: "safety", Summary: detail, Detail: detail})
		return
	case "retry":
		snapshot.Phase, snapshot.Detail = statuscenter.AgentRetrying, "Retrying provider request"
		if values, ok := evt.Data.(map[string]any); ok {
			backoff, _ := values["backoff"].(float64)
			snapshot.RetryAt = time.Now().Add(time.Duration(backoff * float64(time.Second)))
			snapshot.RequestID, _ = values["request_id"].(string)
		}
	case "recovery":
		status, ok := evt.Data.(recovery.Status)
		if !ok || status.ID == "" || node.State == nil || node.State.RecoveryStatus() != status {
			return
		}
		snapshot.Detail, snapshot.RetryAt = status.Summary, status.RetryAt
		snapshot.ReadOnly = false
		snapshot.NeedsAction = status.State == recovery.NeedsAttention || status.State == recovery.Interrupted
		switch status.State {
		case recovery.Recovering:
			if status.RetryAt.IsZero() {
				snapshot.Phase, snapshot.Detail = statuscenter.AgentPreparing, "Resuming run"
			} else {
				snapshot.Phase = statuscenter.AgentRecovering
			}
			center.ResolveIssue("agent:" + evt.AgentID)
		case recovery.NeedsAttention:
			snapshot.Phase = statuscenter.AgentNeedsAttention
		case recovery.Interrupted:
			snapshot.Phase = statuscenter.AgentInterrupted
		case recovery.Recovered:
			snapshot.Phase = statuscenter.AgentPreparing
			center.ResolveIssue("agent:" + evt.AgentID)
		case recovery.Cancelled:
			snapshot.Phase = statuscenter.AgentCancelled
			center.ResolveIssue("agent:" + evt.AgentID)
			center.ResolveAgentFailures(evt.AgentID)
		case recovery.Continued:
			snapshot.Phase = statuscenter.AgentPreparing
			center.ResolveIssue("agent:" + evt.AgentID)
		case recovery.Failed:
			snapshot.Phase = statuscenter.AgentFailed
			center.ResolveIssue("agent:" + evt.AgentID)
		}
		if snapshot.NeedsAction {
			reason := status.Summary
			if reason == "" {
				reason = "Run interrupted"
				if status.State == recovery.NeedsAttention {
					reason = "Run paused"
				}
			}
			summary := snapshot.Label + ": " + reason
			inspect := statuscenter.Action{ID: "status.switch", Label: "Inspect agent", Enabled: true}
			center.SetIssue(statuscenter.IssueSnapshot{
				ID: "agent:" + evt.AgentID, Owner: snapshot.Ref, Severity: statuscenter.SeverityWarning,
				Summary: summary, Detail: status.Action,
				Actions: []statuscenter.Action{{ID: "agent.retry", Label: "Continue run", Enabled: true}, inspect},
			})
			center.Notify(statuscenter.NotificationRecord{
				DedupKey: "agent-recovery:" + status.ID, Owner: snapshot.Ref,
				Severity: statuscenter.SeverityWarning, Source: workstatus.NoticeSourceRecovery,
				Summary: summary, Detail: status.Action,
				// A historical notice cannot continue a newer incident.
				Actions: []statuscenter.Action{inspect},
			})
		}
	case "context_compaction_started", "context_compaction_stage", "context_compaction_retrying", "context_compaction_committing":
		snapshot.Phase, snapshot.Detail, snapshot.NeedsAction = statuscenter.AgentCompacting, "Compacting context", false
		if values, ok := evt.Data.(map[string]any); ok {
			if id, _ := values["request_id"].(string); id != "" && id != snapshot.RequestID {
				snapshot.StartedAt = snapshot.UpdatedAt
				snapshot.RequestID = id
			}
			if label, _ := values["stage_label"].(string); label != "" {
				snapshot.Detail = "Compacting context · " + label
			}
		}
	case "context_compacted", "context_compaction_cancelled", "context_compaction_failed":
		snapshot.NeedsAction = false
		if evt.Type == "context_compacted" {
			snapshot.Checkpoint = ""
			snapshot.CheckpointDetail = ""
		}
		if values, ok := evt.Data.(map[string]any); ok {
			if id, _ := values["request_id"].(string); id != "" {
				snapshot.RequestID = id
			}
		}
		// Automatic compaction resumes the same turn; the next request may
		// update its phase. Manual compaction ends as a separate operation.
		if node.State != nil && node.State.IsActive() {
			snapshot.Phase, snapshot.Detail = statuscenter.AgentPreparing, "Preparing context"
		} else {
			snapshot.Phase = statuscenter.AgentCompactionResult
			switch evt.Type {
			case "context_compacted":
				snapshot.Detail = "Context compacted"
			case "context_compaction_cancelled":
				snapshot.Detail = "Compaction cancelled"
			case "context_compaction_failed":
				snapshot.Detail = "Compaction failed"
			}
		}
	case "done":
		reason := "completed"
		if values, ok := evt.Data.(map[string]any); ok {
			reason, _ = values["reason"].(string)
		}
		snapshot.NeedsAction = false
		switch reason {
		case "failed":
			// The preceding recovery event owns the diagnostic. The terminal
			// acknowledgement must not replace it with a successful state.
			snapshot.Phase, snapshot.Detail = statuscenter.AgentFailed, "Turn failed"
			var detail string
			if node.State != nil {
				if status := node.State.RecoveryStatus(); status.State == recovery.Failed {
					detail = status.Detail
				}
			}
			center.FinishOperations(evt.AgentID, statuscenter.OperationFailed, detail)
		case "cancelled":
			snapshot.Phase, snapshot.Detail = statuscenter.AgentCancelled, "Cancelled"
			center.FinishOperations(evt.AgentID, statuscenter.OperationCancelled, "")
		default:
			snapshot.Phase, snapshot.Detail = w.finishedTurnStatus(snapshot.Ref)
			snapshot.NeedsAction = snapshot.Phase == statuscenter.AgentQuestion
			center.FinishOperations(evt.AgentID, statuscenter.OperationSucceeded, "")
			center.ResolveAgentFailures(evt.AgentID)
		}
	case "error":
		detail := fmt.Sprint(evt.Data)
		snapshot.Phase, snapshot.Detail, snapshot.NeedsAction = statuscenter.AgentFailed, detail, false
		center.FinishOperations(evt.AgentID, statuscenter.OperationFailed, detail)
		center.SetIssue(statuscenter.IssueSnapshot{
			ID: "agent:" + evt.AgentID, Owner: snapshot.Ref, Severity: statuscenter.SeverityError,
			Summary: snapshot.Label + " failed", Detail: detail,
		})
		center.Notify(statuscenter.NotificationRecord{
			DedupKey: "agent-failure:" + evt.AgentID, Owner: snapshot.Ref,
			Severity: statuscenter.SeverityError, Source: workstatus.NoticeSourceRun, Summary: snapshot.Label + " failed", Detail: "Open the agent transcript for details.",
			Actions: []statuscenter.Action{{ID: "status.switch", Label: "Inspect agent", Enabled: true}},
		})
	}
	center.SetAgent(snapshot)
}

// A successful turn releases the composer even when a command can wake the
// agent. Only the last command's settlement restores the completion mark. An
// open question comes first: the work goes on with the answer.
func (w *Workspace) finishedTurnStatus(owner statuscenter.ResourceRef) (statuscenter.AgentPhase, string) {
	if _, open := w.OpenQuestion(owner.ID); open > 0 {
		return statuscenter.AgentQuestion, "Needs answer"
	}
	switch n := w.Status.RunningCommands(owner); n {
	case 0:
		return statuscenter.AgentCompleted, "Completed"
	case 1:
		return statuscenter.AgentBackground, "Background command running"
	default:
		return statuscenter.AgentBackground, fmt.Sprintf("%d background commands running", n)
	}
}

func agentTerminalPhase(status string) (statuscenter.AgentPhase, string) {
	switch status {
	case "cancelled":
		return statuscenter.AgentCancelled, "Cancelled"
	case "failed", "error", "crashed", "failed_error", "failed_timeout", "failed_quota", "failed_policy":
		return statuscenter.AgentFailed, "Failed"
	default:
		return statuscenter.AgentCompleted, "Completed"
	}
}

func agentRequestOperation(snapshot statuscenter.AgentStatusSnapshot) statuscenter.OperationSnapshot {
	id := snapshot.RequestID
	if id == "" {
		id = fmt.Sprintf("agent-request:%s:%d", snapshot.Ref.ID, snapshot.TurnGeneration)
	}
	state := statuscenter.OperationRunning
	if snapshot.Phase == statuscenter.AgentWaiting {
		state = statuscenter.OperationWaiting
	}
	return statuscenter.OperationSnapshot{
		ID: id, Owner: snapshot.Ref, Kind: "provider-request", Label: snapshot.Detail,
		State: state, Progress: snapshot.UploadedBytes, Total: snapshot.TotalBytes, Unit: "bytes",
		StartedAt: snapshot.StartedAt, Cancellable: true,
		Actions: []statuscenter.Action{{ID: "agent.cancel", Label: "Cancel", Enabled: true}},
	}
}

// AgentToolDetail derives the status label without exposing structured tool names.
func AgentToolDetail(data any) string {
	if values, ok := data.(map[string]any); ok {
		if name, _ := values["name"].(string); name != "" {
			return "Running " + tools.DisplayToolName(name)
		}
	}
	return "Running tool"
}
