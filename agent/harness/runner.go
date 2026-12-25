package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/turnloop"
)

// cancelGrace is how long Crude waits for an agent to confirm a cancel
// before it stops waiting. The agent can still send late updates; they go
// nowhere.
const cancelGrace = 10 * time.Second

// Runner runs Crude turns in ACP agents. It implements
// turnloop.ExternalRunner.
type Runner struct {
	Pool     *Pool
	Bindings *Bindings
}

var _ turnloop.ExternalRunner = (*Runner)(nil)

// openedSession is an agent session ready for a prompt.
type openedSession struct {
	id    acp.SessionId
	route *sessionRoute
	// from is the index of the first message in turn.Messages that the
	// agent session does not hold.
	from int
	// fresh is a new agent session that holds none of the conversation.
	fresh bool
	// lost is why the agent could not open the session that this Crude
	// agent used before, when a new session replaces it.
	lost error
	// imported is an agent session that the Crude session adopted from the
	// agent's own history and that no turn used yet.
	imported bool
}

// RunTurn implements turnloop.ExternalRunner.
func (r *Runner) RunTurn(ctx context.Context, turn *turnloop.ExternalTurn) (turnloop.ExternalStop, error) {
	a := turn.Agent
	if a == nil || a.Provider == nil {
		return "", turnloop.ExternalSetupError(errors.New("the turn has no agent account"))
	}
	address, err := a.Provider.AgentAddress()
	if err != nil {
		return "", turnloop.ExternalSetupError(err)
	}
	proc, err := r.Pool.get(ctx, address, workDir(a))
	if err != nil {
		return "", err
	}
	defer proc.release()

	crudeAgent := string(a.AgentID)
	session, err := r.open(ctx, proc, address, turn)
	if err != nil {
		if !proc.alive() {
			r.Pool.drop(proc)
		}
		return "", err
	}
	sink := newTurnSink(ctx, turn, proc, session.route)
	session.route.setSink(sink)
	defer session.route.setSink(nil)
	if session.lost != nil {
		// Not silent: the person sees that the agent started over with the
		// conversation that Crude gives it.
		turn.Thinking(fmt.Sprintf("\n%s could not open its earlier session (%v). Crude started a new session and gave it the whole conversation.\n", proc.command.displayName(), session.lost))
	}
	r.applyOptions(ctx, proc, session, a)

	blocks := promptBlocks(turn.Messages, session.from, session.fresh, proc.init.AgentCapabilities.PromptCapabilities, promptHistory{
		window: session.route.contextWindow(),
		spill:  func(text string) (string, error) { return r.spillConversation(turn.SessionID, crudeAgent, text) },
	})
	// Messages that the agent holds after this prompt: everything given now
	// and the turn's own output, which the turn loop records after RunTurn.
	turn.Recorded = func(last string) error {
		binding := Binding{Agent: address.ID(), Session: string(session.id), Cwd: workDir(a), Synced: last}
		binding.Cost, binding.CostKnown = session.route.costState()
		if err := r.Bindings.Put(turn.SessionID, crudeAgent, binding); err != nil {
			return err
		}
		if session.imported {
			// The main agent's own binding replaces the adopted one.
			return r.Bindings.Delete(turn.SessionID, "", address.ID())
		}
		return nil
	}

	promptCtx, cancelPrompt := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelPrompt()
	type answer struct {
		response acp.PromptResponse
		err      error
	}
	answered := make(chan answer, 1)
	go func() {
		response, err := proc.conn.Prompt(promptCtx, acp.PromptRequest{SessionId: session.id, Prompt: blocks})
		answered <- answer{response, err}
	}()
	var result answer
	cancelled := false
	select {
	case result = <-answered:
	case <-ctx.Done():
		cancelled = true
		_ = proc.conn.Cancel(context.WithoutCancel(ctx), acp.CancelNotification{SessionId: session.id})
		timer := time.NewTimer(cancelGrace)
		select {
		case result = <-answered:
		case <-timer.C:
			cancelPrompt()
			result = <-answered
		}
		timer.Stop()
	}
	sink.finish()
	if cancelled {
		return turnloop.ExternalCancelled, nil
	}
	if result.err != nil {
		if !proc.alive() {
			r.Pool.drop(proc)
			return "", proc.failure("answer", result.err)
		}
		if isAuthRequired(result.err) {
			return "", turnloop.ExternalSetupError(authError(proc, result.err))
		}
		return "", proc.failure("answer", result.err)
	}
	switch result.response.StopReason {
	case acp.StopReasonCancelled:
		return turnloop.ExternalCancelled, nil
	case acp.StopReasonMaxTokens:
		return turnloop.ExternalMaxTokens, nil
	case acp.StopReasonMaxTurnRequests:
		return turnloop.ExternalMaxSteps, nil
	case acp.StopReasonRefusal:
		return turnloop.ExternalRefusal, nil
	}
	return turnloop.ExternalEndTurn, nil
}

