package core

import (
	"bytes"
	"cmp"
	"context"
	"crude/internal/damagedsession"
	"crude/lsp/lspclient"
	"crude/types/usertext"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/core/internal/resourcelane"
	"crude/core/internal/saveorder"
	"crude/core/remoteaccess"
	"crude/core/shellaccess"

	"crude/workspace/agentstate"
	"crude/workspace/eventbus"
	"crude/workspace/fileio"
	"crude/workspace/projectstore"

	"crude/agent/toolstore"
	"crude/core/internal/receipts"
	"crude/workspace/terminalruntime"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessionimport"
	"crude/agent/turnloop"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/core/internal/filewatch"
	"crude/core/internal/rpccall"
	"crude/insight/governor"
	"crude/internal/buildinfo"
	"crude/internal/logger"
	"crude/internal/metrics"
	"crude/internal/perfdata"
	"crude/types/control"
	"crude/types/conversation"
	"crude/types/inspect"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/commandrun"
	"crude/workspace/document"
)

// Factory belongs to the application configuration owner. It is invoked once
// for each canonical project; it must return a newly configured, unshared owner.
type Factory func(root string) (*workspace.Workspace, error)

type Runtime struct {
	pendingDataUpdate atomic.Pointer[coreprotocol.DataUpdate]
	voiceFloor        voiceFloor
	mu                sync.Mutex
	workspaces        map[string]*actor
	clients           map[string]*Connection
	epochs            map[string]uint64
	factory           Factory
	receipts          *receipts.Journal
	closed            bool
	creating          map[string]*workspaceCreation
	factoryWG         sync.WaitGroup
	// One admission authority spans every workspace and retained generation.
	analysisGovernor *governor.Governor
	// tools is the one tool store of this core, opened with the first
	// workspace; nil when it cannot open.
	toolsOnce        sync.Once
	tools            *toolstore.Store
	toolsErr         error
	codeTools        codeToolsState
	history          *prompthistory.Store
	historyPath      string
	uploads          *ReferenceUploads
	pdf              PDFReader
	startup          StartupOwner
	foreignHistory   *sessionimport.Index
	draining         bool
	stopping         bool // reversible lifecycle reservation, under mu
	stopMu           sync.Mutex
	shutdownErr      error  // stopMu protects the joined, idempotent Close result
	idleRelease      func() // retained until runtime resource shutdown joins
	lifetime         lifetimePolicy
	storageGates     map[string]*workspaceStorageGate
	deletionPreviews map[string]workspaceDeletionPreview
	// sessions index live sessions by session ID for resumption.
	sessions map[string]*Connection
	grace    time.Duration
	remoteMu sync.Mutex // serializes remote admission with live revocation
	remote   *remoteaccess.Authority
	// Explicit reads retain bounded immutable evidence, never domain state.
	performanceArchive string
	inspections        inspect.Store
	diagnosticWG       sync.WaitGroup // registered under mu; joined before workspace DB close
	watch              commandWatch
	update             updateRuntime
	access             *shellaccess.Shared // the one administrator approval
}

// coreGoroutineLimit bounds one goroutine dump in a diagnostics report.
const coreGoroutineLimit = 2 << 20

func New(factory Factory, receiptPath string) (*Runtime, error) {
	if factory == nil {
		return nil, errors.New("core workspace factory is required")
	}
	journal, err := receipts.Open(receiptPath)
	if err != nil {
		return nil, err
	}
	analysis, err := governor.New(governor.Limits{
		// Workspace quotas stay authoritative on small machines too. This
		// shared backstop limits process count, not CPU or RSS usage.
		MaxProcesses: setting.MaxLanguageServers, MaxWaiting: 256,
	})
	if err != nil {
		_ = journal.Close()
		return nil, err
	}
	return &Runtime{factory: factory, foreignHistory: sessionimport.NewIndex(filepath.Dir(receiptPath)), lifetime: lifetimePolicy{buildID: buildinfo.ExecutableID()}, receipts: journal, performanceArchive: perfdata.ArchivePathIn(filepath.Dir(receiptPath)), workspaces: make(map[string]*actor), clients: make(map[string]*Connection), epochs: make(map[string]uint64), creating: make(map[string]*workspaceCreation), sessions: make(map[string]*Connection), uploads: NewReferenceUploads(filepath.Join(filepath.Dir(receiptPath), "media-staging")), analysisGovernor: analysis, access: shellaccess.NewShared()}, nil
}

// SetPromptHistory installs the one application-owned history before clients
// attach. Shells receive value snapshots, never another whole-file writer.
func (r *Runtime) SetPromptHistory(store *prompthistory.Store, path string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(r.clients) != 0 || len(r.workspaces) != 0 || len(r.creating) != 0 {
		return errors.New("prompt history must be installed before serving clients")
	}
	if store == nil || path == "" {
		return errors.New("prompt history owner and path are required")
	}
	r.history, r.historyPath = store, path
	return nil
}

// Connection is one client session. It outlives any one carrier for the
// session grace period. Domain replication belongs exclusively to topics;
// bounded private admission never delays the actor or evicts owner requests.
type Connection struct {
	sessionState
	runtime            *Runtime
	Owner              coreprotocol.Owner
	mu                 sync.Mutex
	attached           map[string]*actor
	savePermissions    map[string]savePermission
	elevation          *saveElevation
	privateEffects     chan coreprotocol.SessionEvent
	privateMu          sync.Mutex
	privateBytes       int
	done               chan struct{}
	ctx                context.Context
	cancel             context.CancelFunc
	closeComplete      chan struct{}
	closing            bool // protected by carrierMu
	controls           chan coreprotocol.ControlEnvelope
	controlRegistered  map[string]bool
	controlExternal    map[string]map[control.Effect]bool
	controlTargets     map[string]*control.ShellOwner
	controlReceipts    map[string]*controlReceipt
	controlOutstanding int
	controlBytes       int
	// Immutable after handshake admission. A resumed carrier never widens this
	// session's original authority.
	principal remoteaccess.Principal
	localHost bool
}

func (r *Runtime) Connect(clientID string) (*Connection, error) {
	if !validID(clientID) || strings.HasPrefix(clientID, "lsp:") {
		return nil, errors.New("invalid client identity")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.draining || r.stopping {
		return nil, errors.New("core is closed")
	}
	if r.clients[clientID] != nil {
		return nil, errors.New("client identity already connected")
	}
	r.epochs[clientID]++
	c := &Connection{runtime: r, Owner: coreprotocol.Owner{ClientID: clientID, Epoch: r.epochs[clientID]}, attached: make(map[string]*actor), privateEffects: make(chan coreprotocol.SessionEvent, coreprotocol.SessionPrivateMaxOutstanding), done: make(chan struct{}), closeComplete: make(chan struct{})}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	c.controls = make(chan coreprotocol.ControlEnvelope, coreprotocol.ControlMaxOutstanding)
	c.controlRegistered = make(map[string]bool)
	c.controlExternal = make(map[string]map[control.Effect]bool)
	c.controlTargets = make(map[string]*control.ShellOwner)
	c.controlReceipts = make(map[string]*controlReceipt)
	c.id, c.secret = randomSecret(), randomSecret()
	r.clients[clientID] = c
	r.sessions[c.id] = c
	return c, nil
}

func NewClientID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(value[:])
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > 256 {
		return false
	}
	for _, r := range id {
		if r < 33 || r > 126 {
			return false
		}
	}
	return true
}

func (c *Connection) Done() <-chan struct{} { return c.done }

func (c *Connection) Close() {
	c.closeCarrier(nil)
}

// closeCarrier ends the session only if expected still owns it. A delayed FIN
// from a replaced carrier must never revoke the resumed owner's authority.
func (c *Connection) closeCarrier(expected corewire.Conn) {
	c.carrierMu.Lock()
	if c.closing {
		c.carrierMu.Unlock()
		<-c.closeComplete
		return
	}
	if expected != nil && c.carrier != expected {
		c.carrierMu.Unlock()
		return
	}
	c.closing = true
	c.cancel()
	close(c.done)
	if c.grace != nil {
		c.grace.Stop()
	}
	carrier, control := c.carrier, c.control
	c.carrier, c.control = nil, nil
	c.carrierMu.Unlock()
	defer close(c.closeComplete)
	if c.runtime.remote != nil && c.localHost {
		c.runtime.remote.HidePairing(c.Owner)
	}
	c.mu.Lock()
	owners := c.attached
	c.attached = make(map[string]*actor)
	c.detachControlsLocked("")
	c.mu.Unlock()
	c.DetachCapabilityHosts("")
	for _, owner := range owners {
		c.stopWorkspaceTopics(owner.id)
		owner.unsubscribe(c)
	}
	c.runtime.mu.Lock()
	if c.runtime.clients[c.Owner.ClientID] == c {
		delete(c.runtime.clients, c.Owner.ClientID)
	}
	delete(c.runtime.sessions, c.id)
	for token, preview := range c.runtime.deletionPreviews {
		if preview.owner == c.Owner {
			delete(c.runtime.deletionPreviews, token)
		}
	}
	c.runtime.mu.Unlock()
	if carrier != nil {
		// Cleanup precedes the receipt. The peer consumes SessionEnd and
		// closes its carrier, proving the queued message reached it. A lost
		// or hostile peer cannot hold runtime shutdown indefinitely.
		timer := time.AfterFunc(coreprotocol.SessionDrainTimeout(carrier.RTT()), func() { _ = carrier.Close() })
		defer timer.Stop()
		if control != nil && send(control, &coreprotocol.SessionEnd{Reason: "session ended by the core"}) == nil {
			_ = control.CloseWrite()
			<-carrier.Done()
		}
		_ = carrier.Close()
	}
}

// offerClipboard admits the whole immutable offer or refuses it. It cannot
// evict an accepted offer, control request or capability-host request.
func (c *Connection) offerClipboard(workspaceID string, offer coreprotocol.TerminalClipboard) bool {
	c.privateMu.Lock()
	defer c.privateMu.Unlock()
	select {
	case <-c.done:
		return false
	default:
	}
	size := clipboardBytes(offer)
	if len(c.privateEffects) >= coreprotocol.SessionPrivateMaxOutstanding || size > coreprotocol.SessionPrivateMaxBytes-c.privateBytes {
		return false
	}
	offer.Clipboard = slices.Clone(offer.Clipboard)
	for i := range offer.Clipboard {
		offer.Clipboard[i] = bytes.Clone(offer.Clipboard[i])
	}
	c.privateBytes += size
	c.privateEffects <- coreprotocol.SessionEvent{WorkspaceID: workspaceID, TerminalClipboard: &offer}
	return true
}

func clipboardBytes(offer coreprotocol.TerminalClipboard) int {
	size := len(offer.TerminalID) + 32
	for _, value := range offer.Clipboard {
		size += len(value) + 8
	}
	return size
}

func (c *Connection) takePrivateEffect(event coreprotocol.SessionEvent) {
	c.privateMu.Lock()
	c.privateBytes -= clipboardBytes(*event.TerminalClipboard)
	c.privateMu.Unlock()
}

