package turnloop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	rand2 "math/rand/v2"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/safety"
	"crude/internal/shellparse"
	captypes "crude/types/capability"
	"crude/types/command"
	"crude/types/conversation"
)

// promptLane shows one prompt of a run at a time. An agent program can ask
// for several answers at once, and its tool calls ask on their own
// goroutines; the person sees one prompt for each agent, so the others wait
// for it and no answer goes to the wrong one.
type promptLane struct {
	responses <-chan conversation.BlockResponse
	slot      chan struct{}
}

func newPromptLane(responses <-chan conversation.BlockResponse) *promptLane {
	return &promptLane{responses: responses, slot: make(chan struct{}, 1)}
}

// open gives one caller its own way to ask. Its events go to emit; a
// "blocking" event first waits for the lane, and the answers that arrive
// until "blocking_complete" go only to the returned channel. The caller calls
// done when it asks nothing more.
func (l *promptLane) open(ctx context.Context, emit func(AgentEvent)) (func(AgentEvent), <-chan conversation.BlockResponse, func()) {
	if l == nil || l.responses == nil {
		return emit, nil, func() {}
	}
	answers := make(chan conversation.BlockResponse, 1)
	var mu sync.Mutex
	var stop, stopped chan struct{}
	release := func() {
		mu.Lock()
		defer mu.Unlock()
		if stop == nil {
			return
		}
		close(stop)
		<-stopped
		stop = nil
		<-l.slot
	}
	wrapped := func(event AgentEvent) {
		switch event.Type {
		case "blocking":
			select {
			case l.slot <- struct{}{}:
			case <-ctx.Done():
				// The turn ended first: nobody sees the prompt, and the caller
				// finds the same end while it waits for the answer.
				return
			}
			drainStaleBlockResponses(l.responses)
			quit, ended := make(chan struct{}), make(chan struct{})
			mu.Lock()
			stop, stopped = quit, ended
			mu.Unlock()
			go func() {
				defer close(ended)
				for {
					select {
					case response, ok := <-l.responses:
						if !ok {
							return
						}
						select {
						case answers <- response:
						case <-quit:
							return
						}
					case <-quit:
						return
					}
				}
			}()
			emit(event)
		case "blocking_complete":
			mu.Lock()
			held := stop != nil
			mu.Unlock()
			if held {
				emit(event)
				release()
			}
		default:
			emit(event)
		}
	}
	return wrapped, answers, release
}

// ExternalPermission is a permission request of an agent program.
type ExternalPermission struct {
	// ToolID is the agent's tool call id, when the request is about one.
	ToolID string
	// Operation names the kind of action, for example "Run command".
	Operation string
	Target    string
	// Command is the command line that the agent wants to run, when no tool
	// call says it.
	Command string
	// Dir is the folder that Command runs in.
	Dir string
	// Approved is an action that is part of a call which was already allowed.
	// Crude's rules still apply, but nobody is asked again.
	Approved bool
	// Once reports whether the agent offers an "allow once" answer.
	Once bool
	// Always reports whether the agent offers an "always allow" answer.
	Always bool
}

// Permission answers.
const (
	PermissionAllow  = "allow"
	PermissionAlways = "always"
	PermissionDeny   = "deny"
)

// choices lists the answers that the person may give. Crude keeps an "always"
// answer itself, for this session and exactly this action, as for its own
// tools, and answers the agent once each time. An agent that offers no "allow
// once" gets only its own answers. Deny is always offered: Crude sends the
// agent's "reject once" answer, or cancels the request when the agent has
// none.
func (r ExternalPermission) choices() []string {
	var out []string
	if r.Once {
		out = append(out, PermissionAllow)
	}
	if r.Once || r.Always {
		out = append(out, PermissionAlways)
	}
	return append(out, PermissionDeny)
}

