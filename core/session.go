package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/core/internal/rpccall"
)

// DefaultSessionGrace is how long a session outlives its last carrier. Within
// it, any carrier (the web link after a phone changes networks) resumes the
// session with its attachments, leases, subscriptions and in-flight commands.
const DefaultSessionGrace = 15 * time.Minute

var errSessionGone = errors.New("session ended or is unknown")

// sessionState is the carrier-independent part of a Connection.
type sessionState struct {
	id     string
	secret string

	carrierMu     sync.Mutex
	incognito     map[string]*actor // only sessions enrolled on this carrier
	carrier       corewire.Conn
	control       corewire.Stream
	grace         *time.Timer
	graceDeadline time.Time // recorded by the carrier owner, never inferred from a timer

	// One browser conversation, owned by this session, not its carrier.
	// Protected by Connection.mu with the workspace attachment.
	talk *browserTalk

	commandMu    sync.Mutex
	commands     map[string]*command
	commandBytes int
	// Only awaited results hold a slot. Abandoned operations retain their
	// request preimages until completion and still count toward commandBytes.
	awaitedCommands int
	awaitedPrompts  int

	topicMu                 sync.Mutex
	topicCancel             map[string]context.CancelFunc
	topicRunning            map[string]chan struct{}
	topicObservations       map[string]*topicObservation
	topicGeneration         uint64
	topicObservationDropped uint64
	terminalViews           map[string]*terminalViewState
	documentTopicViews      map[string]*documentTopicView
	// One unacknowledged event is retained, independent of carrier writes.
	// Stop-and-wait leaves further requests in their bounded owner inboxes.
	sessionSeq   uint64
	sessionAck   uint64
	sessionEvent []byte
}

func randomSecret() string {
	var value [24]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(value[:])
}

// SetSessionGrace configures how long sessions survive carrier loss.
func (r *Runtime) SetSessionGrace(grace time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if grace > 0 {
		r.grace = grace
	}
}

func (r *Runtime) sessionGrace() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.grace > 0 {
		return r.grace
	}
	return DefaultSessionGrace
}

// openSession resumes the session a Hello names, or starts a new one that
// replaces any earlier session of the same client identity.
func (r *Runtime) openSession(hello coreprotocol.Hello) (*Connection, bool, error) {
	if hello.Resume != nil {
		r.mu.Lock()
		if r.draining || r.stopping {
			r.mu.Unlock()
			return nil, false, errors.New("core is draining")
		}
		c := r.sessions[hello.Resume.SessionID]
		r.mu.Unlock()
		if c == nil || c.Owner.ClientID != hello.ClientID || subtle.ConstantTimeCompare([]byte(c.secret), []byte(hello.Resume.Secret)) != 1 {
			return nil, false, errSessionGone
		}
		select {
		case <-c.done:
			return nil, false, errSessionGone
		default:
		}
		return c, true, nil
	}
	r.mu.Lock()
	if r.draining || r.stopping {
		r.mu.Unlock()
		return nil, false, errors.New("core is draining")
	}
	previous := r.clients[hello.ClientID]
	r.mu.Unlock()
	if previous != nil {
		previous.Close()
	}
	c, err := r.Connect(hello.ClientID)
	if err != nil {
		return nil, false, err
	}
	return c, false, nil
}

// bind makes conn the session's carrier, closing any carrier it replaces.
func (c *Connection) bind(conn corewire.Conn, control corewire.Stream) {
	c.carrierMu.Lock()
	select {
	case <-c.done:
		c.carrierMu.Unlock()
		_ = conn.Close()
		return
	default:
	}
	old := c.carrier
	c.carrier, c.control = conn, control
	c.graceDeadline = time.Time{}
	if c.grace != nil {
		c.grace.Stop()
		c.grace = nil
	}
	c.carrierMu.Unlock()
	if old != nil && old != conn {
		_ = old.Close()
	}
}

// unbind starts the grace period when conn was the current carrier.
func (c *Connection) unbind(conn corewire.Conn) {
	c.carrierMu.Lock()
	if c.carrier != conn || c.closing {
		c.carrierMu.Unlock()
		return
	}
	c.carrier, c.control = nil, nil
	grace := c.runtime.sessionGrace()
	c.graceDeadline = time.Now().Add(grace)
	c.grace = time.AfterFunc(grace, c.Close)
	private := c.incognito
	c.incognito = nil
	c.carrierMu.Unlock()
	// Only the private sessions present at this exact carrier loss expire.
	// Ordinary attachments and a new enrollment on a resumed carrier survive.
	for id, a := range private {
		select {
		case a.commands <- actorCommand{inspect: func() {
			if a.creators[id].owner == c.Owner {
				delete(a.creators, id)
				a.retireIncognito(id)
			}
		}}:
		case <-a.stop:
		case <-c.done:
		}
	}
}

func (c *Connection) enrollPrivate(a *actor, id string) bool {
	c.carrierMu.Lock()
	defer c.carrierMu.Unlock()
	if c.closing || !c.graceDeadline.IsZero() {
		return false
	}
	if c.incognito == nil {
		c.incognito = make(map[string]*actor)
	}
	c.incognito[id] = a
	return true
}