func (r *Runtime) Close() error {
	r.closeUpdateRestart()
	r.stopMu.Lock()
	defer r.stopMu.Unlock()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return r.shutdownErr
	}
	r.closed = true
	r.analysisGovernor.Close()
	clients := make([]*Connection, 0, len(r.clients))
	for _, c := range r.clients {
		clients = append(clients, c)
	}
	r.mu.Unlock()
	var clientsClosed sync.WaitGroup
	for _, c := range clients {
		clientsClosed.Go(func() { ; c.Close() })
	}
	clientsClosed.Wait()
	r.diagnosticWG.Wait()
	r.factoryWG.Wait()
	r.mu.Lock()
	actors := make([]*actor, 0, len(r.workspaces))
	for _, a := range r.workspaces {
		actors = append(actors, a)
	}
	r.mu.Unlock()
	for _, a := range actors {
		a.close()
	}
	r.access.Close()
	if r.idleRelease != nil {
		r.idleRelease()
	}
	var analysisErr error
	if reserved := r.analysisGovernor.Snapshot().Counts.Reserved(); reserved != 0 {
		analysisErr = fmt.Errorf("analysis shutdown could not verify %d retained process reservation(s)", reserved)
	}
	r.shutdownErr = errors.Join(analysisErr, r.uploads.Close(), r.receipts.Close())
	return r.shutdownErr
}

func (r *Runtime) ClientCount() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.clients) }

func (c *Connection) Call(ctx context.Context, request coreprotocol.Request) coreprotocol.Response {
	result := c.Dispatch(ctx, request)
	select {
	case response := <-result:
		return response
	case <-ctx.Done():
		return rpccall.Fault(request, "outcome_pending", "request may have been admitted; inspect its receipt before retrying")
	case <-c.done:
		return rpccall.Fault(request, "outcome_uncertain", "connection closed; inspect its receipt before retrying")
	}
}

// Dispatch admits actor commands in caller order before returning. Network
// readers may await responses concurrently without reordering the admissions.
func (c *Connection) Dispatch(ctx context.Context, request coreprotocol.Request) <-chan coreprotocol.Response {
	ready := make(chan coreprotocol.Response, 1)
	finish := func(response coreprotocol.Response) <-chan coreprotocol.Response { ready <- response; return ready }
	request.Payload = bytes.Clone(request.Payload)
	if request.Owner != c.Owner || !validID(request.ID) {
		return finish(rpccall.Fault(request, "invalid_owner", "request owner or identity is invalid"))
	}
	if err := ctx.Err(); err != nil {
		return finish(rpccall.FaultOf(request, "cancelled", err))
	}
	c.runtime.mu.Lock()
	draining := c.runtime.draining || c.runtime.stopping
	c.runtime.mu.Unlock()
	if draining && request.Method != coreprotocol.CoreStatusMethod && request.Method != coreprotocol.GetReceipt {
		return finish(rpccall.Fault(request, "core_draining", "core is draining; only status and receipt observation remain available"))
	}
	select {
	case <-c.done:
		return finish(rpccall.Fault(request, "detached", "connection is closed"))
	default:
	}
	if len(request.Payload) > corewire.MaxMessage {
		return finish(rpccall.Fault(request, "invalid_request", "oversized request payload"))
	}
	if result, handled := c.dispatchRemote(ctx, request); handled {
		return finish(result)
	}
	if request.Method == coreprotocol.HistoryList || request.Method == coreprotocol.HistoryDelete {
		return c.dispatchApplicationHistory(ctx, request)
	}
	if startupMethod(request.Method) {
		return c.dispatchStartup(ctx, request)
	}
	if request.Method == coreprotocol.Attach {
		return finish(c.attach(ctx, request))
	}
	if request.Method == coreprotocol.ApplicationPreferencesSave {
		var in coreprotocol.ApplicationPreferencesRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return finish(rpccall.FaultOf(request, "invalid_request", err))
		}
		c.mu.Lock()
		host := c.localHost
		c.mu.Unlock()
		if !host {
			for _, edit := range in.Edits {
				if remotePreference(edit.Path) {
					return finish(rpccall.Fault(request, "forbidden", "remote admission settings require the authenticated local host"))
				}
			}
		}
	}
	if request.Method == coreprotocol.ControlShellRegister || request.Method == coreprotocol.ControlShellReply {
		return finish(c.controlMethod(request))
	}
	if request.Method == coreprotocol.CapabilityHostRegister || request.Method == coreprotocol.CapabilityHostReply {
		return finish(c.CapabilityHostMethod(request))
	}
	if request.Method == coreprotocol.QuestionControl {
		return c.QuestionControlMethod(ctx, request)
	}
	if request.Method == coreprotocol.SubmitControlInput {
		return c.ControlInputMethod(ctx, request)
	}
	if request.Method == coreprotocol.ControlClientRegister || request.Method == coreprotocol.ControlDescribe || request.Method == coreprotocol.ControlResolve || request.Method == coreprotocol.ControlExecute || request.Method == coreprotocol.ControlShells {
		return c.controlClientMethod(ctx, request)
	}
	if request.Method == coreprotocol.CoreMetricsMethod {
		var query metrics.Query
		if err := rpccall.DecodeRequest(request, &query); err != nil {
			return finish(rpccall.FaultOf(request, "invalid_request", err))
		}
		snapshot, err := metrics.TakeContext(ctx, query)
		if err != nil {
			return finish(rpccall.FaultOf(request, "metrics_unavailable", err))
		}
		return finish(rpccall.Respond(request, snapshot))
	}
	if request.Method == coreprotocol.CoreGoroutinesMethod {
		return finish(rpccall.Respond(request, coreprotocol.CoreGoroutines{Dump: string(logger.GoroutineDump(coreGoroutineLimit))}))
	}
	if request.Method == coreprotocol.CorePerformanceInspect || request.Method == coreprotocol.CoreDiagnosticsInspect {
		return c.dispatchDiagnostics(ctx, request)
	}
	if request.Method == coreprotocol.CoreStatusMethod || request.Method == coreprotocol.CoreShutdownMethod {
		return finish(c.runtime.coreMethod(ctx, c, request))
	}
	switch request.Method {
	case coreprotocol.UpdateCheckMethod, coreprotocol.UpdateInstallMethod, coreprotocol.UpdateRestartMethod, coreprotocol.UpdateRestartCancelMethod:
		return finish(c.runtime.updateMethod(c, request))
	}
	if request.Method == coreprotocol.GetReceipt {
		var query coreprotocol.ReceiptRequest
		if err := rpccall.DecodeRequest(request, &query); err != nil {
			return finish(rpccall.FaultOf(request, "invalid_request", err))
		}
		receipt, err := c.runtime.receipts.Lookup(ctx, c.Owner.ClientID, query.RequestID)
		if err != nil {
			return finish(rpccall.FaultOf(request, "receipt_unavailable", err))
		}
		return finish(rpccall.Respond(request, receipt))
	}
	if workspaceDeletionMethod(request.Method) {
		return c.dispatchWorkspaceDeletion(ctx, request)
	}
	c.mu.Lock()
	a := c.attached[request.WorkspaceID]
	c.mu.Unlock()
	if a == nil {
		return finish(rpccall.Fault(request, "not_attached", "workspace is not attached to this client"))
	}
	if request.Method == coreprotocol.Detach {
		c.mu.Lock()
		delete(c.attached, request.WorkspaceID)
		c.detachControlsLocked(request.WorkspaceID)
		c.mu.Unlock()
		c.DetachCapabilityHosts(request.WorkspaceID)
		c.stopWorkspaceTopics(request.WorkspaceID)
		a.unsubscribe(c)
		return finish(rpccall.Respond(request, coreprotocol.Empty{}))
	}
	select {
	case a.commands <- actorCommand{request: &request, client: c, result: ready}:
		return ready
	case <-ctx.Done():
		return finish(rpccall.FaultOf(request, "cancelled", ctx.Err()))
	case <-a.stop:
		return finish(rpccall.Fault(request, "closed", "workspace closed"))
	}
}

func (c *Connection) attach(ctx context.Context, request coreprotocol.Request) coreprotocol.Response {
	var input coreprotocol.AttachRequest
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		return rpccall.FaultOf(request, "invalid_request", err)
	}
	c.mu.Lock()
	localHost := c.localHost
	c.mu.Unlock()
	if input.Environment != nil && !localHost {
		return rpccall.FaultOf(request, "forbidden", usertext.InputError("Could not open the project. Remote shells cannot supply a local terminal environment. Connect without environment variables."))
	}
	if err := input.ValidateEnvironment(); err != nil {
		return rpccall.FaultOf(request, "invalid_request", err)
	}
	root, err := inspectProject(input.Root, input.Entry.Explicit)
	if err != nil {
		return rpccall.FaultOf(request, "project_folder_required", err)
	}
	// Cover creation, subscription and RecordAccess, not just the factory wait.
	// A cancelled factory may outlive this lease; deletion also checks creating.
	release, err := c.runtime.lockWorkspaceStorage(ctx, projectstore.ID(root))
	if err != nil {
		return rpccall.FaultOf(request, "workspace_unavailable", err)
	}
	defer release()
	key := sha256.Sum256([]byte(filepath.Clean(root)))
	id := hex.EncodeToString(key[:])
	r := c.runtime
	a, err := r.workspaceForEntry(ctx, id, root, input.Entry.FileOnly)
	if err != nil {
		return rpccall.FaultOf(request, "workspace_unavailable", err)
	}
	view, err := a.subscribe(ctx, c, input.Entry.FileOnly)
	if err != nil {
		return rpccall.FaultOf(request, "attach_failed", err)
	}
	// Attachment is the access boundary, including a return to a retained actor.
	// Persist off the actor loop; background work and catalog refresh never touch it.
	if err := a.accessDB.RecordAccess(ctx, time.Now()); err != nil {
		a.unsubscribe(c)
		return rpccall.FaultOf(request, "attach_failed", fmt.Errorf("record workspace access: %w", err))
	}
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		a.unsubscribe(c)
		return rpccall.Fault(request, "detached", "connection closed during attach")
	default:
	}
	c.attached[id] = a
	// The last successful same-host attach supplies this workspace's base for
	// new terminals. Absent/remote attaches and detach leave it unchanged. This
	// input is never journaled or included in the returned snapshot.
	if input.Environment != nil {
		a.ws.TermMgr.SetShellEnvironment(input.Environment)
	}
	c.mu.Unlock()
	if input.Environment != nil {
		// Peer forms observe the terminal launch environment of this workspace.
		// Only the topic worker searches the host; attach queues its derivation.
		_ = a.inspect(a.ctx, func() { a.queueState(coreprotocol.TopicSettings) })
	}
	// The first attach brings back terminals saved when an earlier core
	// stopped, with their buffers, after the shell environment is known.
	if terminals, logger := a.ws.Terminals, a.ws.Logger; terminals != nil {
		terminals.StartRevive(func(err error) {
			if logger != nil {
				logger.Warn("TERMINAL", "revive_failed", "error", err.Error())
			}
		})
	}
	return rpccall.Respond(request, coreprotocol.AttachResult{WorkspaceID: id, Epoch: c.Owner.Epoch, Revision: view.snapshot.Revision, View: view.snapshot, Topic: view.topic})
}

