package mcphost

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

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
	// connectWait is how long a step waits for a client that never
	// connected, for example when the person chose it as the model first.
	connectWait time.Duration
	// pickupWait is how long a tool call waits for a step before the host
	// starts the agent's turn again.
	pickupWait time.Duration
	// startWait is how long a started turn may take to give its first step.
	startWait time.Duration
	// gatherWait collects the calls that a client sends together, so that
	// they run as one batch, as parallel tool calls of a model do.
	gatherWait time.Duration
	// presenceCheck is how often a waiting step checks that its client is
	// still present.
	presenceCheck time.Duration
	// toolsWait is how long a tool listing waits for the agent's first
	// step, when the account has never seen its tools.
	toolsWait time.Duration
}

var defaultTiming = timing{
	presenceWindow: 10 * time.Minute,
	detachGrace:    30 * time.Second,
	connectWait:    5 * time.Minute,
	pickupWait:     2 * time.Minute,
	startWait:      90 * time.Second,
	gatherWait:     20 * time.Millisecond,
	presenceCheck:  10 * time.Second,
	toolsWait:      30 * time.Second,
}

// noteLimit bounds one message of the person or of Crude that goes to the
// client with a tool result.
const noteLimit = 8000

// call is one tool call of a client.
type call struct {
	id   string
	name string
	args string
	done chan callResult
	// asks are the decisions that the person in the app may answer while
	// this call waits.
	asks chan *ask
}

type callResult struct {
	content []mcp.Content
	failed  bool
}

func textResult(text string, failed bool) callResult {
	return callResult{content: []mcp.Content{&mcp.TextContent{Text: text}}, failed: failed}
}

// binding is the Crude session that a client drives, and its main agent.
type binding struct {
	session, agent, folder string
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
	queue     []*call
	pending   map[string]*call
	turn      bool // the bound agent runs a turn for this client
	waiting   bool // a step waits for calls
	starting  bool
	startedAt time.Time
	bound     binding
	notes     []string
	markers   map[string]int
	asks      map[string]*ask // by block ID
	seq       uint64
}

func newClient(acct *account, model, label string) *client {
	return &client{
		acct: acct, model: model, label: label,
		signal:   make(chan struct{}, 1),
		sessions: map[*mcp.ServerSession]struct{}{},
		pending:  map[string]*call{},
		markers:  map[string]int{},
		asks:     map[string]*ask{},
	}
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
	return c.turn || c.starting || len(c.queue) > 0 || c.presentLocked(time.Now())
}

func (c *client) touch(label string) {
	c.mu.Lock()
	c.lastSeen, c.graceTill = time.Now(), time.Time{}
	if label != "" {
		c.label = label
	}
	c.mu.Unlock()
}

// attach records an open MCP session of the client.
func (c *client) attach(ss *mcp.ServerSession, label string) {
	c.mu.Lock()
	c.sessions[ss] = struct{}{}
	c.lastSeen, c.graceTill = time.Now(), time.Time{}
	if label != "" {
		c.label = label
	}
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
	start := !c.turn && !c.starting
	if start {
		c.starting, c.startedAt = true, time.Now()
	}
	c.mu.Unlock()
	if start {
		go c.start(reasonConnected)
	}
}

// enqueue adds a tool call. It starts the agent's turn when none runs.
func (c *client) enqueue(next *call) {
	c.mu.Lock()
	c.lastSeen, c.graceTill = time.Now(), time.Time{}
	c.queue = append(c.queue, next)
	start := !c.turn && !c.starting
	if start {
		c.starting, c.startedAt = true, time.Now()
	}
	c.mu.Unlock()
	c.notify()
	if start {
		go c.start(reasonContinued)
	}
}

// abandon removes a call that its client stopped waiting for. A call that a
// step already took runs to its end; its result has nobody to go to.
func (c *client) abandon(gone *call) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, queued := range c.queue {
		if queued == gone {
			c.queue = append(c.queue[:i], c.queue[i+1:]...)
			return
		}
	}
}

