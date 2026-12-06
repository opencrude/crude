package turnloop

import (
	"context"
	"fmt"
	"slices"
	"strings"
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
	Call   provider.ToolCall
	Params map[string]any
	Risk   safety.CommandRisk
	// Reason says what the operation does, from the command checker.
	Reason string
	// Shell is the language of the shell that runs a command.
	Shell string
	// Requests are the latest genuine requests of the user, oldest first.
	// An agent assignment is not evidence that the user approved an action.
	Requests []string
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

const (
	reviewRequestCount = 3
	reviewRequestBytes = 2000
	reviewActionCount  = 8
	reviewActionBytes  = 400
)

// newPermissionEvidence reads the latest requests and tool calls from the
// conversation the agent is about to act on.
func newPermissionEvidence(messages []provider.ChatMessage) permissionEvidence {
	var evidence permissionEvidence
	for _, message := range slices.Backward(messages) {
		switch {
		case message.Role == "user" && message.IsGenuineUserInput():
			if len(evidence.requests) < reviewRequestCount {
				if text := strings.TrimSpace(message.ContentString()); text != "" {
					evidence.requests = append(evidence.requests, clipReviewText(text, reviewRequestBytes))
				}
			}
		case message.Role == "assistant":
			for j := len(message.ToolCalls) - 1; j >= 0 && len(evidence.actions) <= reviewActionCount; j-- {
				call := message.ToolCalls[j]
				evidence.actions = append(evidence.actions, permissionAction{id: call.ID, summary: reviewActionSummary(call)})
			}
		}
		if len(evidence.requests) == reviewRequestCount && len(evidence.actions) > reviewActionCount {
			break
		}
	}
	slices.Reverse(evidence.requests)
	slices.Reverse(evidence.actions)
	return evidence
}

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
	request := PermissionRequest{Call: tc, Params: params, Risk: risk, Reason: reason, Requests: a.permissionEvidence.requests}
	switch tc.Function.Name {
	case "execute_command", "async_execute_command", "exec_command":
		request.Shell = string(a.CommandPolicyFor(tc.Function.Name, params).Syntax)
	}
	for _, action := range a.permissionEvidence.actions {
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

// reviewPermission asks Auto Review about one request. allowed reports that
// it may run; denied is the tool result of a reviewer denial; note explains
// to the user why Auto Review left the decision to them.
func (a *Agent) reviewPermission(ctx context.Context, tc provider.ToolCall, params map[string]any, risk safety.CommandRisk, reason string, emit func(AgentEvent)) (allowed bool, note string, denied *execResult) {
	if a.PermissionReviewer == nil || a.yoloEnabled() {
		return false, "", nil
	}
	review := a.PermissionReviewer(ctx, a.permissionRequest(tc, params, risk, reason), emit)
	if ctx.Err() != nil {
		return false, "", &execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: "Permission review interrupted because the active turn was cancelled.", Outcome: toolresult.Outcome{State: toolresult.Cancelled}}, toolError: true}
	}
	if review.Decision != "allow" && review.Decision != "deny" {
		return false, review.Reason, nil
	}
	tag := "reviewer-allowed"
	if review.Decision == "deny" {
		tag = "reviewer-denied"
	}
	emit(AgentEvent{Type: "permission_resolved", Data: map[string]any{"internal_id": tc.InternalID, "tool_id": tc.ID, "tool": tc.Function.Name, "decision": tag, "reason": review.Reason}})
	if review.Decision == "allow" {
		return true, "", nil
	}
	message := fmt.Sprintf("Automatic reviewer denied this operation. Reason: %s", review.Reason)
	return false, "", &execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: message, AgentHint: prompt.HintDenied, Outcome: toolresult.Outcome{State: toolresult.Denied}}, toolError: true}
}

// permissionWait is the outcome of a permission prompt.
type permissionWait struct {
	response conversation.BlockResponse
	// answered reports a human answer in response.
	answered bool
	// reviewed reports that Auto Review decided after a policy change; the
	// request runs unless denied holds the reviewer's denial.
	reviewed bool
	denied   *execResult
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
			allowed, denied := review()
			if ctx.Err() != nil {
				return permissionWait{}
			}
			if response, ok := takeBlockResponse(responses, blockID); ok {
				return permissionWait{response: response, answered: true}
			}
			if allowed || denied != nil {
				return permissionWait{reviewed: true, denied: denied}
			}
		}
	}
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