type workspaceCreation struct {
	done    chan struct{}
	actor   *actor
	err     error
	savedID string
}

func (r *Runtime) workspaceForEntry(ctx context.Context, id, root string, fileOnly bool) (*actor, error) {
	r.mu.Lock()
	if r.closed || r.draining || r.stopping {
		r.mu.Unlock()
		return nil, errors.New("core is closed")
	}
	if a := r.workspaces[id]; a != nil {
		r.mu.Unlock()
		return a, nil
	}
	creation := r.creating[id]
	if creation == nil {
		creation = &workspaceCreation{done: make(chan struct{}), savedID: projectstore.ID(root)}
		r.creating[id] = creation
		r.factoryWG.Go(func() {
			ws, err := r.factory(root)
			if err == nil && ws != nil {
				// Retained resources initialize before an actor or shell can read
				// them. This I/O belongs to the factory worker, never actor Update.
				ws.SetHistoryIndex(r.foreignHistory)
				ws.SetFileOnly(fileOnly)
				if ws.LSPMgr != nil {
					// Assembly may start a project producer as soon as analysis
					// policy is installed. Fence that admission before starting
					// assembly, not later when the watcher is constructed.
					// The watcher publishes reliable observation after its scan.
					ws.LSPMgr.SetProjectWatchReliable(false)
					r.toolsOnce.Do(func() { r.tools, r.toolsErr = openToolStore() })
					ws.LSPMgr.SetToolStore(r.tools)
				}
				if analysisErr := ws.InitializeAnalysisRuntime(r.analysisGovernor, id, rand.Text()); analysisErr != nil {
					ws.Status.Notify(statuscenter.NotificationRecord{Severity: statuscenter.SeverityWarning, Source: "analysis", Summary: "Could not check this folder", Detail: analysisErr.Error()})
				}
				initCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				initErr := ws.InitializeCoreResources(initCtx)
				if err := ws.FinishPendingSessionClears(initCtx, r.sessionPromptCleanup(ws.RootPath)); err != nil {
					ws.Status.Notify(statuscenter.NotificationRecord{Severity: statuscenter.SeverityWarning, Source: "session-clear", Summary: "Session cleanup needs attention", Detail: err.Error()})
				}
				cancel()
				if initErr != nil {
					if ws.Logger != nil {
						ws.Logger.Warn("CORE", "workspace_resources_failed", "error", initErr.Error())
					}
					ws.Status.Notify(statuscenter.NotificationRecord{Severity: statuscenter.SeverityError, Source: "workspace", Summary: "Workspace resources need attention", Detail: initErr.Error()})
				}
				if ws.Capabilities != nil {
					ws.Capabilities.SetHostDispatcher(r)
				}
			}
			r.mu.Lock()
			if err == nil && r.closed {
				err = errors.New("core is closed")
			}
			if err == nil {
				creation.actor = newActor(id, ws, r.receipts)
				creation.actor.projectTools = workspace.NewProjectToolSetupOwner(ws, r.tools)
				creation.actor.progress = r.publishProgress
				creation.actor.runtime = r
				r.workspaces[id] = creation.actor
			}
			creation.err = err
			if err == nil {
				delete(r.creating, id)
			}
			r.mu.Unlock()
			if err != nil && ws != nil {
				ws.CloseAllSessions()
				ws.Close()
			}
			if err != nil {
				// Failed construction still owns handles until cleanup has joined.
				// Deletion must keep seeing this exact opening resource lifetime.
				r.mu.Lock()
				delete(r.creating, id)
				r.mu.Unlock()
			}
			close(creation.done)
		})
	}
	r.mu.Unlock()
	select {
	case <-creation.done:
		return creation.actor, creation.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A peer can retain a private draft even after it disconnects. Once a
// second attachment has seen the session, a tab close is only a local hide.
type sessionCreator struct {
	owner  coreprotocol.Owner
	shared bool
}

type actorSubscription struct {
	ctx    context.Context
	cancel context.CancelFunc
}

type actor struct {
	// Session creators are exact transport epochs, never the focused shell.
	creators       map[string]sessionCreator
	privateClosing []string
	// activity is the last activity this actor's goroutine sampled for the
	// workspace overview. A read that finds the actor busy reports it instead
	// of dropping the workspace, so badges do not blink off during long steps.
	activity atomic.Pointer[projectstore.Activity]
	// statusVersion is the status-center version last announced to shells.
	statusVersion uint64
	lspVersion    uint64
	analysisTrust setting.WorkspaceAnalysis
	// jobCancels cancels exactly one requester's in-flight job.
	jobCancels map[string]context.CancelFunc
	// progress delivers request-scoped output to the requesting connection.
	progress     func(coreprotocol.Owner, coreprotocol.Progress)
	runtime      *Runtime
	projectTools *workspace.ProjectToolSetupOwner
	id           string
	ws           *workspace.Workspace
	// usage remembers what each session database contributed to the
	// Workspace panel's cost report, for the folder in usageDir.
	usage           *projectstore.UsageReader
	usageDir        string
	accessDB        *workspace.DB // immutable lifetime handle; sql.DB fences concurrent close
	receipts        *receipts.Journal
	commands        chan actorCommand
	ingress         chan agentstate.Event
	serviceEvents   chan any
	stop            chan struct{}
	done            chan struct{}
	once            sync.Once
	subscribers     map[*Connection]actorSubscription
	revision        uint64
	ctx             context.Context
	cancel          context.CancelFunc
	jobs            chan actorJobResult
	inFlight        int
	inputJobs       int // admitted SubmitInput jobs, counted in inFlight too
	independentJobs int // admitted jobs without session data, counted in inFlight too
	lifecycle       bool
	settingsBusy    bool
	settingsHolder  settingsHolder // what holds the settings lane while settingsBusy
	clearingSession bool           // excludes writes while the exact session owner is joined and removed
	historyBusy     bool           // owner-held restore exclusion through mutation and publication
	settingsQueue   []actorCommand
	controlQueue    []*actorControlCommand
	resourceLane    *resourcelane.Lane
	retiring        bool // actor-owned admission fence before off-actor shutdown
	idleFenced      bool
	controlWorkers  atomic.Int32
	// Independent read admission shares this actor's existing resource lifetime.
	// No read may retain ws services after saved-workspace retirement closes them.
	diagnosticMu      sync.Mutex
	diagnosticClosing bool
	diagnosticReads   sync.WaitGroup
	// terminalLane orders PTY effects independently of documents, files and
	// language servers, so their slow work never delays a keystroke.
	terminalLane     *resourcelane.Lane
	fileWatch        *filewatch.Watch
	listings         *filewatch.Listings // the folders that the shells show
	stopMutations    func()
	firstSaves       saveorder.Order
	stopGitFetch     func()
	documentReleases []document.Owner
	terminalReleases []func()
	maintenance      actorMaintenance
	attention        attentionState
	presence         map[coreprotocol.Owner]shellPresence // attached shells' reports; see presence.go
	topic            workspaceTopicState
	states           workspaceStates
	// executionReviews keeps the latest review of each execution for paging.
	executionReviews executionReviewCache
}

type actorCommand struct {
	fileOnly bool
	control  *actorControlCommand
	request  *coreprotocol.Request
	client   *Connection
	attach   *Connection
	detach   *Connection
	result   chan coreprotocol.Response
	view     chan attachedView
	inspect  func()
	// releaseTerminal belongs to the exact detach, even if the same
	// connection leaves and returns while the terminal lane is busy.
	releaseTerminal func()
	independent     bool // the job does not use session data
	// retire acknowledges the atomic quiescence/admission decision before the
	// loop exits. Its worker owns full off-actor resource shutdown afterward.
	retire func() bool
}

// notifyProjectFiles hands one ordered batch of disk events to the language
// servers (one notification each), then to first-save ordering and the text
// index.
func (a *actor) notifyProjectFiles(ctx context.Context, changes []filewatch.Change) {
	files := make([]lspclient.WatchedFile, len(changes))
	for i, change := range changes {
		files[i] = lspclient.WatchedFile{Path: change.Path, Type: change.Kind}
	}
	a.ws.LSPMgr.NotifyWatchedFiles(ctx, files)
	for _, change := range changes {
		if ctx.Err() != nil {
			return // the watch generation ended; its events are void
		}
		if change.Kind == 1 {
			a.firstSaves.Created(ctx, change.Path)
		}
		a.ws.TextIndex.Changed(change.Path)
	}
}

func newActor(id string, ws *workspace.Workspace, receipts *receipts.Journal) *actor {
	ctx, cancel := context.WithCancel(ws.Route().Context(context.Background()))
	a := &actor{ctx: ctx, cancel: cancel, jobs: make(chan actorJobResult, 16), id: id, ws: ws, receipts: receipts, commands: make(chan actorCommand, 128), ingress: make(chan agentstate.Event, 1024), stop: make(chan struct{}), done: make(chan struct{}), subscribers: make(map[*Connection]actorSubscription), revision: 1}
	a.accessDB = ws.WorkspaceDB
	a.resourceLane = resourcelane.New(ctx, 32)
	a.terminalLane = resourcelane.New(ctx, 32)
	a.serviceEvents = make(chan any, 256)
	// The listings read the disk on their own clock and after each change that
	// Crude makes. Watching the disk only makes them look sooner.
	a.listings = filewatch.NewListings(ws.RootPath,
		func(path string) ([]coreprotocol.ClientDirectoryEntry, error) {
			return browseClientDirectory(ctx, ws.RootPath, path, false)
		},
		func(changes ...coreprotocol.FileChange) { a.Send(changes) })
	a.stopMutations = fileio.OnMutation(a.listings.Wake)
	bus := eventbus.New()
	bus.SetSink(a)
	ws.SetEventBus(bus)
	ws.SetEventSender(a)
	a.startStateTopics()
	go a.run()
	// newActor runs in the workspace factory worker. Watcher setup/traversal
	// never executes on the actor or any shell's Update goroutine.
	// The text index builds on its own worker; the watch keeps it current.
	index := ws.TextIndex
	onDemand := ws.EffectiveAppSettings().Entry.DeferProjectScan()

	// A watch that lost events and recovered rebuilds the index, because
	// the changes it missed were never queued.
	const watchIssue = "project-file-observation"
	var watched bool // Coverage callbacks run in observation order.
	coverage := func(c filewatch.Coverage) {
		if c == (filewatch.Coverage{}) {
			// Lost events, not a lost root or an excluded folder: the
			// language servers recover from the files when observation
			// resumes.
			ws.LSPMgr.ProjectWatchGap()
		} else {
			ws.LSPMgr.SetProjectWatchReliable(c.Complete())
		}
		a.firstSaves.SetCoverage(c.Complete())
		switch {
		case c.RootLost:
			if index != nil {
				index.Close()
			}
			ws.Status.SetIssue(statuscenter.IssueSnapshot{ID: watchIssue, Severity: statuscenter.SeverityWarning, Summary: "The workspace folder changed", Detail: "Reopen the folder to watch its files."})
		case c.Excluded != "":
			ws.Status.SetIssue(statuscenter.IssueSnapshot{ID: watchIssue, Severity: statuscenter.SeverityWarning, Summary: "Crude cannot watch every folder", Detail: "Check access to this folder: " + c.Excluded + ". Crude will try again."})
		case c.Complete():
			ws.Status.ResolveIssue(watchIssue)
		}
		if c.Usable {
			if watched {
				index.Rescan()
			} else if !onDemand && index != nil {
				index.Start()
			}
			watched = true
		}
	}
	feed := filewatch.Feed{Publish: func(change coreprotocol.FileChange) { a.Send(change) }, Listings: a.listings, Notify: a.notifyProjectFiles,
		Documents: ws.LiveDocuments.WatchProject,
		Observe:   ws.LSPMgr.ObserveProjectFileChange, Coverage: coverage}
	var promotion *filewatch.Promotion
	if onDemand {
		promotion = &filewatch.Promotion{Analysis: ws.AnalysisDemand(), Demand: index.Demand()}
		if index != nil {
			promotion.OnDemandReady = index.Start
		}
	}
	watch, err := feed.Start(ws.RootPath, promotion)
	if err != nil {
		if ws.Logger != nil {
			ws.Logger.Warn("CORE", "file_watch_failed", "error", err.Error())
		}
		// A bridge can allow reads but not change notifications. Do not
		// blame permissions unless the filesystem actually denied access.
		detail := "The file tree stays current. Search and problems can miss changes from other programs. Reopen the folder to update them."
		if errors.Is(err, fs.ErrPermission) {
			detail = "Check access to this folder and its parent. Then reopen the folder."
		}
		ws.Status.SetIssue(statuscenter.IssueSnapshot{ID: watchIssue, Severity: statuscenter.SeverityWarning, Summary: "Crude cannot watch this folder", Detail: detail})
	} else {
		installed := make(chan struct{})
		select {
		case a.commands <- actorCommand{inspect: func() {
			a.fileWatch = watch
			close(installed)
		}}:
			select {
			case <-installed:
			case <-a.stop:
				watch.Close()
			}
		case <-a.stop:
			watch.Close()
		}
	}
	// Remote-tracking refs stay current for every attached shell; the fetch
	// moves .git refs, which the file watch above turns into a reconcile.
	a.stopGitFetch = ws.Git.StartAutoFetch(a.ctx)
	return a
}

// Backend ingress never depends on a client connection or presentation cadence.
func (a *actor) SendAgentEvent(kind string, data any) { a.SendAgentEventWithID(kind, data, "") }
func (a *actor) SendAgentEventWithID(kind string, data any, id string) {
	a.enqueue(agentstate.Event{Type: kind, Data: data, AgentID: id})
}
func (a *actor) SendAgentEventEnvelope(event turnloop.AgentEvent) {
	a.enqueue(agentstate.Event{Type: event.Type, Data: event.Data, AgentID: event.AgentID, Identity: event.Identity})
}
func (a *actor) enqueue(event agentstate.Event) {
	select {
	case <-a.stop:
		return
	default:
	}
	select {
	case a.ingress <- event:
	case <-a.stop:
	}
}

// Send receives service evidence independently of every shell. Only neutral
// typed facts are projected; PTY bytes remain in TerminalService.
func (a *actor) Send(message any) {
	a.SendContext(context.Background(), message)
}

// SendContext lets a service abandon a blocked handoff when its generation
// ends. Successfully enqueued messages remain ordered in the actor mailbox.
func (a *actor) SendContext(ctx context.Context, message any) bool {
	// Grid state has its own topic and pacing. PTY ingress must never wait on
	// the workspace actor or invalidate unrelated replicas for every read.
	if _, grid := message.(terminalruntime.ChangedMsg); grid {
		return true
	}
	select {
	case <-a.stop:
		return false
	case <-ctx.Done():
		return false
	default:
	}
	select {
	case a.serviceEvents <- message:
		return true
	case <-a.stop:
		return false
	case <-ctx.Done():
		return false
	}
}

func (a *actor) filesChanged(changes ...coreprotocol.FileChange) {
	if a.ws.ProjectContext != nil {
		a.ws.ProjectContext.Invalidate()
	}
	if history := a.ws.HistoryService; history != nil {
		for _, change := range changes {
			switch {
			case change.Resync:
				history.FilesLost()
			case !change.Git:
				history.FileChanged(change.Path)
			}
		}
	}
	a.broadcast(coreprotocol.Change{Files: changes})
}

func (a *actor) serviceEvent(message any) {
	var id string
	var effects *terminalruntime.EffectsMsg
	switch event := message.(type) {
	case coreprotocol.FileChange:
		a.filesChanged(event)
		return
	case []coreprotocol.FileChange:
		a.filesChanged(event...)
		return
	case terminalruntime.ExitedMsg:
		id = event.ID
		if _, kept := a.ws.TermMgr.Get(id); !kept {
			a.releaseTerminalViews(id)
		}
	case terminalruntime.RevivedMsg:
		id = event.ID
	case terminalruntime.RevivalFailedMsg:
		if a.ws.Logger != nil {
			a.ws.Logger.Warn("TERMINAL", "revival_save_failed", "error", event.Err)
		}
		return
	case terminalruntime.TitleMsg:
		id = event.ID
	case terminalruntime.EffectsMsg:
		id = event.ID
		effects = &event
	default:
		return
	}
	if effects == nil || effects.Effects.TitleChanged {
		a.queueState(coreprotocol.TopicTerminalInventory)
	}
	if effects != nil {
		shared := *effects
		shared.Effects.Replies, shared.Effects.Clipboard = nil, nil
		if shared.Effects.TitleChanged || shared.Effects.CWDChanged || shared.Effects.Title != "" || shared.Effects.CWD != "" || shared.Effects.Bell {
			a.queueTopic(coreprotocol.Change{TerminalEffects: &shared})
		}
	}
	a.revision++
	if effects == nil || len(effects.Effects.Clipboard) == 0 || a.ws.Terminals == nil {
		return
	}
	for subscriber := range a.subscribers {
		lease, ok := a.ws.Terminals.ControllerLease(id, terminalruntime.Controller{ClientID: subscriber.Owner.ClientID, Epoch: subscriber.Owner.Epoch})
		if !ok {
			continue
		}
		if !subscriber.offerClipboard(a.id, coreprotocol.TerminalClipboard{TerminalID: id, Generation: lease.Generation, Clipboard: effects.Effects.Clipboard}) {
			a.ws.Status.Notify(statuscenter.NotificationRecord{Severity: statuscenter.SeverityWarning, Source: "terminal", Summary: "Terminal clipboard offer refused", Detail: "The controlling shell's private inbox is full or the offer exceeds its 1 MiB limit. Copy again after the shell catches up."})
			a.queueState(coreprotocol.TopicStatus)
		}
	}
}

func (a *actor) run() {
	trackActorQueue(a, true)
	defer trackActorQueue(a, false)
	defer close(a.done)
	defer a.cancel()
	defer a.maintenance.stop()
	defer a.attention.stop()
	defer a.stopTopicPublication()
	// Capture the next broadcast before publishing the current version. A
	// mutation during publication closes that captured channel, so no generation
	// can be swallowed between a snapshot and the next select.
	_, statusChanged := a.ws.Status.Changed()
	_, lspChanged := a.ws.LSPMgr.Changed()
	// Language-server state first: it can raise status issues.
	a.publishLSPIfChanged()
	a.publishStatusIfChanged()
	a.refreshMaintenance()
	for {
		select {
		case <-a.stop:
			a.cancel()
			// Producers observe stop before session shutdown; completed worker results
			// are still consumed so no admitted producer can deadlock waiting for us.
			for a.inFlight > 0 {
				a.finishJob(<-a.jobs)
			}
			return
		case job := <-a.jobs:
			start := time.Now()
			a.finishJob(job)
			a.refreshMaintenance()
			method := ""
			if job.command.request != nil {
				method = job.command.request.Method
			}
			observeActorStep(start, "finish", method)
		case message := <-a.serviceEvents:
			start := time.Now()
			a.serviceEvent(message)
			observeActorStep(start, "service", message)
		case event := <-a.ingress:
			start := time.Now()
			if event.Type == "agent_session_title" {
				title, _ := event.Data.(string)
				a.recordProgramTitle(event.AgentID, title)
				continue
			}
			if notice, ok := workspace.NoticeFromEvent(event); ok {
				a.notice(notice)
				observeActorStep(start, "notice", event)
				continue
			}
			if reduced := a.ws.ApplyAgentEvent(event); reduced.Accepted {
				a.reduced(reduced)
				a.refreshMaintenance()
			}
			observeActorStep(start, "agent", event)
		case <-statusChanged:
			_, statusChanged = a.ws.Status.Changed()
			a.publishStatusIfChanged()
		case <-lspChanged:
			_, lspChanged = a.ws.LSPMgr.Changed()
			a.publishLSPIfChanged()
		case keys := <-a.attention.finished:
			a.attention.finished = nil
			for _, key := range keys {
				a.attention.sent[key] = true
			}
			// Status changes or a ripeness timer may have arrived during publish.
			if len(keys) != 0 {
				a.evaluateAttention(time.Now())
			} else {
				a.attention.retryLater()
			}
		case now := <-a.attention.ready:
			a.evaluateAttention(now)
		case due := <-a.maintenance.ready:
			a.maintain(due)
		case <-a.topic.ready:
			_ = a.flushTopic()
		case command := <-a.commands:
			start := time.Now()
			retired := a.runCommand(command)
			observeActorStep(start, "request", commandKind(command))
			if retired {
				return
			}
			a.refreshMaintenance()
		}
	}
}

// actorMaintenance has no idle deadline. Only queued tool dwell transitions or
// a detached resource release refused by a bounded lane need the
// existing 100 ms retry/advance bound. Conversation remains the pending owner;
// inspect it after semantic ingress/jobs, never from an idle polling clock.
type actorMaintenance struct {
	timer *time.Timer
	ready <-chan time.Time
}

func (a *actor) maintain(due time.Time) {
	start := time.Now()
	coreMaintenanceWait.Observe(start.Sub(due))
	a.maintenance.ready = nil
	a.drainDocumentReleases()
	a.drainTerminalReleases()
	if reduced := a.ws.AdvanceAgentState(start); reduced.Accepted {
		a.reduced(reduced)
	}
	a.refreshMaintenance()
	observeActorStep(start, "maintenance", nil)
}

func (m *actorMaintenance) stop() {
	if m.timer != nil {
		m.timer.Stop()
	}
	m.ready = nil
}

func (a *actor) refreshMaintenance() {
	pending := len(a.documentReleases) > 0 || len(a.terminalReleases) > 0
	if !pending && a.ws.AgentMgr != nil {
		for _, node := range a.ws.AgentMgr.AllNodes() {
			if node.State != nil && node.State.Messages.HasPendingToolLifecycles() {
				pending = true
				break
			}
		}
	}
	if !pending {
		a.maintenance.stop()
		return
	}
	if a.maintenance.ready != nil {
		return
	}
	if a.maintenance.timer == nil {
		a.maintenance.timer = time.NewTimer(100 * time.Millisecond)
	} else {
		a.maintenance.timer.Reset(100 * time.Millisecond)
	}
	a.maintenance.ready = a.maintenance.timer.C
}

func commandKind(command actorCommand) string {
	switch {
	case command.request != nil:
		return command.request.Method
	case command.retire != nil:
		return "retire"
	case command.control != nil:
		return "control"
	case command.inspect != nil:
		return "inspect"
	case command.attach != nil:
		return "attach"
	case command.detach != nil:
		return "detach"
	}
	return ""
}

// runCommand admits or answers one actor command and reports whether the
// actor retired.
func (a *actor) runCommand(command actorCommand) (retired bool) {
	if command.retire != nil {
		return command.retire()
	}
	if command.control != nil {
		if a.idleFenced {
			c := command.control
			err := errors.New("core shutdown owns workspace admission")
			switch {
			case c.resolve != nil:
				c.resolve <- controlResolveResult{err: err}
			case c.observe != nil:
				c.observe <- controlObserveResult{found: true, result: failedControl(*c.request, control.Unavailable, err.Error())}
			default:
				c.result <- failedControl(*c.request, control.Unavailable, err.Error())
			}
			return false
		}
		a.admitControl(command.control)
		return false
	}
	if command.inspect != nil {
		command.inspect()
		return false
	}
	if command.attach != nil {
		if !command.fileOnly {
			a.openProjectFolder()
		}
		if command.fileOnly && a.ws.LiveDocuments != nil {
			a.ws.LiveDocuments.SetFileOnlyOwner(document.Owner{ClientID: command.attach.Owner.ClientID, Epoch: command.attach.Owner.Epoch})
		}
		a.listings.Attach(command.attach.Owner)
		for id, creator := range a.creators {
			if creator.owner != command.attach.Owner && !creator.shared {
				creator.shared = true
				a.creators[id] = creator
			}
		}
		if _, ok := a.subscribers[command.attach]; !ok {
			ctx, cancel := context.WithCancel(a.ctx)
			a.subscribers[command.attach] = actorSubscription{ctx, cancel}
		}
		a.evaluateAttention(time.Now())
		// The view names its place in the workspace topic, so that the shell
		// follows from there and does not get the same view a second time.
		view := attachedView{}
		if a.flushTopic() == nil {
			view.topic = a.topic.hub.Sequence()
		}
		view.snapshot = a.snapshot()
		command.view <- view
		return false
	}
	if command.detach != nil {
		a.listings.Detach(command.detach.Owner)
		a.fileWatch.Prune()
		if subscription, ok := a.subscribers[command.detach]; ok {
			subscription.cancel()
		}
		delete(a.subscribers, command.detach)
		a.endPrivateSessions(command.detach)
		a.forgetPresence(command.detach.Owner)
		a.evaluateAttention(time.Now())
		if command.releaseTerminal != nil {
			a.terminalReleases = append(a.terminalReleases, command.releaseTerminal)
			a.drainTerminalReleases()
		}
		if a.ws.LiveDocuments != nil {
			a.ws.LiveDocuments.Detach(document.Owner{ClientID: command.detach.Owner.ClientID, Epoch: command.detach.Owner.Epoch})
		}
		a.documentReleases = append(a.documentReleases, document.Owner{ClientID: command.detach.Owner.ClientID, Epoch: command.detach.Owner.Epoch})
		a.drainDocumentReleases()
		return false
	}
	if !a.validClient(command.client) {
		command.result <- rpccall.Fault(*command.request, "detached", "request attachment is stale")
		return false
	}
	if serializedSettings(command.request.Method) && a.settingsBusy {
		if len(a.settingsQueue) >= 16 {
			command.result <- rpccall.Fault(*command.request, "busy", "settings queue is full")
		} else {
			a.queueSettings(command)
		}
		return false
	}
	if a.startJob(command) {
		return false
	}
	command.result <- a.execute(*command.request)
	return false
}

func (a *actor) openProjectFolder() {
	if a.ws.SetFileOnly(false) {
		a.queueState(coreprotocol.TopicSettings)
		a.queueState(coreprotocol.TopicLSP)
	}
}

func (a *actor) changed(ids []string) {
	a.broadcast(coreprotocol.Change{Agents: slices.Clone(ids)})
}

// publishOpenedFamily publishes the same restored inventory a new shell
// would receive in its snapshot. Children installed during a passive open
// emit no live agent events of their own.
func (a *actor) publishOpenedFamily(rootID string) {
	a.bindControlSessions()
	var ids []string
	var visit func(*agentstate.Node)
	visit = func(node *agentstate.Node) {
		if node == nil {
			return
		}
		ids = append(ids, node.ID)
		for _, child := range node.Children {
			visit(child)
		}
	}
	visit(a.ws.AgentMgr.Node(rootID))
	a.broadcast(coreprotocol.Change{Agents: ids, Sessions: true})
}

// reduced publishes one accepted reduction with its effects, so every shell
// presents exactly what the single semantic reducer decided.
func (a *actor) reduced(reduction workspace.AgentReduction) {
	if reduction.Effects.Done != nil || reduction.Effects.Error != nil {
		a.enqueuePlanInvestigationCleanup(reduction.AgentID)
	}
	reduction.ChangedAgents = slices.Clone(reduction.ChangedAgents)
	a.broadcast(coreprotocol.Change{Agents: slices.Clone(reduction.ChangedAgents), Reductions: []workspace.AgentReduction{reduction}})
}

func (a *actor) notice(notice workspace.AgentNotice) {
	change := coreprotocol.Change{Notices: []workspace.AgentNotice{notice}}
	if a.ws.ApplyAgentNotice(notice) {
		change.Agents = []string{notice.AgentID}
	}
	if notice.Type == workspace.NoticeMemorySaved && notice.SummaryChanged {
		a.queueState(coreprotocol.TopicRegistry)
	}
	if notice.Type == workspace.NoticeAsyncCommandStatus && len(notice.Commands) > 0 && !slices.ContainsFunc(notice.Commands, func(info commandrun.Info) bool { return info.Status == commandrun.AsyncRunning }) {
		a.enqueuePlanInvestigationCleanup(notice.AgentID)
	}
	a.broadcast(change)
}

func (a *actor) broadcast(change coreprotocol.Change) {
	old := a.revision
	a.revision++
	change.WorkspaceID, change.BaseRevision, change.Revision = a.id, old, a.revision
	a.queueTopic(change)
}

// attachedView is what a new shell starts from. topic is the last publication
// of the workspace topic that the snapshot contains.
type attachedView struct {
	snapshot coreprotocol.WorkspaceSnapshot
	topic    uint64
}

func (a *actor) subscribe(ctx context.Context, c *Connection, fileOnly bool) (attachedView, error) {
	ch := make(chan attachedView, 1)
	select {
	case a.commands <- actorCommand{attach: c, view: ch, fileOnly: fileOnly}:
	case <-ctx.Done():
		return attachedView{}, ctx.Err()
	case <-a.stop:
		return attachedView{}, errors.New("workspace closed")
	}
	select {
	case view := <-ch:
		return view, nil
	case <-ctx.Done():
		a.unsubscribe(c)
		return attachedView{}, ctx.Err()
	case <-a.stop:
		return attachedView{}, errors.New("workspace closed")
	}
}
func (a *actor) unsubscribe(c *Connection) {
	if a.projectTools != nil {
		a.projectTools.Detach(document.Owner{ClientID: c.Owner.ClientID, Epoch: c.Owner.Epoch})
	}
	if a.runtime != nil {
		a.runtime.codeTools.detach(c.Owner, a.id)
	}
	if a.runtime != nil && a.runtime.uploads != nil {
		a.runtime.uploads.Detach(c.Owner, a.id)
	}
	// Service fences happen independently of the bounded actor mailbox. They
	// invalidate delayed acquisitions, not merely currently held leases.
	command := actorCommand{detach: c}
	if a.ws.Terminals != nil {
		command.releaseTerminal = a.ws.Terminals.BeginDetach(terminalruntime.Controller{ClientID: c.Owner.ClientID, Epoch: c.Owner.Epoch})
	}
	if a.ws.LiveDocuments != nil {
		a.ws.LiveDocuments.Detach(document.Owner{ClientID: c.Owner.ClientID, Epoch: c.Owner.Epoch})
	}
	select {
	case a.commands <- command:
	case <-a.stop:
	}
}
func (a *actor) close() {
	a.once.Do(func() {
		a.diagnosticMu.Lock()
		a.diagnosticClosing = true
		a.diagnosticMu.Unlock()
		close(a.stop)
		if a.projectTools != nil {
			a.projectTools.Close()
		}
		a.stopMutations()
		a.listings.Close()
		a.fileWatch.Close()
		a.firstSaves.SetCoverage(false)
		if a.ws.TextIndex != nil {
			a.ws.TextIndex.Close()
		}
		if a.stopGitFetch != nil {
			a.stopGitFetch()
		}
		<-a.done
		a.diagnosticReads.Wait()
		a.states.wg.Wait()
		a.resourceLane.Close()
		a.terminalLane.Close()
		for _, release := range a.terminalReleases {
			release()
		}
		for _, owner := range a.documentReleases {
			if a.ws.LiveDocuments != nil {
				a.ws.LiveDocuments.ReleaseDetached(owner)
			}
		}
		// On update, a window may already hold the exact ID it will reopen.
		// Keep open sessions (including empty ones) through this close only.
		// All actor work has joined; no later session can miss retention.
		if a.runtime != nil && a.runtime.update.relaunching() {
			for id := range a.ws.SessionsByID {
				if backend := a.ws.BackendSession(id); backend != nil {
					backend.Retain()
				}
			}
		}
		a.ws.Close()
	})
}

// Both RPC and control claims run on the terminal lane. Once the actor has
// removed the subscriber, a FIFO release follows every claim it admitted.
// Private output opens run independently and check the cancelled subscription
// under the service lock before installing a viewer.
func (a *actor) drainTerminalReleases() {
	for len(a.terminalReleases) > 0 {
		release := a.terminalReleases[0]
		if !a.terminalLane.Submit(func(context.Context) { release() }) {
			return
		}
		a.terminalReleases[0] = nil
		a.terminalReleases = a.terminalReleases[1:]
	}
}

// Detached epochs are fenced immediately; ordered final resource release must
// never make the actor wait for a disk save holding the document mutation lock.
func (a *actor) drainDocumentReleases() {
	for len(a.documentReleases) > 0 {
		owner := a.documentReleases[0]
		docs := a.ws.LiveDocuments
		if docs == nil {
			a.documentReleases = a.documentReleases[1:]
			continue
		}
		if !a.resourceLane.Submit(func(context.Context) { docs.ReleaseDetached(owner) }) {
			return
		}
		a.documentReleases = a.documentReleases[1:]
	}
}

func decode(raw []byte, value coreprotocol.Target) error { return coreprotocol.Decode(raw, value) }

// payload encodes a request value in the encoding request already uses.
func payload[T any, P interface {
	*T
	coreprotocol.Value
}](request coreprotocol.Request, value T) ([]byte, error) {
	if request.JSON {
		return json.Marshal(value)
	}
	return coreprotocol.Marshal(P(&value))
}

// wire boxes a result for a method that chooses its result type at run time;
// the compiler still checks that the type has a generated codec.
func wire[T any, P interface {
	*T
	coreprotocol.Value
}](value T) coreprotocol.Value {
	return P(&value)
}

// wired boxes the (result, error) pair a multiplexed method's call returns.
func wired[T any, P interface {
	*T
	coreprotocol.Value
}](value T, err error) (coreprotocol.Value, error) {
	return P(&value), err
}

// wiredList boxes a (slice, error) pair as the named collection L.
func wiredList[L ~[]E, E any, P interface {
	*L
	coreprotocol.Value
}](values []E, err error) (coreprotocol.Value, error) {
	list := L(values)
	return P(&list), err
}

// resultValue reads a typed result back from an in-core response.
func resultValue[T any](response coreprotocol.Response) (T, bool) {
	switch v := response.Value.(type) {
	case T:
		return v, true
	case *T:
		if v != nil {
			return *v, true
		}
	}
	var zero T
	return zero, false
}

func (a *actor) execute(request coreprotocol.Request) coreprotocol.Response {
	if request.Method == coreprotocol.AgentChanges {
		var query coreprotocol.AgentChangesRequest
		if err := rpccall.DecodeRequest(request, &query); err != nil {
			return rpccall.FaultOf(request, "invalid_request", err)
		}
		out := coreprotocol.AgentChangesResult{Revision: a.revision}
		known := make(map[string]bool)
		for _, state := range a.ws.AgentStateSnapshots().Agents {
			known[state.ID] = true
			node := a.ws.AgentMgr.Node(state.ID)
			out.Agents = append(out.Agents, coreprotocol.AgentDelta{State: state, Conversation: node.State.Messages.ChangesSince(query.Revisions[state.ID])})
		}
		for id := range query.Revisions {
			if !known[id] {
				out.Removed = append(out.Removed, id)
			}
		}
		return rpccall.Respond(request, out)
	}
	if request.Method == coreprotocol.Snapshot {
		return rpccall.Respond(request, a.snapshot())
	}
	if request.Method == coreprotocol.SessionSnapshots {
		return rpccall.Respond(request, coreprotocol.SessionSnapshotList(a.sessionSnapshots()))
	}
	if result, ok := a.executeOwner(request); ok {
		return result
	}

	switch request.Method {
	case coreprotocol.NewSession, coreprotocol.OpenSession, coreprotocol.ForkSession, coreprotocol.EnsureSession, coreprotocol.SubmitInput, coreprotocol.SteerInput, coreprotocol.Decide, coreprotocol.CancelAgent:
	default:
		return rpccall.Fault(request, "unknown_method", "method is not offered by this core")
	}
	prior, fresh, err := a.receipts.Begin(context.Background(), request)
	if err != nil {
		return rpccall.FaultOf(request, "receipt_failed", err)
	}
	if !fresh {
		if prior.State == "completed" {
			return prior.Response
		}
		return rpccall.Fault(request, "outcome_"+prior.State, "operation is not safe to replay; inspect its retained receipt")
	}
	result := a.mutate(request)
	result.Revision = a.revision
	if err := a.receipts.Complete(context.Background(), request, result); err != nil {
		return rpccall.FaultOf(request, "outcome_uncertain", fmt.Errorf("effect may have completed; receipt publication failed: %w", err))
	}
	return result
}

func (a *actor) mutate(request coreprotocol.Request) coreprotocol.Response {
	switch request.Method {
	case coreprotocol.SteerInput:
		var input coreprotocol.InputRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return rpccall.FaultOf(request, "invalid_request", err)
		}
		if strings.TrimSpace(input.Text) == "" {
			return rpccall.Fault(request, "invalid_input", "only nonempty human input is accepted")
		}
		_, accepted, err := a.ws.AdmitAgentSteering(input.AgentID, humanInput(request, input))
		if err != nil {
			return rpccall.FaultOf(request, "steering_failed", err)
		}
		if accepted {
			a.changed([]string{input.AgentID})
		}
		return rpccall.Respond(request, coreprotocol.DecisionResult{Accepted: accepted})
	case coreprotocol.Decide:
		var input coreprotocol.DecisionRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return rpccall.FaultOf(request, "invalid_request", err)
		}
		if !a.ws.OwnsDecision(input.AgentID, input.BlockID) {
			return rpccall.Fault(request, "stale_decision", "decision no longer owns this pending block")
		}
		var accepted bool
		if input.Reject != "" {
			accepted = a.ws.RejectQuestion(input.AgentID, input.BlockID, input.Reject)
		} else if input.Choice != "" {
			if input.Choice != "allow" && input.Choice != "deny" && input.Choice != "always" && input.Choice != conversation.PlanInvestigationHostAllow && !conversation.ModelSwitchChoice(input.Choice) {
				return rpccall.Fault(request, "invalid_decision", "invalid permission choice")
			}
			accepted = a.ws.ResolveConfirmation(input.AgentID, input.BlockID, input.Choice)
		} else {
			accepted = a.ws.ResolveQuestion(input.AgentID, input.BlockID, input.Answers, input.Questions, input.References, input.Cancelled)
		}
		if accepted {
			a.changed([]string{input.AgentID})
		}
		return rpccall.Respond(request, coreprotocol.DecisionResult{Accepted: accepted})
	case coreprotocol.CancelAgent:
		var input coreprotocol.AgentRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return rpccall.FaultOf(request, "invalid_request", err)
		}
		node := a.ws.AgentMgr.Node(input.AgentID)
		if node == nil || node.State == nil || node.State.TurnIdentity.Generation != input.Generation {
			return rpccall.Fault(request, "stale_generation", "agent generation changed")
		}
		if input.OperationID != node.State.ActiveCompaction.OperationID {
			return rpccall.Fault(request, "stale_operation", "agent compaction operation changed")
		}
		// Stop applies only to live work; a parked recovery is stopped by
		// its own incident method. A Stop that arrives after the turn ended,
		// or repeats one in progress, changes nothing.
		if !node.State.HasCancellableWork() || !a.ws.CancelAgentWork(input.AgentID) {
			return rpccall.Respond(request, coreprotocol.DecisionResult{})
		}
		a.ws.BeginAgentCancellation(input.AgentID)
		a.changed([]string{input.AgentID})
		return rpccall.Respond(request, coreprotocol.DecisionResult{Accepted: true})
	}
	return rpccall.Fault(request, "unknown_method", fmt.Sprintf("unknown operation %q", request.Method))
}

