package turnloop

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/tools"
	"crude/types/conversation"
	"crude/types/toolresult"
)

// PermissionReview is advisory and request-local. Unknown/error decisions
// return to the existing human permission flow; no persistent grant is made.
// Reason explains every decision; for "ask" it tells the user why Auto
// Review did not decide, and is empty when Auto Review did not run.
type PermissionReview struct {
	Decision string
	Reason   string
}

// PermissionRequest is one operation that Auto Review checks, with the
// evidence it needs to judge whether the user would allow it.
type PermissionRequest struct {
	// WorkspaceAgent is set by the session, never by the tool or its caller.
	WorkspaceAgent bool
	// DrivenByApp is set when an app gives the agent its work over MCP. The
	// person writes to that app, so Requests does not hold what they asked for.
	DrivenByApp bool
	Call        provider.ToolCall
	Params      map[string]any
	Risk        safety.CommandRisk
	// Reason says what the operation does, from the command checker.
	Reason string
	// Shell is the language of the shell that runs a command.
	Shell string
	// Requests are the latest genuine requests of the user, oldest first.
	// An agent assignment is not evidence that the user approved an action.
	Requests []string
	// Decisions are the user's own answers to earlier permission prompts in
	// this session, oldest first, such as "allowed: execute_command: git push".
	Decisions []string
	// Actions are the agent's latest earlier tool calls, oldest first.
	Actions []string
}

// PermissionReviewer decides one PermissionRequest.
type PermissionReviewer func(context.Context, PermissionRequest, func(AgentEvent)) PermissionReview

// permissionEvidence is what Auto Review sees of the conversation: the
// user's requests and the agent's own tool calls. Assistant text and tool
// output stay out, so neither the agent nor a file it read can argue for an
// action.
type permissionEvidence struct {
	requests []string
	actions  []permissionAction
}

type permissionAction struct {
	id, summary string
}

// Auto Review sees enough of the conversation to judge the big picture: an
// explicit order or a standing permission the user gave earlier, and the
// path of the agent's recent work. Requests share one byte budget, so short
// messages such as "ok" do not push an earlier permission out of view. The
// payload limit drops the oldest entries first.
const (
	reviewRequestCount  = 64
	reviewRequestBytes  = 2000
	reviewRequestBudget = 12 * reviewRequestBytes
	reviewActionCount   = 12
	reviewActionBytes   = 400
)

// newPermissionEvidence reads the latest requests and tool calls from the
// conversation the agent is about to act on.
func newPermissionEvidence(messages []provider.ChatMessage) permissionEvidence {
	var evidence permissionEvidence
	budget := reviewRequestBudget
	for _, message := range slices.Backward(messages) {
		switch {
		case message.Role == "user" && message.IsGenuineUserInput() && !message.StartsAppTurn():
			if len(evidence.requests) < reviewRequestCount && budget > 0 {
				if text := strings.TrimSpace(message.ContentString()); text != "" {
					text = clipReviewText(text, min(reviewRequestBytes, max(budget, 64)))
					budget -= len(text)
					evidence.requests = append(evidence.requests, text)
				}
			}
		case message.Role == "assistant":
			for j := len(message.ToolCalls) - 1; j >= 0 && len(evidence.actions) <= reviewActionCount; j-- {
				call := message.ToolCalls[j]
				evidence.actions = append(evidence.actions, permissionAction{id: call.ID, summary: reviewActionSummary(call)})
			}
		}
		if (len(evidence.requests) == reviewRequestCount || budget <= 0) && len(evidence.actions) > reviewActionCount {
			break
		}
	}
	slices.Reverse(evidence.requests)
	slices.Reverse(evidence.actions)
	return evidence
}

func (a *Agent) setReviewEvidence(evidence permissionEvidence) { a.permissionEvidence.Store(&evidence) }

// reviewActionSummary names one earlier tool call: its command, or the
// operand the tool row shows.
func reviewActionSummary(call provider.ToolCall) string {
	name := call.Function.Name
	operand := ""
	switch name {
	case "execute_command", "async_execute_command":
		operand = tools.ExtractArg(call.Function.Arguments, "command")
	case "exec_command":
		operand = tools.ExtractArg(call.Function.Arguments, "cmd")
	default:
		operand = tools.SummarizeArgs(name, call.Function.Arguments)
	}
	return clipReviewText(strings.TrimSpace(name+": "+operand), reviewActionBytes)
}

