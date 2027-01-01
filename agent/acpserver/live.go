package acpserver

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/internal/retry"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

// live is one Crude session that this connection drives. Fields under
// "replica state" belong to space.mu; sync reads the replica and queues the
// session updates in order.
type live struct {
	srv     *server
	sp      *space
	id      string // Crude session ID, also the ACP session ID
	agentID string // the session's main agent

	// replica state
	text   map[string]string   // emitted text by message ID
	tools  map[string]sentTool // emitted tool rows by message ID
	last   string              // the agent message that the last update belongs to
	echo   map[string]int      // prompt texts whose user row the client already shows
	asks   map[string]context.CancelFunc
	mode   string
	model  string
	usage  acp.SessionUsageUpdate
	turn   *turn
	closed bool
	// stuck is the last incident that the client was told about.
	stuck recovery.Status

	qmu    sync.Mutex
	queue  []func(context.Context)
	signal chan struct{}
	done   chan struct{}
}

// sentTool is what the client knows about a tool row. An agent program can
// tell more about its call while it runs.
type sentTool struct{ status, name, input, args string }

func toolState(m conversation.Message, status string) sentTool {
	return sentTool{status: status, name: m.ToolName, input: m.ToolInput, args: m.ToolArgs}
}

// turn is one prompt that waits for the main agent to finish.
type turn struct {
	target    uint64 // the turn generation that answers the prompt
	cancelled bool
	finished  chan acp.StopReason
	ended     chan struct{} // closes when the session can take another prompt
}

func newLive(srv *server, sp *space, id, agentID string) *live {
	l := &live{srv: srv, sp: sp, id: id, agentID: agentID,
		text: map[string]string{}, tools: map[string]sentTool{}, echo: map[string]int{}, asks: map[string]context.CancelFunc{},
		signal: make(chan struct{}, 1), done: make(chan struct{})}
	go l.send()
	l.offerCommands()
	return l
}

// push queues work for the sender. The sender keeps the order, so a tool
// call is announced before its permission request and every update is sent
// before the prompt answer.
func (l *live) push(fn func(context.Context)) {
	l.qmu.Lock()
	l.queue = append(l.queue, fn)
	l.qmu.Unlock()
	select {
	case l.signal <- struct{}{}:
	default:
	}
}

func (l *live) update(u acp.SessionUpdate) {
	l.push(func(ctx context.Context) {
		_ = l.srv.peer().SessionUpdate(ctx, acp.SessionNotification{SessionId: acp.SessionId(l.id), Update: u})
	})
}

func (l *live) send() {
	for {
		l.qmu.Lock()
		work := l.queue
		l.queue = nil
		l.qmu.Unlock()
		for _, fn := range work {
			fn(l.srv.ctx)
		}
		if len(work) > 0 {
			continue
		}
		select {
		case <-l.signal:
		case <-l.done:
			return
		case <-l.srv.ctx.Done():
			return
		}
	}
}

// stop ends the sender after the queued work. It runs under space.mu.
func (l *live) stop() {
	if l.closed {
		return
	}
	l.closed = true
	for _, cancel := range l.asks {
		cancel()
	}
	l.finish(acp.StopReasonCancelled)
	l.push(func(context.Context) { close(l.done) })
}

// finish answers the waiting prompt once the queued updates are sent.
func (l *live) finish(reason acp.StopReason) {
	t := l.turn
	if t == nil {
		return
	}
	l.turn = nil
	close(t.ended)
	if t.cancelled {
		reason = acp.StopReasonCancelled
	}
	l.push(func(context.Context) { t.finished <- reason })
}

// prime marks the current transcript as known, so that only later changes
// are sent. It runs under space.mu.
func (l *live) prime() {
	node := l.sp.view.AgentMgr.Node(l.agentID)
	if node == nil || node.State == nil || node.State.Messages == nil {
		return
	}
	for _, m := range node.State.Messages.Messages() {
		switch m.Role {
		case conversation.RoleTool:
			l.tools[m.InternalID] = toolState(m, node.State.Messages.SettledToolStatus(m.InternalID))
		default:
			l.text[m.InternalID] = m.Content
		}
	}
	l.mode, l.model = l.currentMode(), l.currentModel()
	l.usage, _ = l.readUsage()
}

