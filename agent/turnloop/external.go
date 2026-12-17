package turnloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	rand2 "math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/types/accounting"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/types/toolresult"
)

// ExternalRunner runs a turn in an agent program instead of a model API. The
// program owns its model calls and its own tools; the turn loop keeps the
// transcript, the approvals, steering, recovery and the subagent contract.
// agent/harness implements it for agents that speak the Agent Client
// Protocol.
type ExternalRunner interface {
	// RunTurn gives turn.Prompt to the agent and reports its output through
	// the turn's methods. It returns when the agent ends the turn. A
	// cancelled ctx asks the agent to stop; RunTurn then returns
	// ExternalCancelled after the agent confirms or a short wait.
	RunTurn(ctx context.Context, turn *ExternalTurn) (ExternalStop, error)
}

// ExternalStop is why an agent ended a turn.
type ExternalStop string

// The stop reasons are the ACP stop reasons.
const (
	ExternalEndTurn   ExternalStop = "end_turn"
	ExternalCancelled ExternalStop = "cancelled"
	ExternalMaxTokens ExternalStop = "max_tokens"
	ExternalMaxSteps  ExternalStop = "max_turn_requests"
	ExternalRefusal   ExternalStop = "refusal"
)

// ExternalError classifies a runner failure for run recovery. A runner
// returns an ordinary error for a transport fault (the process ended, the
// connection broke): recovery retries it like a failed model request.
type ExternalError struct {
	Kind RecoveryFailureKind
	Err  error
}

func (e *ExternalError) Error() string { return e.Err.Error() }
func (e *ExternalError) Unwrap() error { return e.Err }

// ExternalSetupError marks a failure that a retry cannot fix, such as an
// agent program that is not installed or needs a sign-in. The run waits for
// the person.
func ExternalSetupError(err error) error {
	if err == nil {
		return nil
	}
	return &ExternalError{Kind: RecoveryFailureConfiguration, Err: err}
}

// ExternalToolCall describes a tool call of an agent program.
type ExternalToolCall struct {
	// Kind is the agent's tool category, such as "read", "edit" or "execute".
	Kind  string
	Title string
	// Input is the raw tool input, as JSON, when the agent reports it.
	Input json.RawMessage
	// Paths are the files that the call reads or changes.
	Paths []string
}

// ExternalToolResult is the end of an agent's tool call.
type ExternalToolResult struct {
	Content string
	Failed  bool
	// Cancelled is a call that the turn ended before it finished.
	Cancelled      bool
	Added, Removed int
}

// ExternalUsage is a usage report of an agent program.
type ExternalUsage struct {
	Model                      string
	Input, Output              int
	CachedRead, CachedWrite    int
	Reasoning                  int
	Cost                       float64
	CostKnown                  bool
	ContextUsed, ContextWindow int
}

// ExternalPermission is a permission request of an agent program.
type ExternalPermission struct {
	// ToolID is the agent's tool call id, when the request is about one.
	ToolID string
	// Operation names the kind of action, for example "Run command".
	Operation string
	Target    string
	// Once reports whether the agent offers an "allow once" answer.
	Once bool
	// Always reports whether the agent offers an "always allow" answer.
	Always bool
}

// choices lists the answers that the person may give: only those that the
// agent offers, so that Crude never sends an answer the person did not pick.
// Deny is always offered: Crude sends the agent's "reject once" answer, or
// cancels the request when the agent has none.
func (r ExternalPermission) choices() []string {
	var out []string
	if r.Once {
		out = append(out, PermissionAllow)
	}
	if r.Always {
		out = append(out, PermissionAlways)
	}
	return append(out, PermissionDeny)
}

// Permission answers.
const (
	PermissionAllow  = "allow"
	PermissionAlways = "always"
	PermissionDeny   = "deny"
)