// clipReviewText keeps the start and the end of a long text.
func clipReviewText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	head := limit * 3 / 4
	tail := limit - head
	for head > 0 && !utf8.RuneStart(text[head]) {
		head--
	}
	start := len(text) - tail
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[:head] + " … " + text[start:]
}

// permissionRequest assembles what Auto Review sees of one call.
func (a *Agent) permissionRequest(tc provider.ToolCall, params map[string]any, risk safety.CommandRisk, reason string) PermissionRequest {
	var evidence permissionEvidence
	if current := a.permissionEvidence.Load(); current != nil {
		evidence = *current
	}
	request := PermissionRequest{Call: tc, Params: params, Risk: risk, Reason: reason, Requests: evidence.requests, DrivenByApp: a.Provider.IsDriven()}
	if a.PermissionDecisions != nil {
		request.Decisions = a.PermissionDecisions.Decisions()
	}
	switch tc.Function.Name {
	case "execute_command", "async_execute_command", "exec_command":
		request.Shell = string(a.CommandPolicyFor(tc.Function.Name, params).Syntax)
	}
	for _, action := range evidence.actions {
		if action.id != "" && action.id == tc.ID {
			continue
		}
		request.Actions = append(request.Actions, action.summary)
	}
	if extra := len(request.Actions) - reviewActionCount; extra > 0 {
		request.Actions = request.Actions[extra:]
	}
	return request
}

// CommandApprovals is the session store of "Always allow" command answers,
// keyed by safety.CommandSafetyResult.ApprovalKeys.
type CommandApprovals interface {
	CommandApproved(keys []string) bool
	ApproveCommand(keys []string)
}

// PermissionDecisions is the session store of the user's answers to
// permission prompts. Auto Review reads them as the user's authorization.
type PermissionDecisions interface {
	RecordDecision(decision string)
	Decisions() []string
}

// recordPermissionAnswer keeps one human answer for later reviews, so a
// repeat of an action the user allowed is not blocked again.
func (a *Agent) recordPermissionAnswer(tc provider.ToolCall, response string) {
	if a.PermissionDecisions == nil {
		return
	}
	var verb string
	switch response {
	case "allow":
		verb = "allowed"
	case "always":
		verb = "always allowed"
	case "deny":
		verb = "denied"
	default:
		return
	}
	a.PermissionDecisions.RecordDecision(verb + ": " + reviewActionSummary(tc))
}

// An Auto Review block goes back to the agent as the tool result, so the
// agent chooses a safer step and the user is not interrupted. Repeated blocks
// show that the agent keeps pushing at a limit; then the user decides. Claude
// Code and Codex use the same kind of limit for their reviewers.
const (
	reviewBlockStreak = 3
	reviewBlockTotal  = 20
)

// reviewBlocks counts the Auto Review blocks of one agent since the user
// last answered one of its permission prompts.
type reviewBlocks struct {
	mu            sync.Mutex
	streak, total int
}

// blocked records one block and reports whether the user must now decide.
func (b *reviewBlocks) blocked() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.streak++
	b.total++
	return b.streak >= reviewBlockStreak || b.total >= reviewBlockTotal
}

// allowed ends a streak of blocks.
func (b *reviewBlocks) allowed() {
	b.mu.Lock()
	b.streak = 0
	b.mu.Unlock()
}

// answered starts a new count after the user decided a permission prompt.
func (b *reviewBlocks) answered() {
	b.mu.Lock()
	b.streak, b.total = 0, 0
	b.mu.Unlock()
}

