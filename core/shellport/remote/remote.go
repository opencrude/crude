// Package remote is the connected shell's implementation of the shell port:
// a client of the per-user core. Shell reads come from replicas owned by the
// shell's Update goroutine; mutations are typed core requests.
package remote

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/eventbus"
	"crude/workspace/terminalruntime"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/internal/terminalvt"
	"crude/workspace"

	"golang.org/x/sync/errgroup"
)

// callTimeout bounds one ordinary core request.
const callTimeout = 30 * time.Second

// Dialer opens a fresh, negotiated connection to the core.
type Dialer func(ctx context.Context, clientID string) (*coreclient.Client, error)

// Options configures one attachment.
type Options struct {
	Entry  coreprotocol.EntryIntent
	Root   string
	Dial   Dialer
	Logger workspace.Logger
	// Namespace separates private drafts for different remote core authorities.
	Namespace string
	// ClientID is stable for an exclusively held private profile. Empty allocates
	// a transient identity (tests and explicit non-profile attachments).
	ClientID string
}

// Workspace is one shell's attachment to a retained core workspace.
type Workspace struct {
	entry      atomic.Pointer[coreprotocol.EntryIntent]
	dial       Dialer
	logger     workspace.Logger
	namespace  string
	invocation workspace.InvocationSelection

	// conn is the current connection; reconnect replaces it. Any goroutine may
	// issue a request through call().
	connMu         sync.Mutex
	client         *coreclient.Client
	id             string
	root           string
	clientID       string
	profileID      string
	controlEnabled bool
	controlClient  *coreclient.Client
	hostEnabled    bool
	hostReader     *capabilityHostReader
	ctx            context.Context
	cancel         context.CancelFunc

	// view is the replica. Only the shell's Update goroutine touches it after
	// Attach returns (ApplyReplicaChanges and the read accessors).
	view *coreclient.WorkspaceView

	busMu     sync.Mutex
	bus       *eventbus.Bus
	busSet    chan struct{}
	startOnce sync.Once

	topicMu            sync.Mutex
	topics             map[string]*replicaTopic
	topicClients       map[string]*coreclient.Client // UI-owned revision domains
	topicCursors       map[string]uint64
	topicUpdated       chan struct{}
	presence           presenceReport
	auxMu              sync.RWMutex
	gitState           *coreprotocol.GitSnapshotResult
	gitError           error
	boardError         error
	boardState         *coreprotocol.BoardSnapshotResult
	initialized        bool
	liveDocumentMu     sync.Mutex
	liveDocumentTopics map[string]*liveDocumentTopic
	// commands carries agent lifecycle and input in typed order, so Stop never
	// overtakes the steer typed before it. services carries status, language
	// server and terminal housekeeping; it never delays an agent command.
	commands     commandQueue
	services     commandQueue
	stops        stopFence
	status       *statusReplica
	terminals    *terminalReplica
	settings     *settingsReplica
	settingsMu   sync.RWMutex
	lsp          *lspReplica
	documents    *documentService
	startup      coreprotocol.StartupResult
	capabilities capabilityObservation
	registryMu   sync.RWMutex
	registry     []sessiondb.SessionMeta
	search       workspace.ProjectSearchService

	// admissions holds submitted input between Prepare (Update goroutine) and
	// Commit (a command goroutine).
	admissionsMu sync.Mutex
	admissions   map[*session.InputAdmissionIntent]provider.UserInput

	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

var _ shellport.Workspace = (*Workspace)(nil)
var _ shellport.Replica = (*Workspace)(nil)

// Attach connects a shell to the core workspace rooted at opts.Root. The
// returned replica already reflects the attach snapshot.
func Attach(ctx context.Context, opts Options) (*Workspace, error) {
	return attachWithClient(ctx, opts, nil)
}

func (opts Options) attachmentID() string {
	if opts.ClientID == "" {
		return randomID()
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(opts.ClientID+"\x00"+opts.Root)))
}