func workDir(a *turnloop.Agent) string {
	if a.WorkDir != "" {
		return a.WorkDir
	}
	dir, err := os.Getwd()
	if err != nil {
		return string(os.PathSeparator)
	}
	return dir
}

// open finds or starts the agent session for a turn.
func (r *Runner) open(ctx context.Context, proc *process, address provider.AgentAddress, turn *turnloop.ExternalTurn) (openedSession, error) {
	a := turn.Agent
	cwd := workDir(a)
	binding, ok := r.Bindings.Get(turn.SessionID, string(a.AgentID), address.ID())
	imported := false
	if !ok && a.ParentID == "" {
		// A session imported from the agent's history names no Crude agent
		// yet: the first turn of the main agent adopts it.
		binding, ok = r.Bindings.Get(turn.SessionID, "", address.ID())
		imported = ok
	}
	var lost error
	if ok && binding.Cwd == cwd {
		from := -1
		if binding.Synced == "" {
			from = 0
		}
		for i, message := range turn.Messages {
			if message.InternalID == binding.Synced {
				from = i + 1
			}
		}
		// A synced message that is gone from the context means Crude
		// compacted or rewound it. The agent's session holds a history that
		// Crude no longer has, so a new session starts from Crude's.
		if from >= 0 {
			id := acp.SessionId(binding.Session)
			route, err := r.attach(ctx, proc, id, cwd)
			if err == nil {
				route.setCost(binding.Cost, binding.CostKnown)
				return openedSession{id: id, route: route, from: from, imported: imported}, nil
			}
			if !proc.alive() {
				return openedSession{}, proc.failure("open its session", err)
			}
			if isAuthRequired(err) {
				if err := authenticate(ctx, proc, err); err != nil {
					return openedSession{}, err
				}
				route, retry := r.attach(ctx, proc, id, cwd)
				if retry == nil {
					route.setCost(binding.Cost, binding.CostKnown)
					return openedSession{id: id, route: route, from: from, imported: imported}, nil
				}
				err = retry
			}
			lost = err
		}
	}
	id, err := r.create(ctx, proc, cwd)
	if err != nil {
		return openedSession{}, err
	}
	return openedSession{id: id, route: proc.client.route(id), from: 0, fresh: true, lost: lost}, nil
}

// attach makes a known agent session ready in this process. A session that
// the process already serves needs nothing; else Crude resumes it, or loads
// it when the agent cannot resume.
func (r *Runner) attach(ctx context.Context, proc *process, id acp.SessionId, cwd string) (*sessionRoute, error) {
	if route := proc.client.find(id); route != nil {
		return route, nil
	}
	capabilities := proc.init.AgentCapabilities
	switch {
	case capabilities.SessionCapabilities.Resume != nil:
		response, err := proc.conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: id, Cwd: proc.agentDir(cwd), McpServers: []acp.McpServer{}})
		if err != nil {
			return nil, err
		}
		route := proc.client.route(id)
		route.setConfig(response.ConfigOptions)
		return route, nil
	case capabilities.LoadSession:
		// The agent replays its history while it loads. Crude has that
		// history already, so the replay goes to no turn.
		route := proc.client.route(id)
		response, err := proc.conn.LoadSession(ctx, acp.LoadSessionRequest{SessionId: id, Cwd: proc.agentDir(cwd), McpServers: []acp.McpServer{}})
		if err != nil {
			proc.client.forget(id)
			return nil, err
		}
		route.setConfig(response.ConfigOptions)
		return route, nil
	}
	return nil, errors.New("the agent cannot open an earlier session")
}

func (r *Runner) create(ctx context.Context, proc *process, cwd string) (acp.SessionId, error) {
	request := acp.NewSessionRequest{Cwd: proc.agentDir(cwd), McpServers: []acp.McpServer{}}
	response, err := proc.conn.NewSession(ctx, request)
	if err != nil && isAuthRequired(err) {
		if err := authenticate(ctx, proc, err); err != nil {
			return "", err
		}
		response, err = proc.conn.NewSession(ctx, request)
	}
	if err != nil {
		if isAuthRequired(err) {
			return "", turnloop.ExternalSetupError(authError(proc, err))
		}
		return "", proc.failure("start a session", err)
	}
	route := proc.client.route(response.SessionId)
	route.setConfig(response.ConfigOptions)
	return response.SessionId, nil
}

func isAuthRequired(err error) bool {
	var request *acp.RequestError
	return errors.As(err, &request) && request.Code == acp.NewAuthRequired(nil).Code
}

