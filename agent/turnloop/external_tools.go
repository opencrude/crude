package turnloop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	rand2 "math/rand/v2"
	"slices"
	"strings"

	"crude/agent/provider"
	"crude/agent/tools"
)

// ExternalToolServer is the name of the tool server that gives an agent
// program Crude's own tools.
const ExternalToolServer = "crude"

// planToolPrefix starts the id of a row that shows the agent's own plan.
const planToolPrefix = "plan-"

// ExternalReply is the result of one of Crude's own tools for an agent
// program.
type ExternalReply struct {
	Parts  []provider.ContentPart
	Failed bool
}

// Tools are Crude's own tools that the agent program can use now. They are
// the tools that a model on any other account of Crude gets, so that an agent
// program can start subagents, use memory, plans, connections and the editor,
// and ask the person in the same way.
func (t *ExternalTurn) Tools() []provider.ToolDef {
	if t.run == nil {
		return nil
	}
	return t.run.toolDefs()
}

// CallTool runs one of Crude's own tools for the agent program, exactly as a
// tool call of a model: with the same checks, approvals, transcript row and
// Local History. ids are the ids in the request; one of them can be the
// agent's own id of the call.
func (t *ExternalTurn) CallTool(ctx context.Context, ids []string, name, arguments string) ExternalReply {
	failed := func(text string) ExternalReply {
		return ExternalReply{Parts: []provider.ContentPart{{Type: "text", Text: text}}, Failed: true}
	}
	if t.Agent == nil || t.run == nil || t.Agent.ToolFn == nil {
		return failed("Crude's tools are not available in this turn.")
	}
	if strings.TrimSpace(arguments) == "" {
		arguments = "{}"
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return failed("The turn ended in Crude.")
	}
	t.calls.Add(1)
	defer t.calls.Done()
	tool := t.claimLocked(ids, name, arguments)
	if tool == nil {
		id := fmt.Sprintf("crude-%016x", rand2.Uint64())
		tool = t.addToolLocked(id, id)
	}
	tool.crude, tool.names = true, ids
	tool.call.Function = provider.FunctionCall{Name: name, Arguments: arguments}
	t.announceLocked(tool)
	t.mu.Unlock()
	t.refreshEvidence()
	result := t.runCrudeTool(ctx, tool)
	return ExternalReply{Parts: tools.ResultContentParts(result.result), Failed: result.toolError}
}

// OnlyWaits reports whether a tool does nothing but wait, so that ending it
// early loses no work.
func OnlyWaits(name string) bool { return name == "wait" || name == "agent_wait" }

// RefreshTools reads again which of Crude's own tools the agent may use, for
// example after a tool connected another tool server, and reports whether it
// did. A native run does this before each request. It does nothing while a
// tool runs: the end of that tool refreshes them.
func (t *ExternalTurn) RefreshTools() bool {
	a := t.Agent
	if t.run == nil || a == nil || a.PrepareStep == nil || !t.run.toolsMu.TryLock() {
		return false
	}
	defer t.run.toolsMu.Unlock()
	defs, notices := a.PrepareStep()
	a.FilteredTools = defs
	t.run.setTools(defs)
	for _, notice := range notices {
		t.run.queue(RuntimeMessage{Message: notice, passive: true})
	}
	return true
}

// runCrudeTool executes an announced call of one of Crude's own tools and
// records its result.
func (t *ExternalTurn) runCrudeTool(ctx context.Context, tool *externalTool) execResult {
	a := t.Agent
	if t.run != nil {
		t.run.toolsMu.RLock()
		defer t.run.toolsMu.RUnlock()
	}
	emit, responses, done := t.lane().open(ctx, t.emit)
	defer done()
	t.mu.Lock()
	call := tool.call
	t.mu.Unlock()
	// The same calls run one after another as in a native tool batch. A wait
	// never holds back the calls that end it.
	if (isPotentiallyBlocking(call.Function.Name) || strings.HasPrefix(call.Function.Name, "mcp__")) && !a.parallelCommandAllowed(call) {
		if t.run != nil {
			select {
			case t.run.serial <- struct{}{}:
				defer func() { <-t.run.serial }()
			case <-ctx.Done():
				// executeOneToolCall reports the cancelled call.
			}
		}
	} else {
		responses = nil
	}
	result := a.executeOneToolCall(ctx, call, emit, responses)
	message := toolResultMessage(result, 0)
	message.InternalID = provider.NewMessageID()
	t.mu.Lock()
	tool.finished = true
	t.storeResultLocked(tool, message)
	t.settleBatchLocked()
	t.mu.Unlock()
	t.observePaths(ctx, guidanceCallPaths([]provider.ToolCall{call}))
	return result
}