// ExternalTurn is one turn given to an ExternalRunner. Its methods are safe
// for concurrent use: an agent program can send output and permission
// requests on different goroutines.
type ExternalTurn struct {
	Agent     *Agent
	SessionID string
	// Messages is the active session context, without the system message.
	Messages []provider.ChatMessage
	// SystemPrompt is Crude's own system prompt. Agents have their own
	// instructions; a runner uses it only for an agent that asks for one.
	SystemPrompt string
	// Recorded, when a runner sets it, is called after the turn loop stored
	// the turn's messages, with the InternalID of the last message of the
	// context. The agent session holds the context up to that message. An
	// error tells the person that the link was not saved.
	Recorded func(lastInternalID string) error

	emit      func(AgentEvent)
	blocks    <-chan conversation.BlockResponse
	requestID string

	mu          sync.Mutex
	text        strings.Builder
	thinking    strings.Builder
	shownText   bool
	textSeen    bool
	thoughtSeen bool
	out         []provider.ChatMessage
	pending     []provider.ToolCall
	tools       map[string]*externalTool
	order       []string
	finished    []provider.ChatMessage
	started     time.Time
}

type externalTool struct {
	call     provider.ToolCall
	kind     string
	title    string
	input    json.RawMessage
	paths    []string
	started  time.Time
	emitted  bool
	finished bool
	// slot is the index in ExternalTurn.out of the result message that
	// waits for this call, or -1 while the call's batch is not written.
	slot int
}

// ExternalToolName is the transcript tool name of an agent tool category.
func ExternalToolName(kind string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" || len(kind) > 32 {
		kind = "other"
	}
	for _, r := range kind {
		if (r < 'a' || r > 'z') && r != '_' {
			kind = "other"
			break
		}
	}
	return tools.ExternalToolPrefix + kind
}

// Text adds assistant text.
func (t *ExternalTurn) Text(delta string) {
	if delta == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushToolsLocked()
	t.text.WriteString(delta)
	event := AgentEvent{Type: "stream_token", Data: delta}
	if !t.textSeen && strings.TrimSpace(delta) != "" {
		event.ResponseMessageID = t.requestID
		t.textSeen = true
		t.shownText = true
	}
	t.emit(event)
}

// Thinking adds visible reasoning.
func (t *ExternalTurn) Thinking(delta string) {
	if delta == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushToolsLocked()
	t.thinking.WriteString(delta)
	event := AgentEvent{Type: "thinking", Data: reasoning.Delta{Text: delta, Kind: reasoning.Raw}}
	if !t.thoughtSeen && strings.TrimSpace(delta) != "" {
		event.ResponseMessageID = t.requestID
		t.thoughtSeen = true
	}
	t.emit(event)
}

// Tool starts or updates an agent tool call. The first report of an id
// opens a transcript tool row; later reports change its title and input.
func (t *ExternalTurn) Tool(id string, call ExternalToolCall) {
	if id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tools == nil {
		t.tools = make(map[string]*externalTool)
	}
	tool, ok := t.tools[id]
	if !ok {
		tool = &externalTool{started: time.Now(), slot: -1}
		tool.call = provider.ToolCall{
			ID: "acp-" + id, Type: "function",
			InternalID: fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64()),
		}
		t.tools[id] = tool
		t.order = append(t.order, id)
	}
	if tool.finished {
		return
	}
	if call.Kind != "" {
		tool.kind = call.Kind
	}
	if call.Title != "" {
		tool.title = call.Title
	}
	if len(call.Input) > 0 {
		tool.input = append(json.RawMessage(nil), call.Input...)
	}
	if len(call.Paths) > 0 {
		tool.paths = append([]string(nil), call.Paths...)
	}
	tool.call.Function.Name = ExternalToolName(tool.kind)
	tool.call.Function.Arguments = externalToolArguments(tool)
	if !ok {
		t.pending = append(t.pending, tool.call)
	} else {
		for i := range t.pending {
			if t.pending[i].ID == tool.call.ID {
				t.pending[i] = tool.call
			}
		}
		for i := tool.slot - 1; tool.slot >= 0 && i >= 0; i-- {
			if t.out[i].Role != "assistant" {
				continue
			}
			for j := range t.out[i].ToolCalls {
				if t.out[i].ToolCalls[j].ID == tool.call.ID {
					t.out[i].ToolCalls[j] = tool.call
				}
			}
			break
		}
	}
	data := map[string]any{
		"internal_id": tool.call.InternalID, "tool_id": tool.call.ID,
		"name": tool.call.Function.Name, "args": tool.call.Function.Arguments,
	}
	if len(tool.paths) > 0 {
		data["path"] = tool.paths[0]
	}
	tool.emitted = true
	t.emit(AgentEvent{Type: "tool_call", Data: data})
}