// attachWithClient takes ownership of an already negotiated startup session,
// or dials the selected root. Reconnect always uses the ordinary dialer.
func attachWithClient(ctx context.Context, opts Options, client *coreclient.Client) (*Workspace, error) {
	if opts.Dial == nil || opts.Root == "" {
		return nil, errors.New("remote attach needs a dialer and a project root")
	}
	if opts.Logger == nil {
		opts.Logger = nopLogger{}
	}
	var err error
	if client == nil {
		client, err = opts.Dial(ctx, opts.attachmentID())
		if err != nil {
			return nil, err
		}
	}
	clientID := client.Owner().ClientID
	attached, err := attach(ctx, client, opts.Root, opts.Entry)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	view, err := coreclient.NewWorkspaceView(client, attached.View)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	view.Logger = opts.Logger
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	w := &Workspace{
		dial: opts.Dial, logger: opts.Logger, namespace: opts.Namespace,
		client: client, id: attached.WorkspaceID, root: attached.View.Root,
		clientID: clientID, ctx: lifeCtx, cancel: lifeCancel,
		profileID: opts.ClientID,
		view:      view, busSet: make(chan struct{}),
		stop: make(chan struct{}), topics: make(map[string]*replicaTopic),
		topicClients: make(map[string]*coreclient.Client), topicCursors: make(map[string]uint64),
	}
	w.entry.Store(&opts.Entry)
	w.status = newStatusReplica(w)
	w.terminals = &terminalReplica{w: w}
	w.settings = &settingsReplica{w: w}
	w.lsp = newLSPReplica(w)
	w.documents = newDocumentService(w)
	// The initial LSP snapshot can already queue a diagnostic read. Its
	// wake must survive until the command worker starts after attachment.
	w.commands.init()
	w.services.init()
	if err := w.loadInitialState(ctx); err != nil {
		lifeCancel()
		_ = client.Close()
		return nil, err
	}
	w.admissions = make(map[*session.InputAdmissionIntent]provider.UserInput)
	w.wg.Add(3)
	go w.collect(client)
	w.startTopics(client, attached)
	go w.runCommands(&w.commands)
	go w.runCommands(&w.services)
	return w, nil
}

var errStatusFollows = errors.New("the status topic brings the first status")