// authenticate signs in with the agent's own method, when it has one that
// needs no terminal.
func authenticate(ctx context.Context, proc *process, cause error) error {
	for _, method := range proc.init.AuthMethods {
		if method.Agent == nil {
			continue
		}
		if _, err := proc.conn.Authenticate(ctx, acp.AuthenticateRequest{MethodId: method.Agent.Id}); err == nil {
			return nil
		}
	}
	return turnloop.ExternalSetupError(authError(proc, cause))
}

// authError tells the person how to sign in to an agent.
func authError(proc *process, cause error) error {
	name := proc.command.displayName()
	for _, method := range proc.init.AuthMethods {
		if method.Terminal == nil {
			continue
		}
		command := append([]string{proc.command.Path}, proc.command.Args...)
		command = append(command, method.Terminal.Args...)
		return fmt.Errorf("%s needs you to sign in. Run this command in a terminal, then send your message again: %s", name, quoteCommand(command))
	}
	var request *acp.RequestError
	if errors.As(cause, &request) && strings.TrimSpace(request.Message) != "" {
		return fmt.Errorf("%s needs you to sign in: %s", name, request.Message)
	}
	return fmt.Errorf("%s needs you to sign in. Sign in with the agent program itself, then send your message again", name)
}

func quoteCommand(parts []string) string {
	quoted := make([]string, len(parts))
	for i, part := range parts {
		if part == "" || strings.ContainsAny(part, " \t\"'\\$`") {
			part = "'" + strings.ReplaceAll(part, "'", `'\''`) + "'"
		}
		quoted[i] = part
	}
	return strings.Join(quoted, " ")
}

// applyOptions sets the agent's model and reasoning level to the ones that
// the person chose in Crude, when the agent offers them.
func (r *Runner) applyOptions(ctx context.Context, proc *process, session openedSession, a *turnloop.Agent) {
	wanted := map[acp.SessionConfigOptionCategory]string{
		acp.SessionConfigOptionCategoryModel:        a.Model,
		acp.SessionConfigOptionCategoryThoughtLevel: a.Provider.ThinkingEffort(),
	}
	for category, value := range wanted {
		value = strings.TrimSpace(value)
		if value == "" || value == DefaultModel {
			continue
		}
		option, ok := session.route.option(category)
		if !ok || strings.EqualFold(string(option.CurrentValue), value) {
			continue
		}
		choice, ok := matchOption(option, value)
		if !ok {
			continue
		}
		response, err := proc.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: session.id, ConfigId: option.Id, Value: choice,
		}})
		if err == nil {
			session.route.setConfig(response.ConfigOptions)
		}
	}
}

func selectOptions(option *acp.SessionConfigOptionSelect) []acp.SessionConfigSelectOption {
	var all []acp.SessionConfigSelectOption
	if option.Options.Ungrouped != nil {
		all = append(all, *option.Options.Ungrouped...)
	}
	if option.Options.Grouped != nil {
		for _, group := range *option.Options.Grouped {
			all = append(all, group.Options...)
		}
	}
	return all
}

func matchOption(option *acp.SessionConfigOptionSelect, value string) (acp.SessionConfigValueId, bool) {
	for _, choice := range selectOptions(option) {
		if strings.EqualFold(string(choice.Value), value) {
			return choice.Value, true
		}
	}
	for _, choice := range selectOptions(option) {
		if strings.EqualFold(choice.Name, value) {
			return choice.Value, true
		}
	}
	return "", false
}

// route state that sessions keep between turns.

func (r *sessionRoute) setConfig(options []acp.SessionConfigOption) {
	if options == nil {
		return
	}
	r.mu.Lock()
	r.config = options
	r.mu.Unlock()
}

func (r *sessionRoute) option(category acp.SessionConfigOptionCategory) (*acp.SessionConfigOptionSelect, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, option := range r.config {
		if option.Select != nil && option.Select.Category != nil && *option.Select.Category == category {
			copied := *option.Select
			return &copied, true
		}
	}
	return nil, false
}

func (r *sessionRoute) setContextWindow(tokens int) {
	r.mu.Lock()
	r.window = tokens
	r.mu.Unlock()
}

// contextWindow is the session's context window in tokens, as the agent
// last reported it, or 0.
func (r *sessionRoute) contextWindow() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.window
}

