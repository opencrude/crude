package turnloop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	captypes "crude/types/capability"

	"crude/agent/codexio"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/tools"
	"crude/internal/logger"
	"crude/internal/metrics"
	"crude/types/command"
	"crude/types/control"
	"crude/types/conversation"
	"crude/types/toolresult"
)

type execResult struct {
	index     int
	id        string
	params    map[string]any
	name      string
	result    tools.ToolResult
	toolError bool
	duration  time.Duration
	// failure marks a tool whose effects are uncertain (it panicked). Later
	// serialized calls of the same batch are skipped, but the run continues:
	// the model receives the error and inspects state before acting again.
	failure error
}

type toolPanicError struct{ message string }

func (e *toolPanicError) Error() string { return e.message }

type toolParamSchema struct {
	Required []string `json:"required"`
}

// PlanInvestigationPolicy asks the session owner whether a command needs
// consent to run. The dispatcher rechecks scope and consent before launch.
type PlanInvestigationPolicy struct {
	// Allows checks the turn contract before any tool can ask for approval or dispatch.
	Allows      func(string) bool
	HostCommand func(context.Context, string, map[string]any) (*PlanInvestigationHostRequest, error)
}

type PlanInvestigationHostRequest struct {
	Directory string
	Decide    func(string) error
}

func findToolDef(name string, defs []tools.ToolDef) *tools.ToolFuncDef {
	for i := range defs {
		if defs[i].Function.Name == name {
			return &defs[i].Function
		}
	}
	return nil
}

// intendedTool is the available tool that a name with a garbled namespace means
// ("jewel_grep_files" for grep_files), or empty when name is available, is that
// of an MCP server, or means none. The longest match wins, so
// "x_async_execute_command" is async_execute_command. The checks of the tool
// itself still apply to the call.
func intendedTool(name string, defs []tools.ToolDef) string {
	if len(defs) == 0 || strings.HasPrefix(name, "mcp__") || findToolDef(name, defs) != nil {
		return ""
	}
	match := ""
	for i := range defs {
		candidate := defs[i].Function.Name
		if candidate != "" && len(candidate) > len(match) && strings.HasSuffix(name, "_"+candidate) {
			match = candidate
		}
	}
	return match
}

// closestToolHint names the tool for the work of a tool that this model does
// not have, so that it need not guess.
func closestToolHint(name string, defs []tools.ToolDef) string {
	match := ""
	// A conversation can move to a model that has the other family of tools.
	if other := map[string]string{"exec_command": "execute_command", "shell": "execute_command", "apply_patch": "edit_file",
		"edit_file": "apply_patch", "write_file": "apply_patch"}[name]; findToolDef(other, defs) != nil {
		match = other
	}
	if match == "" {
		return ""
	}
	return prompt.HintClosestTool(match)
}

// impliedParam fills in an argument that the call leaves out but that has only
// one meaning.
func impliedParam(tool, name string, params map[string]any) bool {
	switch tool + "." + name {
	case "execute_command.command":
		if text, ok := params["cmd"].(string); ok && strings.TrimSpace(text) != "" {
			params["command"] = text
			return true
		}
	case "agent_send.kind":
		params["kind"] = "note"
		if getStr(params, "reply_to") != "" {
			params["kind"] = "reply"
		}
		return true
	case "update_plan.plan_id":
		return true // the active plan
	}
	return false
}

func validateRequiredParams(toolName string, params map[string]any, defs []tools.ToolDef) string {
	if toolName == "apply_patch" {
		if _, err := codexio.Parse(getStr(params, "input")); err != nil {
			return "Error: " + err.Error()
		}
		return ""
	}
	// The plan handler takes two forms of update_plan: Crude's own (with
	// plan_id) and the step list form that Codex models and ACP agents use.
	if _, steps := params["plan"]; toolName == "update_plan" && steps {
		return ""
	}
	def := findToolDef(toolName, defs)
	if def == nil {
		return ""
	}
	var schema toolParamSchema
	if err := json.Unmarshal(def.Parameters, &schema); err != nil || len(schema.Required) == 0 {
		return ""
	}
	var empty []string
	for _, req := range schema.Required {
		val, exists := params[req]
		if !exists && impliedParam(toolName, req, params) {
			continue
		}
		if !exists {
			empty = append(empty, req)
			continue
		}
		if s, ok := val.(string); ok && strings.TrimSpace(s) == "" {
			empty = append(empty, req)
		}
	}
	if len(empty) > 0 {
		return fmt.Sprintf("Error: tool %q has empty required parameter(s): %s", toolName, strings.Join(empty, ", "))
	}
	if toolName == "edit_file" {
		old, oldOK := params["old_string"].(string)
		replacement, newOK := params["new_string"].(string)
		if oldOK && newOK && old == replacement {
			return "Error: no changes to make: old_string and new_string are exactly the same."
		}
	}
	return ""
}

func (a *Agent) executeToolCalls(ctx context.Context, toolCalls []provider.ToolCall, emit func(AgentEvent), blockResolveCh <-chan conversation.BlockResponse) <-chan execResult {
	ch := make(chan execResult, len(toolCalls))

	type indexedToolCall struct {
		index int
		call  provider.ToolCall
	}
	var nonBlocking, waits, blocking []indexedToolCall
	for index, tc := range toolCalls {
		indexed := indexedToolCall{index: index, call: tc}
		switch {
		case tc.Function.Name == "wait" || tc.Function.Name == "agent_wait":
			waits = append(waits, indexed)
		case (isPotentiallyBlocking(tc.Function.Name) || strings.HasPrefix(tc.Function.Name, "mcp__")) && !a.parallelCommandAllowed(tc):
			blocking = append(blocking, indexed)
		default:
			nonBlocking = append(nonBlocking, indexed)
		}
	}

	send := func(result execResult) {
		ch <- result
	}

	// A model batch can contain hundreds of reads or command launches. Size
	// the active workers by local capacity, not by the number of calls. Keep
	// two independent I/O calls possible even on a single processor. The
	// serialized approval lane below never competes for these workers.
	// Waits must not occupy the workers that send messages, stop jobs or
	// otherwise unblock those waits.
	for _, group := range [][]indexedToolCall{nonBlocking, waits} {
		var next atomic.Int64
		for range min(len(group), max(2, runtime.GOMAXPROCS(0))) {
			go func() {
				for {
					i := int(next.Add(1) - 1)
					if i >= len(group) {
						return
					}
					indexed := group[i]
					result := a.executeOneToolCall(ctx, indexed.call, emit, nil)
					result.index = indexed.index
					send(result)
				}
			}()
		}
	}

	if len(blocking) > 0 {
		go func() {
			crashed := ""
			for _, indexed := range blocking {
				if crashed != "" {
					skipped := execResult{index: indexed.index, toolError: true,
						result: tools.ToolResult{Content: "Not run: " + crashed + " crashed before this call, and its effects are not known. Check them, then send this call again.",
							Outcome: toolresult.Outcome{State: toolresult.NotRun, Summary: "Not run. " + crashed + " crashed first."}}}
					send(a.publishToolResult(indexed.call, skipped, emit))
					continue
				}
				result := a.executeOneToolCall(ctx, indexed.call, emit, blockResolveCh)
				result.index = indexed.index
				if result.failure != nil {
					crashed = indexed.call.Function.Name
				}
				send(result)
			}
		}()
	}

	return ch
}

