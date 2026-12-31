package turnloop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	rand2 "math/rand/v2"
	"strings"
	"sync"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/types/accounting"
	"crude/types/reasoning"
	"crude/types/toolresult"
)

// ExternalRunner runs a turn in an agent program, or for an app that drives the
// agent, instead of a model API. The other side owns its model calls and its
// own tools; the turn loop keeps the transcript, the approvals, steering,
// recovery and the subagent contract. agent/harness implements it for agents
// that speak the Agent Client Protocol, and agent/mcphost for apps that
// connect to Crude's MCP server.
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
	Kind string
	// Name is the agent's own name of the tool, when it gives one.
	Name  string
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

// ProgramCompactor is a live agent session's advertised command, not the
// cached list of suggestions a shell can show before starting a program.
type ProgramCompactor struct {
	ProviderID, ModelID string
	AccountID           string
	Available           func() bool
	Run                 func(context.Context) error
}

// ExternalTurn is one turn given to an ExternalRunner. Its methods are safe
// for concurrent use: an agent program can send output and permission
// requests on different goroutines.
type ExternalTurn struct {
	Agent     *Agent
	SessionID string
	// Messages is the active session context, without the system message.
	Messages []provider.ChatMessage
	// SystemPrompt is what Crude tells every agent: its own system prompt
	// with the project's guidance. An agent program keeps its own
	// instructions too; the runner adds this text to them.
	SystemPrompt string
	// Recorded, when a runner sets it, is called after the turn loop stored
	// the turn's messages, with the InternalID of the last message of the
	// context. The agent session holds the context up to that message. An
	// error tells the person that the link was not saved.
	Recorded  func(lastInternalID string) error
	Compactor ProgramCompactor

	emit       func(AgentEvent)
	run        *externalRun
	basePrompt string
	requestID  string
	boundary   chan struct{}

	// taking orders the callers of TakeInput.
	taking sync.Mutex

	// calls counts Crude's own tools that the agent runs now.
	calls sync.WaitGroup

	mu          sync.Mutex
	text        strings.Builder
	thinking    strings.Builder
	message     string
	final       string
	shownText   bool
	textSeen    bool
	thoughtSeen bool
	closed      bool
	wrote       bool
	out         []provider.ChatMessage
	pending     []provider.ToolCall
	tools       map[string]*externalTool
	order       []string
	finished    []provider.ChatMessage
	// held is input that the agent has and the transcript shows when the
	// open tool calls or the current message end.
	held    []externalInput
	started time.Time
}