func (a *actor) snapshot() coreprotocol.WorkspaceSnapshot {
	settings := a.ws.LoadAppSettings()
	view := coreprotocol.WorkspaceSnapshot{ID: a.id, Root: a.ws.RootPath, Username: a.ws.Username, StartedAt: a.ws.StartTime, Revision: a.revision, Agents: a.ws.SnapshotAgents().Agents,
		Settings: coreprotocol.ShellSettings{Theme: settings.Theme, Editor: settings.Editor, UI: settings.UI}}
	view.Sessions = a.sessionSnapshots()
	return view
}

// sessionSnapshots projects the session set without transcripts.
func (a *actor) sessionSnapshots() []coreprotocol.SessionSnapshot {
	var out []coreprotocol.SessionSnapshot
	for _, owner := range a.ws.Sessions {
		s := coreprotocol.SessionSnapshot{ID: owner.SessionID, AgentID: owner.AgentID, CreatedAt: owner.CreatedAt, HistoryBefore: owner.HistoryBefore}
		s.Incognito = owner.Incognito
		if owner.CanIncognito && owner.AgentState != nil && owner.AgentState.TurnIdentity.Generation == 0 {
			s.Creator = a.creators[owner.SessionID].owner
		}
		if owner.Settings != nil {
			effective := owner.Settings.Effective
			s.Settings = coreprotocol.SessionSettings{MainAgent: effective.SessionMainAgent, Model: effective.Model, ProviderID: effective.ProviderID, AccountID: effective.AccountID, ThinkingEffort: effective.ThinkingEffort, MultiAgent: effective.SessionMultiAgent}
		}
		if owner.RefStore != nil {
			s.References = owner.RefStore.ListReferences()
		}
		if backend := a.ws.BackendSession(owner.SessionID); backend != nil {
			full := publicSessionSet(backend.SettingsSnapshots())
			s.Full = &full
		}
		if err := a.ws.SessionConnectionIssue(owner.SessionID); err != nil {
			s.ConnectionIssue = cmp.Or(usertext.Reason(err), err.Error())
		}
		out = append(out, s)
	}
	return out
}