func externalToolArguments(tool *externalTool) string {
	args := map[string]any{"title": tool.title, "kind": tool.kind}
	if len(tool.paths) > 0 {
		args["path"] = tool.paths[0]
		if len(tool.paths) > 1 {
			args["paths"] = tool.paths
		}
	}
	if len(tool.input) > 0 && json.Valid(tool.input) {
		args["input"] = json.RawMessage(tool.input)
	}
	data, err := json.Marshal(args)
	if err != nil {
		return `{}`
	}
	return string(data)
}

// FinishTool ends an agent tool call with its result.
func (t *ExternalTurn) FinishTool(id string, result ExternalToolResult) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tool, ok := t.tools[id]
	if !ok || tool.finished {
		return
	}
	tool.finished = true
	t.finishToolLocked(tool, result, true)
}

func (t *ExternalTurn) finishToolLocked(tool *externalTool, result ExternalToolResult, publish bool) {
	state := toolresult.Succeeded
	switch {
	case result.Cancelled:
		state = toolresult.Cancelled
	case result.Failed:
		state = toolresult.Failed
	}
	content := result.Content
	if content == "" {
		switch state {
		case toolresult.Cancelled:
			content = "The turn ended before this tool call finished."
		case toolresult.Failed:
			content = "The tool call failed."
		default:
			content = "Done."
		}
	}
	outcome := toolresult.Outcome{State: state, CallID: tool.call.InternalID}
	data := map[string]any{
		"internal_id": tool.call.InternalID, "tool_id": tool.call.ID, "name": tool.call.Function.Name,
		"result": content, "outcome": outcome,
		"tool_dur_ms":   time.Since(tool.started).Milliseconds(),
		"lines_added":   result.Added,
		"lines_removed": result.Removed,
	}
	if state != toolresult.Succeeded {
		data["error"] = "true"
	}
	if publish {
		t.emit(AgentEvent{Type: "tool_result", Data: data})
	}
	message := provider.NewTextMessage("tool", content)
	message.ToolCallID = tool.call.ID
	message.Origin = provider.OriginTool
	message.ToolError = state != toolresult.Succeeded
	message.ToolOutcome = &outcome
	message.InternalID = fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64())
	if tool.slot >= 0 {
		t.out[tool.slot] = message
		return
	}
	t.finished = append(t.finished, message)
}

// flushToolsLocked writes the current tool batch when new text starts: the
// assistant message that announced the batch, then one result message for
// each call. A call that is still running keeps its place, so the result
// follows its call in the transcript when it finishes later.
func (t *ExternalTurn) flushToolsLocked() {
	if len(t.pending) == 0 {
		return
	}
	t.out = append(t.out, t.assistantLocked(t.pending))
	done := make(map[string]provider.ChatMessage, len(t.finished))
	for _, message := range t.finished {
		done[message.ToolCallID] = message
	}
	for _, call := range t.pending {
		if message, ok := done[call.ID]; ok {
			t.out = append(t.out, message)
			continue
		}
		for _, tool := range t.tools {
			if tool.call.ID == call.ID {
				tool.slot = len(t.out)
			}
		}
		t.out = append(t.out, provider.ChatMessage{})
	}
	t.pending = nil
	t.finished = nil
}

