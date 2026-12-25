package mcphost

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/agent/mcptools"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/turnloop"
)

// timing of a driven agent. A client is present while it holds an open MCP
// session, and for presenceWindow after its last request when it uses MCP
// without sessions. The agent's turn runs while the client is present and
// ends when it leaves.
type timing struct {
	presenceWindow time.Duration
	// detachGrace keeps the turn after the last session of a client
	// closed, so that a client that reconnects at once keeps its turn.
	detachGrace time.Duration
	// connectWait is how long a turn waits for a client that never
	// connected, for example when the person chose it as the model first.
	connectWait time.Duration
	// startWait is how long a started turn may take to begin.
	startWait time.Duration
	// presenceCheck is how often a turn checks that its client is still
	// present.
	presenceCheck time.Duration
	// toolsWait is how long a tool listing waits for the agent's first
	// turn, when the account has never seen its tools.
	toolsWait time.Duration
	// answerWait is how long a call may run before a client that asks for no
	// progress gets the answer that it still runs. Most apps end a request
	// that says nothing for a minute, and then show an error.
	answerWait time.Duration
	// limitFloor is the shortest wait that can be the client's own limit.
	// A request that ends sooner was stopped by the person.
	limitFloor time.Duration
	// batchWait is how far apart the calls of one batch can arrive. The same
	// call after that is the app asking again, not a second call.
	batchWait time.Duration
	// wrongKeyWait slows down guesses of an access key.
	wrongKeyWait time.Duration
}

var defaultTiming = timing{
	presenceWindow: 10 * time.Minute,
	detachGrace:    30 * time.Second,
	connectWait:    5 * time.Minute,
	startWait:      90 * time.Second,
	presenceCheck:  10 * time.Second,
	toolsWait:      30 * time.Second,
	answerWait:     50 * time.Second,
	limitFloor:     20 * time.Second,
	batchWait:      2 * time.Second,
	wrongKeyWait:   time.Second,
}

// binding is the Crude session that a client drives, and its main agent.
type binding struct {
	session, agent, folder string
}

// drivenTurn is the agent's turn that runs the calls of a client.
type drivenTurn struct {
	*turnloop.ExternalTurn
	ctx context.Context
}

func (t *drivenTurn) offers(tool string) bool {
	return slices.ContainsFunc(t.Tools(), func(def provider.ToolDef) bool { return def.Function.Name == tool })
}

// call is one tool call of a client. It belongs to the agent's turn, not to
// the request: a request that ends early does not stop the work.
type call struct {
	seq  uint64
	name string
	// key is the same for a call that the client sends again.
	key    string
	began  time.Time
	turn   *drivenTurn
	cancel context.CancelFunc
	done   chan struct{} // closes when content and failed are set

	content []mcp.Content
	failed  bool

	// waits reports that a request of the client waits for the result, and
	// waiter counts the requests that did: only the last one counts.
	waits  bool
	waiter int
	// asks are the decisions that the person in the app may answer while
	// this call waits.
	asks chan *ask
	// forms counts the forms that the app shows for this call.
	forms int
}

func (c *call) finished() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// client is one MCP client of an account, named by the client's own name.
// Its name is the account's model: the person chooses it as the model of a
// session like any other model. All MCP sessions of one client drive the
// same Crude session.
type client struct {
	acct  *account
	model string

	mu        sync.Mutex
	label     string
	signal    chan struct{}
	sessions  map[*mcp.ServerSession]struct{}
	lastSeen  time.Time
	graceTill time.Time
	requests  uint64 // the requests that the client sent
	bound     binding
	markers   map[string]int
	asks      map[string]*ask // by block ID

	// turn is the agent's turn that takes the calls of the client. ready
	// closes when a turn began or its start failed; failure is why.
	turn      *drivenTurn
	released  bool // the core stops, so the turn ends when nothing runs
	ready     chan struct{}
	starting  bool
	startedAt time.Time
	failure   string

	// calls run, or ended with nobody there to take the result.
	calls map[*call]struct{}
	seq   uint64
	// notes go to the client with the next result.
	notes []mcp.Content
	// synced is the last message of the session that the client knows.
	synced string

	// limit is how long the client waits for an answer before it gives up,
	// as far as Crude saw, and lastLimit is the wait that ended last.
	limit, lastLimit time.Duration
}