func (t *ExternalTurn) lane() *promptLane {
	if t.run == nil {
		return nil
	}
	return t.run.prompts
}

// IsCrudeTool reports whether an agent's tool call is a call of one of
// Crude's own tools. Crude asks for approval of such a call itself, when it
// runs it, so the agent's own question about it needs no person.
func (t *ExternalTurn) IsCrudeTool(call ExternalToolCall) bool {
	if call.Kind == "execute" || t.run == nil {
		return false
	}
	for _, def := range t.run.toolDefs() {
		if namesCrudeTool(call, def.Function.Name) {
			return true
		}
	}
	return false
}

// claimLocked finds the row that the agent already opened for its call of a
// Crude tool, so that the call shows once.
func (t *ExternalTurn) claimLocked(ids []string, name, arguments string) *externalTool {
	free := func(tool *externalTool) bool {
		return tool != nil && tool.reported && !tool.crude && !tool.finished
	}
	for _, id := range ids {
		if tool := t.tools[id]; free(tool) {
			return tool
		}
	}
	// Calls of one tool can run side by side, so the arguments decide first.
	var named, same *externalTool
	for _, id := range t.order {
		tool := t.tools[id]
		if !free(tool) {
			continue
		}
		equal := sameJSON(string(tool.input), arguments) || sameJSON(tool.title, arguments)
		switch names := namesCrudeTool(ExternalToolCall{Kind: tool.kind, Title: tool.title, Input: tool.input}, name); {
		case names && equal:
			return tool
		case names && named == nil:
			named = tool
		case equal && same == nil:
			same = tool
		}
	}
	if named != nil {
		return named
	}
	return same
}

// adoptReportLocked links an agent's first report of a call to the Crude
// tool that already runs for it. It reports whether it found one.
func (t *ExternalTurn) adoptReportLocked(id string, call ExternalToolCall) bool {
	var found *externalTool
	for _, known := range t.order {
		tool := t.tools[known]
		if !tool.crude || tool.reported || strings.HasPrefix(known, planToolPrefix) {
			continue
		}
		if slices.Contains(tool.names, id) {
			found = tool
			break
		}
		if found == nil && namesCrudeTool(call, tool.call.Function.Name) {
			found = tool
		}
	}
	if found == nil {
		return false
	}
	found.reported = true
	t.tools[id] = found
	return true
}

// namesCrudeTool reports whether an agent's call names the Crude tool name.
// Agents write a tool of a tool server in their own way, for example
// "mcp__crude__agent_list", "crude/agent_list" or "agent_list (crude MCP
// Server)", or put the two names in the input.
func namesCrudeTool(call ExternalToolCall, name string) bool {
	var input struct {
		Server     string `json:"server"`
		ServerName string `json:"server_name"`
		Tool       string `json:"tool"`
		ToolName   string `json:"tool_name"`
	}
	if json.Unmarshal(call.Input, &input) == nil {
		if (input.Server == ExternalToolServer || input.ServerName == ExternalToolServer) && (input.Tool == name || input.ToolName == name) {
			return true
		}
	}
	title := "_" + plainWords(call.Title) + "_"
	before, after, found := strings.Cut(title, "_"+plainWords(name)+"_")
	if !found {
		return false
	}
	server := false
	for word := range strings.SplitSeq(before+"_"+after, "_") {
		switch {
		case word == ExternalToolServer:
			server = true
		case word != "" && !slices.Contains(toolTitleWords, word):
			return false
		}
	}
	return server
}

// toolTitleWords are the words that agents put around the names of a tool
// server and its tool.
var toolTitleWords = []string{"mcp", "tool", "server", "call", "calling", "run", "running", "use", "using", "from", "the", "on"}

// plainWords is text in lower case with one '_' for each run of other
// characters than letters and digits.
func plainWords(text string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(text) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			out.WriteRune(r)
		} else if out.Len() > 0 && !strings.HasSuffix(out.String(), "_") {
			out.WriteByte('_')
		}
	}
	return strings.Trim(out.String(), "_")
}

// sameJSON reports whether two texts are the same JSON object with content.
func sameJSON(a, b string) bool {
	var left, right map[string]any
	if json.Unmarshal([]byte(a), &left) != nil || json.Unmarshal([]byte(b), &right) != nil || len(left) == 0 {
		return false
	}
	x, errX := json.Marshal(left)
	y, errY := json.Marshal(right)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}