func (t *ExternalTurn) assistantLocked(calls []provider.ToolCall) provider.ChatMessage {
	message := provider.NewTextMessage("assistant", t.text.String())
	message.Origin = provider.OriginAssistant
	message.ReasoningContent = t.thinking.String()
	message.ToolCalls = append([]provider.ToolCall(nil), calls...)
	message.InternalID = fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64())
	if t.Agent != nil && t.Agent.Provider != nil {
		message.ReplayScope = t.Agent.Provider.ReplayScope()
		message.ReplaySourceModel = t.Agent.Model
		message.ReplayAccount = t.Agent.Provider.AccountID
	}
	t.text.Reset()
	t.thinking.Reset()
	return message
}

// NewRecordingTurn returns a turn that only records: it shows nothing and
// asks nothing. History import gives an agent's replayed session to it, so an
// imported message is the same as a message of a live turn. agent supplies the
// account and model that the messages name; it can be nil.
func NewRecordingTurn(agent *Agent) *ExternalTurn {
	return &ExternalTurn{Agent: agent, emit: func(AgentEvent) {}, started: time.Now()}
}

// Close ends a recording turn and returns its messages in transcript order.
func (t *ExternalTurn) Close() []provider.ChatMessage { return t.messages() }

// messages ends the turn: every open tool call is closed as cancelled and the
// turn's messages are returned in transcript order.
func (t *ExternalTurn) messages() []provider.ChatMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range t.order {
		if tool := t.tools[id]; !tool.finished {
			tool.finished = true
			t.finishToolLocked(tool, ExternalToolResult{Cancelled: true}, true)
		}
	}
	t.flushToolsLocked()
	if t.text.Len() > 0 || t.thinking.Len() > 0 {
		t.out = append(t.out, t.assistantLocked(nil))
	}
	out := t.out
	t.out = nil
	return out
}

func (t *ExternalTurn) finalText() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, v := range slices.Backward(t.out) {
		if v.Role == "assistant" && len(v.ToolCalls) == 0 {
			return v.Content.String()
		}
		if v.Role == "assistant" {
			break
		}
	}
	return ""
}

// ExternalPlanEntry is one step of an agent's plan.
type ExternalPlanEntry struct {
	Step string
	// Status is pending, in_progress or completed.
	Status string
}

// Plan shows an agent's plan in Crude's plan banner. Each report is the
// whole plan; it goes through Crude's own plan tool, so the banner, the plan
// history and the transcript are the same as for a native model.
func (t *ExternalTurn) Plan(ctx context.Context, entries []ExternalPlanEntry) {
	a := t.Agent
	if a == nil || a.ToolFn == nil {
		return
	}
	steps := make([]map[string]string, 0, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.Step) == "" {
			continue
		}
		status := entry.Status
		switch status {
		case "pending", "in_progress", "completed":
		default:
			status = "pending"
		}
		steps = append(steps, map[string]string{"step": entry.Step, "status": status})
	}
	args, err := json.Marshal(map[string]any{"plan": steps})
	if err != nil {
		return
	}
	t.mu.Lock()
	if t.tools == nil {
		t.tools = make(map[string]*externalTool)
	}
	id := fmt.Sprintf("plan-%016x", rand2.Uint64())
	tool := &externalTool{started: time.Now(), slot: -1, kind: "plan", finished: true}
	tool.call = provider.ToolCall{
		ID: "acp-" + id, Type: "function",
		InternalID: fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64()),
		Function:   provider.FunctionCall{Name: "update_plan", Arguments: string(args)},
	}
	t.tools[id] = tool
	t.order = append(t.order, id)
	t.pending = append(t.pending, tool.call)
	t.emit(AgentEvent{Type: "tool_call", Data: map[string]any{
		"internal_id": tool.call.InternalID, "tool_id": tool.call.ID,
		"name": tool.call.Function.Name, "args": tool.call.Function.Arguments,
	}})
	t.mu.Unlock()
	// The plan tool publishes its own result event.
	result := a.executeOneToolCall(ctx, tool.call, t.emit, t.blocks)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finishToolLocked(tool, ExternalToolResult{Content: result.result.Content, Failed: result.toolError}, false)
}

