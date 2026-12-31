package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/mcptools"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/types/conversation"
)

// openedSession is an agent session ready for a prompt.
type openedSession struct {
	original *Binding
	prefix   sourcePrefix
	id       acp.SessionId
	route    *sessionRoute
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

// open finds or starts the agent session for a turn.
func (r *Runner) open(ctx context.Context, proc *process, address provider.AgentAddress, turn *turnloop.ExternalTurn) (openedSession, error) {
	a := turn.Agent
	cwd := workDir(a)
	binding, ok := r.Bindings.Get(turn.SessionID, string(a.AgentID), address.ID())
	imported := false
	if a.ParentID == "" {
		// A session imported from the agent's history names no Crude agent
		// yet: the first turn of the main agent adopts it.
		adopted, found := r.Bindings.Get(turn.SessionID, "", address.ID())
		if !ok || found && adopted.Original != nil {
			binding, ok = adopted, found
			imported = found
		}
	}
	var lost error
	var original *Binding
	var prefix sourcePrefix
	if binding.Original != nil {
		if binding.Synced == "" || binding.Original.Pending || !imported || binding.Cwd != cwd {
			return openedSession{}, errOriginal
		}
		record, err := readOriginal(ctx, binding, a.Provider)
		if err != nil {
			return openedSession{}, err
		}
		digest, err := recordDigest(record)
		if err != nil {
			return openedSession{}, err
		}
		if digest != binding.Original.Digest {
			return openedSession{}, errOriginal
		}
		prefix.count = len(record.Messages)
		prefix.digest, err = recordDigest(record.Messages)
		if err != nil {
			return openedSession{}, err
		}
		original = &binding
	}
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
			r.holders.take(ctx, address.ID(), id, proc)
			route, err := r.attach(ctx, proc, id, cwd, turn, binding.Instructed)
			if err != nil && proc.alive() && isAuthRequired(err) {
				if err := authenticate(ctx, proc, err); err != nil {
					return openedSession{}, err
				}
				route, err = r.attach(ctx, proc, id, cwd, turn, binding.Instructed)
			}
			if err == nil {
				route.setCost(binding.Cost, binding.CostKnown)
				return openedSession{id: id, route: route, from: from, imported: imported, original: original, prefix: prefix}, nil
			}
			if !proc.alive() {
				return openedSession{}, proc.failure("open its session", err)
			}
			if ctx.Err() != nil {
				return openedSession{}, ctx.Err()
			}
			lost = err
		}
	}
	if original != nil {
		return openedSession{}, errors.Join(errOriginal, lost)
	}
	id, err := r.create(ctx, proc, cwd, turn)
	if err != nil {
		return openedSession{}, err
	}
	r.holders.take(ctx, address.ID(), id, proc)
	return openedSession{id: id, route: proc.client.route(id), from: 0, fresh: true, lost: lost}, nil
}

// sessionSetup is what Crude gives an agent session when the agent opens it:
// Crude's own tools and Crude's instructions.
type sessionSetup struct {
	link    *toolLink
	servers []acp.McpServer
	system  *acp.SystemPrompt
}

func (r *Runner) setup(proc *process, cwd string, turn *turnloop.ExternalTurn) sessionSetup {
	out := sessionSetup{servers: []acp.McpServer{}}
	if turn == nil {
		return out
	}
	link, err := r.tools.open(toolPlace{proc, cwd}, mcptools.Tools(turn.Tools(), turn.ToolMetadata), proc.steers)
	if err == nil {
		var server acp.McpServer
		if proc.command.ToolFile != nil {
			if err = proc.command.writeToolFile(link.address()); err == nil {
				out.link = link
			} else {
				link.close()
			}
		} else if server, err = link.config(proc.init.AgentCapabilities.McpCapabilities, r.Pool.Installer.Executable); err == nil {
			out.link, out.servers = link, append(out.servers, server)
		} else {
			link.close()
		}
	}
	if err != nil {
		turn.Status(fmt.Sprintf("%s works without Crude's own tools: %v.", proc.command.displayName(), err))
	}
	if proc.init.AgentCapabilities.SessionCapabilities.SystemPrompt != nil {
		out.system = &acp.SystemPrompt{
			Mode:    acp.SystemPromptModeAppend,
			Content: []acp.ContentBlock{acp.TextBlock(prompt.AgentProgram(turn.SystemPrompt))},
		}
	}
	return out
}