// TODO: explicit typed service dispatch can share startJob's bounded worker and
// finishJob's serialized application; remote payloads must never carry callbacks.
type actorJobResult struct {
	command   actorCommand
	apply     func() coreprotocol.Response
	finish    func() // owner-only release after publication and immutable receipt
	lifecycle bool
	journal   bool
	admitted  bool
	settings  bool
}

func (a *actor) validClient(c *Connection) bool {
	if c == nil || a.retiring || a.idleFenced {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
	}
	_, ok := a.subscribers[c]
	c.mu.Lock()
	attached := c.attached[a.id] == a
	c.mu.Unlock()
	c.runtime.mu.Lock()
	current := c.runtime.clients[c.Owner.ClientID] == c && c.runtime.epochs[c.Owner.ClientID] == c.Owner.Epoch
	c.runtime.mu.Unlock()
	return ok && current && attached
}

func humanInput(request coreprotocol.Request, input coreprotocol.InputRequest) provider.UserInput {
	target := control.Target{WorkspaceID: request.WorkspaceID, Shell: &control.ShellOwner{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}}
	return provider.UserInput{Text: input.Text, DisplayText: input.DisplayText, ReferenceIDs: slices.Clone(input.ReferenceIDs), AttachmentSpans: slices.Clone(input.AttachmentSpans), ControlTarget: &target,
		ContextParts: slices.Clone(input.ContextParts), ActivePaths: slices.Clone(input.ActivePaths),
		Origin: provider.OriginHuman, InternalID: "client-" + request.Owner.ClientID + "-" + request.ID}
}