// Usage reports token use and cost.
func (t *ExternalTurn) Usage(usage ExternalUsage) {
	agent := t.Agent
	model := usage.Model
	if model == "" && agent != nil {
		model = agent.Model
	}
	data := map[string]any{
		"request_outcome": string(accounting.Succeeded),
		"prompt":          usage.Input, "completion": usage.Output,
		"prompt_cached": usage.CachedRead, "prompt_written": usage.CachedWrite,
		"cache_read_known": usage.CachedRead > 0, "cache_write_known": usage.CachedWrite > 0,
		"reasoning": usage.Reasoning, "reasoning_known": usage.Reasoning > 0,
		"context_window": usage.ContextWindow,
		"cost":           usage.Cost, "cost_known": usage.CostKnown,
		"cost_source":  "reported by the agent",
		"model":        model,
		"request_id":   t.requestID,
		"request_kind": "normal",
		"reported_at":  time.Now().UnixNano(),
		"estimated":    false,
	}
	if agent != nil {
		data["turn_generation"] = agent.TurnGeneration
		if agent.Provider != nil {
			data["provider"] = agent.Provider.ID
			data["account_id"] = agent.Provider.AccountID
		}
	}
	t.emit(AgentEvent{Type: "usage", Data: data})
}

// AskPermission shows a permission request and returns the answer: allow,
// always or deny. It returns "" when the turn is cancelled first. In YOLO
// mode it allows at once, as for Crude's own tools, but only when the agent
// offers "allow once": YOLO never answers "always" for the person, because
// the agent keeps that answer after YOLO is off.
func (t *ExternalTurn) AskPermission(ctx context.Context, request ExternalPermission) string {
	a := t.Agent
	if a != nil && request.Once && a.yoloEnabled() {
		return PermissionAllow
	}
	if t.blocks == nil {
		return PermissionDeny
	}
	t.mu.Lock()
	call := provider.ToolCall{ID: "acp-permission", InternalID: fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64())}
	name := ExternalToolName("other")
	if tool, ok := t.tools[request.ToolID]; ok {
		call = tool.call
		name = tool.call.Function.Name
	}
	t.mu.Unlock()
	blockID := call.InternalID
	operation := request.Operation
	if operation == "" {
		operation = "Use a tool"
	}
	choices := request.choices()
	t.emit(AgentEvent{Type: "blocking", Data: map[string]string{
		"block_id":  blockID,
		"operation": operation,
		"tool":      name,
		"target":    request.Target,
		"question":  "Allow this action of " + t.agentName() + "?",
		"choices":   strings.Join(choices, ","),
	}})
	var wait permissionWait
	if request.Once && a != nil {
		wait = a.awaitPermission(ctx, t.blocks, blockID, nil)
	} else {
		wait = awaitHumanAnswer(ctx, t.blocks, blockID)
	}
	t.emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": blockID}})
	switch {
	case wait.automatic != "":
		// Only YOLO decides here, and only when the agent offers "allow once".
		return PermissionAllow
	case !wait.answered:
		return ""
	}
	answer := wait.response.Value
	if !slices.Contains(choices, answer) {
		// An answer that the request did not offer is never widened or
		// narrowed to another one.
		answer = PermissionDeny
	}
	call.Function.Name = name
	emitPermissionDecision(t.emit, call, answer)
	return answer
}

// awaitHumanAnswer waits for the person's answer to blockID, with no policy
// that can answer for them.
func awaitHumanAnswer(ctx context.Context, responses <-chan conversation.BlockResponse, blockID string) permissionWait {
	for {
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
		}
	}
}

// AskForm asks the person to fill in a form that the agent program sends,
// with Crude's question view. toolID names the tool call that the form is
// about, if any. It returns a cancel answer when nobody can answer. YOLO
// never fills a form: only the person gives data.
func (t *ExternalTurn) AskForm(ctx context.Context, toolID string, form captypes.Form) captypes.FormReply {
	if t.blocks == nil {
		return captypes.FormReply{Action: "cancel"}
	}
	t.mu.Lock()
	name := ExternalToolName("other")
	if tool, ok := t.tools[toolID]; ok {
		name = tool.call.Function.Name
	}
	t.mu.Unlock()
	if form.Recipient == "" {
		form.Recipient = t.agentName()
	}
	blockID := fmt.Sprintf("acp-form-%016x", rand2.Uint64())
	return formQuestionLane(blockID, name, t.emit, t.blocks)(ctx, form)
}