// attach makes a known agent session ready in this process. A session that
// the process already serves needs nothing; else Crude resumes it, or loads
// it when the agent cannot resume.
func (r *Runner) attach(ctx context.Context, proc *process, id acp.SessionId, cwd string, turn *turnloop.ExternalTurn, instructed bool) (*sessionRoute, error) {
	if route := proc.client.find(id); route != nil {
		return route, nil
	}
	capabilities := proc.init.AgentCapabilities
	if capabilities.SessionCapabilities.Resume == nil && !capabilities.LoadSession {
		return nil, errors.New("the agent cannot open an earlier session")
	}
	setup := r.setup(proc, cwd, turn)
	// An agent that loads a session replays its history first. Crude has that
	// history already, so the replay goes to no turn.
	route := proc.client.route(id)
	var config []acp.SessionConfigOption
	var modes *acp.SessionModeState
	var err error
	if capabilities.SessionCapabilities.Resume != nil {
		var response acp.ResumeSessionResponse
		response, err = proc.conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: id, Cwd: cwd, McpServers: setup.servers, SystemPrompt: setup.system})
		config, modes = response.ConfigOptions, response.Modes
	} else {
		var response acp.LoadSessionResponse
		response, err = proc.conn.LoadSession(ctx, acp.LoadSessionRequest{SessionId: id, Cwd: cwd, McpServers: setup.servers, SystemPrompt: setup.system})
		config, modes = response.ConfigOptions, response.Modes
	}
	if err != nil {
		proc.client.forget(id)
		setup.link.close()
		return nil, err
	}
	route.start(setup.link, config, modes, instructed || setup.system != nil)
	return route, nil
}

// create starts a new agent session. A nil turn makes a session without
// Crude's tools, for a question about the agent itself.
func (r *Runner) create(ctx context.Context, proc *process, cwd string, turn *turnloop.ExternalTurn) (acp.SessionId, error) {
	setup := r.setup(proc, cwd, turn)
	request := acp.NewSessionRequest{Cwd: cwd, McpServers: setup.servers, SystemPrompt: setup.system}
	response, err := proc.conn.NewSession(ctx, request)
	if err != nil && isAuthRequired(err) {
		if err := authenticate(ctx, proc, err); err != nil {
			setup.link.close()
			return "", err
		}
		response, err = proc.conn.NewSession(ctx, request)
	}
	if err != nil {
		setup.link.close()
		if isAuthRequired(err) {
			return "", turnloop.ExternalSetupError(authError(proc, err))
		}
		return "", proc.failure("start a session", err)
	}
	proc.client.route(response.SessionId).start(setup.link, response.ConfigOptions, response.Modes, setup.system != nil)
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

// accountProvider is the provider name that agent_programs.json gives a Crude
// account in the configuration of an agent program.
const accountProvider = "crude"

// matchOption finds the choice that value names: by its id, its name, or the
// model part of an id such as "crude/model". The person's own accounts in the
// agent can offer the same model, so the one of the Crude account goes first.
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
	var found []acp.SessionConfigValueId
	for _, choice := range selectOptions(option) {
		id := string(choice.Value)
		if strings.EqualFold(id, accountProvider+"/"+value) {
			return choice.Value, true
		}
		if at := len(id) - len(value) - 1; at > 0 && id[at] == '/' && strings.EqualFold(id[at+1:], value) {
			found = append(found, choice.Value)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return "", false
}

// start fills the route of a session that the agent opened.
func (r *sessionRoute) start(link *toolLink, config []acp.SessionConfigOption, modes *acp.SessionModeState, instructed bool) {
	r.setConfig(config)
	link.belongsTo(r.id)
	r.mu.Lock()
	r.link, r.instructed = link, instructed
	if modes != nil {
		r.modes = *modes
	}
	r.mu.Unlock()
}

// toolLink is the session's connection to Crude's tools, or nil.
func (r *sessionRoute) toolLink() *toolLink {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.link
}

// isInstructed reports whether the agent has Crude's instructions in this
// session.
func (r *sessionRoute) isInstructed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.instructed
}

// sessionModes returns the modes of the agent session.
func (r *sessionRoute) sessionModes() acp.SessionModeState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.modes
}