// pushOptions sends the models and modes that the client can choose. It runs
// under space.mu.
func (l *live) pushOptions(model, mode string) {
	l.push(func(ctx context.Context) {
		options := l.srv.options(ctx, l.sp, model, mode)
		_ = l.srv.peer().SessionUpdate(ctx, acp.SessionNotification{SessionId: acp.SessionId(l.id), Update: acp.SessionUpdate{ConfigOptionUpdate: &acp.SessionConfigOptionUpdate{ConfigOptions: options}}})
	})
}

// sync sends what changed in the replica since the last call. It runs under
// space.mu.
func (l *live) sync() {
	if l.closed {
		return
	}
	view := l.sp.view
	node := view.AgentMgr.Node(l.agentID)
	if node == nil || node.State == nil {
		return
	}
	state := node.State
	if state.Messages != nil {
		for _, m := range state.Messages.Messages() {
			if m.Role == conversation.RoleTool {
				m.ToolStatus = state.Messages.SettledToolStatus(m.InternalID)
				if !state.Running && !state.Cancelling {
					m.ToolStatus = storedToolStatus(m)
				}
			}
			l.message(m)
		}
	}
	l.prompts(node)
	mode, model := l.currentMode(), l.currentModel()
	if mode != l.mode {
		l.update(acp.SessionUpdate{CurrentModeUpdate: &acp.SessionCurrentModeUpdate{CurrentModeId: acp.SessionModeId(mode)}})
	}
	if mode != l.mode || model != l.model {
		l.mode, l.model = mode, model
		l.pushOptions(model, mode)
	}
	l.syncUsage()
	t := l.turn
	if t == nil || state.Cancelling {
		return
	}
	if !state.Running {
		// The answer to an open question starts the next turn of this prompt.
		if prompt, asks := l.sp.view.PromptFor(l.agentID); asks && prompt.Open {
			return
		}
		if state.TurnIdentity.Generation >= t.target {
			l.finish(acp.StopReasonEndTurn)
		}
		return
	}
	// A run that waits for the person does not go on by itself, and a client
	// has no other sign of it: it gets the reason, and the next prompt goes on.
	// The run can stop before its turn starts, so the incident names the turn.
	incident := state.RecoveryStatus()
	waits := incident.ID != "" && incident.State == recovery.NeedsAttention && incident.Generation >= t.target
	if waits && (incident.ID != l.stuck.ID || incident.Attempt != l.stuck.Attempt || !incident.UpdatedAt.Equal(l.stuck.UpdatedAt)) {
		l.stuck = incident
		if text := strings.TrimSpace(strings.Join([]string{incident.Summary, incident.Detail, incident.Action}, "\n")); text != "" {
			l.update(acp.UpdateAgentMessageText("\n\n" + text))
		}
		l.finish(acp.StopReasonEndTurn)
	}
}