// externalAction is one action of an agent program as Crude's own permission
// rules see it.
type externalAction struct {
	// call and params describe the action to Auto Review, in the words of the
	// Crude tool that does the same.
	call                               provider.ToolCall
	params                             map[string]any
	operation, target, question        string
	reason, suggestion, rule, refusal  string
	risk                               safety.CommandRisk
	asks, person, command, singleWrite bool
	keys                               []string
}

// externalAction reads what the agent wants to do. The kinds are the tool
// kinds of the Agent Client Protocol.
func (t *ExternalTurn) externalAction(request ExternalPermission) (externalAction, provider.ToolCall) {
	a := t.Agent
	t.mu.Lock()
	row := provider.ToolCall{ID: "acp-permission", InternalID: provider.NewMessageID()}
	row.Function.Name = ExternalToolName("other")
	kind, title := "", ""
	var input json.RawMessage
	var paths []string
	if tool, ok := t.tools[request.ToolID]; ok {
		row = tool.call
		shown := tool.describe()
		kind, title, input, paths = shown.kind, shown.title, tool.input, t.absolutePaths(shown.paths)
		if kind != tool.kind && !slices.Contains([]string{"execute", "edit", "delete", "move"}, kind) {
			// A tool that only looks harmless by its name still asks.
			kind = tool.kind
		}
	}
	t.mu.Unlock()
	action := externalAction{
		call: row, operation: request.Operation, target: request.Target, asks: true, risk: safety.RiskUnknown,
		question: "Allow this action of " + t.agentName() + "?",
	}
	if action.operation == "" {
		action.operation = "Use a tool"
	}
	if title != "" {
		action.target = title
	}
	line := request.Command
	if line == "" && kind == "execute" {
		line = externalCommandLine(input)
	}
	allowed := func(op safety.CRUDEOp) bool { return a == nil || a.Policy.IsAllowed(op) }
	switch {
	case line != "":
		dir := request.Dir
		if dir == "" {
			dir = externalCommandDir(input, a)
		}
		t.commandAction(&action, line, dir)
		return action, row
	case kind == "execute":
		if !allowed(safety.OpExecute) {
			action.refusal = "This agent can only read."
		}
	case kind == "read", kind == "search", kind == "think", kind == "fetch":
		// Crude's own tools of these kinds never ask.
		action.asks, action.risk = false, safety.RiskSafe
		if !allowed(safety.OpRead) {
			action.refusal = "This agent cannot read files."
		}
	case (kind == "edit" || kind == "delete" || kind == "move") && len(paths) > 0:
		t.fileAction(&action, kind, input, paths)
		op := safety.OpUpdate
		if kind == "delete" {
			op = safety.OpDelete
		}
		if !allowed(op) {
			action.refusal = "This agent can only read."
		}
	default:
		if !allowed(safety.OpUpdate) {
			action.refusal = "This agent can only read."
		}
	}
	if action.keys == nil {
		// Always allow covers only this exact action.
		key, _ := json.Marshal([]any{t.accountID(), kind, title, paths, string(input)})
		action.keys = []string{fmt.Sprintf("acp:%x", sha256.Sum256(key))}
	}
	return action, row
}

// commandAction applies Crude's command rules to a command line.
func (t *ExternalTurn) commandAction(action *externalAction, line, dir string) {
	a := t.Agent
	if a == nil {
		return
	}
	policy := a.CommandPolicyFor("execute_command", nil)
	check := safety.CheckCommandSafetyWithPolicy(line, a.logger, policy)
	// An agent program chooses its own shell and does not name it. On Windows
	// that is a POSIX shell or PowerShell, so the stricter reading decides.
	for _, syntax := range externalShellSyntaxes(runtime.GOOS) {
		if syntax == policy.Syntax {
			continue
		}
		other := policy
		other.Syntax = syntax
		if result := safety.CheckCommandSafetyWithPolicy(line, a.logger, other); stricterCommand(result, check) {
			check, policy = result, other
		}
	}
	action.command = true
	action.call.Function = provider.FunctionCall{Name: "execute_command"}
	action.params = map[string]any{"command": line}
	if dir != "" {
		action.params["cwd"] = dir
	}
	encoded, _ := json.Marshal(action.params)
	action.call.Function.Arguments = string(encoded)
	action.operation, action.target, action.question = "Run command", line, "Allow this command?"
	action.risk, action.reason, action.suggestion, action.rule = check.Risk, check.Reason, check.Suggestion, check.MatchedRule
	action.person = check.PersonDecides
	action.asks = check.NeedsConfirmation() || check.Risk != safety.RiskSafe
	action.keys = a.commandApprovalKeys("execute_command", map[string]any{"cwd": dir}, policy, check)
	switch {
	case check.Risk.IsAlwaysBlocked():
		action.refusal = check.Reason
	case !a.Policy.IsAllowed(safety.OpExecute) && (!a.Policy.IsAllowed(safety.OpExecuteReadOnly) || check.Risk != safety.RiskSafe):
		action.refusal = "This agent can only run commands that change nothing."
	}
}

