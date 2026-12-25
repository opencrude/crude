package workspace

import (
	"fmt"

	"crude/types/conversation"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
	"crude/workspace/commandrun"
)

// Agent service notices change no conversation. Canonical ingress records their
// resource status before delivering typed presentation facts to attached shells.
const (
	NoticeResponseContinuationUnavailable = "response_continuation_unavailable"
	NoticeCompactionRoute                 = "compaction_route_notice"
	NoticeProjectGuidanceWarning          = "project_guidance_warning"
	NoticeMemorySaved                     = "memory_saved"
	NoticeMemoryRecallUnavailable         = "memory_recall_unavailable"
	NoticeAsyncCommandStatus              = "async_command_status"
	NoticeAttachmentExcluded              = "attachment_excluded"
	NoticeAgentSessionLinkUnsaved         = "agent_session_link_unsaved"
	NoticeQueuedInputFailed               = "queued_input_failed"
)

// AgentNotice is one typed service notice.
type AgentNotice struct {
	Type    string `json:"type"`
	AgentID string `json:"agent_id,omitempty"`
	// Identity preserves exact source-event identity when the producer has one.
	// Bare service events are admitted once by the canonical actor, not shells.
	Identity conversation.RuntimeEventIdentity `json:"identity"`
	// Reason explains a service notice.
	Reason string `json:"reason,omitempty"`
	// Count and Titles describe memories saved from the session.
	Count  int      `json:"count,omitempty"`
	Titles []string `json:"titles,omitempty"`
	// SummaryChanged refreshes the saved-session registry even if the curator
	// did not save a separate memory to notify the user about.
	SummaryChanged bool `json:"summary_changed,omitempty"`
	// Commands is the owner's complete background-command snapshot.
	Commands []commandrun.Info `json:"commands,omitempty"`
}

// NoticeFromEvent recognizes a service notice. It reports false for every
// semantic event, which must enter ApplyAgentEvent instead.
func NoticeFromEvent(evt agentstate.Event) (AgentNotice, bool) {
	notice := AgentNotice{Type: evt.Type, AgentID: evt.AgentID, Identity: evt.Identity}
	switch evt.Type {
	case NoticeResponseContinuationUnavailable, NoticeAttachmentExcluded, NoticeMemoryRecallUnavailable, NoticeCompactionRoute, NoticeProjectGuidanceWarning, NoticeQueuedInputFailed, NoticeAgentSessionLinkUnsaved:
		data, _ := evt.Data.(map[string]any)
		notice.Reason, _ = data["reason"].(string)
	case NoticeMemorySaved:
		data, _ := evt.Data.(map[string]any)
		notice.Count, _ = data["count"].(int)
		notice.Titles, _ = data["titles"].([]string)
		notice.SummaryChanged, _ = data["summary_changed"].(bool)
	case NoticeAsyncCommandStatus:
		commands, ok := evt.Data.([]commandrun.Info)
		if !ok {
			return AgentNotice{}, false
		}
		notice.Commands = append([]commandrun.Info(nil), commands...)
	default:
		return AgentNotice{}, false
	}
	return notice, true
}

// ApplyAgentNotice records resource facts once at the serialized workspace
// ingress. Shells only project the notice; neither attachment nor repaint owns
// command operations or failure notifications. It reports whether the
// agent's activity also changed and needs to reach attached shells.
func (w *Workspace) ApplyAgentNotice(notice AgentNotice) (activityChanged bool) {
	if w == nil || w.Status == nil {
		return
	}
	owner := statuscenter.ResourceRef{Kind: statuscenter.ResourceWorkspace, ID: w.RootPath}
	var node *agentstate.Node
	if notice.AgentID != "" {
		if w.AgentMgr == nil {
			return
		}
		node = w.AgentMgr.Node(notice.AgentID)
		session := w.SessionForAgent(notice.AgentID)
		if node == nil || session == nil {
			return
		}
		owner = statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: notice.AgentID, SessionID: session.SessionID}
		if node.Parent != nil {
			owner.ParentID = node.Parent.ID
		}
	}
	if notice.Identity != (conversation.RuntimeEventIdentity{}) &&
		(!notice.Identity.Valid() || notice.Identity.AgentID != notice.AgentID ||
			!w.agentEventOwnerMatches(node, nil, notice.Identity)) {
		return
	}
	n := statuscenter.NotificationRecord{Owner: owner}
	switch notice.Type {
	case NoticeAsyncCommandStatus:
		if node == nil {
			return false
		}
		w.Status.ObserveCommands(owner, notice.Commands)
		status, ok := w.Status.Agent(node.ID)
		if !ok || status.Ref.SessionID != owner.SessionID ||
			(status.Phase != statuscenter.AgentCompleted && status.Phase != statuscenter.AgentBackground) {
			return false
		}
		phase, detail := w.finishedTurnStatus(owner)
		if phase == status.Phase && detail == status.Detail {
			return false
		}
		status.Phase, status.Detail = phase, detail
		w.Status.SetAgent(status)
		return true
	case NoticeCompactionRoute:
		n.Severity, n.Source, n.Summary, n.Detail = statuscenter.SeverityInfo, "compaction", "Compaction method changed", notice.Reason
	case NoticeQueuedInputFailed:
		n.Severity, n.Source, n.Summary = statuscenter.SeverityError, "input", notice.Reason
	case NoticeProjectGuidanceWarning:
		n.Severity, n.Source, n.Summary, n.Detail = statuscenter.SeverityWarning, "guidance", "Crude could not read some project instructions.", notice.Reason
	case NoticeMemoryRecallUnavailable:
		n.Severity, n.Source, n.Summary, n.Detail = statuscenter.SeverityWarning, "memory", "This task starts without saved memories.", notice.Reason
	case NoticeAgentSessionLinkUnsaved:
		n.Severity, n.Source = statuscenter.SeverityWarning, "agent"
		n.Summary = "Crude could not save the link to the agent's session. The next turn starts a new agent session with the full history."
		n.Detail = notice.Reason
	case NoticeAttachmentExcluded:
		n.DedupKey = "attachment:" + notice.AgentID + ":" + notice.Reason
		n.Severity, n.Source, n.Summary, n.Detail = statuscenter.SeverityWarning, "attachment", notice.Reason, notice.Reason
	case NoticeResponseContinuationUnavailable:
		n.Summary = "The provider did not return a request ID. Crude sends the full context with each request."
		if notice.Reason == "response_not_stored" {
			n.Summary = "The provider does not keep earlier requests. Crude sends the full context with each request."
		}
		n.Source, n.Read, n.Transient = "feedback", true, true
	case NoticeMemorySaved:
		if notice.Count <= 0 {
			return
		}
		n.Summary = fmt.Sprintf("Memory: saved %d from this session", notice.Count)
		if len(notice.Titles) > 0 {
			n.Summary = fmt.Sprintf("Memory: saved %q", notice.Titles[0])
			if notice.Count > 1 {
				n.Summary += fmt.Sprintf(" +%d more", notice.Count-1)
			}
		}
		n.Source, n.Read, n.Transient = "feedback", true, true
	default:
		return
	}
	if n.DedupKey == "" {
		n.DedupKey = n.Source + ":" + string(owner.Kind) + ":" + owner.ID + ":" + n.Summary
	}
	if notice.Identity.Valid() {
		n.ID = "agent-notice:" + notice.Identity.EventID
		w.Status.NotifyOnce(n)
	} else {
		w.Status.Notify(n)
	}
	return false
}