func (l *live) message(m conversation.Message) {
	if m.InternalID == "" || m.PendingSteering {
		return
	}
	last := l.last
	switch m.Role {
	case conversation.RoleAssistant, conversation.RoleThinking, conversation.RoleUser, conversation.RoleError:
		sent, known := l.text[m.InternalID]
		if m.Role == conversation.RoleUser && !known {
			if n := l.echo[m.Content]; n > 0 {
				l.echo[m.Content] = n - 1
				l.last = "" // the client shows the prompt between the two
				l.text[m.InternalID] = m.Content
				return
			}
		}
		if m.Content == sent || !strings.HasPrefix(m.Content, sent) {
			return
		}
		chunk := m.Content[len(sent):]
		l.text[m.InternalID] = m.Content
		l.last = ""
		switch m.Role {
		case conversation.RoleThinking:
			l.update(acp.UpdateAgentThoughtText(chunk))
		case conversation.RoleUser:
			l.update(acp.UpdateUserMessageText(chunk))
		case conversation.RoleError:
			if sent == "" {
				chunk = "\n\n" + chunk
			}
			l.update(acp.UpdateAgentMessageText(chunk))
		default:
			// A client joins the chunks of two messages in a row.
			if l.last = m.InternalID; last != "" && last != l.last {
				chunk = "\n\n" + chunk
			}
			l.update(acp.UpdateAgentMessageText(chunk))
		}
	case conversation.RoleTool:
		if m.ToolName == "" {
			return
		}
		sent, known := l.tools[m.InternalID]
		now := toolState(m, m.ToolStatus)
		if known && sent == now {
			return
		}
		l.tools[m.InternalID], l.last = now, ""
		status := toolStatus(m.ToolStatus)
		id := acp.ToolCallId(m.InternalID)
		if !known {
			opts := []acp.ToolCallStartOpt{acp.WithStartKind(toolKind(m.ToolName)), acp.WithStartStatus(status), acp.WithStartName(m.ToolName)}
			if locations := toolLocations(l.sp.root, m); locations != nil {
				opts = append(opts, acp.WithStartLocations(locations))
			}
			if m.ToolInput != "" {
				opts = append(opts, acp.WithStartRawInput(rawInput(m.ToolInput)))
			}
			if status == acp.ToolCallStatusCompleted || status == acp.ToolCallStatusFailed {
				opts = append(opts, acp.WithStartContent(toolOutput(m)))
			}
			l.update(acp.StartToolCall(id, toolTitle(m), opts...))
			return
		}
		opts := []acp.ToolCallUpdateOpt{acp.WithUpdateStatus(status), acp.WithUpdateTitle(toolTitle(m))}
		if now.name != sent.name || now.input != sent.input || now.args != sent.args {
			opts = append(opts, acp.WithUpdateKind(toolKind(m.ToolName)), acp.WithUpdateName(m.ToolName))
			if locations := toolLocations(l.sp.root, m); locations != nil {
				opts = append(opts, acp.WithUpdateLocations(locations))
			}
			if m.ToolInput != "" {
				opts = append(opts, acp.WithUpdateRawInput(rawInput(m.ToolInput)))
			}
		}
		if status == acp.ToolCallStatusCompleted || status == acp.ToolCallStatusFailed {
			if content := toolOutput(m); content != nil {
				opts = append(opts, acp.WithUpdateContent(content))
			}
		}
		l.update(acp.UpdateToolCall(id, opts...))
	}
}

// rawInput keeps structured tool input as JSON and plain input as a string.
func rawInput(input string) any {
	if json.Valid([]byte(input)) {
		return json.RawMessage(input)
	}
	return input
}