func newClient(acct *account, model, label string) *client {
	c := &client{
		acct: acct, model: model, label: label,
		signal:   make(chan struct{}, 1),
		sessions: map[*mcp.ServerSession]struct{}{},
		markers:  map[string]int{},
		asks:     map[string]*ask{},
		ready:    make(chan struct{}),
		calls:    map[*call]struct{}{},
	}
	c.limit = acct.h.store.account(acct.id).Clients[model].AnswerLimit
	return c
}

func (c *client) notify() {
	select {
	case c.signal <- struct{}{}:
	default:
	}
}

func (c *client) presentLocked(now time.Time) bool {
	return len(c.sessions) > 0 || now.Before(c.lastSeen.Add(c.acct.h.timing.presenceWindow)) || now.Before(c.graceTill)
}

// busy reports whether the client holds the core link open.
func (c *client) busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turn != nil || c.starting || c.presentLocked(time.Now())
}

// release ends the turn of the client when none of its calls run. It reports
// whether it ended a turn, and whether the client still works.
func (c *client) release() (ended, works bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turn == nil {
		return false, c.starting
	}
	if c.runningLocked(c.turn) {
		return false, true
	}
	c.released = true
	c.notify()
	return true, false
}

func (c *client) touch(label string) {
	c.mu.Lock()
	c.lastSeen, c.graceTill = time.Now(), time.Time{}
	c.requests++
	if label != "" {
		c.label = label
	}
	c.mu.Unlock()
}

// attach records an open MCP session of the client.
func (c *client) attach(ss *mcp.ServerSession, label string) {
	c.touch(label)
	c.mu.Lock()
	c.sessions[ss] = struct{}{}
	c.mu.Unlock()
	go func() {
		_ = ss.Wait()
		c.detach(ss)
	}()
}

func (c *client) detach(ss *mcp.ServerSession) {
	c.mu.Lock()
	delete(c.sessions, ss)
	if len(c.sessions) == 0 {
		// The client left: the turn ends after a short grace, unless it
		// comes back.
		c.lastSeen = time.Now().Add(c.acct.h.timing.detachGrace - c.acct.h.timing.presenceWindow)
	}
	c.mu.Unlock()
	c.notify()
}

// marker is the input text that starts a turn for the client. The host
// leaves it out of what it sends to the client.
func (c *client) markerLocked(reason string) string {
	label := c.label
	if label == "" {
		label = c.model
	}
	text := label + " connected over MCP."
	if reason == reasonContinued {
		text = label + " continued over MCP."
	}
	c.markers[text]++
	return text
}

const (
	reasonConnected = "connected"
	reasonContinued = "continued"
)

// connect starts the agent's turn when a client opens a session, so that
// its tools are known and the agent shows as working for it.
func (c *client) connect() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.startLocked(reasonConnected)
}

// startLocked starts the agent's turn when none runs or starts.
func (c *client) startLocked(reason string) {
	if c.turn != nil || c.starting {
		return
	}
	c.starting, c.startedAt, c.failure = true, time.Now(), ""
	select {
	case <-c.ready:
		c.ready = make(chan struct{})
	default:
	}
	go c.start(reason)
}

// start wakes the bound agent, or opens or starts a session for the client,
// with a marker input.
func (c *client) start(reason string) {
	h := c.acct.h
	ctx, cancel := context.WithTimeout(h.ctx, 60*time.Second)
	defer cancel()
	c.mu.Lock()
	text := c.markerLocked(reason)
	bound := c.bound
	c.mu.Unlock()
	err := c.wakeOrOpen(ctx, bound, text)
	if err == nil {
		time.AfterFunc(h.timing.startWait, c.startTimedOut)
		return
	}
	h.warn("start_failed", "account", c.acct.id, "client", c.model, "error", err.Error())
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.markers[text]--; c.markers[text] <= 0 {
		delete(c.markers, text)
	}
	c.settleStartLocked("Crude could not start the agent for this client: " + err.Error())
}

func (c *client) startTimedOut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.starting && time.Since(c.startedAt) >= c.acct.h.timing.startWait {
		c.settleStartLocked("The Crude agent did not start. Open it in Crude to see why.")
	}
}

// settleStartLocked ends a start: failure is empty when the turn runs.
func (c *client) settleStartLocked(failure string) {
	c.starting, c.failure = false, failure
	select {
	case <-c.ready:
	default:
		close(c.ready)
	}
}