func (a *Agent) executeOneToolCall(
	ctx context.Context,
	tc provider.ToolCall,
	emit func(AgentEvent),
	blockResolveCh <-chan conversation.BlockResponse,
) (result execResult) {
	started := time.Now()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.RecoveredPanic("tool "+tc.Function.Name, recovered)
			message := fmt.Sprintf("Error: tool %q panicked: %v", tc.Function.Name, recovered)
			a.logger.Error("TOOL", "panic", "name", tc.Function.Name, "error", recovered)
			result = execResult{id: tc.ID, name: tc.Function.Name, toolError: true,
				result: tools.ToolResult{Content: message, AgentHint: prompt.HintUncertain,
					Outcome: toolresult.Outcome{State: toolresult.Uncertain, Summary: "Effects are unknown. Check the affected state."}},
				failure: &toolPanicError{message: message}}
		}
		if result.duration == 0 {
			result.duration = time.Since(started)
		}
		result = a.publishToolResult(tc, result, emit)

	}()
	if err := ctx.Err(); err != nil {
		return execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: "Turn cancelled before tool execution.", Outcome: toolresult.Outcome{State: toolresult.Cancelled}}, toolError: true}
	}
	defer toolRuns.Since(tc.Function.Name, time.Now())
	return a.executeToolCall(ctx, tc, emit, blockResolveCh)
}

// publishToolResult is the only completion projection for executed calls.
// The returned value is also used to compose the immutable provider result.
func (a *Agent) publishToolResult(tc provider.ToolCall, result execResult, emit func(AgentEvent)) execResult {
	result.id, result.name = tc.ID, tc.Function.Name
	result.result = tools.SettleResult(tc.Function.Name, result.result, result.toolError)
	result.result.Outcome.CallID = tc.InternalID
	data := map[string]any{
		"internal_id": tc.InternalID, "tool_id": tc.ID, "name": tc.Function.Name,
		"result": result.result.Content, "outcome": result.result.Outcome,
		"tool_dur_ms":     result.duration.Milliseconds(),
		"tool_est_tokens": provider.EstimateTokens(tc.Function.Arguments, a.Model),
		"lines_added":     result.result.Added, "lines_removed": result.result.Removed,
	}
	if result.toolError {
		data["error"] = "true"
	}
	if len(result.result.References) > 0 {
		data["references"] = slices.Clone(result.result.References)
	}
	emit(AgentEvent{Type: "tool_result", Data: data})
	return result
}

func isPotentiallyBlocking(name string) bool {
	switch name {
	case "question", "multi_tool_use.parallel":
		return true
	case "exec_command", "write_stdin", "execute_command", "async_execute_command":
		return true
	case "apply_patch", "write_file", "edit_file", "delete_file", "move_file", "copy_file", "open_plan_investigation":
		return true
	case "publish_report":
		return true
	case "update_plan", "get_plan":
		return true
	// Approval-producing operations need the shared block response channel;
	// without it an authorization prompt resolves as an immediate denial.
	case "capability_activate", "crude_control":
		return true
	default:
		return false
	}
}