// prompts asks the client for each decision that an agent of this session
// waits for, and withdraws a question that Crude answered by itself.
func (l *live) prompts(root *agentstate.Node) {
	pending := map[string]bool{}
	var walk func(*agentstate.Node)
	walk = func(n *agentstate.Node) {
		if prompt, ok := l.sp.view.PromptFor(n.ID); ok && prompt.BlockID != "" {
			pending[prompt.BlockID] = true
			if _, asked := l.asks[prompt.BlockID]; !asked {
				ctx, cancel := context.WithCancel(l.srv.ctx)
				l.asks[prompt.BlockID] = cancel
				agentID, tool := n.ID, l.pendingTool(n)
				l.push(func(context.Context) { go l.ask(ctx, agentID, prompt, tool) })
			}
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(root)
	for id, cancel := range l.asks {
		if !pending[id] {
			cancel()
			delete(l.asks, id)
		}
	}
}

// pendingTool returns the tool row that waits for a decision, if the agent
// is the main agent and its row was announced.
func (l *live) pendingTool(n *agentstate.Node) string {
	if n.ID != l.agentID || n.State == nil || n.State.Messages == nil {
		return ""
	}
	messages := n.State.Messages.Messages()
	for _, m := range slices.Backward(messages) {

		if m.Role != conversation.RoleTool {
			continue
		}
		switch toolStatus(n.State.Messages.SettledToolStatus(m.InternalID)) {
		case acp.ToolCallStatusPending, acp.ToolCallStatusInProgress:
			if _, announced := l.tools[m.InternalID]; announced {
				return m.InternalID
			}
		}
		return ""
	}
	return ""
}

func (l *live) currentMode() string {
	switch {
	case l.sp.view.PlanModeForAgent(l.agentID):
		return modePlan
	case l.sp.view.YoloForAgent(l.agentID):
		return modeAuto
	}
	return modeAsk
}

// readUsage returns the session's context use and cost, if Crude knows it.
func (l *live) readUsage() (acp.SessionUsageUpdate, bool) {
	summary, ok := l.sp.view.UsageSummary(l.agentID, statuscenter.UsageSession)
	if !ok || !summary.ContextLimit.Known {
		return acp.SessionUsageUpdate{}, false
	}
	next := acp.SessionUsageUpdate{Size: uint64(max(summary.ContextLimit.Value, 0)), Used: uint64(max(summary.ContextUsed.Value, 0))}
	if summary.Cost.Known {
		next.Cost = &acp.Cost{Amount: summary.Cost.USD, Currency: "USD"}
	}
	return next, true
}

func (l *live) syncUsage() {
	next, ok := l.readUsage()
	if !ok {
		return
	}
	if next.Size == l.usage.Size && next.Used == l.usage.Used && costEqual(next.Cost, l.usage.Cost) {
		return
	}
	l.usage = next
	l.update(acp.SessionUpdate{UsageUpdate: &next})
}

func costEqual(a, b *acp.Cost) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Amount == b.Amount && a.Currency == b.Currency
}

// busyWait is how long a prompt waits for the turn before it to end.
const busyWait = 10 * time.Second

// prompt sends one prompt and returns the turn that answers it. A new prompt
// replaces the one that runs: the connection cancelled that one when the new
// prompt arrived, so the new one starts when it stopped.
func (l *live) prompt(ctx context.Context, input promptInput) (*turn, error) {
	deadline := time.Now().Add(busyWait)
	for {
		l.sp.mu.Lock()
		before := l.turn
		if before == nil {
			t, err := l.submit(ctx, input)
			l.sp.mu.Unlock()
			if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok && fault.Code == coreprotocol.InputBusy && time.Now().Before(deadline) {
				// The turn before this prompt still ends in Crude.
				if err := retry.Wait(ctx, 50*time.Millisecond); err != nil {
					return nil, err
				}
				continue
			}
			return t, err
		}
		l.sp.mu.Unlock()
		select {
		case <-before.ended:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-l.srv.ctx.Done():
			return nil, l.srv.ctx.Err()
		}
	}
}

// submit sends one input and returns the turn that answers it: the turn that
// runs when it takes the input, else a new one. It runs under space.mu.
func (l *live) submit(ctx context.Context, input promptInput) (*turn, error) {
	text := input.text
	node := l.sp.view.AgentMgr.Node(l.agentID)
	if node == nil || node.State == nil {
		return nil, acp.NewInternalError(map[string]string{"error": "The session is not open in Crude."})
	}
	generation := node.State.TurnIdentity.Generation
	l.srv.revision++
	var result coreprotocol.InputResult
	l.echo[text]++
	if err := l.sp.call(ctx, coreprotocol.SubmitInput, &coreprotocol.InputRequest{AgentID: l.agentID, Text: text, ReferenceIDs: input.ids, AttachmentSpans: input.spans, DraftRevision: l.srv.revision}, &result); err != nil {
		l.echo[text]--
		return nil, err
	}
	if result.Error != nil || result.Status == "rejected" {
		l.echo[text]--
		message := "Crude did not accept the prompt."
		if result.Error != nil {
			message = result.Error.Error()
		}
		return nil, acp.NewInternalError(map[string]string{"error": message})
	}
	target := generation + 1
	switch {
	case result.Receipt.TurnGeneration > 0:
		// The core names the turn. The view here can be behind it, for example
		// when a subagent's report just started a turn.
		target = result.Receipt.TurnGeneration
	case result.Status == session.InputAdmissionSteered:
		target = generation
	}
	if l.turn == nil {
		l.turn = &turn{finished: make(chan acp.StopReason, 1), ended: make(chan struct{})}
	}
	l.turn.target = target
	return l.turn, nil
}
