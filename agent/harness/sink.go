package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/safety"
	"crude/agent/turnloop"
)

// turnSink turns ACP session updates into the turn's transcript.
type turnSink struct {
	ctx   context.Context
	turn  *turnloop.ExternalTurn
	proc  *process
	route *sessionRoute

	mu        sync.Mutex
	usage     turnloop.ExternalUsage
	usageSeen bool
	// commandApprovals counts the person's answers that allowed a command
	// tool call of the agent. Each one covers one terminal that the agent
	// starts, so Crude does not ask a second time for the same command.
	commandApprovals int
	// refusals counts the clean room requests that the trampoline refused
	// in this turn, to name their rows.
	refusals int
	// shells are the commands that the agent runs itself, by tool call.
	shells map[string]*shellOutput
}

// shellOutput is what a command printed that the agent runs in a shell of its
// own. Agents send it in the metadata of the tool call, in pieces or whole.
type shellOutput struct {
	text strings.Builder
	exit *int
}

// noteShell keeps the output of a command in the metadata of a tool call.
func (s *turnSink) noteShell(id string, meta acp.Meta) {
	var printed struct {
		Data string `json:"data"`
	}
	var ended struct {
		Code *int `json:"exit_code"`
	}
	piece := json.Unmarshal(meta["terminal_output_delta"], &printed) == nil
	whole := !piece && json.Unmarshal(meta["terminal_output"], &printed) == nil
	done := json.Unmarshal(meta["terminal_exit"], &ended) == nil
	if !piece && !whole && !done {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	shell := s.shells[id]
	if shell == nil {
		if s.shells == nil {
			s.shells = map[string]*shellOutput{}
		}
		shell = &shellOutput{}
		s.shells[id] = shell
	}
	if whole {
		shell.text.Reset()
	}
	shell.text.WriteString(printed.Data)
	if ended.Code != nil {
		shell.exit = ended.Code
	}
}

// takeShell returns the output of the command of a tool call that ended.
func (s *turnSink) takeShell(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	shell := s.shells[id]
	if shell == nil {
		return ""
	}
	delete(s.shells, id)
	text := strings.ReplaceAll(shell.text.String(), "\r\n", "\n")
	if shell.exit != nil && *shell.exit != 0 {
		text = strings.TrimRight(text, "\n") + fmt.Sprintf("\nExit code %d", *shell.exit)
	}
	return strings.TrimLeft(text, "\n")
}

// live reports an error when the person stopped the turn, so a request that
// arrives late changes nothing.
func (s *turnSink) live() error {
	if s.ctx.Err() != nil {
		return errTurnEnded
	}
	return nil
}

func (s *turnSink) readFile(_ context.Context, path string, line, limit *uint32) (string, error) {
	if err := s.live(); err != nil {
		return "", err
	}
	a := s.turn.Agent
	if a != nil && !a.Policy.IsAllowed(safety.OpRead) {
		return "", fmt.Errorf("reading files: %w", errNotAllowed)
	}
	if a != nil && a.OpenDocument != nil {
		if text, ok := a.OpenDocument(filepath.Clean(path)); ok {
			if line == nil && limit == nil {
				return text, nil
			}
			return readLines(path, strings.NewReader(text), line, limit)
		}
	}
	return readTextFile(path, line, limit)
}

func (s *turnSink) writeFile(_ context.Context, path, content string) error {
	if err := s.live(); err != nil {
		return err
	}
	a := s.turn.Agent
	if a == nil || a.ToolFn == nil {
		// Crude never writes around its own file tool: without it the change
		// would miss Local History and the workspace's checks.
		return fmt.Errorf("writing files: %w", errNotAllowed)
	}
	if !a.Policy.IsAllowed(safety.OpUpdate) || !a.Policy.IsAllowed(safety.OpCreate) {
		return fmt.Errorf("changing files: %w", errNotAllowed)
	}
	return s.turn.WriteFile(s.ctx, path, content)
}

// terminalDir applies Crude's command rules to a command that the agent
// starts in a terminal of Crude. It asks nothing for a command whose tool call
// was already allowed in this turn.
func (s *turnSink) terminalDir(_ context.Context, request acp.CreateTerminalRequest) (string, error) {
	if err := s.live(); err != nil {
		return "", err
	}
	a := s.turn.Agent
	if a == nil {
		return "", fmt.Errorf("running commands: %w", errNotAllowed)
	}
	dir := workDir(a)
	if request.Cwd != nil && *request.Cwd != "" {
		dir = *request.Cwd
	}
	if !filepath.IsAbs(dir) {
		return "", acp.NewInvalidParams(map[string]any{"cwd": "the folder must be absolute"})
	}
	s.mu.Lock()
	approved := s.commandApprovals > 0
	if approved {
		s.commandApprovals--
	}
	s.mu.Unlock()
	answer := s.turn.AskPermission(s.ctx, turnloop.ExternalPermission{
		Command: turnloop.CommandLine(append([]string{request.Command}, request.Args...)), Dir: dir, Once: true, Approved: approved,
	})
	if answer != turnloop.PermissionAllow {
		if err := s.live(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("the command was not allowed: %w", errNotAllowed)
	}
	return dir, nil
}

func newTurnSink(ctx context.Context, turn *turnloop.ExternalTurn, proc *process, route *sessionRoute) *turnSink {
	return &turnSink{ctx: ctx, turn: turn, proc: proc, route: route}
}

func (s *turnSink) update(update acp.SessionUpdate) {
	switch {
	case update.AgentMessageChunk != nil:
		s.turn.Text(messageID(update.AgentMessageChunk.MessageId), blockText(update.AgentMessageChunk.Content))
	case update.AgentThoughtChunk != nil:
		s.turn.Thinking(messageID(update.AgentThoughtChunk.MessageId), blockText(update.AgentThoughtChunk.Content))
	case update.ToolCall != nil:
		call := update.ToolCall
		id := string(call.ToolCallId)
		s.turn.Tool(id, turnloop.ExternalToolCall{
			Kind: string(call.Kind), Name: toolName(call.Name, call.Meta), Title: call.Title, Input: call.RawInput,
			Paths: s.proc.displayPaths(toolPaths(call.Locations, call.Content)),
		})
		s.noteShell(id, call.Meta)
		s.finishIfDone(id, call.Status, call.Content, call.RawOutput)
	case update.ToolCallUpdate != nil:
		patch := update.ToolCallUpdate
		id := string(patch.ToolCallId)
		call := turnloop.ExternalToolCall{Name: patchedToolName(patch.Name, patch.Meta)}
		if kind, ok := patch.Kind.Value(); ok {
			call.Kind = string(kind)
		}
		if title, ok := patch.Title.Value(); ok {
			call.Title = title
		}
		if input, ok := patch.RawInput.Value(); ok {
			call.Input = input
		}
		locations, _ := patch.Locations.Value()
		content, _ := patch.Content.Value()
		call.Paths = s.proc.displayPaths(toolPaths(locations, content))
		status, _ := patch.Status.Value()
		if len(call.Input) == 0 && status != acp.ToolCallStatusCompleted && status != acp.ToolCallStatusFailed {
			call.Input = streamedInput(content)
		}
		s.turn.Tool(id, call)
		output, _ := patch.RawOutput.Value()
		meta, _ := patch.Meta.Value()
		s.noteShell(id, meta)
		s.finishIfDone(id, status, content, output)
	case update.Plan != nil:
		s.turn.Plan(s.ctx, planEntries(update.Plan.Entries))
	case update.PlanUpdate != nil:
		// A plan update names one plan of the agent. A list of steps goes to
		// Crude's plan; a written plan shows in the agent's reasoning.
		content := update.PlanUpdate.Plan
		switch {
		case content.Items != nil:
			s.turn.Plan(s.ctx, planEntries(content.Items.Entries))
		case content.Markdown != nil && strings.TrimSpace(content.Markdown.Content) != "":
			s.turn.Thinking("", "\n"+strings.TrimSpace(content.Markdown.Content)+"\n")
		}
	case update.PlanRemoved != nil:
		s.turn.Plan(s.ctx, nil)
	case update.CompactionUpdate != nil:
		compaction := update.CompactionUpdate
		switch compaction.Status {
		case acp.CompactionStatusCompleted:
			// The summary can leave out Crude's instructions, so an agent that
			// got them in a message gets them again.
			if s.proc.init.AgentCapabilities.SessionCapabilities.SystemPrompt == nil {
				s.route.setInstructed(false)
			}
			s.turn.Thinking("", "\nThe agent made its earlier conversation shorter.\n")
		case acp.CompactionStatusFailed:
			text := "\nThe agent could not make its earlier conversation shorter"
			if problem, ok := compaction.Error.Value(); ok && strings.TrimSpace(problem) != "" {
				text += ": " + strings.TrimSpace(problem)
			}
			s.turn.Thinking("", text+".\n")
		}
	case update.UsageUpdate != nil:
		usage := update.UsageUpdate
		s.mu.Lock()
		s.usageSeen = true
		s.usage.ContextUsed, s.usage.ContextWindow = int(usage.Used), int(usage.Size)
		s.route.setContextWindow(int(usage.Size))
		if usage.Cost != nil && strings.EqualFold(usage.Cost.Currency, "USD") {
			s.usage.Cost += s.route.costDelta(usage.Cost.Amount)
			s.usage.CostKnown = true
		}
		s.mu.Unlock()
	case update.TokenUsage != nil:
		usage := update.TokenUsage.Usage
		s.mu.Lock()
		s.usageSeen = true
		if update.TokenUsage.Model != nil {
			s.usage.Model = *update.TokenUsage.Model
		}
		s.usage.Input += count(usage.InputTokens)
		s.usage.Output += count(usage.OutputTokens)
		s.usage.CachedRead += count(usage.CachedReadTokens)
		s.usage.CachedWrite += count(usage.CachedWriteTokens)
		s.usage.Reasoning += count(usage.ThoughtTokens)
		s.mu.Unlock()
	case update.Notice != nil:
		notice := update.Notice
		text := notice.Title
		if notice.Description != nil && *notice.Description != "" {
			text += ": " + *notice.Description
		}
		if strings.TrimSpace(text) != "" {
			s.turn.Thinking("", "\n"+text+"\n")
		}
	}
}

// streamedInput finds the input of a call that the agent shows as the text of
// the call while its model writes it, and does not report as the raw input. It
// returns nil until the input is complete.
func streamedInput(content []acp.ToolCallContent) json.RawMessage {
	if len(content) != 1 || content[0].Content == nil {
		return nil
	}
	text := strings.TrimSpace(blockText(content[0].Content.Content))
	if strings.HasPrefix(text, "{") && strings.HasSuffix(text, "}") && json.Valid([]byte(text)) {
		return json.RawMessage(text)
	}
	return nil
}

func planEntries(entries []acp.PlanEntry) []turnloop.ExternalPlanEntry {
	out := make([]turnloop.ExternalPlanEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, turnloop.ExternalPlanEntry{Step: entry.Content, Status: string(entry.Status)})
	}
	return out
}

func count(value *uint64) int {
	if value == nil {
		return 0
	}
	return int(*value)
}

func (s *turnSink) finishIfDone(id string, status acp.ToolCallStatus, content []acp.ToolCallContent, output json.RawMessage) {
	if status != acp.ToolCallStatusCompleted && status != acp.ToolCallStatusFailed {
		return
	}
	text, added, removed := s.toolContent(content, output)
	if printed := s.takeShell(id); printed != "" {
		text = printed
	}
	s.turn.FinishTool(id, turnloop.ExternalToolResult{
		Content: text, Failed: status == acp.ToolCallStatusFailed, Added: added, Removed: removed,
	})
}

// toolContent is the complete text of a tool result, as the transcript
// keeps it. Nothing is cut: what the person and later turns see is what the
// agent reported. When the raw output holds more than the content that the
// agent shows, the raw output is the result.
func (s *turnSink) toolContent(content []acp.ToolCallContent, output json.RawMessage) (string, int, int) {
	var parts []string
	added, removed := 0, 0
	for _, item := range content {
		switch {
		case item.Content != nil:
			if text := blockText(item.Content.Content); text != "" {
				parts = append(parts, text)
			}
		case item.Diff != nil:
			old := ""
			if item.Diff.OldText != nil {
				old = *item.Diff.OldText
			}
			plus, minus := lineChanges(old, item.Diff.NewText)
			added, removed = added+plus, removed+minus
			if item.Diff.OldText == nil {
				parts = append(parts, "Created "+item.Diff.Path)
			} else {
				parts = append(parts, fmt.Sprintf("Edited %s (+%d -%d)", item.Diff.Path, plus, minus))
			}
		case item.Terminal != nil:
			if term, ok := s.proc.client.terminals.output(s.route.id, item.Terminal.TerminalId); ok {
				output, truncated, status := term.snapshot()
				if truncated {
					output = "…\n" + output
				}
				if status != nil && status.ExitCode != nil && *status.ExitCode != 0 {
					output += fmt.Sprintf("\nExit code %d", *status.ExitCode)
				}
				parts = append(parts, output)
			}
		}
	}
	text := strings.Join(parts, "\n")
	if raw := rawOutputText(output); len(raw) > len(text) {
		text = raw
	} else if len(parts) == 0 && len(output) > 0 && string(output) != "null" {
		text = string(output)
	}
	return text, added, removed
}

// lineChanges counts added and removed lines between two texts.
func lineChanges(old, new string) (int, int) {
	split := func(text string) []string {
		if text == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
	before, after := split(old), split(new)
	counts := make(map[string]int, len(before))
	for _, line := range before {
		counts[line]++
	}
	added := 0
	for _, line := range after {
		if counts[line] > 0 {
			counts[line]--
			continue
		}
		added++
	}
	removed := 0
	for _, n := range counts {
		removed += n
	}
	return added, removed
}

// toolName is the agent's own name of a tool. The protocol has a field for it;
// agents that are older than the field give it as "toolName" in the metadata,
// often inside an object with the name of the agent.
func toolName(name *string, meta acp.Meta) string {
	if name != nil && *name != "" {
		return *name
	}
	return metaToolName(meta, 3)
}

func patchedToolName(name acp.Patch[string], meta acp.Patch[acp.Meta]) string {
	value, _ := name.Value()
	fields, _ := meta.Value()
	return toolName(&value, fields)
}

func metaToolName(fields map[string]json.RawMessage, depth int) string {
	var name string
	if json.Unmarshal(fields["toolName"], &name) == nil && name != "" {
		return name
	}
	if depth == 0 {
		return ""
	}
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		var inner map[string]json.RawMessage
		if json.Unmarshal(fields[key], &inner) == nil {
			if name := metaToolName(inner, depth-1); name != "" {
				return name
			}
		}
	}
	return ""
}

// refused shows a guest message that the clean room's trampoline refused as
// a failed step of the turn.
func (s *turnSink) refused(text string) {
	s.mu.Lock()
	s.refusals++
	id := fmt.Sprintf("crude-refused-%d", s.refusals)
	s.mu.Unlock()
	s.turn.Tool(id, turnloop.ExternalToolCall{Kind: "other", Title: "Crude refused a request of the clean room"})
	s.turn.FinishTool(id, turnloop.ExternalToolResult{Content: text, Failed: true})
}

// displayPaths shows the paths of a tool call as Crude shows them.
func (p *process) displayPaths(paths []string) []string {
	if p == nil || p.root == "" {
		return paths
	}
	for i, name := range paths {
		paths[i] = p.displayPath(name)
	}
	return paths
}

func toolPaths(locations []acp.ToolCallLocation, content []acp.ToolCallContent) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(path string) {
		if path != "" && !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	for _, location := range locations {
		add(location.Path)
	}
	for _, item := range content {
		if item.Diff != nil {
			add(item.Diff.Path)
		}
	}
	return paths
}

func (s *turnSink) finish() {
	s.mu.Lock()
	usage, seen := s.usage, s.usageSeen
	s.mu.Unlock()
	if seen {
		s.turn.Usage(usage)
	}
}

// permission answers an agent's request for approval with Crude's own rules.
func (s *turnSink) permission(ctx context.Context, request acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	cancelled := acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
	// choose selects the agent's option of exactly this kind. Crude never
	// sends another kind in its place: "allow once" never becomes "always
	// allow", and the reverse. With no exact option the request is cancelled.
	choose := func(kind acp.PermissionOptionKind) (acp.RequestPermissionResponse, bool) {
		for _, option := range request.Options {
			if option.Kind == kind {
				return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(option.OptionId)}, true
			}
		}
		return cancelled, false
	}
	_, once := choose(acp.PermissionOptionKindAllowOnce)
	_, always := choose(acp.PermissionOptionKindAllowAlways)
	call := request.ToolCall
	id := string(call.ToolCallId)
	tool := turnloop.ExternalToolCall{Name: patchedToolName(call.Name, call.Meta)}
	if kind, ok := call.Kind.Value(); ok {
		tool.Kind = string(kind)
	}
	if title, ok := call.Title.Value(); ok {
		tool.Title = title
	}
	if input, ok := call.RawInput.Value(); ok {
		tool.Input = input
	}
	locations, _ := call.Locations.Value()
	content, _ := call.Content.Value()
	tool.Paths = s.proc.displayPaths(toolPaths(locations, content))
	if id != "" {
		s.turn.Tool(id, tool)
	}
	if s.turn.IsCrudeTool(id) {
		// Crude asks for approval itself when it runs its own tool.
		if once {
			allowed, _ := choose(acp.PermissionOptionKindAllowOnce)
			return allowed
		}
		allowed, _ := choose(acp.PermissionOptionKindAllowAlways)
		return allowed
	}
	target := tool.Title
	if target == "" && len(tool.Paths) > 0 {
		target = tool.Paths[0]
	}
	// The request ends when the turn stops or the agent withdraws it.
	askCtx, stop := context.WithCancel(s.ctx)
	defer stop()
	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-askCtx.Done():
		}
	}()
	answer := s.turn.AskPermission(askCtx, turnloop.ExternalPermission{
		ToolID: id, Operation: operationName(tool.Kind), Target: target, Once: once, Always: always,
	})
	if tool.Kind == string(acp.ToolKindExecute) && (answer == turnloop.PermissionAllow || answer == turnloop.PermissionAlways) {
		s.mu.Lock()
		s.commandApprovals++
		s.mu.Unlock()
	}
	var response acp.RequestPermissionResponse
	switch answer {
	case turnloop.PermissionAlways:
		response, _ = choose(acp.PermissionOptionKindAllowAlways)
	case turnloop.PermissionAllow:
		response, _ = choose(acp.PermissionOptionKindAllowOnce)
	case turnloop.PermissionDeny:
		response, _ = choose(acp.PermissionOptionKindRejectOnce)
	default:
		response = cancelled
	}
	return response
}

func operationName(kind string) string {
	switch kind {
	case "read":
		return "Read a file"
	case "edit":
		return "Edit a file"
	case "delete":
		return "Delete a file"
	case "move":
		return "Move a file"
	case "search":
		return "Search"
	case "execute":
		return "Run a command"
	case "fetch":
		return "Get a web page"
	case "switch_mode":
		return "Change the agent mode"
	}
	return "Use a tool"
}