func (a *Agent) executeToolCall(ctx context.Context, tc provider.ToolCall, emit func(AgentEvent), blockResolveCh <-chan conversation.BlockResponse) execResult {
	internalID := tc.InternalID
	blockID := internalID
	if blockID == "" {
		blockID = tc.ID
	}

	if meant := intendedTool(tc.Function.Name, a.FilteredTools); meant != "" {
		a.logger.Info("TOOL", "name_repaired", "sent", tc.Function.Name, "tool", meant)
		tc.Function.Name = meant
	}
	params, parseErr := provider.ToolCallParams(tc)
	if err := parseErr; err != nil {
		a.logger.Error("TOOL", "invalid_args", "name", tc.Function.Name, "error", err.Error())
		errResult := "Error: invalid arguments: " + err.Error()
		emit(AgentEvent{Type: "tool_call", Data: map[string]any{
			"internal_id": internalID,
			"tool_id":     tc.ID,
			"name":        tc.Function.Name,
			"args":        tc.Function.Arguments,
		}})
		return execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: errResult}, toolError: true}
	}

	validationDefs := a.FilteredTools
	if validationDefs == nil {
		validationDefs = tools.ForModel(tools.AgentTools, a.Provider.ToolModel(a.Model))
	}
	errMsg, errHint := "", ""
	var errOutcome toolresult.Outcome
	if a.FilteredTools != nil && findToolDef(tc.Function.Name, validationDefs) == nil {
		errMsg = fmt.Sprintf("Error: tool %q is not available to this agent.", tc.Function.Name)
		errHint = closestToolHint(tc.Function.Name, validationDefs)
	} else {
		errMsg = validateRequiredParams(tc.Function.Name, params, validationDefs)
		if errMsg != "" && tc.Function.Name == "crude_control" {
			errHint = prompt.HintControlShape
		}
	}
	if plan := a.PlanInvestigation; errMsg == "" && plan != nil && plan.Allows != nil && !plan.Allows(tc.Function.Name) {
		errMsg = fmt.Sprintf("Plan mode does not allow %s.", tc.Function.Name)
		errHint, errOutcome.State = prompt.HintPlanMode, toolresult.Denied
	}
	if errMsg == "" && tc.Function.Name == "apply_patch" {
		errMsg = a.validatePatchPermissions(params)
		if errMsg != "" {
			errHint = prompt.HintDenied
			errOutcome.State = toolresult.Denied
		}
	}
	var metadata tools.ToolMetadata
	if errMsg == "" {
		var known bool
		metadata, known = tools.NativeMetadata(tc.Function.Name)
		if a.ToolMetadata != nil {
			metadata, known = a.ToolMetadata(tc.Function.Name)
		}
		if strings.HasPrefix(tc.Function.Name, "mcp__") && (!known || !PolicyAllowsMetadata(a.Policy, metadata)) {
			errMsg = "Error: dynamic tool is unknown or denied by the effective agent policy."
			errHint = prompt.HintDenied
			errOutcome.State = toolresult.Denied
		}
	}
	if errMsg != "" {
		a.logger.Warn("TOOL", "empty_required_param", "name", tc.Function.Name)
		emit(AgentEvent{Type: "tool_call", Data: map[string]any{
			"internal_id": internalID,
			"tool_id":     tc.ID,
			"name":        tc.Function.Name,
			"args":        tc.Function.Arguments,
		}})
		return execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: errMsg, AgentHint: errHint, Outcome: errOutcome}, toolError: true}
	}

	if tc.Function.Name == "question" && blockResolveCh != nil {
		questionsJSON, questionErr := normalizeQuestionRequest(params)
		if questionErr != nil {
			errResult := "Error: invalid question request: " + questionErr.Error()
			emit(AgentEvent{Type: "tool_call", Data: map[string]any{
				"internal_id": internalID, "tool_id": tc.ID, "name": "question", "args": formatToolArgs(params),
			}})
			return execResult{id: tc.ID, name: "question", result: tools.ToolResult{Content: errResult}, toolError: true}
		}

		emit(AgentEvent{Type: "tool_call", Data: map[string]any{
			"internal_id": internalID,
			"tool_id":     tc.ID,
			"name":        "question",
			"args":        formatToolArgs(params),
		}})
		if a.OpenQuestion != nil {
			if err := a.OpenQuestion(blockID, string(questionsJSON)); err != nil {
				return execResult{id: tc.ID, name: "question", result: tools.ToolResult{Content: "Error: " + err.Error()}, toolError: true}
			}
			return execResult{id: tc.ID, name: "question", result: tools.ToolResult{Content: openQuestionResult(questionsJSON), AgentHint: prompt.HintQuestionOpen}}
		}
		drainStaleBlockResponses(blockResolveCh)
		emit(AgentEvent{Type: "blocking", Data: map[string]any{
			"block_id":       blockID,
			"operation":      "questions",
			"tool":           "question",
			"questions_json": string(questionsJSON),
		}})
		resp, ok := waitForBlockResponse(ctx, blockResolveCh, blockID)
		if !ok {
			emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": blockID}})
			result := "Question interrupted because the active turn was cancelled."
			return execResult{id: tc.ID, name: "question", result: tools.ToolResult{Content: result, Outcome: toolresult.Outcome{State: toolresult.Cancelled}}, toolError: true}
		}
		emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": blockID}})
		result, resultError := questionBlockResult(resp)
		if !resultError {
			result = a.withAnswerAttachments(ctx, result, resp)
		}

		return execResult{id: tc.ID, name: "question", result: result, toolError: resultError}
	}

	if tc.Function.Name == "reply" {
		text := getStr(params, "content")
		emit(AgentEvent{Type: "tool_call", Data: map[string]any{
			"internal_id": internalID, "tool_id": tc.ID, "name": "reply", "content": text,
		}})
		// A reopened session reads the text from the call. When the arguments
		// needed a repair, the result keeps it.
		result := "The user can read this message now."
		if tools.ExtractArg(tc.Function.Arguments, "content") != text {
			result = text
		}
		return execResult{id: tc.ID, params: params, name: "reply", result: tools.ToolResult{Content: result}}
	}

	if tc.Function.Name == "execute_command" || tc.Function.Name == "async_execute_command" || tc.Function.Name == "exec_command" || (tc.Function.Name == "write_stdin" && getStr(params, "chars") != "") {
		cmd := getStr(params, "command")
		if tc.Function.Name == "exec_command" {
			cmd = getStr(params, "cmd")
		}
		if tc.Function.Name == "write_stdin" {
			cmd = getStr(params, "chars")
		}
		policy := a.CommandPolicyFor(tc.Function.Name, params)
		sr := safety.CheckCommandSafetyWithPolicy(cmd, a.logger, policy)
		if getStr(params, "sandbox_permissions") == "require_escalated" || (tc.Function.Name == "write_stdin" && cmd != "\x03") {
			if !sr.Risk.IsAlwaysBlocked() {
				sr.Risk = safety.RiskUnknown
				sr.ConfirmationRequired = true
				sr.Reason = "This request needs approval to run with extra access or send input to a running command."
			}
		}
		if a.CommandPolicy.NotifyDangerous && sr.Risk >= safety.RiskDestructive {
			emit(AgentEvent{Type: "safety_alert", Data: map[string]any{
				"risk": sr.Risk.String(), "reason": sr.Reason, "command": cmd,
			}})
		}
		if sr.Risk.IsAlwaysBlocked() {
			errMsg := fmt.Sprintf("Command blocked: %s\nSuggestion: %s", sr.Reason, sr.Suggestion)
			a.logger.Warn("SAFETY", "blocked", "command", cmd, "reason", sr.Reason)
			return execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: errMsg, AgentHint: prompt.HintDenied, Outcome: toolresult.Outcome{State: toolresult.Denied}}, toolError: true}
		}
		if a.PlanInvestigation != nil && tc.Function.Name != "write_stdin" {
			if refused := a.confirmPlanInvestigationHost(ctx, tc, params, cmd, blockID, emit, blockResolveCh); refused != nil {
				return *refused
			}
		}
		autoAllowed := false
		reviewNote := ""
		approvalKeys := a.commandApprovalKeys(tc.Function.Name, params, policy, sr)
		asks := func() bool { return sr.NeedsConfirmation() && (sr.PersonDecides || !a.yoloEnabled()) }
		if asks() {
			if a.CommandApprovals != nil && a.CommandApprovals.CommandApproved(approvalKeys) {
				// "Always allow" earlier in this session covers every command here.
				autoAllowed = true
				emitPermissionDecision(emit, tc, "always")
			} else if !sr.PersonDecides {
				var denied *execResult
				autoAllowed, reviewNote, denied = a.reviewPermission(ctx, tc, params, sr.Risk, sr.Reason, emit)
				if denied != nil {
					return *denied
				}
			}
		}
		if !autoAllowed && asks() {
			drainStaleBlockResponses(blockResolveCh)
			emit(AgentEvent{Type: "blocking", Data: map[string]string{
				"block_id":       blockID,
				"operation":      "Run command",
				"tool":           tc.Function.Name,
				"target":         cmd,
				"question":       "Allow this command?",
				"risk":           sr.Risk.String(),
				"reason":         sr.Reason,
				"suggestion":     sr.Suggestion,
				"rule":           sr.MatchedRule,
				"auto_review":    reviewNote,
				"person_decides": strconv.FormatBool(sr.PersonDecides),
			}})
			await := a.awaitPermission
			if sr.PersonDecides {
				await = a.awaitPerson
			}
			wait := await(ctx, blockResolveCh, blockID, func() (bool, *execResult) {
				allowed, _, denied := a.reviewPermission(ctx, tc, params, sr.Risk, sr.Reason, emit)
				return allowed, denied
			})
			emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": blockID}})
			switch {
			case wait.denied != nil:
				return *wait.denied
			case wait.automatic != "":
				a.logger.Info("BLOCK", "resolved", "policy", wait.automatic, "operation", sr.Risk.String(), "tool", tc.Function.Name)
			case !wait.answered:
				return execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: "Permission request interrupted because the active turn was cancelled.", Outcome: toolresult.Outcome{State: toolresult.Cancelled}}, toolError: true}
			default:
				resp := wait.response.Value
				a.reviewBlocks.answered()
				a.recordPermissionAnswer(tc, resp)
				emitPermissionDecision(emit, tc, resp)
				if resp == "deny" {
					errMsg := fmt.Sprintf("Command denied by the user.\nReason: %s", sr.Reason)
					a.logger.Warn("SAFETY", "denied", "command", cmd, "risk", sr.Risk.String())
					return execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: errMsg, AgentHint: prompt.HintDenied, Outcome: toolresult.Outcome{State: toolresult.Denied}}, toolError: true}
				}
				a.logger.Info("BLOCK", "resolved", "response", resp, "operation", sr.Risk.String(), "tool", tc.Function.Name)
				if resp == "always" && a.CommandApprovals != nil {
					a.CommandApprovals.ApproveCommand(approvalKeys)
				}
			}
		}
	}

	fileCheck := false
	fileOp := ""
	fileTarget := ""
	filePath := ""
	switch tc.Function.Name {
	case "apply_patch":
		fileCheck = true
		fileOp = "Update"
		parsed, _ := codexio.Parse(getStr(params, "input"))
		fileTarget = strings.Join(parsed.Paths(""), ", ")
	case "write_file":
		fileCheck = true
		fileOp = "Create"
		filePath = getStr(params, "path")
		fileTarget = filePath
	case "edit_file":
		fileCheck = true
		fileOp = "Update"
		filePath = getStr(params, "path")
		fileTarget = filePath
	case "delete_file":
		fileCheck = true
		fileOp = "Delete"
		filePath = getStr(params, "path")
		fileTarget = filePath
	case "move_file":
		fileCheck = true
		fileOp = "Update"
		src := getStr(params, "source")
		dst := getStr(params, "destination")
		filePath = dst
		fileTarget = src + " → " + dst
	case "copy_file":
		fileCheck = true
		fileOp = "Create"
		src := getStr(params, "source")
		dst := getStr(params, "destination")
		filePath = dst
		fileTarget = src + " → " + dst
	}

	// Files and external tools share one permission decision on the actual call.
	needsPermission := fileCheck
	operation, target, reason := fileOp, fileTarget, fmt.Sprintf("The %s tool modifies files on disk", tc.Function.Name)
	question := fileQuestion("the agent", operation, target)
	risk, riskLabel := safety.RiskProjectWrite, "write"
	var approvalKeys []string
	if metadata.Dynamic && metadata.Effect != captypes.EffectRead {
		needsPermission = true
		operation, target = "MCP call", tc.Function.Name
		question = "Allow this tool call?"
		reason = controlArgumentLines(json.RawMessage(tc.Function.Arguments))
		risk = approvalRisk(map[string]any{"effect": metadata.Effect})
		riskLabel = risk.String()
		// Always allow covers only these arguments, this tool, server and contract.
		key, _ := json.Marshal([]any{metadata.ServerRevision, metadata.Name, metadata.Scope, metadata.Effect, metadata.Fingerprint, params})
		approvalKeys = []string{fmt.Sprintf("mcp:%x", sha256.Sum256(key))}
	}
	autoAllowed := false
	reviewNote := ""
	if needsPermission && !a.yoloEnabled() {
		var denied *execResult
		if len(approvalKeys) > 0 && a.CommandApprovals != nil && a.CommandApprovals.CommandApproved(approvalKeys) {
			autoAllowed = true
			emitPermissionDecision(emit, tc, "always")
		} else {
			autoAllowed, reviewNote, denied = a.reviewPermission(ctx, tc, params, risk, reason, emit)
		}
		if denied != nil {
			return *denied
		}
	}
	if needsPermission && !autoAllowed && !a.yoloEnabled() {

		drainStaleBlockResponses(blockResolveCh)
		blockingData := map[string]string{
			"block_id":    blockID,
			"operation":   operation,
			"tool":        tc.Function.Name,
			"target":      target,
			"question":    question,
			"risk":        riskLabel,
			"reason":      reason,
			"suggestion":  "",
			"auto_review": reviewNote,
		}
		if tc.Function.Name == "apply_patch" {
			blockingData["patch_input"] = getStr(params, "input")
		}
		if a.PlanInvestigation != nil {
			blockingData["plan_investigation_path"] = "true"
		}
		emit(AgentEvent{Type: "blocking", Data: blockingData})
		wait := a.awaitPermission(ctx, blockResolveCh, blockID, func() (bool, *execResult) {
			allowed, _, denied := a.reviewPermission(ctx, tc, params, risk, reason, emit)
			return allowed, denied
		})
		emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": blockID}})
		if wait.denied != nil {
			return *wait.denied
		}
		if wait.automatic == "" && !wait.answered {
			return execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: "Permission request interrupted because the active turn was cancelled.", Outcome: toolresult.Outcome{State: toolresult.Cancelled}}, toolError: true}
		}
		resp := wait.response.Value
		if wait.automatic != "" {
			resp = wait.automatic
		} else {
			a.reviewBlocks.answered()
			a.recordPermissionAnswer(tc, resp)
			emitPermissionDecision(emit, tc, resp)
		}
		if wait.automatic == "" && resp != "allow" && resp != "always" {
			errMsg := fmt.Sprintf("%s operation denied by the user.\nTarget: %s", operation, target)
			a.logger.Warn("SAFETY", "denied", "tool", tc.Function.Name, "target", fileTarget, "op", operation)
			return execResult{id: tc.ID, name: tc.Function.Name, result: tools.ToolResult{Content: errMsg, AgentHint: prompt.HintDenied, Outcome: toolresult.Outcome{State: toolresult.Denied}}, toolError: true}
		}
		a.logger.Info("BLOCK", "resolved", "response", resp, "operation", fileOp, "tool", tc.Function.Name)
		// Scoped changes never grant a corresponding ordinary source write.
		if resp == "always" && a.PlanInvestigation == nil {
			if len(approvalKeys) > 0 {
				if a.CommandApprovals != nil {
					a.CommandApprovals.ApproveCommand(approvalKeys)
				}
			} else if tc.Function.Name == "apply_patch" {
				emit(AgentEvent{Type: "confirmation_always", Data: map[string]string{"operation": fileOp, "tool": tc.Function.Name, "patch_input": getStr(params, "input")}})
			} else {
				emit(AgentEvent{Type: "confirmation_always", Data: map[string]string{
					"operation": fileOp, "tool": tc.Function.Name, "target": filePath,
				}})
			}
		}
	}

	emit(AgentEvent{Type: "tool_call", Data: map[string]any{
		"internal_id": internalID,
		"tool_id":     tc.ID,
		"name":        tc.Function.Name,
		"args":        tc.Function.Arguments,
	}})

	path := getStr(params, "path")

	switch tc.Function.Name {
	case "apply_patch":
		paths, _, _ := codexio.Preview(getStr(params, "input"))
		path = strings.Join(paths, ", ")
		emit(AgentEvent{Type: "tool_progress", Data: map[string]any{"internal_id": internalID, "tool_id": tc.ID, "name": tc.Function.Name, "phase": "patching", "path": path}})
	case "write_file":
		content := getStr(params, "content")
		lines := CountLines(content)
		emit(AgentEvent{Type: "tool_progress", Data: map[string]any{
			"internal_id": internalID,
			"tool_id":     tc.ID,
			"name":        tc.Function.Name,
			"phase":       "writing",
			"path":        path,
			"message":     fmt.Sprintf("Writing %d lines to %s", lines, path),
		}})
	case "publish_report":
		report := getStr(params, "body")
		lines := CountLines(report)
		emit(AgentEvent{Type: "tool_progress", Data: map[string]any{
			"internal_id": internalID,
			"tool_id":     tc.ID,
			"name":        tc.Function.Name,
			"phase":       "publishing",
			"path":        "report",
			"message":     fmt.Sprintf("Publishing report (%d lines)", lines),
		}})
	case "edit_file":
		oldStr := getStr(params, "old_string")
		newStr := getStr(params, "new_string")
		oldLines := CountLines(oldStr)
		newLines := CountLines(newStr)
		emit(AgentEvent{Type: "tool_progress", Data: map[string]any{
			"internal_id": internalID,
			"tool_id":     tc.ID,
			"name":        tc.Function.Name,
			"phase":       "patching",
			"path":        path,
			"message":     fmt.Sprintf("Editing %s (−%d/+%d lines)", path, oldLines, newLines),
		}})
	case "read_file":
		if path != "" {
			emit(AgentEvent{Type: "tool_progress", Data: map[string]any{
				"internal_id": internalID,
				"tool_id":     tc.ID,
				"name":        tc.Function.Name,
				"phase":       "reading",
				"path":        path,
				"message":     fmt.Sprintf("Reading %s", path),
			}})
		}
	case "execute_command":
		cmd := getStr(params, "command")
		if cmd != "" {
			display := cmd
			if len([]rune(display)) > 60 {
				display = string([]rune(display)[:60]) + "\u2026"
			}
			emit(AgentEvent{Type: "tool_progress", Data: map[string]any{
				"internal_id": internalID,
				"tool_id":     tc.ID,
				"name":        tc.Function.Name,
				"phase":       "running",
				"message":     fmt.Sprintf("Running %s", display),
			}})
		}
	}

	a.logger.Info("TOOL", "call", "name", tc.Function.Name, "params", formatToolArgs(params))
	toolStart := time.Now()
	ctx = context.WithValue(ctx, tools.ExecutionIdentityKey{}, tools.ExecutionIdentity{AgentID: string(a.AgentID), RunID: a.RunID, MessageID: tc.InternalID, ToolCallID: tc.ID})
	if metadata.Dynamic && strings.HasPrefix(tc.Function.Name, "mcp__") && blockResolveCh != nil &&
		findToolDef("question", validationDefs) != nil && PolicyAllows(a.Policy, "question") {
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		defer stop()
		ctx = captypes.WithFormHandler(ctx, tc.Function.Name, formQuestionLane(blockID, tc.Function.Name, emit, blockResolveCh))
	}

	var result tools.ToolResult
	var toolErr error
	if tc.Function.Name == "multi_tool_use.parallel" {
		result, toolErr = a.executeParallel(ctx, tc, emit, blockResolveCh)
	} else if fileCheck && filePath != "" {
		mu := a.fileMutex(filePath)
		func() {
			mu.Lock()
			defer mu.Unlock()
			result, toolErr = a.ToolFn(ctx, tc.Function.Name, params)
		}()
	} else {
		if tc.Function.Name == "agent_start" {
			ctx = context.WithValue(ctx, SubAgentToolCallIDKey{}, tc.ID)
		}
		result, toolErr = a.ToolFn(ctx, tc.Function.Name, params)
	}
	var approval interface {
		CapabilityApproval() (string, string)
		CapabilityApprovalContext(context.Context) context.Context
	}
	seenApprovals := make(map[string]bool)
	for phase := 0; phase < 3 && errors.As(toolErr, &approval); phase++ {
		id, reason := approval.CapabilityApproval()
		intent := id + "\x00" + reason
		if seenApprovals[intent] {
			toolErr = errors.New("identical authorized intent did not advance; capability execution stopped")
			break
		}
		seenApprovals[intent] = true
		origin := "human"
		authorized := false
		var automatic interface {
			CapabilityApprovalContextFor(context.Context, string) context.Context
			Evidence() map[string]any
		}
		personDecides := false
		if errors.As(toolErr, &automatic) {
			evidence := automatic.Evidence()
			personDecides = evidence["person_decides"] == true
			switch {
			case personDecides:
			case a.yoloEnabled():
				authorized, origin = true, "yolo"
			default:
				risk := approvalRisk(evidence)
				// The reviewer receives actual redacted phase evidence, not just the
				// model's opaque capability ID or its claimed authorization.
				encoded, _ := json.Marshal(evidence)
				reviewCall := tc
				reviewCall.Function.Arguments = string(encoded)
				var denied *execResult
				authorized, _, denied = a.reviewPermission(ctx, reviewCall, evidence, risk, reason, emit)
				if denied != nil {
					return *denied
				}
				if authorized {
					origin = "reviewer"
				}
			}
		}
		if !authorized {
			drainStaleBlockResponses(blockResolveCh)
			emit(AgentEvent{Type: "blocking", Data: approvalBlockingData(blockID, tc.Function.Name, id, reason, toolErr)})
			var response conversation.BlockResponse
			var answered bool
			if automatic != nil && !personDecides {
				wait := a.awaitPermission(ctx, blockResolveCh, blockID, nil)
				response, answered = wait.response, wait.answered
				if wait.automatic == "yolo" {
					origin, authorized = "yolo", true
				}
			} else {
				response, answered = waitForBlockResponse(ctx, blockResolveCh, blockID)
			}
			emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": blockID}})
			if answered {
				a.reviewBlocks.answered()
				a.recordPermissionAnswer(tc, response.Value)
			}
			authorized = authorized || answered && (response.Value == "allow" || response.Value == "always")
		}
		if authorized {
			if origin == "human" {
				emitPermissionDecision(emit, tc, "allow")
			}
			approvedContext := approval.CapabilityApprovalContext(ctx)
			if automatic != nil {
				approvedContext = automatic.CapabilityApprovalContextFor(ctx, origin)
			}
			ctx = approvedContext
			result, toolErr = a.ToolFn(approvedContext, tc.Function.Name, params)
		} else {
			if tc.Function.Name == "crude_control" {
				result = tools.ToolResult{Content: "Crude control operation was not approved.", AgentHint: prompt.HintDenied, Outcome: toolresult.Outcome{State: toolresult.Denied}}
				toolErr = errors.New("crude control operation not approved")
			} else {
				result = tools.ToolResult{Content: "Capability change was not approved.", AgentHint: prompt.HintDenied, Outcome: toolresult.Outcome{State: toolresult.Denied}}
				toolErr = errors.New("capability change not approved")
			}
			break
		}
	}
	if toolErr != nil && result.Content == "" {
		result.Content = fmt.Sprintf("Error: %s", toolErr.Error())
		if result.ContentParts != nil {
			result.ContentParts = append(result.ContentParts, provider.ContentPart{Type: "text", Text: result.Content})
		}
	}
	toolFailed := toolErr != nil
	if result.Outcome.State != "" {
		toolFailed = toolFailed || result.Outcome.Status(false) == "error"
	} else {
		toolFailed = toolFailed || IsToolError(result.Content)
	}
	if toolErr != nil && result.Outcome.Summary == "" {
		result.Outcome.Summary = tools.ResultReason(toolErr.Error())
	}
	if tc.Function.Name == "publish_report" && !toolFailed && getStr(params, "kind") == "final" {
		a.reportPublished = true
	}
	toolDur := time.Since(toolStart).Milliseconds()

	if toolFailed {
		a.logger.Error("TOOL", "error", "name", tc.Function.Name, "error", result.Content, "latency_ms", toolDur)
	} else {
		a.logger.Info("TOOL", "result", "name", tc.Function.Name, "latency_ms", toolDur, "len", len(result.Content))
	}

	if (tc.Function.Name == "apply_patch" || tc.Function.Name == "write_file" || tc.Function.Name == "edit_file") && !toolFailed {
		emit(AgentEvent{Type: "tool_progress", Data: map[string]any{
			"internal_id":     internalID,
			"tool_id":         tc.ID,
			"name":            tc.Function.Name,
			"phase":           "done",
			"path":            path,
			"message":         fmt.Sprintf("\u2212%d/+%d lines", result.Removed, result.Added),
			"lines_added":     result.Added,
			"lines_removed":   result.Removed,
			"tool_dur_ms":     toolDur,
			"tool_est_tokens": provider.EstimateTokens(tc.Function.Arguments, a.Model),
		}})
	}

	if tc.Function.Name == "publish_report" && !toolFailed {
		reportID := ""
		revision := 0
		if raw := result.Content; raw != "" {
			var parsed struct {
				Artifact struct {
					ID       string `json:"id"`
					Revision int    `json:"revision"`
				} `json:"artifact"`
			}
			if json.Unmarshal([]byte(raw), &parsed) == nil {
				reportID, revision = parsed.Artifact.ID, parsed.Artifact.Revision
			}
		}
		emit(AgentEvent{Type: "tool_progress", Data: map[string]any{
			"internal_id":     internalID,
			"tool_id":         tc.ID,
			"name":            tc.Function.Name,
			"phase":           "done",
			"path":            reportID,
			"message":         fmt.Sprintf("Published report revision %d", revision),
			"tool_dur_ms":     toolDur,
			"tool_est_tokens": provider.EstimateTokens(tc.Function.Arguments, a.Model),
		}})
	}

	var failure error
	if panicErr, ok := errors.AsType[*toolPanicError](toolErr); ok {
		failure = panicErr
	}
	return execResult{id: tc.ID, params: params, name: tc.Function.Name, result: result, toolError: toolFailed, failure: failure, duration: time.Duration(toolDur) * time.Millisecond}
}