func (t *ExternalTurn) agentName() string {
	if t.Agent != nil && t.Agent.Provider != nil && strings.TrimSpace(t.Agent.Provider.Name) != "" {
		return t.Agent.Provider.Name
	}
	return "the agent"
}

// ExternalPromptOrigin tells whether a message is new input for the agent:
// what the person or the runtime wrote, as opposed to output of a model.
func ExternalPromptOrigin(message provider.ChatMessage) bool {
	switch message.EffectiveOrigin() {
	case provider.OriginHuman, provider.OriginHumanSteering, provider.OriginAssignment,
		provider.OriginPeer, provider.OriginContinuation, provider.OriginRuntimeContext,
		provider.OriginCompactionRequest:
		return message.Role == "user"
	}
	return false
}

// externalStart is the state at which a run goes to an agent program: the
// start of a run, or a request boundary of a native run whose connection the
// person changed to an agent.
type externalStart struct {
	messages     []provider.ChatMessage
	archive      []provider.ChatMessage // nil: build it as Run does
	systemPrompt string
	runtime      <-chan RuntimeMessage
	stopID       string
	shownText    bool
}

// runExternal is Run for an agent with an ExternalRunner.
func (a *Agent) runExternal(
	ctx context.Context,
	start externalStart,
	emit func(AgentEvent),
	blockResolveCh <-chan conversation.BlockResponse,
	sessionID string,
) []provider.ChatMessage {
	systemPrompt, runtimeCh, stopID := start.systemPrompt, start.runtime, start.stopID
	msgs := append([]provider.ChatMessage(nil), start.messages...)
	archive := start.archive
	if archive == nil {
		system := provider.ChatMessage{Role: "system", Content: provider.TextContent(systemPrompt)}
		archive = []provider.ChatMessage{system}
		if a.ContextArchive != nil {
			archive = append(archive, a.ContextArchive...)
		} else if a.ReviewArchive == nil {
			archive = append(archive, start.messages...)
		}
	}
	var checkpointErr error
	appendWire := func(messages ...provider.ChatMessage) {
		for i := range messages {
			if messages[i].InternalID == "" {
				messages[i].InternalID = fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64())
			}
		}
		msgs = append(msgs, messages...)
		archive = append(archive, messages...)
		a.lastActiveContext = append([]provider.ChatMessage(nil), msgs...)
		a.lastArchive = append([]provider.ChatMessage(nil), archive...)
		if checkpointErr == nil && a.Checkpoint != nil {
			checkpointErr = a.Checkpoint(append([]provider.ChatMessage(nil), archive...), append([]provider.ChatMessage(nil), msgs...))
		}
	}
	stopped := false
	returnMessages := func() []provider.ChatMessage {
		if stopped {
			boundary := provider.NewTextMessage("user", rootprompt.TurnStoppedBoundary())
			boundary.Origin, boundary.Visibility = provider.OriginTurnStopped, provider.VisibilityContextOnly
			boundary.InternalID = stopID
			appendWire(boundary)
			stopped = false
		}
		a.lastActiveContext = append([]provider.ChatMessage(nil), msgs...)
		a.lastArchive = append([]provider.ChatMessage(nil), archive...)
		return append([]provider.ChatMessage(nil), archive...)
	}
	a.lastActiveContext = append([]provider.ChatMessage(nil), msgs...)
	a.lastArchive = append([]provider.ChatMessage(nil), archive...)

	var buffered []RuntimeMessage
	defer func() {
		for _, runtime := range buffered {
			if runtime.Release != nil {
				runtime.Release("attempt ended before context admission")
			}
		}
	}()
	admit := func(runtime RuntimeMessage) error {
		staged, prepareErr := runtime.staged(ctx, msgs)
		prospective := append(append([]provider.ChatMessage(nil), msgs...), staged...)
		if runtime.Admit != nil {
			if err := runtime.Admit(prospective); err != nil {
				if runtime.Release != nil {
					runtime.Release("context admission failed")
				}
				a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
				return err
			}
		}
		if len(staged) > 0 {
			appendWire(staged...)
		}
		if prepareErr != nil {
			if runtime.Release != nil {
				runtime.Release("human steering preparation failed")
			}
			a.setRunFailure(prepareErr, rootprompt.RecoveryInterrupted, RecoveryFailurePrepareInput)
			return prepareErr
		}
		return nil
	}
	drain := func() (int, error) {
		if a.FlushRuntimeMessages != nil {
			if err := a.FlushRuntimeMessages(ctx); err != nil {
				a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
				return 0, fmt.Errorf("flush runtime inbox: %w", err)
			}
		}
		count := 0
		for len(buffered) > 0 {
			runtime := buffered[0]
			buffered = buffered[1:]
			if err := admit(runtime); err != nil {
				return count, err
			}
			count++
		}
		for runtimeCh != nil {
			select {
			case runtime, ok := <-runtimeCh:
				if !ok {
					runtimeCh = nil
					continue
				}
				if err := admit(runtime); err != nil {
					return count, err
				}
				count++
			default:
				return count, nil
			}
		}
		return count, nil
	}
	fail := func(err error) []provider.ChatMessage {
		kind := RecoveryFailureTransport
		if external, ok := errors.AsType[*ExternalError](err); ok && external.Kind != "" {
			kind = external.Kind
		}
		a.setRunFailure(err, rootprompt.RecoveryInterrupted, kind)
		a.emitError(emit, err)
		return returnMessages()
	}
	if _, err := drain(); err != nil {
		a.emitError(emit, err)
		return returnMessages()
	}
	shown := start.shownText
	lastText := ""
	for turnIndex := 0; ; turnIndex++ {
		if ctx.Err() != nil {
			stopped = true
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
			return returnMessages()
		}
		turn := &ExternalTurn{
			Agent: a, SessionID: sessionID,
			Messages:     append([]provider.ChatMessage(nil), msgs...),
			SystemPrompt: systemPrompt,
			blocks:       blockResolveCh,
			requestID:    fmt.Sprintf("req-%016x", rand2.Uint64()),
			started:      time.Now(),
		}
		turn.emit = func(event AgentEvent) {
			if event.Type == "done" || event.Type == "error" {
				return
			}
			emit(event)
		}
		emit(AgentEvent{Type: "phase", Data: map[string]any{"name": "waiting"}})
		turnCtx, cancelTurn := context.WithCancel(ctx)
		runtimeDone := make(chan struct{})
		var runtimeMu sync.Mutex
		go func() {
			defer close(runtimeDone)
			for runtimeCh != nil {
				select {
				case runtime, ok := <-runtimeCh:
					if !ok {
						return
					}
					runtimeMu.Lock()
					buffered = append(buffered, runtime)
					runtimeMu.Unlock()
				case <-turnCtx.Done():
					return
				}
			}
		}()
		stop, err := a.External.RunTurn(turnCtx, turn)
		cancelTurn()
		<-runtimeDone
		produced := turn.messages()
		if len(produced) > 0 {
			appendWire(produced...)
		}
		// After a failure the agent may not hold the prompt; the next attempt
		// gives it again with what the failed turn showed.
		if turn.Recorded != nil && len(msgs) > 0 && checkpointErr == nil && (err == nil || ctx.Err() != nil || stop == ExternalCancelled) {
			if err := turn.Recorded(msgs[len(msgs)-1].InternalID); err != nil {
				emit(AgentEvent{Type: "agent_session_link_unsaved", Data: map[string]any{"reason": err.Error()}})
			}
		}
		if turn.shownText {
			shown = true
		}
		if text := turn.finalText(); text != "" {
			lastText = text
		} else if len(produced) > 0 {
			lastText = ""
		}
		if checkpointErr != nil {
			a.setRunFailure(checkpointErr, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
			a.emitError(emit, checkpointErr)
			return returnMessages()
		}
		if ctx.Err() != nil || stop == ExternalCancelled {
			stopped = true
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
			return returnMessages()
		}
		if err != nil {
			return fail(err)
		}
		switch stop {
		case ExternalMaxTokens:
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "length"}})
			return returnMessages()
		case ExternalRefusal:
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "content_filter"}})
			return returnMessages()
		}
		if a.RequestBoundary != nil && a.RequestBoundary() && !a.Provider.IsExternalAgent() {
			// The person moved this session to a model. The agent finished
			// its turn; queued input starts the next run on the new route.
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "completed"}})
			return returnMessages()
		}
		// Input that arrived while the agent worked starts another prompt,
		// as steering starts another model request in a native run.
		if queued, err := drain(); err != nil {
			a.emitError(emit, err)
			return returnMessages()
		} else if queued > 0 {
			continue
		}
		if a.Depth > 0 && !a.reportPublished {
			if published := a.publishExternalReport(ctx, lastText, emit, blockResolveCh, appendWire); !published {
				emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "missing_final_report"}})
				return returnMessages()
			}
		}
		if a.SealRuntimeMessages != nil {
			if err := a.SealRuntimeMessages(ctx); err != nil {
				a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
				a.emitError(emit, err)
				return returnMessages()
			}
			queued, err := drain()
			if err != nil {
				a.emitError(emit, err)
				return returnMessages()
			}
			if queued > 0 {
				if a.ResumeRuntimeMessages != nil {
					a.ResumeRuntimeMessages()
				}
				continue
			}
		}
		switch {
		case lastText != "":
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "completed"}})
		case shown:
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": "", "reason": "completed"}})
		default:
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Done.", "reason": "completed"}})
		}
		return returnMessages()
	}
}