func (c *client) wakeOrOpen(ctx context.Context, bound binding, text string) error {
	acct := c.acct
	saved := acct.h.store.account(acct.id).Clients[c.model]
	if bound.session == "" && saved.Session != "" {
		bound = binding{session: saved.Session, folder: saved.Folder}
	}
	if bound.session != "" {
		err := turnloop.WakeSession(ctx, bound.session, acct.id, c.model, text)
		if errors.Is(err, turnloop.ErrSessionClosed) {
			// The session is saved but not open: open it in the core,
			// as a shell does, then start its turn.
			folder := bound.folder
			if folder == "" {
				folder = acct.folder()
			}
			if _, _, openErr := acct.h.link.start(ctx, folder, acct.id, c.model, bound.session); openErr == nil {
				err = turnloop.WakeSession(ctx, bound.session, acct.id, c.model, text)
			} else {
				err = openErr
			}
		}
		if err == nil {
			return nil
		}
		if !errors.Is(err, turnloop.ErrNotDriven) && !errors.Is(err, turnloop.ErrSessionClosed) && !errors.Is(err, errSessionMissing) {
			return err
		}
		// The session moved to another model or is gone: the client gets
		// a new session, and the old one keeps its model.
	}
	folder := acct.folder()
	session, agent, err := acct.h.link.start(ctx, folder, acct.id, c.model, "")
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.bound = binding{session: session, agent: agent, folder: folder}
	c.mu.Unlock()
	acct.saveBinding(c.model, session, folder)
	return turnloop.WakeSession(ctx, session, acct.id, c.model, text)
}

// run is one turn of the bound agent. It runs the calls of the client until the
// client leaves, the person stops the agent or chooses another model for it.
func (c *client) run(ctx context.Context, turn *turnloop.ExternalTurn) (turnloop.ExternalStop, error) {
	h := c.acct.h
	agent := turn.Agent
	c.acct.setTools(mcptools.Tools(turn.Tools(), turn.ToolMetadata))
	c.acct.setEnvironment(prompt.Environment(turn.SystemPrompt))
	current := &drivenTurn{ExternalTurn: turn, ctx: ctx}
	now := time.Now()
	c.mu.Lock()
	next := binding{session: turn.SessionID, agent: string(agent.AgentID), folder: c.bound.folder}
	rebound := c.bound.session != next.session
	if rebound {
		next.folder = agent.WorkDir
	}
	c.bound = next
	c.noteLocked(c.unknownLocked(turn.Messages))
	// The person may choose the app, or write to its agent, while the app
	// is away: the turn waits a while for it to connect.
	absent, requests := !c.presentLocked(now), c.requests
	if absent {
		c.graceTill = now.Add(h.timing.connectWait)
	}
	c.turn, c.released = current, false
	c.settleStartLocked("")
	c.mu.Unlock()
	if rebound {
		c.acct.saveBinding(c.model, next.session, next.folder)
		if next.folder != "" {
			// Read the session's workspace, so that its decisions can go
			// to the person in the app too.
			go func() {
				ctx, cancel := context.WithTimeout(h.ctx, 30*time.Second)
				defer cancel()
				_, _, _ = h.link.attach(ctx, next.folder)
			}()
		}
	}
	turn.Recorded = func(last string) error {
		c.mu.Lock()
		c.synced = last
		c.mu.Unlock()
		return nil
	}
	rerouted := turn.RouteChanged()
	moved := false
	ticker := time.NewTicker(h.timing.presenceCheck)
	defer ticker.Stop()
	// end stops the turn from taking calls, unless one runs.
	end := func(when func() bool) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.runningLocked(current) || !when() {
			return false
		}
		c.turn = nil
		return true
	}
	for {
		if end(func() bool { return moved }) {
			turn.Text("", c.name()+" stopped driving this agent, because you chose another model.")
			return turnloop.ExternalEndTurn, nil
		}
		if end(func() bool { return c.released }) {
			turn.Text("", "Crude stops or restarts. "+c.name()+" continues when it calls a tool again.")
			return turnloop.ExternalEndTurn, nil
		}
		if end(func() bool { return !c.presentLocked(time.Now()) }) {
			text := c.name() + " disconnected."
			if absent && !c.askedSince(requests) {
				text = c.name() + " is not connected. Open Crude's MCP address in it to let it drive this agent."
			}
			turn.Text("", text)
			return turnloop.ExternalEndTurn, nil
		}
		select {
		case <-c.signal:
		case <-ticker.C:
		case <-rerouted:
			moved, rerouted = true, nil
		case <-c.acct.closed:
			c.drop(current)
			turn.Text("", "The MCP client account changed in Settings, so "+c.name()+" stopped driving this agent.")
			return turnloop.ExternalEndTurn, nil
		case <-ctx.Done():
			c.drop(current)
			return turnloop.ExternalCancelled, nil
		}
	}
}