func (c *Connection) forgetPrivate(id string) {
	c.carrierMu.Lock()
	delete(c.incognito, id)
	c.carrierMu.Unlock()
}

// ownerAway reports a session that no longer exists, or that lost its carrier
// and waits for its reconnect grace. Such a window cannot type. A session
// that never had a carrier (an in-process client) is present.
func (r *Runtime) ownerAway(owner coreprotocol.Owner) bool {
	r.mu.Lock()
	c := r.clients[owner.ClientID]
	r.mu.Unlock()
	if c == nil || c.Owner.Epoch != owner.Epoch {
		return true
	}
	c.carrierMu.Lock()
	defer c.carrierMu.Unlock()
	return c.closing || c.carrier == nil && !c.graceDeadline.IsZero()
}

// Carrier reports the current carrier kind and RTT; empty while detached.
func (c *Connection) Carrier() (corewire.Carrier, time.Duration) {
	c.carrierMu.Lock()
	defer c.carrierMu.Unlock()
	if c.carrier == nil {
		return "", 0
	}
	return c.carrier.Carrier(), c.carrier.RTT()
}

// command is one admitted request. It outlives the stream that carried it,
// so a client resuming after carrier loss re-attaches by request identity
// instead of executing the request twice.
type command struct {
	admitted  time.Time
	enqueued  chan struct{} // closes after Dispatch synchronously admits the request
	completed time.Time     // published by close(done), never read before completion
	request   coreprotocol.Request
	done      chan struct{}
	response  coreprotocol.Response
	progress  chan string
	// abandoned (guarded by commandMu) means the client no longer awaits the
	// result: it is forgotten as soon as it exists. Re-attachment clears it.
	abandoned bool
}

// Unacknowledged results are never evicted to admit another command. Bounded
// result lanes and 128 MiB of request preimages survive a carrier. Retention exists only so a client can re-attach a call it
// still awaits: the final ACK, the client's explicit release request, or
// session expiry releases it. A stream failure alone never proves abandonment. Durable
// receipts separately protect journaled mutations across process crashes and
// later calls under the same identity.
const sessionCommandLimit = coreprotocol.SessionRetainedCommands
const sessionCommandBytes = coreprotocol.SessionRetainedCommandBytes

var errCommandCapacity = errors.New("unacknowledged command capacity exceeded")

// commandKey identifies a command in flight. Distinct methods may share a
// request identity (resolving a control, then executing it).
func commandKey(request coreprotocol.Request) string { return request.Method + "\x00" + request.ID }

// commandSlots returns the count and limit for the method. Callers hold commandMu.
func (c *Connection) commandSlots(method string) (*int, int) {
	if method == coreprotocol.SubmitInput {
		return &c.awaitedPrompts, coreprotocol.SessionRetainedPrompts
	}
	return &c.awaitedCommands, sessionCommandLimit
}