type externalTool struct {
	call  provider.ToolCall
	kind  string
	name  string
	title string
	input json.RawMessage
	paths []string
	// opened is the first report of the call. It can name the tool server when
	// a later one, for example a permission request, has a title for people.
	opened   ExternalToolCall
	started  time.Time
	emitted  bool
	finished bool
	// slot is the index in ExternalTurn.out of the result message that
	// waits for this call, or -1 while the call's batch is not written.
	slot int
	// crude is a call of one of Crude's own tools. Crude runs it and records
	// its result, so what the agent reports about it changes nothing.
	crude bool
	// reported is a call that the agent announced itself.
	reported bool
	// names are the ids that the tool server request carried. One of them can
	// be the agent's own id of the call, which it can announce later.
	names []string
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

// Text adds assistant text. message names the agent's message that the text
// belongs to, or is empty when the agent does not say.
func (t *ExternalTurn) Text(message, delta string) {
	if delta == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.startMessageLocked(message)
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

// startMessageLocked places held input before a new message of the agent: a
// new message is the agent's answer to it.
func (t *ExternalTurn) startMessageLocked(message string) {
	if message == "" || message == t.message {
		return
	}
	earlier := t.message
	t.message = message
	if earlier != "" && len(t.held) > 0 {
		t.placeHeldLocked()
	}
}

// Thinking adds visible reasoning. message is as in Text.
func (t *ExternalTurn) Thinking(message, delta string) {
	if delta == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.startMessageLocked(message)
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
	if t.closed {
		return
	}
	tool, ok := t.tools[id]
	if !ok {
		if t.adoptReportLocked(id, call) {
			return
		}
		tool = t.addToolLocked(id, externalCallID(id))
		tool.reported, tool.opened = true, call
	}
	if tool.finished || tool.crude {
		return
	}
	if call.Kind != "" {
		tool.kind = call.Kind
	}
	if call.Name != "" {
		tool.name = call.Name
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
	if isReplyReport(id, ExternalToolCall{Kind: tool.kind, Name: tool.name, Title: tool.title, Input: tool.input}) {
		// The text shows as a message when the call arrives. A row that says
		// "reply" before it tells the person nothing.
		tool.call.Function = provider.FunctionCall{Name: tools.ReplyTool.Function.Name, Arguments: "{}"}
		t.recordLocked(tool)
		return
	}
	shown := tool.describe()
	shown.paths = t.projectPaths(shown.paths)
	name, arguments := ExternalToolName(shown.kind), externalToolArguments(shown, tool.input)
	if tool.emitted && name == tool.call.Function.Name && arguments == tool.call.Function.Arguments {
		// Some agents report each piece of their own progress.
		return
	}
	tool.call.Function.Name, tool.call.Function.Arguments = name, arguments
	t.announceLocked(tool)
}

// externalCallID is the id of an agent's tool call in the transcript. A model of
// Crude can get the transcript later, and model servers take only short ids of
// plain characters.
func externalCallID(id string) string {
	plain := !strings.ContainsFunc(id, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-'
	})
	if plain && len(id) <= 40 {
		return "acp-" + id
	}
	sum := sha256.Sum256([]byte(id))
	return "acp-" + hex.EncodeToString(sum[:16])
}

// addToolLocked opens a tool call of the current batch.
func (t *ExternalTurn) addToolLocked(id, callID string) *externalTool {
	if t.tools == nil {
		t.tools = make(map[string]*externalTool)
	}
	tool := &externalTool{started: time.Now(), slot: -1}
	tool.call = provider.ToolCall{ID: callID, Type: "function", InternalID: provider.NewMessageID()}
	t.tools[id] = tool
	t.order = append(t.order, id)
	t.pending = append(t.pending, tool.call)
	return tool
}

// isReplyReport reports whether an agent's call is one of Crude's reply tool.
func isReplyReport(id string, call ExternalToolCall) bool {
	name := tools.ReplyTool.Function.Name
	return namesCrudeTool(call, name) || idNamesCrudeTool(id, name)
}

// announceLocked writes a tool call as it is now to the transcript and shows
// it.
func (t *ExternalTurn) announceLocked(tool *externalTool) {
	t.recordLocked(tool)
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

// recordLocked writes a tool call as it is now to the transcript.
func (t *ExternalTurn) recordLocked(tool *externalTool) {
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

func externalToolArguments(call agentCall, input json.RawMessage) string {
	args := map[string]any{"title": call.title, "kind": call.kind}
	if len(call.paths) > 0 {
		args["path"] = call.paths[0]
		if len(call.paths) > 1 {
			args["paths"] = call.paths
		}
	}
	if call.command != "" {
		args["command"] = call.command
	}
	if len(input) > 0 && json.Valid(input) {
		args["input"] = input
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
	tool, ok := t.tools[id]
	if t.closed || !ok || tool.finished || tool.crude {
		t.mu.Unlock()
		return
	}
	tool.finished = true
	t.finishToolLocked(tool, result, true)
	settled := t.settleBatchLocked()
	t.mu.Unlock()
	if settled {
		t.toolBoundary()
	}
}

// openLocked reports whether a tool call of the turn still runs.
func (t *ExternalTurn) openLocked() bool {
	for _, tool := range t.tools {
		if !tool.finished {
			return true
		}
	}
	return false
}

// settleBatchLocked writes the batch when its last open call ended, so that
// the finished work is saved at each tool boundary, as in a native run. It
// reports whether the turn is at such a boundary.
func (t *ExternalTurn) settleBatchLocked() bool {
	if t.run == nil || t.openLocked() {
		return false
	}
	t.flushToolsLocked()
	t.placeHeldLocked()
	return true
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
	message.InternalID = provider.NewMessageID()
	t.storeResultLocked(tool, message)
}

func (t *ExternalTurn) storeResultLocked(tool *externalTool, message provider.ChatMessage) {
	if tool.slot >= 0 {
		t.out[tool.slot] = message
		tool.slot = -1
		t.settleLocked()
		return
	}
	t.finished = append(t.finished, message)
}

// settleLocked gives the finished start of the turn to the run, which saves
// it. A batch with a call that still runs waits: its announcement can change.
func (t *ExternalTurn) settleLocked() {
	if t.run == nil {
		return
	}
	done, batch := 0, 0
	for i, message := range t.out {
		if message.Role == "" {
			done = batch
			break
		}
		if message.Role != "tool" {
			batch = i
		}
		done = i + 1
	}
	if done == 0 {
		return
	}
	t.run.append(t.out[:done]...)
	t.wrote = true
	t.out = append([]provider.ChatMessage(nil), t.out[done:]...)
	for _, id := range t.order {
		if tool := t.tools[id]; tool.slot >= 0 {
			tool.slot -= done
		}
	}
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
	t.settleLocked()
}

func (t *ExternalTurn) assistantLocked(calls []provider.ToolCall) provider.ChatMessage {
	message := provider.NewTextMessage("assistant", t.text.String())
	message.Origin = provider.OriginAssistant
	message.ReasoningContent = t.thinking.String()
	message.ToolCalls = append([]provider.ToolCall(nil), calls...)
	message.InternalID = provider.NewMessageID()
	t.final = ""
	if len(calls) == 0 {
		t.final = t.text.String()
	}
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

// messages ends a recording turn: every open tool call is closed as cancelled
// and the turn's messages are returned in transcript order.
func (t *ExternalTurn) messages() []provider.ChatMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endLocked()
	out := t.out
	t.out = nil
	return out
}

// end closes the turn after the agent ended it: it waits for Crude's own
// tools, closes each open call as cancelled and gives the rest of the turn to
// the run. Reports that come later change nothing.
func (t *ExternalTurn) end() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.calls.Wait()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endLocked()
	t.settleLocked()
	t.placeHeldLocked()
}

func (t *ExternalTurn) endLocked() {
	t.closeToolsLocked()
	t.flushToolsLocked()
	t.flushTextLocked()
}

// closeToolsLocked ends each open call of the agent as cancelled.
func (t *ExternalTurn) closeToolsLocked() {
	for _, id := range t.order {
		if tool := t.tools[id]; !tool.finished {
			tool.finished = true
			t.finishToolLocked(tool, ExternalToolResult{Cancelled: true}, true)
		}
	}
}

func (t *ExternalTurn) flushTextLocked() {
	if t.text.Len() > 0 || t.thinking.Len() > 0 {
		t.out = append(t.out, t.assistantLocked(nil))
	}
}

// finalText is the agent's last message when it called no tool after it.
func (t *ExternalTurn) finalText() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.final
}

// ExternalPlanEntry is one step of an agent's plan.
type ExternalPlanEntry struct {
	Step string
	// Status is pending, in_progress or completed.
	Status string
}

// Status shows what Crude does before the agent can work, for example that it
// downloads the agent program.
func (t *ExternalTurn) Status(text string) {
	if text = strings.TrimSpace(text); text != "" {
		t.Thinking("crude-status", "\n"+text+"\n")
	}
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
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.calls.Add(1)
	defer t.calls.Done()
	id := planToolPrefix + fmt.Sprintf("%016x", rand2.Uint64())
	tool := t.addToolLocked(id, externalCallID(id))
	tool.crude = true
	tool.call.Function = provider.FunctionCall{Name: "update_plan", Arguments: string(args)}
	t.announceLocked(tool)
	t.mu.Unlock()
	t.runCrudeTool(ctx, tool)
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

// ExternalPromptOrigin tells whether a message is new input for the agent:
// what the person or the runtime wrote, as opposed to output of a model.
func ExternalPromptOrigin(message provider.ChatMessage) bool {
	switch message.EffectiveOrigin() {
	case provider.OriginHuman, provider.OriginHumanSteering, provider.OriginAssignment,
		provider.OriginPeer, provider.OriginContinuation, provider.OriginRuntimeContext,
		provider.OriginTurnStopped, provider.OriginCompactionRequest:
		return message.Role == "user"
	}
	return false
}