// setMode records the mode that the agent changed to.
func (r *sessionRoute) setMode(mode acp.SessionModeId) {
	r.mu.Lock()
	r.modes.CurrentModeId = mode
	r.mu.Unlock()
}

// observe records what the agent says about the session itself. It can say it
// at any time, also when no turn runs.
func (r *sessionRoute) observe(update acp.SessionUpdate) {
	switch {
	case update.SessionInfoUpdate != nil:
		if title, ok := update.SessionInfoUpdate.Title.Value(); ok {
			r.sessionTitle(strings.TrimSpace(title), nil)
		}
	case update.CompactionUpdate != nil:
		r.mu.Lock()
		r.compactStatus = update.CompactionUpdate.Status
		r.mu.Unlock()
	case update.CurrentModeUpdate != nil:
		r.setMode(update.CurrentModeUpdate.CurrentModeId)
	case update.AvailableCommandsUpdate != nil:
		r.setCommands(agentCommands(update.AvailableCommandsUpdate.AvailableCommands))
	case update.ConfigOptionUpdate != nil:
		r.setConfig(update.ConfigOptionUpdate.ConfigOptions)
	}
}

// sessionTitle pairs the first nonempty title with its owner in either order.
// A program can send it after the prompt ends. Never retain a completed turn.
func (r *sessionRoute) sessionTitle(title string, report func(string)) {
	r.mu.Lock()
	if r.titleReported {
		r.mu.Unlock()
		return
	}
	if r.title == "" && title != "" {
		r.title = title
	}
	if report != nil {
		r.reportTitle = report
	}
	title, report = r.title, r.reportTitle
	if title != "" && report != nil {
		r.titleReported = true
		r.title, r.reportTitle = "", nil
	}
	r.mu.Unlock()
	if title != "" && report != nil {
		report(title)
	}
}

// setCommands records the slash commands that the agent offers now.
func (r *sessionRoute) setCommands(commands []conversation.AgentCommand) {
	r.mu.Lock()
	r.commands = commands
	offered := r.offered
	r.mu.Unlock()
	if offered != nil {
		offered(commands)
	}
}

// onCommands tells offered the commands of the agent, now and when they
// change.
func (r *sessionRoute) onCommands(offered func([]conversation.AgentCommand)) {
	r.mu.Lock()
	r.offered = offered
	commands := r.commands
	r.mu.Unlock()
	if commands != nil {
		offered(commands)
	}
}

func (r *sessionRoute) sessionCommands() []conversation.AgentCommand {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.commands
}

// deferMessages keeps messages for the next prompt.
func (r *sessionRoute) deferMessages(messages []provider.ChatMessage) {
	r.mu.Lock()
	r.deferred = append(r.deferred, messages...)
	r.mu.Unlock()
}

func (r *sessionRoute) takeDeferred() []provider.ChatMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	deferred := r.deferred
	r.deferred = nil
	return deferred
}

func (r *sessionRoute) setInstructed(instructed bool) {
	r.mu.Lock()
	r.instructed = instructed
	r.mu.Unlock()
}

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
