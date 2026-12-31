package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/turnloop"
)

const (
	// cancelGrace is how long Crude waits for an agent to confirm a cancel
	// before it stops waiting. The agent can still send late updates; they go
	// nowhere.
	cancelGrace = 10 * time.Second
	// steeringMethod gives an agent input for the turn that runs. It is an
	// extension of the protocol that an agent offers in its first answer.
	steeringMethod = "_session/steering"
	// steeringTimeout is how long an agent may take to accept input for the
	// turn that runs. Input that it does not accept is its next prompt.
	steeringTimeout = 30 * time.Second
)

// Runner runs Crude turns in ACP agents. It implements
// turnloop.ExternalRunner.
type Runner struct {
	Pool     *Pool
	Bindings *Bindings
	Commands *CommandLists

	tools   toolServer
	holders sessionHolders
}

var _ turnloop.ExternalRunner = (*Runner)(nil)

// RunTurn implements turnloop.ExternalRunner.
func (r *Runner) RunTurn(ctx context.Context, turn *turnloop.ExternalTurn) (turnloop.ExternalStop, error) {
	a := turn.Agent
	if a == nil || a.Provider == nil {
		return "", turnloop.ExternalSetupError(errors.New("the turn has no agent account"))
	}
	want, err := r.Pool.launchOf(a.Provider, a.Model)
	if err != nil {
		return "", turnloop.ExternalSetupError(err)
	}
	want = want.forSession(turn.SessionID, string(a.AgentID))
	proc, err := r.Pool.get(ctx, want, turn.Status)
	if err != nil {
		return "", err
	}
	defer proc.release()

	crudeAgent := string(a.AgentID)
	session, err := r.open(ctx, proc, want.address, turn)
	if err != nil {
		if !proc.alive() {
			r.Pool.drop(proc)
		}
		return "", err
	}
	// Do not attach the program if the workspace switched routes while it opened.
	proxy := a.Provider.Route().Proxy()
	proxy.DirectPrograms = false
	if proxy == want.proxy {
		a.Provider.BindProgramPlan(r.programPlan(proc, session.route))
	}
	if a.ParentID == "" && a.ReportSessionTitle != nil {
		session.route.sessionTitle("", a.ReportSessionTitle)
	}
	sink := newTurnSink(ctx, turn, proc, session.route)
	session.route.setSink(sink)
	defer session.route.setSink(nil)
	link := session.route.toolLink()
	link.serve(ctx, turn)
	defer link.serve(ctx, nil)
	if session.lost != nil {
		// Not silent: the person sees that the agent started over with the
		// conversation that Crude gives it.
		turn.Status(fmt.Sprintf("%s could not open its earlier session (%v). Crude started a new session and gave it the whole conversation.", proc.command.displayName(), session.lost))
	}
	if err := r.askForApproval(ctx, proc, session, want.setup.AskMode, turn.Status); err != nil {
		return "", err
	}
	r.applyOptions(ctx, proc, session, a)
	commands := r.followCommands(ctx, session.route, want.address.ID(), workDir(a), turn.Messages, session.from)
	turn.Compactor = r.programCompactor(proc, session.route, a.Provider.AccountID, turn.SessionID, crudeAgent, want.address.ID())
	turn.Compactor.ProviderID, turn.Compactor.ModelID = a.Provider.ID, a.Model
	if a.BindProgramCompactor != nil {
		a.BindProgramCompactor(turn.Compactor)
	}
	if proc.steers {
		turn.InputJoins()
	}
	turn.InputAlone(func(message provider.ChatMessage) bool {
		_, command := commandInput([]provider.ChatMessage{message}, 0, commands())
		return command
	})

	capabilities := proc.init.AgentCapabilities.PromptCapabilities
	var blocks []acp.ContentBlock
	if session.original != nil {
		if err := verifyMissed(turn.Messages, session.from, capabilities); err != nil {
			return "", err
		}
	}
	if command, ok := commandInput(turn.Messages, session.from, commands()); ok {
		blocks = []acp.ContentBlock{acp.TextBlock(command)}
		session.route.deferMessages(slices.DeleteFunc(slices.Clone(turn.Messages[session.from:]), func(message provider.ChatMessage) bool {
			return message.EffectiveOrigin() != provider.OriginRuntimeContext
		}))
	} else {
		blocks = promptBlocks(turn.Messages, session.from, session.fresh, capabilities, promptHistory{
			window: session.route.contextWindow(),
			spill:  func(text string) (string, error) { return r.spillConversation(turn.SessionID, crudeAgent, text) },
		})
		var before []acp.ContentBlock
		if !session.route.isInstructed() {
			preamble := prompt.AgentProgramPreamble(prompt.AgentProgram(turn.SystemPrompt))
			before = append(before, acp.TextBlock(preamble))
			session.route.setInstructed(true)
		}
		for _, message := range session.route.takeDeferred() {
			before = append(before, messageBlocks(message, capabilities)...)
		}
		blocks = append(before, blocks...)
	}
	// Messages that the agent holds after this prompt: everything given now
	// and the turn's own output, which the turn loop records after RunTurn.
	var pending Binding
	if session.original != nil {
		prior := *session.original
		pending = cloneBinding(prior)
		pending.Original.Pending = true
		pending.UpdatedAt = time.Now().UTC()
		if err := r.Bindings.advanceOriginal(turn.SessionID, prior, pending); err != nil {
			return "", err
		}
	}
	var acknowledged bool
	turn.Recorded = func(last string) error {
		binding := Binding{
			Agent: want.address.ID(), Session: string(session.id), Cwd: workDir(a), Synced: last,
			Instructed: session.route.isInstructed(),
		}
		binding.Cost, binding.CostKnown = session.route.costState()
		if session.original != nil {
			if !acknowledged || last == "" {
				return errOriginal
			}
			ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer stop()
			record, err := readOriginal(ctx, *session.original, a.Provider)
			if err != nil {
				return err
			}
			if err = verifyPrefix(record, session.prefix); err != nil {
				return err
			}
			digest, err := recordDigest(record)
			if err != nil {
				return err
			}
			saved := cloneBinding(*session.original)
			saved.Synced = last
			saved.Original.Digest = digest
			saved.Instructed = binding.Instructed
			saved.Cost, saved.CostKnown = binding.Cost, binding.CostKnown
			saved.UpdatedAt = time.Now().UTC()
			return r.Bindings.advanceOriginal(turn.SessionID, pending, saved)
		}
		if err := r.Bindings.Put(turn.SessionID, crudeAgent, binding); err != nil {
			return err
		}
		if session.imported {
			// The main agent's own binding replaces the adopted one.
			return r.Bindings.Delete(turn.SessionID, "", want.address.ID())
		}
		return nil
	}

	result := r.converse(ctx, proc, session, turn, blocks)
	sink.finish()
	if result.cancelled {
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
		if session.route.failed() && !session.fresh && session.original == nil {
			// The agent opened its earlier session and cannot go on with it,
			// for example because the session names a model that is gone. The
			// next attempt starts a new session with the conversation.
			_ = r.Bindings.Delete(turn.SessionID, crudeAgent, want.address.ID())
			proc.client.forget(session.id)
			turn.Status(fmt.Sprintf("%s could not continue its earlier session. Crude starts a new session and gives it the whole conversation.", proc.command.displayName()))
		}
		return "", proc.failure("answer", result.err)
	}
	acknowledged = result.response.StopReason != acp.StopReasonCancelled
	session.route.answered()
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

// answer is the end of one prompt.
type answer struct {
	response acp.PromptResponse
	err      error
	// cancelled is a prompt that the person stopped.
	cancelled bool
}

// converse gives the agent its prompt and the input that arrives while it
// works, and returns when the agent has nothing more to do. An agent that
// takes input during a turn gets it at once. Any other agent is stopped when
// its tool calls ended, so that no work is lost, and gets the input as its
// next prompt.
func (r *Runner) converse(ctx context.Context, proc *process, session openedSession, turn *turnloop.ExternalTurn, blocks []acp.ContentBlock) answer {
	capabilities := proc.init.AgentCapabilities.PromptCapabilities
	link := session.route.toolLink()
	for {
		result, undelivered, redirected := r.prompt(ctx, proc, session.id, turn, blocks)
		if result.cancelled || result.err != nil {
			return result
		}
		if late := link.lateCalls(); late != nil && len(undelivered) == 0 && !redirected && result.response.StopReason == acp.StopReasonEndTurn {
			// A tool of Crude still runs whose result the agent did not wait
			// for. Its result starts the next prompt.
			select {
			case <-late:
			case <-turn.InputWaits():
			case <-ctx.Done():
				return answer{cancelled: true}
			}
		}
		if len(undelivered) == 0 && !redirected {
			// The turn loop gives input that still waits as the next turn,
			// with all that a new turn gets.
			return result
		}
		undelivered = append(undelivered, turn.TakeInput(ctx)...)
		turn.StartPrompt()
		blocks = nil
		for _, message := range undelivered {
			blocks = append(blocks, messageBlocks(message, capabilities)...)
		}
		if len(blocks) == 0 {
			blocks = []acp.ContentBlock{acp.TextBlock("Continue.")}
		}
	}
}

// prompt sends one prompt and follows it to its end. It returns the input
// that the agent did not accept during the prompt, and whether Crude ended the
// prompt to give the agent input that waits.
func (r *Runner) prompt(ctx context.Context, proc *process, id acp.SessionId, turn *turnloop.ExternalTurn, blocks []acp.ContentBlock) (result answer, undelivered []provider.ChatMessage, redirected bool) {
	promptCtx, cancelPrompt := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelPrompt()
	answered := make(chan answer, 1)
	go func() {
		response, err := proc.conn.Prompt(promptCtx, acp.PromptRequest{SessionId: id, Prompt: blocks})
		answered <- answer{response: response, err: err}
	}()
	waits, boundary := turn.InputWaits(), turn.AtBoundary()
	if proc.steers {
		boundary = nil
	} else {
		waits = nil
	}
	for {
		select {
		case result = <-answered:
			result.cancelled = ctx.Err() != nil
			return result, undelivered, redirected
		case <-waits:
			messages := turn.TakeInput(ctx)
			if len(messages) > 0 && !steer(ctx, proc, id, messages) {
				undelivered = append(undelivered, messages...)
			}
		case <-boundary:
			boundary, redirected = nil, true
			_ = proc.conn.Cancel(ctx, acp.CancelNotification{SessionId: id})
		case <-ctx.Done():
			_ = proc.conn.Cancel(context.WithoutCancel(ctx), acp.CancelNotification{SessionId: id})
			timer := time.NewTimer(cancelGrace)
			select {
			case result = <-answered:
			case <-timer.C:
				cancelPrompt()
				result = <-answered
			}
			timer.Stop()
			result.cancelled = true
			return result, undelivered, redirected
		}
	}
}

// steer gives messages to the turn that the agent runs. It reports whether
// the agent took them.
func steer(ctx context.Context, proc *process, id acp.SessionId, messages []provider.ChatMessage) bool {
	var blocks []acp.ContentBlock
	for _, message := range messages {
		blocks = append(blocks, messageBlocks(message, proc.init.AgentCapabilities.PromptCapabilities)...)
	}
	if len(blocks) == 0 {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, steeringTimeout)
	defer cancel()
	raw, err := proc.conn.CallExtension(ctx, steeringMethod, map[string]any{
		"sessionId": id, "prompt": blocks,
		// The input is the next prompt when the turn ended first: Crude then
		// starts that prompt itself and follows it.
		"_meta": map[string]any{"steering": map[string]any{"idleBehavior": "promptRequired"}},
	})
	if err != nil {
		return false
	}
	var reply struct {
		Outcome string `json:"outcome"`
	}
	return json.Unmarshal(raw, &reply) == nil && (reply.Outcome == "injected" || reply.Outcome == "startedNewTurn")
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