func (a *actor) bindInputExecution(input *provider.UserInput, agentID string) {
	if input.ControlTarget == nil {
		return
	}
	if owner := a.ws.SessionForAgent(agentID); owner != nil {
		input.ControlTarget.SessionID = owner.SessionID
		if backend := a.ws.BackendSession(owner.SessionID); backend != nil {
			input.ControlTarget.ExecutionID = backend.ExecutionSelection().ID
		}
	}
}

// Bound prompt admission separately from general workspace operations. A
// burst across independent session databases must not exhaust the general lane.
const maxInputJobs = coreprotocol.SessionRetainedPrompts

func (a *actor) startJob(command actorCommand) bool {
	request := *command.request
	parent := a.ctx
	if request.Method == coreprotocol.CommandViewOpen {
		parent = a.subscribers[command.client].ctx
		if parent == nil {
			command.result <- rpccall.Fault(request, "detached", "request attachment is stale")
			return true
		}
	}
	clearMethod := request.Method == coreprotocol.SessionClearPreview || request.Method == coreprotocol.SessionClearApply
	historyRestore := request.Method == coreprotocol.HistoryApply
	if a.historyBusy && (request.Method == coreprotocol.NewSession || request.Method == coreprotocol.OpenSession || request.Method == coreprotocol.ForkSession || request.Method == coreprotocol.EnsureSession || request.Method == coreprotocol.SubmitInput || request.Method == coreprotocol.SteerInput || request.Method == coreprotocol.AgentRecover || request.Method == coreprotocol.AgentCompact || request.Method == coreprotocol.AgentPlanSettle) {
		command.result <- rpccall.Fault(request, "restore_busy", "history restore owns admission; input and work are retained")
		return true
	}
	closeAgent := request.Method == coreprotocol.TerminateAgent || request.Method == coreprotocol.CloseUnusedAgent
	lifecycle := request.Method == coreprotocol.SessionPin || request.Method == coreprotocol.AgentRename || request.Method == coreprotocol.SessionIncognito || request.Method == coreprotocol.NewSession || request.Method == coreprotocol.OpenSession || request.Method == coreprotocol.ForkSession || request.Method == coreprotocol.EnsureSession || closeAgent
	// The person's answer to an open question is a message like every other one.
	answer, answers := a.questionAnswer(request)
	input := request.Method == coreprotocol.SubmitInput || answers
	service, serviceKnown := a.prepareService(request)
	resource, resourceKnown := a.prepareClientResource(request, command.client)
	if resourceKnown {
		service, serviceKnown = resource, true
	}
	files, filesKnown := a.prepareFiles(request)
	if replace, known := a.prepareProjectReplace(request); known {
		files, filesKnown = replace, true
	}
	if clientFiles, known := a.prepareClientFiles(request); known {
		files, filesKnown = clientFiles, true
	}
	if filesKnown {
		service, serviceKnown = files, true
	}
	references, referencesKnown := a.prepareReferences(request)
	if referencesKnown {
		service, serviceKnown = references, true
	}
	settings, settingsApply, settingsKnown := a.prepareSettings(request)
	if preferences, apply, known := a.prepareWorkspacePreferences(request); known {
		settings, settingsApply, settingsKnown = preferences, apply, true
	}
	if settingsKnown {
		service, serviceKnown = settings, true
	}
	upload, uploadKnown := a.prepareUpload(request)
	if uploadKnown {
		service, serviceKnown = upload, true
	}
	// Owner preparation can reserve session work or reduce a lifecycle row.
	// Capacity and exact receipt replay checks must precede those effects.
	ownerKnown := ownerOperation(request.Method)
	lsp, lspKnown := a.prepareLSP(request)
	if lspKnown {
		service, serviceKnown = lsp, true
	}
	documentSave, documentSaveKnown := a.prepareDocumentSnapshotSave(request)
	if documentSaveKnown {
		service, serviceKnown = documentSave, true
	}
	// Files, terminals and language servers do not use session data, so they
	// go on while a session is cleared, and a clear does not wait for them.
	command.independent = resourceKnown || filesKnown || lspKnown
	if a.clearingSession && !command.independent {
		command.result <- rpccall.FaultOf(request, "session_clear_busy", usertext.InputError("A session is being cleared. Try again when it finishes."))
		return true
	}
	if !lifecycle && !historyRestore && !clearMethod && !input && request.Method != coreprotocol.ListSessions && !serviceKnown && !ownerKnown {
		return false
	}
	if input && a.inputJobs >= maxInputJobs || !input && a.inFlight-a.inputJobs >= 16 || lifecycle && a.lifecycle {
		command.result <- rpccall.Fault(request, "busy", "bounded workspace operation capacity is occupied; retry with a new request identity")
		return true
	}
	journal := request.Method != coreprotocol.ListSessions && request.Method != coreprotocol.SessionClearPreview && (request.Method == coreprotocol.ProjectToolsDecide || request.Method == coreprotocol.ReviewedEditApply || historyRestore || (!serviceKnown && !ownerKnown) || serviceMutation(request.Method) || resourceMutation(request.Method) || filesMutation(request.Method) || referenceMutation(request.Method) || settingsMutation(request.Method) || uploadMutation(request.Method) || ownerMutation(request.Method) || documentSnapshotSaveMutation(request.Method))
	if journal {
		prior, fresh, err := a.receipts.Begin(a.ctx, request)
		if err != nil {
			command.result <- rpccall.FaultOf(request, "receipt_failed", err)
			return true
		}
		if !fresh {
			if prior.State == "completed" {
				command.result <- prior.Response
			} else {
				command.result <- rpccall.Fault(request, "outcome_"+prior.State, "operation cannot be replayed")
			}
			return true
		}
	}
	if ownerKnown {
		service, serviceKnown = a.prepareOwner(request)
	}
	var historyApply func(coreprotocol.Response) error
	var historyFinish func()
	if historyRestore {
		service, historyApply, historyFinish = a.prepareHistoryApply(request)
		serviceKnown = true
	}
	// Each job has its own context so its requester can cancel exactly it.
	jobCtx, jobCancel := context.WithCancel(parent)
	if a.jobCancels == nil {
		a.jobCancels = make(map[string]context.CancelFunc)
	}
	a.jobCancels[jobKey(request)] = jobCancel
	fail := func(result coreprotocol.Response) bool {
		a.finishJob(actorJobResult{command: command, apply: func() coreprotocol.Response { return result }, journal: journal, finish: historyFinish})
		return true
	}
	var run func() func() coreprotocol.Response
	if clearMethod {
		service, finish, err := a.prepareClearService(request)
		if err != nil {
			return fail(sessionClearFault(request, err))
		}
		if finish != nil {
			historyFinish = func() { a.clearingSession = false }
		}
		run = func() func() coreprotocol.Response {
			result := service(jobCtx)
			return func() coreprotocol.Response {
				if finish != nil {
					finish()
				}
				return result
			}
		}
	} else if serviceKnown {
		run = func() func() coreprotocol.Response {
			result := service(jobCtx)
			return func() coreprotocol.Response {
				a.applyService(request, result)
				if resourceKnown {
					a.applyResource(request, result)
				}
				if historyApply != nil {
					if err := historyApply(result); err != nil {
						result.Error = coreprotocol.NewFault("publication_failed", fmt.Errorf("restore committed; inspect original receipt and safety snapshot: %w", err))
					}
				}
				if settingsApply != nil {
					settingsApply(result)
				}
				if (resourceKnown || filesKnown || referencesKnown || settingsKnown || uploadKnown || historyRestore) && journal && result.Error == nil {
					a.changed(nil)
				}
				if result.Error == nil {
					a.announceSettings(request.Method)
				}
				return result
			}
		}
	} else if request.Method == coreprotocol.SessionPin {
		var input coreprotocol.SessionPinRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return fail(rpccall.FaultOf(request, "invalid_request", err))
		}
		pin, err := a.ws.PrepareSessionPin(input.SessionID, input.Pinned)
		if err != nil {
			return fail(rpccall.FaultOf(request, "session_pin_failed", err))
		}
		a.lifecycle = true
		run = func() func() coreprotocol.Response {
			err := pin(jobCtx)
			return func() coreprotocol.Response {
				if err != nil {
					return rpccall.FaultOf(request, "session_pin_failed", err)
				}
				a.broadcast(coreprotocol.Change{Sessions: true})
				return rpccall.Respond(request, coreprotocol.Empty{})
			}
		}
	} else if request.Method == coreprotocol.AgentRename {
		var input coreprotocol.AgentRenameRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return fail(rpccall.FaultOf(request, "invalid_request", err))
		}
		op, err := a.ws.PrepareAgentRename(input.SessionID, input.ChildID, input.Previous, input.Name)
		if err != nil {
			return fail(rpccall.FaultOf(request, "rename_failed", err))
		}
		a.lifecycle = true
		run = func() func() coreprotocol.Response {
			err := op.Run(jobCtx)
			return func() coreprotocol.Response {
				if errors.Is(err, damagedsession.Err) {
					return rpccall.FaultOf(request, coreprotocol.FaultSessionDamaged, err)
				}
				if err != nil {
					return rpccall.FaultOf(request, "rename_failed", err)
				}
				ids := a.ws.ApplyAgentRename(op)
				a.broadcast(coreprotocol.Change{Agents: ids, Sessions: true})
				a.queueState(coreprotocol.TopicRegistry)
				a.queueState(coreprotocol.TopicBoard)
				return rpccall.Respond(request, coreprotocol.Empty{})
			}
		}
	} else if request.Method == coreprotocol.SessionIncognito {
		var input coreprotocol.IncognitoRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil || request.Owner.Epoch == 0 || a.creators[input.SessionID].owner != request.Owner {
			return fail(rpccall.FaultOf(request, "incognito_unavailable", usertext.InputError("Use a new empty agent in this window.")))
		}
		id := input.SessionID
		change, err := a.ws.PrepareIncognito(id, input.Enabled)
		if err != nil {
			return fail(rpccall.FaultOf(request, "incognito_unavailable", err))
		}
		if input.Enabled && !command.client.enrollPrivate(a, id) {
			return fail(rpccall.FaultOf(request, "detached", usertext.InputError("This window disconnected. Start a new session.")))
		}
		a.lifecycle = true
		run = func() func() coreprotocol.Response {
			err := change(jobCtx)
			return func() coreprotocol.Response {
				if err != nil {
					if input.Enabled {
						command.client.forgetPrivate(id)
					}
					return rpccall.FaultOf(request, "incognito_unavailable", err)
				}
				if !input.Enabled {
					command.client.forgetPrivate(id)
				}
				a.ws.ApplyIncognito(id, input.Enabled)
				a.broadcast(coreprotocol.Change{Sessions: true, Agents: []string{a.ws.SessionsByID[id].AgentID}})
				if a.creators[id].owner != request.Owner {
					a.retireIncognito(id)
				}
				return rpccall.Respond(request, coreprotocol.Empty{})
			}
		}
	} else if closeAgent {
		var input coreprotocol.AgentRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return fail(rpccall.FaultOf(request, "invalid_request", err))
		}
		node := a.ws.AgentMgr.Node(input.AgentID)
		if node == nil || node.State == nil || node.State.TurnIdentity.Generation != input.Generation {
			return fail(rpccall.Fault(request, "stale_generation", "agent generation changed"))
		}
		owner := a.ws.SessionForAgent(input.AgentID)
		if workspace.SessionIsErrand(owner) {
			return fail(rpccall.Fault(request, "agent_permanent", "Workspace Errand cannot be terminated"))
		}
		unused := request.Method == coreprotocol.CloseUnusedAgent
		var op *workspace.AgentCloseOperation
		if unused {
			if owner != nil && request.Owner.Epoch != 0 && a.validClient(command.client) &&
				a.creators[owner.SessionID] == (sessionCreator{owner: request.Owner}) {
				op = a.ws.PrepareUnusedAgentClose(input.AgentID)
			}
			if op == nil {
				return fail(rpccall.Respond(request, coreprotocol.DecisionResult{}))
			}
		} else {
			op = a.ws.PrepareAgentClose(input.AgentID)
		}
		a.lifecycle = true
		run = func() func() coreprotocol.Response {
			if unused {
				if !op.RunIfUnused(jobCtx) {
					return func() coreprotocol.Response { return rpccall.Respond(request, coreprotocol.DecisionResult{}) }
				}
			} else {
				op.Run()
			}
			return func() coreprotocol.Response {
				if !a.ws.ApplyAgentClose(op) {
					return rpccall.Fault(request, "stale_generation", "agent owner changed during close")
				}
				if node.Parent == nil && owner != nil {
					a.forgetSessionCreator(owner.SessionID)
				}
				a.ws.ForgetAgentInventory(input.AgentID)
				a.broadcast(coreprotocol.Change{Agents: []string{input.AgentID}, Sessions: node.Parent == nil})
				return rpccall.Respond(request, coreprotocol.DecisionResult{Accepted: true})
			}
		}
	} else if lifecycle {
		op, incognito, err := a.prepareInvocation(request)
		if err != nil {
			code := "session_failed"
			if errors.Is(err, session.ErrAccountRequired) {
				code = "account_required"
			} else if errors.Is(err, session.ErrModelRequired) {
				code = "model_required"
			}
			return fail(rpccall.FaultOf(request, code, err))
		}
		if incognito && (request.Owner.Epoch == 0 || !a.validClient(command.client)) {
			return fail(rpccall.FaultOf(request, "incognito_unavailable", usertext.InputError("Use a new empty agent in this window.")))
		}
		a.lifecycle = true
		run = func() func() coreprotocol.Response {
			result := op.Run(a.ctx)
			return func() coreprotocol.Response {
				out := a.ws.ApplyAgentSession(result)
				if out.Error != "" {
					code := "session_failed"
					switch {
					case out.Damaged:
						code = coreprotocol.FaultSessionDamaged
					case out.Missing:
						code = "session_missing"
					case out.NeedsAccount:
						code = "account_required"
					case out.NeedsModel:
						code = "model_required"
					}
					return coreprotocol.Response{ID: request.ID, Error: &coreprotocol.Fault{Code: code, Message: out.Error, Reason: out.Reason}}
				}
				if request.Method == coreprotocol.NewSession && a.validClient(command.client) {
					if a.creators == nil {
						a.creators = make(map[string]sessionCreator)
					}
					a.creators[out.SessionID] = sessionCreator{owner: request.Owner, shared: len(a.subscribers) > 1}
				}
				retire := false
				if incognito {
					// A window that left during the open never sees its
					// private agent, so it is erased like any other.
					retire = !command.client.enrollPrivate(a, out.SessionID)
				}
				a.publishOpenedFamily(out.OrchID)
				if retire {
					a.retireIncognito(out.SessionID)
				}
				return rpccall.Respond(request, *out)
			}
		}
	} else if input {
		var input coreprotocol.InputRequest
		if answers {
			input.AgentID, input.Text, input.ReferenceIDs = answer.agentID, answer.input.Text, answer.input.ReferenceIDs
		} else if err := rpccall.DecodeRequest(request, &input); err != nil {
			return fail(rpccall.FaultOf(request, "invalid_request", err))
		}
		if strings.TrimSpace(input.Text) == "" {
			return fail(rpccall.Fault(request, "invalid_input", "only nonempty human input is accepted"))
		}
		value := humanInput(request, input)
		value.QuestionID = answer.input.QuestionID
		respond := func(result coreprotocol.InputResult) coreprotocol.Response {
			if answers {
				return a.questionAnswered(request, answer, result)
			}
			return rpccall.Respond(request, result)
		}
		a.bindInputExecution(&value, input.AgentID)
		// Enter has one authoritative route. Shell activity is a lagging mirror,
		// so only the execution owner decides whether this input steers its live
		// run or goes through fresh/queued admission. A storage error is never a
		// confirmed refusal and cannot fall through to another publication.
		steering, steered, err := a.ws.AdmitAgentSteering(input.AgentID, value)
		if err != nil {
			return fail(rpccall.FaultOf(request, "steering_failed", err))
		}
		if steered {
			steering.DraftRevision = input.DraftRevision
			a.changed([]string{input.AgentID})
			return fail(respond(coreprotocol.InputResult{Status: workspace.InputAdmissionSteered, Receipt: steering}))
		}
		intent, err := a.ws.PrepareAgentInputAdmission(input.AgentID, value, input.DraftRevision)
		if err != nil {
			code := "input_rejected"
			if errors.Is(err, session.ErrInputOwnerBusy) {
				code = coreprotocol.InputBusy
			}
			return fail(rpccall.FaultOf(request, code, err))
		}
		owner := a.ws.SessionForAgent(input.AgentID)
		backend := a.ws.BackendSession(owner.SessionID)
		var labels []string
		if owner.RefStore != nil {
			for _, id := range input.ReferenceIDs {
				if ref, ok := owner.RefStore.Reference(id); ok {
					labels = append(labels, ref.DisplayName())
				}
			}
		}
		run = func() func() coreprotocol.Response {
			result := backend.CommitInputAdmission(a.ctx, intent)
			return func() coreprotocol.Response {
				if a.ws.ApplyAgentInputAdmission(intent, result, value, labels) {
					if !owner.Incognito {
						owner.CanIncognito = false
						delete(a.creators, owner.SessionID)
					}
					a.changed([]string{input.AgentID})
				}
				out := coreprotocol.InputResult{Status: result.Status, Receipt: result.Receipt}
				if result.Err != nil {
					out.Error = coreprotocol.NewFault("", result.Err)
				}
				return respond(out)
			}
		}
	} else {
		read := a.ws.SessionRegistryReader()
		run = func() func() coreprotocol.Response {
			out, err := read(a.ctx)
			return func() coreprotocol.Response {
				if err != nil {
					return rpccall.FaultOf(request, "session_registry_failed", err)
				}
				return rpccall.Respond(request, coreprotocol.SessionRegistry(out))
			}
		}
	}
	a.inFlight++
	if input {
		a.inputJobs++
	}
	if command.independent {
		a.independentJobs++
	}
	settingsExclusive := settingsKnown && serializedSettings(request.Method)
	if settingsExclusive {
		a.holdSettings(request.Method)
	}
	work := func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.RecoveredPanic("workspace command", recovered)
				a.jobs <- actorJobResult{command: command, admitted: true, lifecycle: lifecycle, settings: settingsExclusive, journal: journal, finish: historyFinish,
					apply: func() coreprotocol.Response {
						return rpccall.Fault(request, "outcome_uncertain", fmt.Sprintf("operation panicked: %v; inspect receipt before retrying", recovered))
					}}
			}
		}()
		apply := run()
		a.jobs <- actorJobResult{command: command, apply: apply, lifecycle: lifecycle, journal: journal, admitted: true, settings: settingsExclusive, finish: historyFinish}
	}
	if resourceKnown && request.Method != coreprotocol.TerminalWait || lspKnown && !independentLSPRead(request.Method) || historyRestore || (filesKnown && filesMutation(request.Method)) {
		lane := a.resourceLane
		if terminalMethod(request.Method) {
			lane = a.terminalLane
		}
		if !lane.Submit(func(context.Context) { work() }) {
			a.finishJob(actorJobResult{command: command, admitted: true, journal: journal, finish: historyFinish, apply: func() coreprotocol.Response { return rpccall.Fault(request, "cancelled", "resource owner is closing") }})
		}
	} else {
		go work()
	}
	return true
}