func externalShellSyntaxes(goos string) []command.Syntax {
	if goos == "windows" {
		return []command.Syntax{command.SyntaxPOSIX, command.SyntaxPowerShell}
	}
	return []command.Syntax{command.SyntaxPOSIX}
}

// stricterCommand reports whether a treats a command as more dangerous.
func stricterCommand(a, b *safety.CommandSafetyResult) bool {
	rank := func(r *safety.CommandSafetyResult) int {
		switch {
		case r.Risk.IsAlwaysBlocked():
			return 4
		case r.PersonDecides:
			return 3
		case r.Risk == safety.RiskDestructive:
			return 2
		case r.NeedsConfirmation() || r.Risk != safety.RiskSafe:
			return 1
		}
		return 0
	}
	return rank(a) > rank(b)
}

// fileAction describes a file change as Crude's own file tools do, so that
// the person sees the same question and an "always" answer covers both.
func (t *ExternalTurn) fileAction(action *externalAction, kind string, input json.RawMessage, paths []string) {
	tool, operation := "edit_file", string(safety.OpUpdate)
	if kind == "delete" {
		tool, operation = "delete_file", string(safety.OpDelete)
	}
	var fields map[string]any
	if json.Unmarshal(input, &fields) != nil || fields == nil {
		fields = map[string]any{}
	}
	params := map[string]any{"path": paths[0]}
	if len(paths) > 1 {
		params["paths"] = paths
	}
	for name, value := range fields {
		if _, taken := params[name]; !taken {
			params[name] = value
		}
	}
	encoded, _ := json.Marshal(params)
	action.call.Function = provider.FunctionCall{Name: tool, Arguments: string(encoded)}
	action.params, action.operation, action.target = params, operation, strings.Join(paths, ", ")
	action.risk, action.reason = safety.RiskProjectWrite, t.agentName()+" changes files on disk"
	action.question = fileQuestion(t.agentName(), operation, action.target)
	action.singleWrite = len(paths) == 1 && kind != "move"
}

// externalCommandLine finds the command line in the raw input of an execute
// call. Agents name it differently and some give the argument list of a
// shell. It returns "" when the input says no command.
func externalCommandLine(input json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return ""
	}
	for _, name := range []string{"command", "cmd", "script", "CommandLine"} {
		raw, ok := fields[name]
		if !ok {
			continue
		}
		var line string
		if json.Unmarshal(raw, &line) == nil {
			if strings.TrimSpace(line) != "" {
				return shellCallScript(line)
			}
			continue
		}
		var argv []string
		if json.Unmarshal(raw, &argv) == nil && len(argv) > 0 {
			return CommandLine(argv)
		}
	}
	return ""
}

// shellCallScript returns the script of a line that only calls a shell for it,
// as in `"C:\\…\\pwsh.exe" -Command 'make'`, and any other line unchanged. The
// person reads the script, and Crude's command rules read it too.
func shellCallScript(line string) string {
	if argv, ok := shellparse.Argv(line); ok {
		if script, ok := shellScript(argv); ok {
			return script
		}
	}
	return line
}