// admit returns the in-flight command for request, starting it if new.
func (c *Connection) admit(ctx context.Context, request coreprotocol.Request, onAdmitted ...func()) (*command, error) {
	notify := func() {
		for _, callback := range onAdmitted {
			callback()
		}
	}
	c.commandMu.Lock()
	slots, limit := c.commandSlots(request.Method)
	if existing := c.commands[commandKey(request)]; existing != nil {
		if existing.request.Method != request.Method || existing.request.WorkspaceID != request.WorkspaceID || !bytes.Equal(existing.request.Payload, request.Payload) {
			c.commandMu.Unlock()
			return nil, errors.New("request identity reused with different content")
		}
		if existing.abandoned { // a caller awaits this result again
			if *slots >= limit {
				c.commandMu.Unlock()
				return nil, errCommandCapacity
			}
			existing.abandoned = false
			(*slots)++
		}
		c.commandMu.Unlock()
		// An exact reattachment can find the retained entry before its initial
		// Dispatch returns. Never publish admission ahead of that enqueue.
		select {
		case <-existing.enqueued:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		notify()
		return existing, nil
	}
	if *slots >= limit || c.commandBytes+len(request.Payload) > sessionCommandBytes {
		c.commandMu.Unlock()
		return nil, errCommandCapacity
	}
	cmd := &command{request: request, admitted: time.Now(), enqueued: make(chan struct{}), done: make(chan struct{}), progress: make(chan string, 1)}
	c.retainLocked(cmd)
	c.commandMu.Unlock()
	// Carrier replacement abandons only the waiter, not the admitted operation.
	finished := c.runtime.watchCommand(request, cmd.admitted)
	pending := c.Dispatch(c.ctx, request)
	close(cmd.enqueued)
	notify()
	go func() {
		select {
		case cmd.response = <-pending:
		case <-c.done:
			cmd.response = rpccall.Fault(request, "outcome_uncertain", "session ended; inspect the receipt before retrying")
		}
		finished(cmd.response)
		cmd.completed = time.Now()
		c.commandMu.Lock()
		close(cmd.done)
		if cmd.abandoned {
			c.forgetLocked(cmd)
		}
		c.commandMu.Unlock()
	}()
	return cmd, nil
}

// retainLocked installs a newly admitted command and charges its capacity.
func (c *Connection) retainLocked(cmd *command) {
	if c.commands == nil {
		c.commands = make(map[string]*command)
	}
	c.commands[commandKey(cmd.request)] = cmd
	c.commandBytes += len(cmd.request.Payload)
	slots, _ := c.commandSlots(cmd.request.Method)
	(*slots)++
}

// release forgets a command whose result the client no longer awaits: at once
// when it completed, otherwise when it completes. It never cancels the work.
func (c *Connection) release(cmd *command) {
	c.commandMu.Lock()
	if c.commands[commandKey(cmd.request)] != cmd {
		c.commandMu.Unlock()
		return
	}
	if !cmd.abandoned {
		cmd.abandoned = true
		slots, _ := c.commandSlots(cmd.request.Method)
		(*slots)--
	}
	select {
	case <-cmd.done:
		c.forgetLocked(cmd)
	default:
	}
	c.commandMu.Unlock()
}

// releaseIdentities applies a client release request. Unknown identities
// are already released or never admitted.
func (c *Connection) releaseIdentities(identities []coreprotocol.CommandIdentity) {
	for _, identity := range identities {
		c.commandMu.Lock()
		cmd := c.commands[commandKey(coreprotocol.Request{Method: identity.Method, ID: identity.ID})]
		c.commandMu.Unlock()
		if cmd != nil {
			c.release(cmd)
		}
	}
}

// forget drops a command after the client acknowledged or released its result.
func (c *Connection) forget(cmd *command) {
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	c.forgetLocked(cmd)
}

func (c *Connection) forgetLocked(cmd *command) {
	if key := commandKey(cmd.request); c.commands[key] == cmd {
		delete(c.commands, key)
		c.commandBytes -= len(cmd.request.Payload)
		if !cmd.abandoned {
			slots, _ := c.commandSlots(cmd.request.Method)
			(*slots)--
		}
	}
}

// reportProgress offers the latest cumulative progress text to the stream
// awaiting the command; an unread older note is replaced.
func (c *Connection) reportProgress(requestID, text string) {
	c.commandMu.Lock()
	var cmd *command
	for _, candidate := range c.commands {
		if candidate.request.ID == requestID {
			cmd = candidate
			break
		}
	}
	c.commandMu.Unlock()
	if cmd == nil {
		return
	}
	for {
		select {
		case cmd.progress <- text:
			return
		default:
		}
		select {
		case <-cmd.progress:
		default:
		}
	}
}

// claimTopic gives one stream exclusive delivery of a session topic. A
// resumed subscription replaces the stream of the carrier it outlived.
func (c *Connection) claimTopic(ctx context.Context, key string, closeStream ...func()) (context.Context, func()) {
	c.topicMu.Lock()
	if c.topicCancel == nil {
		c.topicCancel = make(map[string]context.CancelFunc)
		c.topicRunning = make(map[string]chan struct{})
	}
	if cancel := c.topicCancel[key]; cancel != nil {
		cancel()
	}
	previous := c.topicRunning[key]
	ctx, cancel := context.WithCancel(ctx)
	var closeOnce sync.Once
	interrupt := func() {
		cancel()
		closeOnce.Do(func() {
			for _, close := range closeStream {
				close()
			}
		})
	}
	running := make(chan struct{})
	c.topicCancel[key], c.topicRunning[key] = interrupt, running
	ctx = c.claimTopicObservationLocked(ctx, key)
	c.topicMu.Unlock()
	if previous != nil {
		// Even a cancelled replacement must join its predecessor: otherwise a
		// third claimant could skip that still-running owner through this one.
		<-previous
	}
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			interrupt()
			c.topicMu.Lock()
			if c.topicRunning[key] == running {
				if observation := c.topicObservations[key]; observation != nil {
					observation.Active = false
				}
				delete(c.topicCancel, key)
				delete(c.topicRunning, key)
			}
			c.topicMu.Unlock()
			close(running)
		})
	}
}

// stopWorkspaceTopics joins exact producers before dropping their retained
// bases. Carrier loss never calls this: only explicit workspace/session detach.
func (c *Connection) stopWorkspaceTopics(workspaceID string) {
	prefix := workspaceID + "/"
	c.topicMu.Lock()
	var joined []chan struct{}
	for key, cancel := range c.topicCancel {
		if strings.HasPrefix(key, prefix) {
			cancel()
			joined = append(joined, c.topicRunning[key])
		}
	}
	c.topicMu.Unlock()
	for _, done := range joined {
		if done != nil {
			<-done
		}
	}
	c.topicMu.Lock()
	for key := range c.topicObservations {
		if strings.HasPrefix(key, prefix) {
			delete(c.topicObservations, key)
		}
	}
	for key := range c.terminalViews {
		if strings.HasPrefix(key, prefix) {
			delete(c.terminalViews, key)
		}
	}
	for key := range c.documentTopicViews {
		if strings.HasPrefix(key, prefix) {
			delete(c.documentTopicViews, key)
		}
	}
	c.topicMu.Unlock()
}