func (c *client) name() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.labelLocked()
}

func (c *client) askedSince(requests uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests != requests
}

// drop ends the turn for the client and the calls that run in it.
func (c *client) drop(turn *drivenTurn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turn == turn {
		c.turn = nil
	}
	for running := range c.calls {
		if running.turn == turn {
			running.cancel()
		}
	}
}

func (c *client) runningLocked(turn *drivenTurn) bool {
	for running := range c.calls {
		if running.turn == turn && !running.finished() {
			return true
		}
	}
	return false
}

func (c *client) labelLocked() string {
	if c.label != "" {
		return c.label
	}
	return c.model
}

// unknownLocked returns the messages at the end of the context that the client
// did not get: what the person and Crude wrote since its last turn.
func (c *client) unknownLocked(messages []provider.ChatMessage) []provider.ChatMessage {
	from := -1
	for i, message := range messages {
		if c.synced != "" && message.InternalID == c.synced {
			from = i + 1
		}
	}
	if from < 0 {
		from = 0
		for i, message := range slices.Backward(messages) {
			if message.Role == "assistant" {
				from = i + 1
				break
			}
		}
	}
	return messages[from:]
}

// noteLocked keeps messages for the client's next result.
func (c *client) noteLocked(messages []provider.ChatMessage) {
	for _, message := range messages {
		if message.Role != "user" {
			continue
		}
		text := strings.TrimSpace(message.ContentString())
		if c.markers[text] > 0 {
			if c.markers[text]--; c.markers[text] == 0 {
				delete(c.markers, text)
			}
			continue
		}
		c.notes = append(c.notes, messageContent(message)...)
	}
}

// messageContent is a message of the person or of Crude, for the client.
func messageContent(message provider.ChatMessage) []mcp.Content {
	if prompt.IsEmptyTurnContext(message.ContentString()) {
		return nil
	}
	content := partsContent(message)
	if message.EffectiveOrigin() == provider.OriginHuman && len(content) > 0 {
		if first, ok := content[0].(*mcp.TextContent); ok {
			content[0] = &mcp.TextContent{Text: prompt.UserMessageFromCrude + first.Text}
		} else {
			content = append([]mcp.Content{&mcp.TextContent{Text: prompt.UserMessageFromCrude}}, content...)
		}
	}
	return content
}

func partsContent(message provider.ChatMessage) []mcp.Content {
	if parts := message.Content.Parts(); len(parts) > 0 {
		return mcptools.Content(parts)
	}
	if text := strings.TrimSpace(message.ContentString()); text != "" {
		return []mcp.Content{&mcp.TextContent{Text: text}}
	}
	return nil
}

// errClientGone is the end of a call whose client closed the request.
var errClientGone = errors.New("the client closed the request")