func (a *actor) finishJob(job actorJobResult) {
	defer a.drainIncognito()
	if job.finish != nil {
		defer job.finish()
	}
	if job.command.request != nil {
		key := jobKey(*job.command.request)
		if cancel := a.jobCancels[key]; cancel != nil {
			cancel()
			delete(a.jobCancels, key)
		}
	}
	// Validation failures were never admitted as workers.
	if job.lifecycle {
		a.lifecycle = false
	}
	if job.apply == nil {
		return
	}
	result := applyActorJob(job)
	// Effects of an applied job (an accepted prompt starting a turn) reach
	// shells now, not on the next tick.
	// Language-server state first: it can raise status issues.
	a.publishLSPIfChanged()
	a.publishStatusIfChanged()
	result.Revision = a.revision
	if job.journal {
		if err := a.receipts.Complete(context.Background(), *job.command.request, result); err != nil {
			result = rpccall.FaultOf(*job.command.request, "outcome_uncertain", fmt.Errorf("effect may have completed; receipt publication failed: %w", err))
		}
	}
	job.command.result <- result
	if job.admitted {
		a.inFlight--
		if job.command.request != nil && job.command.request.Method == coreprotocol.SubmitInput {
			a.inputJobs--
		}
		if job.command.independent {
			a.independentJobs--
		}
	}
	if job.settings {
		a.settingsBusy = false
		for len(a.settingsQueue) > 0 {
			command := a.settingsQueue[0]
			a.settingsQueue[0] = actorCommand{}
			a.settingsQueue = a.settingsQueue[1:]
			if a.ctx.Err() != nil || !a.validClient(command.client) {
				command.result <- rpccall.Fault(*command.request, "detached", "settings owner is no longer attached")
				continue
			}
			if !a.startJob(command) {
				command.result <- a.execute(*command.request)
			}
			if a.settingsBusy {
				break
			}
		}
		for !a.settingsBusy && len(a.controlQueue) > 0 {
			command := a.controlQueue[0]
			a.controlQueue[0] = nil
			a.controlQueue = a.controlQueue[1:]
			a.admitControl(command)
		}
	}
}

// A publication fault cannot terminate the retained actor or label a possibly
// committed effect as refused. The original request remains the receipt owner.
func applyActorJob(job actorJobResult) (result coreprotocol.Response) {
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.RecoveredPanic("command publication", recovered)
			var request coreprotocol.Request
			if job.command.request != nil {
				request = *job.command.request
			}
			result = rpccall.Fault(request, "outcome_uncertain", fmt.Sprintf("publication panicked: %v; inspect original receipt before retrying", recovered))
		}
	}()
	return job.apply()
}