func (a *Agent) confirmPlanInvestigationHost(
	ctx context.Context, tc provider.ToolCall, params map[string]any, cmd, blockID string, emit func(AgentEvent), responses <-chan conversation.BlockResponse,
) *execResult {
	refuse := func(message string, state toolresult.State) *execResult {
		return &execResult{id: tc.ID, name: tc.Function.Name, toolError: true, result: tools.ToolResult{
			Content: message, AgentHint: prompt.HintDenied, Outcome: toolresult.Outcome{State: state},
		}}
	}
	request, err := a.PlanInvestigation.HostCommand(ctx, tc.Function.Name, params)
	if err != nil {
		return refuse(err.Error(), toolresult.Denied)
	}
	if request == nil {
		return nil
	}
	if responses == nil {
		return refuse("A person must allow commands for this investigation.", toolresult.Denied)
	}
	// A later per-command safety prompt may use the original call ID.
	blockID += ":plan-host"
	drainStaleBlockResponses(responses)
	emit(AgentEvent{Type: "blocking", Data: map[string]string{
		"block_id": blockID, "operation": conversation.PlanInvestigationHostOperation, "tool": tc.Function.Name,
		"target": cmd, "question": "Allow commands for this investigation?",
		"reason":     "Commands run on this computer, outside a sandbox. They can access files outside the investigation folder.",
		"suggestion": "Only allow commands from a project you trust.", "directory": request.Directory,
	}})
	response, answered := waitForBlockResponse(ctx, responses, blockID)
	emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": blockID}})
	if !answered || ctx.Err() != nil || response.Outcome == conversation.BlockUserCancelled {
		return refuse("Investigation command cancelled. No command started.", toolresult.Cancelled)
	}
	if response.Outcome != conversation.BlockAnswered || response.AttributionKind == "agent" || response.AttributionKind == "external" {
		return refuse("A person must allow commands for this investigation.", toolresult.Denied)
	}
	decision := "deny"
	if response.Value == conversation.PlanInvestigationHostAllow {
		decision = "allow"
	} else if response.Value != "deny" {
		return refuse("A person must allow commands for this investigation.", toolresult.Denied)
	}
	if err := request.Decide(decision); err != nil {
		return refuse("Could not save the investigation command decision. No command started. "+err.Error(), toolresult.Denied)
	}
	emitPermissionDecision(emit, tc, decision)
	if decision != "allow" {
		return refuse("The user did not allow commands for this investigation.", toolresult.Denied)
	}
	return nil
}