// serve runs one tool call of the client in the agent's turn and waits for the
// result, exactly as for a model's tool call: it asks for approval where Crude
// asks, and it shows in the transcript.
func (c *client) serve(ctx context.Context, request *mcp.CallToolRequest, arguments string) (*mcp.CallToolResult, error) {
	started := time.Now()
	name := request.Params.Name
	c.touch("")
	progress := mcptools.NewProgress(request)
	defer progress.Stop()
	gone := c.acct.requests.Gone(request)
	limit := c.answerLimit(progress.Wanted())
	var expired <-chan time.Time
	var timer *time.Timer
	if limit > 0 {
		timer = time.NewTimer(limit)
		defer timer.Stop()
		expired = timer.C
	}
	next, waiter := c.adopt(callKey(name, arguments))
	for next == nil {
		c.mu.Lock()
		if turn := c.turn; turn != nil {
			if !turn.offers(name) {
				c.mu.Unlock()
				return mcptools.Error("This Crude agent has no tool named " + name + " now. List the tools again."), nil
			}
			next, waiter = c.beginLocked(turn, name, arguments), 1
			c.mu.Unlock()
			break
		}
		if c.failure != "" {
			text := c.failure
			c.failure = ""
			c.mu.Unlock()
			return mcptools.Error(text), nil
		}
		c.startLocked(reasonContinued)
		ready := c.ready
		c.mu.Unlock()
		select {
		case <-ready:
		case <-progress.Due():
			progress.Report(ctx)
		case <-expired:
			return mcptools.Error(prompt.AgentStillStarts), nil
		case <-c.acct.closed:
			return mcptools.Error(accountChanged), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-gone:
			return nil, errClientGone
		}
	}
	for {
		select {
		case <-next.done:
			select {
			case <-gone:
				// The app closed the request just before the result came.
				c.leave(next, waiter, time.Since(started))
				return nil, errClientGone
			default:
			}
			return c.answer(ctx, next, waiter), nil
		case pending := <-next.asks:
			go c.acct.elicit(ctx, request.Session, next, pending)
		case <-progress.Due():
			progress.Report(ctx)
		case <-expired:
			if c.showsForm(next) {
				// The person reads a form of this call in the app.
				timer.Reset(limit)
				continue
			}
			return c.postpone(ctx, next, waiter), nil
		case <-c.acct.closed:
			return mcptools.Error(accountChanged), nil
		case <-ctx.Done():
			c.leave(next, waiter, time.Since(started))
			return nil, ctx.Err()
		case <-gone:
			c.leave(next, waiter, time.Since(started))
			return nil, errClientGone
		}
	}
}

const (
	accountChanged = "The MCP client account changed in Crude. Connect again."
	agentStopped   = "The person stopped this agent in Crude."
	// keptResults is the number of results that wait for a client that did
	// not take them. All results are in the session's transcript.
	keptResults = 32
)

func callKey(name, arguments string) string {
	var value any
	if json.Unmarshal([]byte(arguments), &value) == nil {
		if plain, err := json.Marshal(value); err == nil {
			arguments = string(plain)
		}
	}
	return name + "\x00" + arguments
}

// adopt returns the call that the client sends again: one with the same tool
// and arguments whose result the client did not get. It runs once. A tunnel
// does not always tell that the app closed its request, so a call whose request
// looks open counts too, unless both can belong to one batch.
func (c *client) adopt(key string) (*call, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var found *call
	for candidate := range c.calls {
		again := !candidate.waits || time.Since(candidate.began) > c.acct.h.timing.batchWait
		if candidate.key == key && again && (found == nil || candidate.seq < found.seq) {
			found = candidate
		}
	}
	if found == nil {
		return nil, 0
	}
	c.releaseAsksLocked(found)
	found.waits = true
	found.waiter++
	c.offerLocked()
	return found, found.waiter
}

// beginLocked starts a new call in the agent's turn.
func (c *client) beginLocked(turn *drivenTurn, name, arguments string) *call {
	for idle := range c.calls {
		// The client goes on with other work, so it no longer waits.
		if !idle.waits && turnloop.OnlyWaits(idle.name) {
			idle.cancel()
			delete(c.calls, idle)
		}
	}
	c.seq++
	ctx, cancel := context.WithCancel(turn.ctx)
	next := &call{seq: c.seq, name: name, key: callKey(name, arguments), began: time.Now(), turn: turn, cancel: cancel, done: make(chan struct{}), waits: true, waiter: 1, asks: make(chan *ask, 4)}
	c.calls[next] = struct{}{}
	go func() {
		defer cancel()
		reply := turn.CallTool(ctx, nil, name, arguments)
		if turn.RefreshTools() {
			c.acct.setTools(mcptools.Tools(turn.Tools(), turn.ToolMetadata))
		}
		next.content, next.failed = mcptools.Content(reply.Parts), reply.Failed
		if turn.ctx.Err() != nil {
			next.content, next.failed = []mcp.Content{&mcp.TextContent{Text: agentStopped}}, true
		}
		if len(next.content) == 0 {
			next.content = []mcp.Content{&mcp.TextContent{Text: "Done."}}
		}
		close(next.done)
		c.trim()
		c.notify()
	}()
	c.offerLocked()
	return next
}

// trim forgets the oldest results that no client took.
func (c *client) trim() {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := c.untakenLocked()
	for _, old := range kept[:max(0, len(kept)-keptResults)] {
		delete(c.calls, old)
	}
}