func (w *Workspace) loadInitialState(ctx context.Context) error {
	// The initial reads are independent snapshots. Issue them together: on a
	// remote link each sequential request costs a full round trip before the
	// shell can paint. No replica is published before this batch succeeds.
	reads, readCtx := errgroup.WithContext(ctx)
	var (
		settings                        settingsSnapshot
		status                          statusSnapshot
		terminals                       []terminalruntime.Info
		lsp                             coreprotocol.LSPSnapshot
		statusErr, terminalsErr, lspErr error
	)
	reads.Go(func() error {
		if err := w.call(readCtx, coreprotocol.ListSessions, &coreprotocol.Empty{}, (*coreprotocol.SessionRegistry)(&w.registry)); err != nil {
			return fmt.Errorf("load session registry: %w", err)
		}
		return nil
	})
	reads.Go(func() error {
		var err error
		if settings, err = w.settings.load(readCtx); err != nil {
			return fmt.Errorf("load workspace settings: %w", err)
		}
		return nil
	})
	reads.Go(func() error {
		if err := w.call(readCtx, coreprotocol.WorkspaceStartup, &coreprotocol.Empty{}, &w.startup); err != nil {
			return fmt.Errorf("load startup diagnostics: %w", err)
		}
		return nil
	})
	// The live topics also supply these optional initial snapshots. A failed
	// fetch is not an attachment failure, but it must obey the attach deadline.
	reads.Go(func() error {
		// On another computer the topic brings the status a moment later, without
		// the whole notification history before the first screen.
		if client, _ := w.conn(); client != nil && !client.LocalHost() {
			statusErr = errStatusFollows
			return nil
		}
		status, statusErr = w.status.fetch(readCtx)
		return nil
	})
	reads.Go(func() error { terminals, terminalsErr = w.terminals.fetch(readCtx); return nil })
	reads.Go(func() error { lsp, lspErr = w.lsp.fetch(readCtx); return nil })
	if err := reads.Wait(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w.settings.install(settings)
	if statusErr == nil {
		w.status.install(status)
	}
	if terminalsErr == nil {
		w.terminals.install(terminals)
	}
	if lspErr == nil {
		w.lsp.install(lsp)
		client, _ := w.conn()
		w.lsp.fetchDiagnostics(client)
	}
	return nil
}

func attach(ctx context.Context, client *coreclient.Client, root string, entry coreprotocol.EntryIntent) (coreprotocol.AttachResult, error) {
	var result coreprotocol.AttachResult
	request := coreprotocol.AttachRequest{Root: root, Entry: entry}
	// LocalHost is negotiated by the transport owner. Remote network
	// sessions must not send this computer's paths or credentials.
	if client.LocalHost() {
		request.Environment = os.Environ()
		if err := request.ValidateEnvironment(); err != nil {
			return result, err
		}
	}
	err := client.Call(ctx, "", coreprotocol.Attach, &request, &result)
	if err == nil && result.WorkspaceID == "" {
		err = errors.New("core returned no workspace")
	}
	return result, err
}

// Close detaches this shell. The core keeps the workspace and its work.
func (w *Workspace) Close() error {
	w.stopOnce.Do(func() {
		w.connMu.Lock()
		w.cancel()
		w.connMu.Unlock()
		close(w.stop)
		w.CancelProjectSearch()
		w.FenceDocumentTopics()
		w.documents.Close()
	})
	w.connMu.Lock()
	client := w.client
	w.connMu.Unlock()
	var err error
	if client != nil {
		err = client.Close()
	}
	w.search.Close()
	w.wg.Wait()
	return err
}

// conn returns the current connection and workspace identity.
func (w *Workspace) conn() (*coreclient.Client, string) {
	w.connMu.Lock()
	defer w.connMu.Unlock()
	return w.client, w.id
}

// rpc returns a request-only view bound to the current connection. Workers
// must never use the replica view, whose fields belong to the Update goroutine.
func (w *Workspace) rpc() *coreclient.WorkspaceView {
	client, id := w.conn()
	return &coreclient.WorkspaceView{Client: client, ID: id, RootPath: w.root}
}

// call performs one typed request on the current connection.
func (w *Workspace) call(ctx context.Context, method string, in coreprotocol.Value, out coreprotocol.Target) error {
	client, id := w.conn()
	if client == nil {
		return errDisconnected
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(w.ctx, cancel)
	defer stop()
	return client.Call(ctx, id, method, in, out)
}

// callWithProgress delivers the command's partial output as it arrives.
// Cancelling the await sends a typed cancellation for that request only,
// never a replay.
func (w *Workspace) callWithProgress(ctx context.Context, method string, in coreprotocol.Value, out coreprotocol.Target, onProgress func(string)) error {
	client, id := w.conn()
	if client == nil {
		return errDisconnected
	}
	requestID := randomID()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(w.ctx, cancel)
	defer stop()
	_, err := client.CallWith(ctx, id, method, in, out, coreclient.CallOptions{ID: requestID, Progress: onProgress})
	if err != nil && ctx.Err() != nil {
		cancelCtx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		_ = client.Call(cancelCtx, id, coreprotocol.CancelRequest, &coreprotocol.CancelRequestPayload{RequestID: requestID}, &coreprotocol.BoolResult{})
	}
	return err
}

var errDisconnected = errors.New("not connected to the crude core")

func (w *Workspace) post(batch any) {
	w.send(shellport.ReplicaChangesMsg{Owner: w, Batch: batch})
}

func (w *Workspace) send(msg any) {
	w.sendContext(w.ctx, msg)
}

// sendContext keeps both sink installation and FIFO admission inside the
// producer's lifetime. Neither step acknowledges application by Update.
func (w *Workspace) sendContext(ctx context.Context, msg any) bool {
	select {
	case <-w.busSet:
	case <-ctx.Done():
		return false
	case <-w.stop:
		return false
	}
	w.busMu.Lock()
	bus := w.bus
	w.busMu.Unlock()
	return bus != nil && bus.SendContext(ctx, msg)
}

// SetEventBus connects the shell's FIFO. Replica batches wait for it.
func (w *Workspace) SetEventBus(bus *eventbus.Bus) {
	w.busMu.Lock()
	w.bus = bus
	w.busMu.Unlock()
}

func (w *Workspace) StartReplica() {
	w.startOnce.Do(func() { close(w.busSet) })
	w.StartShellControl()
	w.StartCapabilityHost()
}

// collect drains one connection's private effects. When the connection fails it
// reconnects, re-attaches and requests a snapshot; work in the core continues.
func (w *Workspace) collect(client *coreclient.Client) {
	defer w.wg.Done()
	for {
		connected := true
		for connected {
			select {
			case effect, ok := <-client.PrivateEffects():
				if !ok {
					connected = false
					continue
				}
				w.post(privateEffectsBatch{client: client, effect: effect})
			case <-client.Done():
				connected = false
			case <-w.stop:
				return
			}
		}
		select {
		case <-w.stop:
			return
		default:
		}
		w.logger.Warn("REMOTE", "connection_lost", "error", fmt.Sprint(client.Err()))
		next, ok := w.reconnect()
		if !ok {
			return
		}
		client = next
	}
}

func (w *Workspace) reconnect() (*coreclient.Client, bool) {
	for delay := 100 * time.Millisecond; ; delay = min(delay*2, 5*time.Second) {
		select {
		case <-w.stop:
			return nil, false
		case <-time.After(delay):
		}
		ctx, cancel := context.WithTimeout(w.ctx, callTimeout)
		client, err := w.dial(ctx, w.clientID)
		if err == nil {
			var attached coreprotocol.AttachResult
			entry := w.EntryIntent()
			attached, err = attach(ctx, client, w.root, entry)
			if err == nil {
				cancel()
				w.connMu.Lock()
				if w.ctx.Err() != nil {
					w.connMu.Unlock()
					_ = client.Close()
					return nil, false
				}
				if entry != w.EntryIntent() {
					w.connMu.Unlock()
					_ = client.Close()
					continue // Promotion was acknowledged while this connection attached.
				}
				w.client, w.id = client, attached.WorkspaceID
				w.startControlLocked(client, attached.WorkspaceID)
				w.startCapabilityHostLocked(client, attached.WorkspaceID)
				w.connMu.Unlock()
				w.logger.Info("REMOTE", "reconnected", "workspace", attached.WorkspaceID)
				w.startTopics(client, attached)
				return client, true
			}
			_ = client.Close()
		}
		cancel()
		w.logger.Warn("REMOTE", "reconnect_failed", "error", err.Error())
	}
}

// Each topic has one cancellation-owned generation. Explicit refreshes reset the
// subscription, never fetch state; cancellation fences already queued UI batches.
type replicaTopic struct {
	cancel  context.CancelFunc
	applied bool // protected by topicMu; set only after Update installs a value
}
type privateEffectsBatch struct {
	client *coreclient.Client
	effect coreclient.PrivateEffect
}

type publicationBatch struct {
	client *coreclient.Client
	ctx    context.Context
	topic  string
	header coreprotocol.TopicHeader
	update coreprotocol.WorkspaceUpdate
	state  coreprotocol.WorkspaceState
	done   chan error
	owner  *replicaTopic
}

var replicaTopics = []string{coreprotocol.TopicWorkspace, coreprotocol.TopicStatus,
	coreprotocol.TopicSettings, coreprotocol.TopicLSP, coreprotocol.TopicTerminalInventory,
	coreprotocol.TopicRegistry, coreprotocol.TopicGit, coreprotocol.TopicBoard, coreprotocol.TopicPresence}

// startTopics follows the core from an attachment. The workspace topic goes on
// from the view that came with it.
func (w *Workspace) startTopics(client *coreclient.Client, attached coreprotocol.AttachResult) {
	w.topicMu.Lock()
	for _, topic := range w.topics {
		topic.cancel()
	}
	w.topics = make(map[string]*replicaTopic)
	w.topicMu.Unlock()
	for _, name := range replicaTopics {
		w.wg.Add(1)
		var view *coreprotocol.AttachResult
		if name == coreprotocol.TopicWorkspace && attached.Topic > 0 {
			view = &attached
		}
		go w.followTopic(client, name, view)
	}
	w.startDocumentTopics(client)
	w.sendPresence()
}

func (w *Workspace) followTopic(client *coreclient.Client, name string, view *coreprotocol.AttachResult) {
	defer w.wg.Done()
	for {
		ctx, cancel := context.WithCancel(w.ctx)
		token := &replicaTopic{cancel: cancel}
		w.connMu.Lock()
		current := w.client == client
		id := w.id
		w.topicMu.Lock()
		if current && ctx.Err() == nil {
			w.topics[name] = token
			w.notifyTopicUpdated()
		}
		w.topicMu.Unlock()
		w.connMu.Unlock()
		if !current || ctx.Err() != nil {
			cancel()
			return
		}
		failures := 0
		apply := func(batch publicationBatch) error {
			if !w.sendContext(ctx, shellport.ReplicaChangesMsg{Owner: w, Batch: batch}) {
				return context.Canceled
			}
			select {
			case err := <-batch.done:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		// The attached view is the first publication. It is on this side already.
		var since uint64
		if view != nil {
			first := publicationBatch{client: client, ctx: ctx, topic: name, header: coreprotocol.TopicHeader{Seq: view.Topic, Reset: true},
				update: coreprotocol.WorkspaceUpdate{Snapshot: &view.View}, done: make(chan error, 1), owner: token}
			if apply(first) == nil {
				since = view.Topic
			}
			view = nil // a reset asks for a new one
		}
		sub := client.SubscribeAfter(ctx, id, name, "", since, func(header coreprotocol.TopicHeader, body []byte) error {
			batch := publicationBatch{client: client, ctx: ctx, topic: name, header: header, done: make(chan error, 1), owner: token}
			var err error
			if name == coreprotocol.TopicWorkspace {
				err = coreprotocol.Decode(body, &batch.update)
			} else {
				err = coreprotocol.Decode(body, &batch.state)
			}
			if err != nil {
				w.reportFailure(ctx, "Decode "+name, err)
				failures++
				if failures > 1 {
					return fmt.Errorf("repeated malformed %s: %v", name, err)
				}
				return coreclient.ErrTopicReset
			}
			if err = apply(batch); errors.Is(err, coreclient.ErrTopicReset) {
				failures++
				if failures > 1 {
					return fmt.Errorf("repeated rejected %s", name)
				}
			} else if err == nil {
				failures = 0
			}
			return err
		})
		<-sub.Done()
		reset := ctx.Err() != nil && w.ctx.Err() == nil
		cancel()
		if !reset {
			return
		}
	}
}

func (w *Workspace) resetTopic(name string) {
	w.topicMu.Lock()
	if topic := w.topics[name]; topic != nil {
		topic.cancel()
	}
	w.topicMu.Unlock()
}

// notifyTopicUpdated runs with topicMu held. Waiters observe subscription
// replacement and UI application, never network delivery alone.
func (w *Workspace) notifyTopicUpdated() {
	if w.topicUpdated != nil {
		close(w.topicUpdated)
		w.topicUpdated = nil
	}
}

// refreshTopicApplied waits off Update for a post-request subscription value.
// Reset fences queued pre-save publications; only the topic installer remains a
// replica writer. Another reset/reconnect may supersede ours without losing the
// waiter, and attachment cancellation releases it during shutdown.
func (w *Workspace) refreshTopicApplied(ctx context.Context, name string) error {
	w.topicMu.Lock()
	before := w.topics[name]
	if before != nil {
		before.cancel()
	}
	for {
		current := w.topics[name]
		if current != nil && current != before && current.applied {
			w.topicMu.Unlock()
			return nil
		}
		if w.topicUpdated == nil {
			w.topicUpdated = make(chan struct{})
		}
		updated := w.topicUpdated
		w.topicMu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-updated:
		}
		w.topicMu.Lock()
	}
}
func (w *Workspace) requestResync() { w.resetTopic(coreprotocol.TopicWorkspace) }

// ApplyReplicaChanges validates and commits on Update. Completing done only after
// this transaction lets the subscription ACK the exact UI-applied cursor off UI.
func (w *Workspace) ApplyReplicaChanges(msg shellport.ReplicaChangesMsg) shellport.ReplicaApplied {
	var applied shellport.ReplicaApplied
	if msg.Owner != w {
		return applied
	}
	if private, ok := msg.Batch.(privateEffectsBatch); ok {
		w.connMu.Lock()
		defer w.connMu.Unlock()
		if private.client == w.client && w.ctx.Err() == nil {
			if private.effect.WorkspaceID != w.id {
				return applied
			}
			if private.effect.Error != "" {
				applied.Follow = append(applied.Follow, shellport.ReplicaFailureMsg{Owner: w, Operation: "Terminal clipboard", Error: private.effect.Error})
			} else if offer := private.effect.TerminalClipboard; offer != nil && w.terminals.ownsClipboard(*offer, private.client.Owner()) {
				applied.Follow = append(applied.Follow, terminalruntime.EffectsMsg{ID: offer.TerminalID, Effects: terminalvt.Effects{Clipboard: offer.Clipboard}})
			}
		}
		return applied
	}
	if diagnostics, ok := msg.Batch.(lspDiagnosticsBatch); ok {
		w.connMu.Lock()
		client := w.client
		w.connMu.Unlock()
		applied.Follow = w.lsp.applyDiagnostics(diagnostics, client)
		return applied
	}
	if notices, ok := msg.Batch.(noticesBatch); ok {
		client, _ := w.conn()
		applied.Follow = w.status.applyNotices(notices, client)
		return applied
	}
	batch, ok := msg.Batch.(publicationBatch)
	if !ok {
		return applied
	}
	var err error
	defer func() { batch.done <- err }()
	w.connMu.Lock()
	defer w.connMu.Unlock()
	w.topicMu.Lock()
	defer w.topicMu.Unlock()
	current := batch.client == w.client
	if !current || batch.ctx.Err() != nil {
		err = context.Canceled
		return applied
	}
	if previous, exists := w.topicCursors[batch.topic]; exists && w.topicClients[batch.topic] == batch.client && !batch.header.Reset && (batch.header.Seq <= previous || batch.topic == coreprotocol.TopicWorkspace && batch.header.Seq != previous+1) {
		err = fmt.Errorf("topic cursor mismatch: have %d, next %d", previous, batch.header.Seq)
	} else if batch.topic != coreprotocol.TopicWorkspace {
		applied, err = w.applyState(batch)
	} else {
		applied, err = w.applyPublication(batch)
	}
	if err == nil {
		w.topicCursors[batch.topic] = batch.header.Seq
		w.topicClients[batch.topic] = batch.client
		if batch.owner != nil && w.topics[batch.topic] == batch.owner && batch.state.Fault == nil {
			batch.owner.applied = true
			w.notifyTopicUpdated()
		}
	}
	if err != nil {
		applied = shellport.ReplicaApplied{Follow: []any{shellport.ReplicaFailureMsg{Owner: w, Operation: "Apply " + batch.topic, Error: err.Error(), Reloaded: true}}}
		err = coreclient.ErrTopicReset
	}
	return applied
}

func (w *Workspace) applyPublication(batch publicationBatch) (shellport.ReplicaApplied, error) {
	var applied shellport.ReplicaApplied
	u := batch.update
	if batch.header.Reset != (u.Snapshot != nil) {
		return applied, fmt.Errorf("snapshot/reset boundary mismatch")
	}
	known := make(map[string]bool)
	blocks, questions := make(map[string]string), make(map[string]string)
	for _, node := range w.view.AgentMgr.AllNodes() {
		known[node.ID] = true
		blocks[node.ID] = node.State.PendingBlockID
		questions[node.ID] = w.openQuestionID(node.ID)
	}
	var ids []string
	snapshots := make(map[string]agentstate.Snapshot)
	if u.Snapshot != nil {
		if len(u.Changes.Agents)+len(u.Changes.Removed)+len(u.Conversations) != 0 || u.Sessions != nil {
			return applied, fmt.Errorf("snapshot mixed with incremental state")
		}
		if err := w.view.InstallPublicationSnapshot(*u.Snapshot, batch.client != w.view.Client); err != nil {
			return applied, err
		}
		w.view.Client = batch.client
		applied.Initial = !w.initialized
		w.initialized = true
		for _, a := range u.Snapshot.Agents {
			ids = append(ids, a.ID)
			snapshots[a.ID] = a
			if len(a.Messages) != 0 {
				applied.Conversations = addConversationSeed(applied.Conversations, a.ID, shellport.ConversationSeed{Messages: a.Messages})
			}
		}
		applied.SessionsChanged = true
		applied.Follow = append(applied.Follow, shellport.ClientFilesChangedMsg{Owner: w, Changes: []coreprotocol.FileChange{{Resync: true}}})
	} else {
		if !w.initialized {
			return applied, fmt.Errorf("publication before snapshot")
		}
		var err error
		ids, err = w.view.ApplyPublication(u)
		if err != nil {
			return applied, err
		}
		for _, delta := range u.Changes.Agents {
			snapshots[delta.State.ID] = delta.State
			if delta.Conversation.Reset && len(delta.Conversation.Upserts) != 0 {
				applied.Conversations = addConversationSeed(applied.Conversations, delta.State.ID, shellport.ConversationSeed{
					Messages: delta.Conversation.Upserts, Order: delta.Conversation.Order,
				})
			}
		}
		for _, update := range u.Conversations {
			if update.Delta.Reset && len(update.Delta.Upserts) != 0 {
				applied.Conversations = addConversationSeed(applied.Conversations, update.AgentID, shellport.ConversationSeed{
					Messages: update.Delta.Upserts, Order: update.Delta.Order,
				})
			}
		}
		applied.SessionsChanged = u.Sessions != nil
	}
	w.stops.reconcile(w.view.AgentMgr, snapshots)
	// Effects and follow-up invalidations are emitted only after successful commit.
	applied.Notices = u.Notices
	applied.Reductions = u.Reductions
	for _, id := range ids {
		node := w.view.AgentMgr.Node(id)
		previous := blocks[id]
		if previous != "" && (node == nil || node.State.PendingBlockID != previous) {
			applied.Reductions = append(applied.Reductions, workspace.AgentReduction{Accepted: true, AgentID: id, Effects: agentstate.Effects{DismissPrompt: true, DismissBlockID: previous}})
		}
		if question := questions[id]; question != "" && w.openQuestionID(id) != question {
			applied.Reductions = append(applied.Reductions, workspace.AgentReduction{Accepted: true, AgentID: id, Effects: agentstate.Effects{DismissPrompt: true, DismissBlockID: question}})
		}
	}
	for _, node := range w.view.AgentMgr.Orchestrators() {
		if applied.Initial || !known[node.ID] {
			applied.Attached = append(applied.Attached, node.ID)
		}
	}
	for _, id := range ids {
		if node := w.view.AgentMgr.Node(id); node != nil {
			if prompt := snapshots[id].Prompt; prompt != nil && (applied.Initial || prompt.BlockID != blocks[id]) {
				applied.Reductions = append(applied.Reductions, workspace.AgentReduction{Accepted: true, AgentID: id, Effects: agentstate.Effects{Prompt: prompt}})
			}
			if question := snapshots[id].Question; question != nil && (applied.Initial || question.BlockID != questions[id]) {
				applied.Reductions = append(applied.Reductions, workspace.AgentReduction{Accepted: true, AgentID: id, Effects: agentstate.Effects{Prompt: question}})
			}
		}
	}
	if len(ids) > 0 {
		applied.Reductions = append(applied.Reductions, workspace.AgentReduction{Accepted: true, EvidenceOnly: true, ChangedAgents: ids})
	}
	if len(u.Files) > 0 {
		applied.Follow = append(applied.Follow, shellport.ClientFilesChangedMsg{Owner: w, Changes: u.Files})
	}
	for _, effect := range u.TerminalEffects {
		applied.Follow = append(applied.Follow, effect)
	}
	return applied, nil
}

func addConversationSeed(seeds map[string]shellport.ConversationSeed, id string, seed shellport.ConversationSeed) map[string]shellport.ConversationSeed {
	if seeds == nil {
		seeds = make(map[string]shellport.ConversationSeed)
	}
	seeds[id] = seed
	return seeds
}

func (w *Workspace) applyState(batch publicationBatch) (shellport.ReplicaApplied, error) {
	var applied shellport.ReplicaApplied
	s := batch.state
	if s.Fault != nil {
		if s.Registry != nil || s.Settings != nil || s.AgentDefaults != nil || s.Status != nil || s.LSP != nil || s.Terminals != nil || s.Git != nil || s.Board != nil || s.Presence != nil {
			return applied, fmt.Errorf("state fault mixed with value")
		}
		w.auxMu.Lock()
		switch batch.topic {
		case coreprotocol.TopicGit:
			w.gitError = s.Fault
			applied.Follow = append(applied.Follow, shellport.GitSnapshotChangedMsg{Owner: w, Stale: true})
		case coreprotocol.TopicBoard:
			w.boardError = s.Fault
			applied.Follow = append(applied.Follow, shellport.BoardSnapshotFreshnessMsg{Owner: w, Stale: true})
		default:
			applied.Follow = append(applied.Follow, shellport.ReplicaFailureMsg{Owner: w, Operation: batch.topic, Error: s.Fault.Error()})
		}
		w.auxMu.Unlock()
		return applied, nil
	}
	count := 0
	for _, present := range []bool{s.Registry != nil, s.Settings != nil, s.Status != nil, s.LSP != nil, s.Terminals != nil, s.Git != nil, s.Board != nil, s.Presence != nil} {
		if present {
			count++
		}
	}
	if count != 1 || s.AgentDefaults != nil && batch.topic != coreprotocol.TopicSettings {
		return applied, fmt.Errorf("state topic requires exactly one projection")
	}
	valid := false
	switch batch.topic {
	case coreprotocol.TopicRegistry:
		if s.Registry != nil {
			w.registryMu.Lock()
			w.registry = *s.Registry
			w.registryMu.Unlock()
			applied.RegistryChanged = true
			valid = true
		}
	case coreprotocol.TopicSettings:
		if s.Settings != nil && s.AgentDefaults != nil {
			previous := w.ErrandPolicy()
			if w.settings.install(settingsSnapshot{fetch: *s.Settings, defaults: *s.AgentDefaults}) {
				if next := s.Settings.ErrandPolicy; next != previous {
					applied.Follow = append(applied.Follow, shellport.ErrandPolicyChangedMsg{Owner: w, Policy: next})
				}
				applied.Follow = append(applied.Follow, shellport.SettingsChangedMsg{})
			}
			valid = true
		}
	case coreprotocol.TopicStatus:
		if s.Status != nil {
			if previous := w.topicClients[batch.topic]; previous != nil && previous != batch.client {
				w.status.resetRevision()
			}
			if w.status.install(*s.Status) {
				applied.Follow = append(applied.Follow, workspace.StatusCenterHydratedMsg{})
			}
			w.status.fetchNotices(batch.client)
			valid = true
		}
	case coreprotocol.TopicLSP:
		if s.LSP != nil {
			applied.Follow = append(applied.Follow, w.lsp.install(*s.LSP)...)
			w.lsp.fetchDiagnostics(batch.client)
			valid = true
		}
	case coreprotocol.TopicTerminalInventory:
		if s.Terminals != nil {
			applied.Follow = append(applied.Follow, w.terminals.install(*s.Terminals)...)
			valid = true
		}
	case coreprotocol.TopicGit:
		if s.Git != nil {
			w.auxMu.Lock()
			changed := w.gitState == nil || w.gitError != nil || !reflect.DeepEqual(w.gitState, s.Git)
			w.gitState = s.Git
			w.gitError = nil
			w.auxMu.Unlock()
			if changed {
				applied.Follow = append(applied.Follow, shellport.GitSnapshotChangedMsg{Owner: w, Snapshot: s.Git.Snapshot})
			}
			valid = true
		}
	case coreprotocol.TopicPresence:
		if s.Presence != nil {
			// The election names a connection; this shell notifies only
			// through the connection that the core elected.
			notifier := s.Presence.Notifier
			notify := !s.Presence.Present && notifier.ClientID != "" && batch.client != nil && notifier == batch.client.Owner()
			applied.Follow = append(applied.Follow, shellport.PresenceChangedMsg{Owner: w, Present: s.Presence.Present, Notify: notify})
			valid = true
		}
	case coreprotocol.TopicBoard:
		if s.Board != nil {
			w.auxMu.Lock()
			becameReady := w.boardState == nil || w.boardError != nil
			w.boardState = s.Board
			w.boardError = nil
			w.auxMu.Unlock()
			if becameReady {
				applied.Follow = append(applied.Follow, shellport.BoardSnapshotFreshnessMsg{Owner: w, Snapshot: &s.Board.Snapshot})
			}
			valid = true
		}
	}
	if !valid {
		return shellport.ReplicaApplied{}, fmt.Errorf("wrong projection for %s", batch.topic)
	}

	return applied, nil
}

type nopLogger struct{}

func (nopLogger) Info(string, string, ...any)  {}
func (nopLogger) Warn(string, string, ...any)  {}
func (nopLogger) Error(string, string, ...any) {}
func (nopLogger) Debug(string, string, ...any) {}

// openQuestionID names the oldest question of an agent that waits for the person
// while the agent goes on.
func (w *Workspace) openQuestionID(agentID string) string {
	if question, _ := w.view.OpenQuestion(agentID); question != nil {
		return question.BlockID
	}
	return ""
}