// reviewPermission asks Auto Review about one request. allowed reports that
// it may run; denied is the tool result of a reviewer block; note explains
// to the user why Auto Review left the decision to them.
func (a *Agent) reviewPermission(ctx context.Context, tc provider.ToolCall, params map[string]any, risk safety.CommandRisk, reason string, emit func(AgentEvent)) (allowed bool, note string, denied *execResult) {
	if a.PermissionReviewer == nil || a.yoloEnabled() {
		return false, "", nil
	}
	review := a.PermissionReviewer(ctx, a.permissionRequest(tc, params, risk, reason), emit)
	if ctx.Err() != nil {
		return false, "", &execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: "Permission review interrupted because the active turn was cancelled.", Outcome: toolresult.Outcome{State: toolresult.Cancelled}}, toolError: true}
	}
	switch review.Decision {
	case "allow":
		a.reviewBlocks.allowed()
		emit(AgentEvent{Type: "permission_resolved", Data: map[string]any{"internal_id": tc.InternalID, "tool_id": tc.ID, "tool": tc.Function.Name, "decision": "reviewer-allowed", "reason": review.Reason}})
		return true, "", nil
	case "deny":
		if a.reviewBlocks.blocked() {
			return false, "Auto Review blocked this and other recent actions of this agent, so you decide. It says: " + review.Reason, nil
		}
		emit(AgentEvent{Type: "permission_resolved", Data: map[string]any{"internal_id": tc.InternalID, "tool_id": tc.ID, "tool": tc.Function.Name, "decision": "reviewer-denied", "reason": review.Reason}})
		message := fmt.Sprintf("Auto Review blocked this action. Reason: %s", review.Reason)
		return false, "", &execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: message, AgentHint: prompt.HintReviewBlocked, Outcome: toolresult.Outcome{State: toolresult.Denied}}, toolError: true}
	default:
		return false, review.Reason, nil
	}
}

// permissionWait is the outcome of a permission prompt.
type permissionWait struct {
	response conversation.BlockResponse
	// answered reports a human answer in response.
	answered bool
	// automatic is the policy that decided, never a human approval or grant.
	automatic string
	denied    *execResult
}

// awaitPermission waits for the answer to a permission prompt. When the
// session permission policy changes while the prompt waits, review checks
// the request again under the new policy, so turning Auto Review on answers
// the requests that are already waiting. A human answer always wins.
func (a *Agent) awaitPermission(ctx context.Context, responses <-chan conversation.BlockResponse, blockID string, review func() (bool, *execResult)) permissionWait {
	if responses == nil {
		return permissionWait{}
	}
	for {
		var changed <-chan struct{}
		if a.PermissionPolicyChanged != nil {
			changed = a.PermissionPolicyChanged()
		}
		// Subscribe before checking: YOLO may have changed while the blocking
		// event was being delivered, or while another child was waiting.
		if ctx.Err() != nil {
			return permissionWait{}
		}
		if a.yoloEnabled() {
			select {
			case response, ok := <-responses:
				if !ok {
					return permissionWait{}
				}
				if response.RequestID == blockID {
					return permissionWait{response: response, answered: true}
				}
				continue
			default:
				return permissionWait{automatic: "yolo"}
			}
		}
		select {
		case response, ok := <-responses:
			if !ok {
				return permissionWait{}
			}
			if response.RequestID == blockID {
				return permissionWait{response: response, answered: true}
			}
		case <-ctx.Done():
			return permissionWait{}
		case <-changed:
			if review == nil || a.yoloEnabled() {
				continue
			}
			allowed, denied := review()
			if ctx.Err() != nil {
				return permissionWait{}
			}
			if response, ok := takeBlockResponse(responses, blockID); ok {
				return permissionWait{response: response, answered: true}
			}
			if allowed || denied != nil {
				return permissionWait{automatic: "reviewer", denied: denied}
			}
		}
	}
}

// awaitPerson waits for the person, whatever the permission mode becomes.
func (a *Agent) awaitPerson(ctx context.Context, responses <-chan conversation.BlockResponse, blockID string, _ func() (bool, *execResult)) permissionWait {
	response, answered := waitForBlockResponse(ctx, responses, blockID)
	return permissionWait{response: response, answered: answered}
}

// takeBlockResponse returns an answer to blockID that is already queued.
func takeBlockResponse(responses <-chan conversation.BlockResponse, blockID string) (conversation.BlockResponse, bool) {
	for {
		select {
		case response, ok := <-responses:
			if !ok {
				return conversation.BlockResponse{}, false
			}
			if response.RequestID == blockID {
				return response, true
			}
		default:
			return conversation.BlockResponse{}, false
		}
	}
}