// commandApprovalKeys returns the session approval keys of a command call.
// The scope holds the shell program, its syntax and the working directory:
// the same text is a different command in another shell or directory, and
// the user can change the command shell in Settings at any time. Keystrokes
// to a running program are approved only as that exact input to that process.
func (a *Agent) commandApprovalKeys(tool string, params map[string]any, policy safety.CommandPolicy, sr *safety.CommandSafetyResult) []string {
	if tool == "write_stdin" {
		return sr.ExactApprovalKeys("stdin\x00" + fmt.Sprint(params["session_id"]))
	}
	dir := getStr(params, "cwd")
	if tool == "exec_command" {
		dir = getStr(params, "workdir")
	}
	syntax := policy.Syntax
	if syntax == "" {
		syntax = command.SyntaxPOSIX
	}
	program := strings.TrimSpace(getStr(params, "shell"))
	if tool != "exec_command" || program == "" {
		program = ""
		if a.CommandShell != nil {
			program = a.CommandShell().Path
		}
	}
	return sr.ApprovalKeys("shell:" + string(syntax) + "\x00" + program + "\x00" + dir)
}

func emitPermissionDecision(emit func(AgentEvent), tc provider.ToolCall, response string) {
	var decision string
	switch response {
	case "allow":
		decision = "allowed"
	case "always":
		decision = "always"
	case "deny":
		decision = "denied"
	default:
		return
	}
	emit(AgentEvent{Type: "permission_resolved", Data: map[string]any{
		"internal_id": tc.InternalID,
		"tool_id":     tc.ID,
		"tool":        tc.Function.Name,
		"decision":    decision,
	}})
}