// stale reports whether a queued call has waited for a step for too long,
// and restarts the turn if so.
func (c *client) stale(waiting *call) {
	c.mu.Lock()
	queued := false
	for _, item := range c.queue {
		queued = queued || item == waiting
	}
	start := queued && !c.waiting && !c.starting
	if start {
		c.turn, c.starting, c.startedAt = false, true, time.Now()
	}
	c.mu.Unlock()
	if start {
		go c.start(reasonContinued)
	}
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
		time.AfterFunc(c.acct.h.timing.startWait, c.startTimedOut)
		return
	}
	h.warn("start_failed", "account", c.acct.id, "client", c.model, "error", err.Error())
	c.mu.Lock()
	c.starting = false
	if c.markers[text]--; c.markers[text] <= 0 {
		delete(c.markers, text)
	}
	c.failQueueLocked("Crude could not start the agent for this client: " + err.Error())
	c.mu.Unlock()
}

func (c *client) startTimedOut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.starting && time.Since(c.startedAt) >= c.acct.h.timing.startWait {
		c.starting = false
		c.failQueueLocked("The Crude agent did not start. Open it in Crude to see why.")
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

func (c *client) failQueueLocked(text string) {
	for _, queued := range c.queue {
		queued.done <- textResult(text, true)
	}
	c.queue = nil
}

func (c *client) failPendingLocked(text string) {
	for id, waiting := range c.pending {
		waiting.done <- textResult(text, true)
		delete(c.pending, id)
	}
}

// step gives one model step of the bound agent to the client.
func (c *client) step(ctx context.Context, step *turnloop.DrivenStep) (turnloop.DrivenReply, error) {
	now := time.Now()
	c.mu.Lock()
	c.turn, c.starting = true, false
	folder := c.bound.folder
	if c.bound.session != step.SessionID {
		folder = step.Folder
	}
	rebound := c.bound.session != step.SessionID
	c.bound = binding{session: step.SessionID, agent: step.AgentID, folder: folder}
	c.deliverLocked(step.Messages)
	// The person may choose the app, or write to its agent, while the app
	// is away: the step waits a while for it to connect.
	absent := !c.presentLocked(now)
	if absent {
		c.graceTill = now.Add(c.acct.h.timing.connectWait)
	}
	c.mu.Unlock()
	if rebound {
		c.acct.saveBinding(c.model, step.SessionID, folder)
		if folder != "" {
			// Read the session's workspace, so that its decisions can go
			// to the person in the app too.
			go func() {
				ctx, cancel := context.WithTimeout(c.acct.h.ctx, 30*time.Second)
				defer cancel()
				_, _, _ = c.acct.h.link.attach(ctx, folder)
			}()
		}
	}
	c.acct.setTools(step.Tools)

	ticker := time.NewTicker(c.acct.h.timing.presenceCheck)
	defer ticker.Stop()
	for {
		c.mu.Lock()
		if len(c.queue) > 0 {
			c.mu.Unlock()
			if err := sleep(ctx, c.acct.h.timing.gatherWait); err != nil {
				return c.cancelled(err)
			}
			c.mu.Lock()
			reply := c.takeLocked()
			c.waiting = false
			c.offerLocked()
			c.mu.Unlock()
			if len(reply.ToolCalls) > 0 {
				return reply, nil
			}
			continue
		}
		if !c.presentLocked(time.Now()) {
			text := c.labelLocked() + " disconnected."
			if absent && !c.lastSeen.After(now) {
				text = c.labelLocked() + " is not connected. Open Crude's MCP address in it to let it drive this agent."
			}
			c.turn, c.waiting = false, false
			c.failPendingLocked("The agent's turn ended.")
			c.mu.Unlock()
			return turnloop.DrivenReply{Text: text}, nil
		}
		c.waiting = true
		signal := c.signal
		c.mu.Unlock()
		select {
		case <-signal:
		case <-ticker.C:
		case <-c.acct.closed:
			c.mu.Lock()
			c.turn, c.waiting = false, false
			c.failQueueLocked("The MCP client account changed in Crude. Connect again.")
			c.failPendingLocked("The MCP client account changed in Crude. Connect again.")
			c.mu.Unlock()
			return turnloop.DrivenReply{Text: "The MCP client account changed in Settings, so " + c.label + " stopped driving this agent."}, nil
		case <-ctx.Done():
			return c.cancelled(ctx.Err())
		}
	}
}

func (c *client) cancelled(err error) (turnloop.DrivenReply, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.turn, c.waiting = false, false
	c.failQueueLocked("The person stopped this agent in Crude.")
	c.failPendingLocked("The person stopped this agent in Crude.")
	return turnloop.DrivenReply{}, err
}

func (c *client) labelLocked() string {
	if c.label != "" {
		return c.label
	}
	return c.model
}

// takeLocked gives the queued calls to the step. A call of a tool that the
// agent does not have now fails at once.
func (c *client) takeLocked() turnloop.DrivenReply {
	var reply turnloop.DrivenReply
	for _, next := range c.queue {
		if !c.acct.hasTool(next.name) {
			next.done <- textResult("This Crude agent has no tool named "+next.name+" now. List the tools again.", true)
			continue
		}
		c.pending[next.id] = next
		reply.ToolCalls = append(reply.ToolCalls, provider.ToolCall{
			ID: next.id, Type: "function",
			Function: provider.FunctionCall{Name: next.name, Arguments: next.args},
		})
	}
	c.queue = nil
	return reply
}

// deliverLocked sends the results of the client's calls, and the messages
// that reached the agent since its last step, to the client.
func (c *client) deliverLocked(messages []provider.ChatMessage) {
	last := -1
	for i, message := range slices.Backward(messages) {
		if message.Role == "assistant" {
			last = i
			break
		}
	}
	var trailing []provider.ChatMessage
	switch {
	case last >= 0:
		trailing = messages[last+1:]
	case len(messages) > 0 && messages[len(messages)-1].Role == "user":
		trailing = messages[len(messages)-1:]
	}
	var results []*call
	var contents []callResult
	for _, message := range trailing {
		switch message.Role {
		case "tool":
			if waiting := c.pending[message.ToolCallID]; waiting != nil {
				delete(c.pending, message.ToolCallID)
				results = append(results, waiting)
				contents = append(contents, toolResult(message))
			}
		case "user":
			text := strings.TrimSpace(message.ContentString())
			if text == "" {
				continue
			}
			if c.markers[text] > 0 {
				if c.markers[text]--; c.markers[text] == 0 {
					delete(c.markers, text)
				}
				continue
			}
			prefix := "Crude: "
			if message.IsGenuineUserInput() {
				prefix = "The person in Crude wrote: "
			}
			c.notes = append(c.notes, prefix+clip(text, noteLimit))
		}
	}
	if len(c.notes) > 0 && len(results) > 0 {
		lastResult := &contents[len(contents)-1]
		lastResult.content = append(lastResult.content, &mcp.TextContent{Text: strings.Join(c.notes, "\n\n")})
		c.notes = nil
	}
	for i, waiting := range results {
		waiting.done <- contents[i]
	}
	c.failPendingLocked("Crude ended this call before it finished.")
}

// toolResult is the MCP content of a tool result message.
func toolResult(message provider.ChatMessage) callResult {
	out := callResult{failed: message.ToolError}
	if message.Content.IsText() {
		out.content = []mcp.Content{&mcp.TextContent{Text: message.ContentString()}}
		return out
	}
	for _, part := range message.Content.Parts() {
		switch {
		case part.Type == "text":
			if part.Text != "" {
				out.content = append(out.content, &mcp.TextContent{Text: part.Text})
			}
		case len(part.Data) > 0 && strings.HasPrefix(part.MimeType, "image/"):
			out.content = append(out.content, &mcp.ImageContent{Data: part.Data, MIMEType: part.MimeType})
		case part.ImageURL != nil:
			if mime, data, ok := dataURL(part.ImageURL.URL); ok {
				out.content = append(out.content, &mcp.ImageContent{Data: data, MIMEType: mime})
			} else {
				out.content = append(out.content, &mcp.TextContent{Text: "Image: " + part.ImageURL.URL})
			}
		case part.Filename != "":
			out.content = append(out.content, &mcp.TextContent{Text: fmt.Sprintf("Attached file %s (%s) is not shown over MCP.", part.Filename, part.MimeType)})
		}
	}
	if len(out.content) == 0 {
		out.content = []mcp.Content{&mcp.TextContent{Text: message.Content.ContentDescription()}}
	}
	return out
}

func dataURL(raw string) (string, []byte, bool) {
	rest, ok := strings.CutPrefix(raw, "data:")
	if !ok {
		return "", nil, false
	}
	header, payload, ok := strings.Cut(rest, ",")
	mime, base64Mark := strings.CutSuffix(header, ";base64")
	if !ok || !base64Mark || !strings.HasPrefix(mime, "image/") {
		return "", nil, false
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", nil, false
	}
	return mime, data, true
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

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// nextCallID names a call of the client. The turn loop keeps it as the tool
// call ID of the transcript.
func (c *client) nextCallID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	return fmt.Sprintf("mcp_%x_%d", time.Now().UnixNano(), c.seq)
}