// untakenLocked returns the calls that ended with nobody there, oldest first.
func (c *client) untakenLocked() []*call {
	var out []*call
	for candidate := range c.calls {
		if !candidate.waits && candidate.finished() {
			out = append(out, candidate)
		}
	}
	slices.SortFunc(out, func(a, b *call) int { return int(a.seq) - int(b.seq) })
	return out
}

// answer gives the client the result of a call, with what else waits for it.
func (c *client) answer(ctx context.Context, next *call, waiter int) *mcp.CallToolResult {
	c.mu.Lock()
	last := next.waiter == waiter
	if last {
		delete(c.calls, next)
	}
	c.mu.Unlock()
	if !last {
		// The app asked again, so nobody reads this answer. What else waits
		// for the app goes with the other one.
		return &mcp.CallToolResult{Content: next.content, IsError: next.failed}
	}
	return &mcp.CallToolResult{Content: append(slices.Clone(next.content), c.news(ctx)...), IsError: next.failed}
}

// postpone answers a call that runs longer than the client waits.
func (c *client) postpone(ctx context.Context, next *call, waiter int) *mcp.CallToolResult {
	c.mu.Lock()
	if next.waiter != waiter {
		c.mu.Unlock()
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: prompt.ToolStillRuns(next.name, "")}}}
	}
	next.waits = false
	c.releaseAsksLocked(next)
	decision := ""
	for _, pending := range c.asks {
		if pending.prompt.Tool == next.name || decision == "" {
			decision = decisionTitle(pending.prompt)
		}
	}
	c.mu.Unlock()
	text := &mcp.TextContent{Text: prompt.ToolStillRuns(next.name, decision)}
	return &mcp.CallToolResult{Content: append([]mcp.Content{text}, c.news(ctx)...)}
}

// news is what the client gets with an answer: messages of the person and of
// Crude, and the results of calls that it stopped waiting for.
func (c *client) news(ctx context.Context) []mcp.Content {
	c.mu.Lock()
	turn := c.turn
	out := c.notes
	c.notes = nil
	for _, late := range c.untakenLocked() {
		delete(c.calls, late)
		var text []string
		var other []mcp.Content
		for _, content := range late.content {
			if plain, ok := content.(*mcp.TextContent); ok {
				text = append(text, plain.Text)
			} else {
				other = append(other, content)
			}
		}
		out = append(out, &mcp.TextContent{Text: prompt.LateToolResult(late.name, strings.Join(text, "\n"), late.failed)})
		out = append(out, other...)
	}
	c.mu.Unlock()
	if turn != nil {
		for _, message := range append(turn.TakeNotices(), turn.TakeInput(ctx)...) {
			out = append(out, messageContent(message)...)
		}
	}
	return out
}

// leave records that the client closed the request of a call. The call runs to
// its end, and the client gets the result with a later answer. A tool that
// only waits ends at once.
func (c *client) leave(gone *call, waiter int, waited time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gone.waiter != waiter {
		return
	}
	gone.waits = false
	c.releaseAsksLocked(gone)
	if turnloop.OnlyWaits(gone.name) {
		gone.cancel()
		delete(c.calls, gone)
	}
	c.learnLimitLocked(waited)
}

// learnLimitLocked learns how long the client waits for an answer. Two
// requests in a row that ended after the same time show a limit of the client;
// a person who stops a request does not repeat its time.
func (c *client) learnLimitLocked(waited time.Duration) {
	if waited < c.acct.h.timing.limitFloor {
		return
	}
	earlier := c.lastLimit
	c.lastLimit = waited
	if earlier == 0 || (waited-earlier).Abs() > waited/20 {
		return
	}
	c.limit = min(waited, earlier) * 4 / 5
	limit := c.limit
	model := c.model
	c.acct.h.info("answer_limit", "client", model, "limit", limit.String())
	go c.acct.saveLimit(model, limit)
}

// answerLimit is how long a call may take to answer, or 0 for no limit.
func (c *client) answerLimit(progress bool) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if progress {
		// The client hears that the tool still runs, and most clients then
		// wait on. Only a limit that it showed counts.
		return c.limit
	}
	if c.limit > 0 {
		return min(c.limit, c.acct.h.timing.answerWait)
	}
	return c.acct.h.timing.answerWait
}

func (c *client) showsForm(shown *call) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return shown.forms > 0
}

func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + " …"
}