// drainStaleBlockResponses drops any value already buffered in the shared
// block-resolve channel. The channel is size-1 and lives for the
// orchestrator's whole lifetime, so a late response from a replaced panel can
// otherwise resolve a brand-new request before its UI renders. Call this
// immediately before emitting a blocking event, when any buffered response is
// necessarily stale.
func drainStaleBlockResponses(responses <-chan conversation.BlockResponse) {
	if responses == nil {
		return
	}
	for {
		select {
		case _, ok := <-responses:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

func waitForBlockResponse(ctx context.Context, responses <-chan conversation.BlockResponse, requestID string) (conversation.BlockResponse, bool) {
	if responses == nil {
		return conversation.BlockResponse{}, false
	}
	for {
		select {
		case response, ok := <-responses:
			if !ok {
				return conversation.BlockResponse{}, false
			}
			if response.RequestID != requestID {
				continue
			}
			return response, true
		case <-ctx.Done():
			return conversation.BlockResponse{}, false
		}
	}
}

type normalizedQuestion struct {
	Question string   `json:"question"`
	Header   string   `json:"header"`
	Options  []string `json:"options,omitempty"`
	Multiple bool     `json:"multiple,omitempty"`
}

func normalizeQuestionRequest(params map[string]any) ([]byte, error) {
	raw, exists := params["questions"]
	if !exists || raw == nil {
		return nil, fmt.Errorf("missing required parameter %q", "questions")
	}
	var encoded []byte
	var err error
	if text, ok := raw.(string); ok {
		encoded = []byte(text)
	} else {
		encoded, err = json.Marshal(raw)
		if err != nil {
			return nil, fmt.Errorf("questions cannot be encoded: %w", err)
		}
	}
	var source []struct {
		Question string            `json:"question"`
		Header   string            `json:"header"`
		Options  []json.RawMessage `json:"options"`
		Multiple bool              `json:"multiple"`
	}
	if err := json.Unmarshal(encoded, &source); err != nil {
		return nil, fmt.Errorf("questions must be a JSON array: %w", err)
	}
	if len(source) == 0 || len(source) > 4 {
		return nil, fmt.Errorf("questions must contain between 1 and 4 items")
	}
	questions := make([]normalizedQuestion, 0, len(source))
	for i, item := range source {
		item.Question = strings.TrimSpace(item.Question)
		item.Header = strings.TrimSpace(item.Header)
		if item.Question == "" {
			return nil, fmt.Errorf("questions[%d].question must be non-empty", i)
		}
		if item.Header == "" {
			return nil, fmt.Errorf("questions[%d].header must be non-empty", i)
		}
		if len([]rune(item.Header)) > 30 {
			return nil, fmt.Errorf("questions[%d].header must be at most 30 characters", i)
		}
		if len(item.Options) > 5 {
			return nil, fmt.Errorf("questions[%d].options must contain at most 5 choices", i)
		}
		options := make([]string, 0, len(item.Options))
		seen := make(map[string]struct{}, len(item.Options))
		for optionIndex, optionJSON := range item.Options {
			var label string
			if err := json.Unmarshal(optionJSON, &label); err != nil {
				var option struct {
					Label string `json:"label"`
				}
				if objectErr := json.Unmarshal(optionJSON, &option); objectErr != nil {
					return nil, fmt.Errorf("questions[%d].options[%d] must be a string or label object", i, optionIndex)
				}
				label = option.Label
			}
			label = strings.TrimSpace(label)
			if label == "" {
				return nil, fmt.Errorf("questions[%d].options[%d] must be non-empty", i, optionIndex)
			}
			if _, duplicate := seen[label]; duplicate {
				return nil, fmt.Errorf("questions[%d].options contains duplicate choice %q", i, label)
			}
			seen[label] = struct{}{}
			options = append(options, label)
		}
		questions = append(questions, normalizedQuestion{
			Question: item.Question, Header: item.Header, Options: options,
			Multiple: item.Multiple,
		})
	}
	return json.Marshal(questions)
}

// openQuestionResult says what the person was asked. The transcript shows it in
// the row of the call, as it shows an answer.
func openQuestionResult(questionsJSON []byte) string {
	var questions []normalizedQuestion
	_ = json.Unmarshal(questionsJSON, &questions) // normalizeQuestionRequest made it
	var text strings.Builder
	for i, q := range questions {
		if i > 0 {
			text.WriteString("\n\n")
		}
		fmt.Fprintf(&text, "Q%d: %s\nA%d: %s", i+1, q.Question, i+1, tools.OpenAnswer)
	}
	return text.String()
}

func questionBlockResult(response conversation.BlockResponse) (tools.ToolResult, bool) {
	switch response.Outcome {
	case conversation.BlockAnswered:
		if strings.TrimSpace(response.Value) == "" {
			return tools.ToolResult{Content: "No answer was supplied.", AgentHint: prompt.HintQuestionRequired}, true
		}
		if response.AttributionKind == "agent" || response.AttributionKind == "external" {
			return tools.ToolResult{Content: fmt.Sprintf("Answer supplied by %s %q, not by the human user:\n%s", response.AttributionKind, response.AttributionID, response.Value)}, false
		}
		return tools.ToolResult{Content: response.Value}, false
	case conversation.BlockUserCancelled:
		result := tools.ToolResult{Content: "The user cancelled this question without answering.",
			Outcome: toolresult.Outcome{State: toolresult.Cancelled}, AgentHint: prompt.HintQuestionRequired}
		if response.AttributionKind == "agent" || response.AttributionKind == "external" {
			result.Content = fmt.Sprintf("The %s %q cancelled this question without a human answer.", response.AttributionKind, response.AttributionID)
		}
		return result, true
	case conversation.BlockValidationError:
		detail := strings.TrimSpace(response.Detail)
		if detail == "" {
			detail = "the question payload could not be rendered"
		}
		return tools.ToolResult{Content: "Question request validation failed: " + detail}, true
	default:
		return tools.ToolResult{Content: "Question request failed because its completion outcome was invalid."}, true
	}
}

// withAnswerAttachments places each answer's attachments after the answer
// text, so the model reads every image, file or pasted text as the person's
// answer. Content stays the text evidence for display and search.
func (a *Agent) withAnswerAttachments(ctx context.Context, result tools.ToolResult, response conversation.BlockResponse) tools.ToolResult {
	var parts []provider.ContentPart
	for i, ids := range response.HumanReferences {
		if len(ids) == 0 {
			continue
		}
		if a.AnswerReferences != nil {
			result.References = append(result.References, a.AnswerReferences(ids)...)
		}
		if parts == nil {
			parts = []provider.ContentPart{{Type: "text", Text: result.Content}}
		}
		parts = append(parts, provider.ContentPart{Type: "text", Text: prompt.QuestionAnswerAttachments(i + 1)})
		if a.AnswerAttachments == nil {
			label := fmt.Sprintf("A%d attachments", i+1)
			parts = append(parts, provider.ContentPart{Type: "text", Text: prompt.UnavailableAttachment(strings.Join(ids, ","), label, "This agent cannot read attachments.")})
			continue
		}
		parts = append(parts, a.AnswerAttachments(ctx, ids, a.MediaReadPolicy)...)
	}
	if parts != nil {
		result.ContentParts = parts
	}
	return result
}

// approvalRisk maps the owner-resolved effect of an exact authorization phase
// to the reviewer's risk vocabulary. Unknown effects stay unknown, never safe.
func approvalRisk(evidence map[string]any) safety.CommandRisk {
	// The same risks as the Git commands of a shell.
	switch evidence["command"] {
	case "git.commit":
		return safety.RiskProjectWrite
	case "git.push":
		return safety.RiskNetwork
	}
	switch fmt.Sprint(evidence["effect"]) {
	case "write":
		return safety.RiskProjectWrite
	case "delete":
		return safety.RiskDestructive
	default:
		return safety.RiskUnknown
	}
}

// approvalBlockingData describes an exact authorization phase by its resolved
// effect. Crude control operations are not capability changes, and a write,
// delete or execute must never be presented as a read.
func approvalBlockingData(blockID, tool, target, reason string, cause error) map[string]string {
	data := map[string]string{"block_id": blockID, "operation": "Read", "tool": tool, "target": target,
		"question": "Approve this exact capability change?", "reason": reason}
	var evidence interface{ Evidence() map[string]any }
	if !errors.As(cause, &evidence) {
		return data
	}
	fields := evidence.Evidence()
	effect := fmt.Sprint(fields["effect"])
	if effect == "" || effect == "<nil>" {
		return data
	}
	data["operation"] = strings.ToUpper(effect[:1]) + effect[1:]
	data["risk"] = approvalRisk(fields).String()
	if fields["phase"] != "control" {
		return data
	}
	if fields["person_decides"] == true {
		data["person_decides"] = "true"
	}
	if text, ok := fields["prompt"].(control.ApprovalPrompt); ok {
		data["operation"], data["question"], data["target"], data["reason"] = text.Operation, text.Question, text.Subject, text.Reason
		return data
	}
	data["question"] = controlQuestion(control.Effect(effect))
	data["reason"] = ""
	if input, ok := fields["input"].(json.RawMessage); ok {
		data["reason"] = controlArgumentLines(input)
	}
	return data
}

// controlQuestion asks about a command of Crude that has no words of its own.
// The prompt shows the command and its arguments below.
func controlQuestion(effect control.Effect) string {
	switch effect {
	case control.Write:
		return "Allow this change in Crude?"
	case control.Delete:
		return "Allow Crude to delete this?"
	case control.Communication:
		return "Allow Crude to send this?"
	}
	return "Allow Crude to do this?"
}

// controlArgumentLines presents exact control arguments as readable
// "path: value" lines rather than a raw JSON envelope.
func controlArgumentLines(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	var lines []string
	sensitive := func(path string) bool {
		path = strings.ToLower(path)
		for _, term := range []string{"password", "secret", "token", "credential", "api_key", "apikey", "private_key", "authorization"} {
			if strings.Contains(path, term) {
				return true
			}
		}
		// Connection environment and header values are write-only settings.
		return strings.HasPrefix(path, "connection.environment.") || strings.HasPrefix(path, "connection.headers.")
	}
	var walk func(prefix string, value any)
	walk = func(prefix string, value any) {
		if sensitive(prefix) {
			lines = append(lines, prefix+": [redacted]")
			return
		}
		switch typed := value.(type) {
		case map[string]any:
			keys := make([]string, 0, len(typed))
			for key := range typed {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				path := key
				if prefix != "" {
					path = prefix + "." + key
				}
				walk(path, typed[key])
			}
		case []any:
			if len(typed) == 0 {
				lines = append(lines, prefix+": (none)")
			}
			for index, item := range typed {
				walk(fmt.Sprintf("%s[%d]", prefix, index), item)
			}
		case nil:
			lines = append(lines, prefix+": null")
		default:
			lines = append(lines, prefix+": "+fmt.Sprint(typed))
		}
	}
	walk("", value)
	return strings.Join(lines, "\n")
}

var toolRuns = metrics.NewTable(metrics.Meta{Name: "tools.run", Group: metrics.GroupTools, Title: "Tool time by tool",
	Help: "Tool execution per tool, including any approval or question wait.", Warn: 10_000_000, Crit: 120_000_000, Stall: 300_000_000})

func getStr(params map[string]any, key string) string {
	if v, ok := params[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
		if v == nil {
			return ""
		}
		return fmt.Sprintf("%v", v)
	}
	return ""
}

func formatToolArgs(params map[string]any) string {
	if input, ok := params["input"].(string); ok {
		if patch, err := codexio.Parse(input); err == nil {
			return strings.Join(patch.Paths(""), ", ")
		}
	}
	if len(params) == 0 {
		return ""
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var parts []string
	for _, k := range keys {
		v := params[k]
		switch val := v.(type) {
		case string:
			text := val
			if len([]rune(text)) > 80 {
				text = string([]rune(text)[:80]) + "…"
			}
			// Quote values that contain whitespace: the summary is a
			// space-separated "key: value" line, and every consumer that reads
			// operands back out of it (tool labels, live and resumed rows) can
			// only recover a multi-word value when it is delimited.
			if strings.ContainsAny(text, " \t") {
				text = `"` + text + `"`
			}
			parts = append(parts, k+": "+text)
		case []any:
			var items []string
			for _, item := range val {
				if s, ok := item.(string); ok && s != "" {
					items = append(items, s)
				}
			}
			parts = append(parts, k+": "+strings.Join(items, ","))
		default:
			parts = append(parts, fmt.Sprintf("%s: %v", k, v))
		}
	}
	return strings.Join(parts, " ")
}

// FormatToolArgs exposes the canonical presentation-neutral argument summary
// for durable conversation snapshots. Live events and child transcript
// persistence must use the same formatter.
func FormatToolArgs(params map[string]any) string { return formatToolArgs(params) }

// CountLines returns the number of lines in s; an empty string has none.
func CountLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}