// spillConversation saves the complete conversation that an agent did not
// see, for a prompt that links to it. Each agent of a Crude session has one
// file, which the next such prompt replaces.
func (r *Runner) spillConversation(crudeSession, agent, text string) (string, error) {
	if r.Bindings == nil || r.Bindings.Path == "" {
		return "", errors.New("the harness has no data folder")
	}
	name := sanitizeFileName(crudeSession + "-" + agent)
	path := filepath.Join(filepath.Dir(r.Bindings.Path), "conversations", name+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func sanitizeFileName(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, name)
}

func (r *sessionRoute) setCost(cost float64, known bool) {
	r.mu.Lock()
	r.cost, r.costKnown = cost, known
	r.mu.Unlock()
}

func (r *sessionRoute) costState() (float64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cost, r.costKnown
}

// costDelta takes a cumulative session cost and returns the part that is
// new since the last report.
func (r *sessionRoute) costDelta(total float64) float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	delta := total - r.cost
	if !r.costKnown || delta < 0 {
		// The first report of a session that Crude did not start, or an
		// agent that reset its count, has no known base.
		if !r.costKnown && total >= 0 {
			delta = total
		} else {
			delta = 0
		}
	}
	r.cost, r.costKnown = total, true
	return delta
}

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
	result, err := a.ToolFn(s.ctx, "write_file", map[string]any{"path": path, "content": content})
	if err != nil {
		return err
	}
	if after, ok := strings.CutPrefix(result.Content, "Error:"); ok {
		return errors.New(strings.TrimSpace(after))
	}
	return nil
}

// terminalDir applies Crude's command policy to a command that the agent
// starts. A blocked command never runs. A command that needs approval runs
// only when the person allowed the agent's command tool call in this turn,
// or allows the command when Crude asks.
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
	line := quoteCommand(append([]string{request.Command}, request.Args...))
	check := safety.CheckCommandSafetyWithPolicy(line, nil, a.CommandPolicyFor("run_command", map[string]any{"command": line}))
	switch {
	case check.Risk.IsAlwaysBlocked():
		return "", fmt.Errorf("command blocked by safety policy (%s): %w", check.Reason, errNotAllowed)
	case !a.Policy.IsAllowed(safety.OpExecute) && (!a.Policy.IsAllowed(safety.OpExecuteReadOnly) || check.Risk != safety.RiskSafe):
		return "", fmt.Errorf("running commands that can change files: %w", errNotAllowed)
	case !check.NeedsConfirmation() && check.Risk == safety.RiskSafe:
		return dir, nil
	}
	s.mu.Lock()
	approved := s.commandApprovals > 0
	if approved {
		s.commandApprovals--
	}
	s.mu.Unlock()
	if approved {
		return dir, nil
	}
	answer := s.turn.AskPermission(s.ctx, turnloop.ExternalPermission{Operation: "Run command", Target: line, Once: true})
	if answer != turnloop.PermissionAllow {
		if err := s.live(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("the person did not allow the command: %w", errNotAllowed)
	}
	return dir, nil
}

func newTurnSink(ctx context.Context, turn *turnloop.ExternalTurn, proc *process, route *sessionRoute) *turnSink {
	return &turnSink{ctx: ctx, turn: turn, proc: proc, route: route}
}

func (s *turnSink) update(update acp.SessionUpdate) {
	switch {
	case update.AgentMessageChunk != nil:
		s.turn.Text(blockText(update.AgentMessageChunk.Content))
	case update.AgentThoughtChunk != nil:
		s.turn.Thinking(blockText(update.AgentThoughtChunk.Content))
	case update.ToolCall != nil:
		call := update.ToolCall
		id := string(call.ToolCallId)
		s.turn.Tool(id, turnloop.ExternalToolCall{
			Kind: string(call.Kind), Title: call.Title, Input: call.RawInput,
			Paths: s.proc.displayPaths(toolPaths(call.Locations, call.Content)),
		})
		s.finishIfDone(id, call.Status, call.Content, call.RawOutput)
	case update.ToolCallUpdate != nil:
		patch := update.ToolCallUpdate
		id := string(patch.ToolCallId)
		var call turnloop.ExternalToolCall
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
		s.turn.Tool(id, call)
		status, _ := patch.Status.Value()
		output, _ := patch.RawOutput.Value()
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
			s.turn.Thinking("\n" + strings.TrimSpace(content.Markdown.Content) + "\n")
		}
	case update.PlanRemoved != nil:
		s.turn.Plan(s.ctx, nil)
	case update.CompactionUpdate != nil:
		compaction := update.CompactionUpdate
		switch compaction.Status {
		case acp.CompactionStatusCompleted:
			s.turn.Thinking("\nThe agent made its earlier conversation shorter.\n")
		case acp.CompactionStatusFailed:
			text := "\nThe agent could not make its earlier conversation shorter"
			if problem, ok := compaction.Error.Value(); ok && strings.TrimSpace(problem) != "" {
				text += ": " + strings.TrimSpace(problem)
			}
			s.turn.Thinking(text + ".\n")
		}
	case update.ConfigOptionUpdate != nil:
		s.route.setConfig(update.ConfigOptionUpdate.ConfigOptions)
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
			s.turn.Thinking("\n" + text + "\n")
		}
	}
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

// permission asks the person about an agent's request.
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
	var tool turnloop.ExternalToolCall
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