// publishExternalReport publishes the agent's last answer as the final report
// of a child run. An agent program does not know Crude's report tool, so the
// turn loop calls it for the agent, through the ordinary tool path.
func (a *Agent) publishExternalReport(
	ctx context.Context,
	answer string,
	emit func(AgentEvent),
	blockResolveCh <-chan conversation.BlockResponse,
	appendWire func(...provider.ChatMessage),
) bool {
	if a.ToolFn == nil {
		return false
	}
	body := strings.TrimSpace(answer)
	if body == "" {
		body = "The agent ended its work without a written answer."
	}
	summary := body
	if line, _, ok := strings.Cut(summary, "\n"); ok {
		summary = line
	}
	if runes := []rune(summary); len(runes) > 200 {
		summary = string(runes[:199]) + "…"
	}
	args := map[string]any{"kind": "final", "summary": summary, "body": body}
	if a.ParentID != "" {
		args["recipient_ids"] = []string{string(a.ParentID)}
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return false
	}
	call := provider.ToolCall{
		ID: fmt.Sprintf("acp-report-%016x", rand2.Uint64()), Type: "function",
		InternalID: fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64()),
		Function:   provider.FunctionCall{Name: "publish_report", Arguments: string(encoded)},
	}
	announce := provider.NewTextMessage("assistant", "")
	announce.Origin = provider.OriginAssistant
	announce.ToolCalls = []provider.ToolCall{call}
	emit(AgentEvent{Type: "tool_call", Data: map[string]any{
		"internal_id": call.InternalID, "tool_id": call.ID, "name": call.Function.Name, "args": call.Function.Arguments,
	}})
	result := a.executeOneToolCall(ctx, call, emit, blockResolveCh)
	message := provider.NewTextMessage("tool", result.result.Content)
	message.ToolCallID = call.ID
	message.Origin = provider.OriginTool
	message.ToolError = result.toolError
	outcome := result.result.Outcome
	message.ToolOutcome = &outcome
	appendWire(announce, message)
	return a.reportPublished
}