func shellScript(argv []string) (string, bool) {
	if len(argv) != 3 {
		return "", false
	}
	switch strings.ToLower(argv[1]) {
	case "-c", "-lc", "-command", "/c":
		base := strings.TrimSuffix(strings.ToLower(path.Base(strings.ReplaceAll(argv[0], `\`, "/"))), ".exe")
		return argv[2], slices.Contains([]string{"sh", "bash", "zsh", "dash", "pwsh", "powershell", "cmd"}, base)
	}
	return "", false
}

// CommandLine writes an argument list as one command line: the script of a
// shell call such as ["bash", "-lc", "make"], or the quoted arguments of any
// other program.
func CommandLine(argv []string) string {
	if script, ok := shellScript(argv); ok {
		return script
	}
	quoted := make([]string, len(argv))
	for i, part := range argv {
		if part == "" || strings.ContainsAny(part, " \t\n\"'\\$`|&;<>()*?[]{}#!~") {
			part = "'" + strings.ReplaceAll(part, "'", `'\''`) + "'"
		}
		quoted[i] = part
	}
	return strings.Join(quoted, " ")
}

func externalCommandDir(input json.RawMessage, a *Agent) string {
	var fields map[string]any
	_ = json.Unmarshal(input, &fields)
	for _, name := range []string{"cwd", "workdir", "working_directory", "dir"} {
		if dir, ok := fields[name].(string); ok && dir != "" {
			return dir
		}
	}
	if a != nil {
		return a.WorkDir
	}
	return ""
}

// AskPermission answers a permission request of the agent with the rules that
// Crude has for its own tools. What the agent's role may not do is denied and
// what needs no approval is allowed. YOLO, an earlier "always" answer or Auto
// Review can decide; the person decides the rest. It returns allow, always
// or deny, or "" when the turn is cancelled first. Only the person answers
// for an agent that offers no "allow once": it would keep the answer after the
// permission mode changes.
func (t *ExternalTurn) AskPermission(ctx context.Context, request ExternalPermission) string {
	a := t.Agent
	action, row := t.externalAction(request)
	if action.refusal != "" {
		t.emit(AgentEvent{Type: "permission_resolved", Data: map[string]any{
			"internal_id": row.InternalID, "tool_id": row.ID, "tool": row.Function.Name,
			"decision": "denied", "reason": action.refusal,
		}})
		t.Note(prompt.ActionRefused(action.refusal))
		return PermissionDeny
	}
	if request.Approved {
		return PermissionAllow
	}
	automatic := request.Once && !action.person && a != nil
	if request.Once && (!action.asks || automatic && a.yoloEnabled()) {
		return PermissionAllow
	}
	if t.run == nil || t.run.prompts == nil || t.run.prompts.responses == nil {
		return PermissionDeny
	}
	if request.Once && a != nil && a.CommandApprovals != nil && !action.singleWrite && a.CommandApprovals.CommandApproved(action.keys) {
		emitPermissionDecision(t.emit, row, PermissionAlways)
		return PermissionAllow
	}
	note := ""
	review := func() (bool, *execResult) {
		allowed, reason, denied := a.reviewPermission(ctx, action.call, action.params, action.risk, action.reason, t.emit)
		note = reason
		return allowed, denied
	}
	if automatic {
		t.refreshEvidence()
		switch allowed, denied := review(); {
		case denied != nil:
			return t.reviewDenied(ctx, denied)
		case allowed:
			return PermissionAllow
		}
	}
	emit, responses, done := t.run.prompts.open(ctx, t.emit)
	defer done()
	// Crude can ask about the same call again when it runs it, so the question
	// has an id of its own.
	blockID := provider.NewMessageID()
	choices := request.choices()
	tool := row.Function.Name
	if action.command || action.singleWrite {
		tool = action.call.Function.Name
	}
	emit(AgentEvent{Type: "blocking", Data: map[string]string{
		"block_id": blockID, "operation": action.operation, "tool": tool,
		"target": action.target, "question": action.question,
		"choices": strings.Join(choices, ","), "risk": action.risk.String(),
		"reason": action.reason, "suggestion": action.suggestion, "rule": action.rule,
		"auto_review": note, "person_decides": strconv.FormatBool(action.person),
	}})
	var wait permissionWait
	if automatic {
		wait = a.awaitPermission(ctx, responses, blockID, review)
	} else {
		wait.response, wait.answered = waitForBlockResponse(ctx, responses, blockID)
	}
	emit(AgentEvent{Type: "blocking_complete", Data: map[string]string{"block_id": blockID}})
	switch {
	case wait.denied != nil:
		return t.reviewDenied(ctx, wait.denied)
	case wait.automatic != "":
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
	if a != nil {
		a.reviewBlocks.answered()
		a.recordPermissionAnswer(action.call, answer)
	}
	emitPermissionDecision(t.emit, row, answer)
	if answer != PermissionAlways || !request.Once {
		return answer
	}
	if action.singleWrite {
		t.emit(AgentEvent{Type: "confirmation_always", Data: map[string]string{
			"operation": action.operation, "tool": action.call.Function.Name, "target": action.target,
		}})
	} else if a != nil && a.CommandApprovals != nil {
		a.CommandApprovals.ApproveCommand(action.keys)
	}
	return PermissionAllow
}

// reviewDenied tells the agent why Auto Review blocked its action: a
// permission answer of the protocol carries no reason.
func (t *ExternalTurn) reviewDenied(ctx context.Context, denied *execResult) string {
	if ctx.Err() != nil {
		return ""
	}
	t.Note(prompt.ActionRefused(denied.result.Content + " " + denied.result.AgentHint))
	return PermissionDeny
}

// refreshEvidence gives Auto Review the conversation up to now.
func (t *ExternalTurn) refreshEvidence() {
	a := t.Agent
	if a == nil || a.PermissionReviewer == nil || t.run == nil {
		return
	}
	messages := t.run.archiveMessages()
	if a.ReviewArchive != nil {
		if history, err := a.ReviewArchive(reviewRequestCount, reviewActionCount+1); err == nil {
			messages = append(history, messages...)
		}
	}
	t.mu.Lock()
	messages = append(messages, t.out...)
	messages = append(messages, provider.ChatMessage{Role: "assistant", ToolCalls: append([]provider.ToolCall(nil), t.pending...)})
	t.mu.Unlock()
	a.setReviewEvidence(newPermissionEvidence(messages))
}

// AskForm asks the person to fill in a form that the agent program sends,
// with Crude's question view. toolID names the tool call that the form is
// about, if any. It returns a cancel answer when nobody can answer. YOLO
// never fills a form: only the person gives data.
func (t *ExternalTurn) AskForm(ctx context.Context, toolID string, form captypes.Form) captypes.FormReply {
	if t.run == nil || t.run.prompts == nil || t.run.prompts.responses == nil {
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
	emit, responses, done := t.run.prompts.open(ctx, t.emit)
	defer done()
	blockID := fmt.Sprintf("acp-form-%016x", rand2.Uint64())
	return formQuestionLane(blockID, name, emit, responses)(ctx, form)
}

func (t *ExternalTurn) agentName() string {
	if t.Agent != nil && t.Agent.Provider != nil && strings.TrimSpace(t.Agent.Provider.Name) != "" {
		return t.Agent.Provider.Name
	}
	return "the agent"
}

func (t *ExternalTurn) accountID() string {
	if t.Agent != nil && t.Agent.Provider != nil {
		return t.Agent.Provider.AccountID
	}
	return ""
}

// fileQuestion asks a person about one change of a file, in the words that a
// person has for it.
func fileQuestion(who, operation, target string) string {
	verb, known := map[string]string{
		"Create": "create", "Update": "change", "Delete": "delete", "Move": "move", "Rename": "rename",
	}[operation]
	if !known {
		return fmt.Sprintf("Allow this %s operation on %s?", operation, target)
	}
	return fmt.Sprintf("Let %s %s %s?", who, verb, target)
}
