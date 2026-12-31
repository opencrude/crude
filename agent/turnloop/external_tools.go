package turnloop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	rand2 "math/rand/v2"
	"path/filepath"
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

// ToolMetadata tells what one of the agent's tools does.
func (t *ExternalTurn) ToolMetadata(name string) (tools.ToolMetadata, bool) {
	if t.Agent != nil && t.Agent.ToolMetadata != nil {
		return t.Agent.ToolMetadata(name)
	}
	return tools.NativeMetadata(name)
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
	tool, _ := t.claimLocked(ids, name, arguments)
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

// WriteFile writes a file for the agent program with Crude's own file tool, as
// part of the agent's open tool call for that file. The change is then in Local
// History and in the session's changes, and no other agent of the workspace
// writes the file at the same time.
func (t *ExternalTurn) WriteFile(ctx context.Context, path, content string) error {
	a := t.Agent
	identity := tools.ExecutionIdentity{AgentID: string(a.AgentID), RunID: a.RunID, MessageID: provider.NewMessageID()}
	identity.ToolCallID = "acp-" + identity.MessageID
	t.mu.Lock()
	for _, id := range t.order {
		tool := t.tools[id]
		if tool.finished || tool.crude {
			continue
		}
		shown := tool.describe()
		if slices.ContainsFunc(t.absolutePaths(shown.paths), func(named string) bool { return filepath.Clean(named) == filepath.Clean(path) }) {
			identity.MessageID, identity.ToolCallID = tool.call.InternalID, tool.call.ID
			break
		}
	}
	t.mu.Unlock()
	mu := a.fileMutex(path)
	mu.Lock()
	defer mu.Unlock()
	ctx = context.WithValue(ctx, tools.ExecutionIdentityKey{}, identity)
	result, err := a.ToolFn(ctx, "write_file", map[string]any{"path": path, "content": content})
	if err != nil {
		return err
	}
	if reason, failed := strings.CutPrefix(result.Content, "Error:"); failed {
		return errors.New(strings.TrimSpace(reason))
	}
	return nil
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
	t.shownText = t.shownText || result.name == "reply" && !result.toolError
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

// IsCrudeTool reports whether an open tool call of the agent is a call of one
// of Crude's own tools. Crude asks for approval of such a call itself, when it
// runs it, so the agent's own question about it needs no person.
func (t *ExternalTurn) IsCrudeTool(id string) bool {
	if t.run == nil {
		return false
	}
	t.mu.Lock()
	tool, ok := t.tools[id]
	if !ok || tool.crude {
		t.mu.Unlock()
		return ok
	}
	reports := tool.reports()
	t.mu.Unlock()
	for _, def := range t.run.toolDefs() {
		if reportsNameTool(id, reports, def.Function.Name) {
			return true
		}
	}
	return false
}

// reports returns what the agent says about the call: its last report and the
// one that opened it.
func (t *externalTool) reports() [2]ExternalToolCall {
	return [2]ExternalToolCall{{Kind: t.kind, Name: t.name, Title: t.title, Input: t.input}, t.opened}
}

// reportsNameTool reports whether an agent's reports of the call id name the
// Crude tool name.
func reportsNameTool(id string, reports [2]ExternalToolCall, name string) bool {
	return namesCrudeTool(reports[0], name) || namesCrudeTool(reports[1], name) || idNamesCrudeTool(id, name)
}

// idNamesCrudeTool reports whether an agent made the id of its call from the
// names of the tool server and the tool, for example
// "mcp_crude_read_file__call_1".
func idNamesCrudeTool(id, name string) bool {
	return strings.HasPrefix(plainWords(id)+"_", plainWords("mcp_"+ExternalToolServer+"_"+name)+"_")
}

// Expects reports whether the agent announced a call of a Crude tool in this
// turn that did not arrive yet: exact when the arguments are the same too.
// ids are the ids in the request, as in CallTool.
func (t *ExternalTurn) Expects(ids []string, name, arguments string) (expected, exact bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false, false
	}
	tool, exact := t.claimLocked(ids, name, arguments)
	return tool != nil, exact
}

// claimLocked finds the row that the agent already opened for its call of a
// Crude tool, so that the call shows once. exact reports that the row has the
// id or the tool and the arguments of the call.
func (t *ExternalTurn) claimLocked(ids []string, name, arguments string) (claimed *externalTool, exact bool) {
	free := func(tool *externalTool) bool {
		return tool != nil && tool.reported && !tool.crude && !tool.finished
	}
	for _, id := range ids {
		if tool := t.tools[id]; free(tool) {
			return tool, true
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
		switch names := reportsNameTool(id, tool.reports(), name); {
		case names && equal:
			return tool, true
		case names && named == nil:
			named = tool
		case equal && same == nil:
			same = tool
		}
	}
	if named != nil {
		return named, false
	}
	return same, false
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
		if found == nil && (namesCrudeTool(call, tool.call.Function.Name) || idNamesCrudeTool(id, tool.call.Function.Name)) {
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
	if input := readServerCall(call.Input); input.names(name) {
		return true
	}
	if titleNamesTool(call.Name, name) {
		return true
	}
	if !titleNamesTool(call.Title, name) {
		return false
	}
	if call.Kind != "execute" || namesToolServer(call.Input) {
		return true
	}
	// The title of a command can be the command itself, which can hold any
	// words.
	line := externalCommandLine(call.Input)
	return line != "" && !strings.Contains(plainWords(line), plainWords(call.Title))
}

func titleNamesTool(title, name string) bool {
	// Some agents put the arguments after the name: crude__remember: {"title": …
	title, _, _ = strings.Cut(title, ": {")
	before, after, found := strings.Cut("_"+plainWords(title)+"_", "_"+plainWords(name)+"_")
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

// serverCall is the raw input of an agent that names the tool server and the
// tool in it.
type serverCall struct {
	Server     string `json:"server"`
	ServerName string `json:"server_name"`
	Tool       string `json:"tool"`
	ToolName   string `json:"tool_name"`
}

func readServerCall(input json.RawMessage) serverCall {
	var call serverCall
	if json.Unmarshal(input, &call) != nil {
		return serverCall{}
	}
	return call
}

func (c serverCall) names(tool string) bool {
	return (c.Server == ExternalToolServer || c.ServerName == ExternalToolServer) && (c.Tool == tool || c.ToolName == tool)
}

func namesToolServer(input json.RawMessage) bool {
	call := readServerCall(input)
	return call.Server == ExternalToolServer || call.ServerName == ExternalToolServer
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
