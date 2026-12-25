package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/internal/buildinfo"
	"crude/internal/retry"
	"crude/types/conversation"
	"crude/workspace"
	"crude/workspace/terminalruntime"
)

// lifetimePolicy is host-provided description and the shutdown trigger. The
// Runtime owns the facts (clients, workspaces, work); the host owns the policy.
type lifetimePolicy struct {
	mu              sync.Mutex
	server          bool
	grace           time.Duration
	started         time.Time
	shutdown        func()
	idleFrom        time.Time
	outside         OutsideServer
	buildID         string
	ownerGeneration string
}

func (r *Runtime) buildID() string {
	r.lifetime.mu.Lock()
	defer r.lifetime.mu.Unlock()
	return r.lifetime.buildID
}

// startedAt is when the host started this core, or zero before the host set
// its lifetime policy.
func (r *Runtime) startedAt() time.Time {
	r.lifetime.mu.Lock()
	defer r.lifetime.mu.Unlock()
	return r.lifetime.started
}

// SetBuildID records the executable identity reported by core.status.
func (r *Runtime) SetBuildID(id string) {
	r.lifetime.mu.Lock()
	r.lifetime.buildID = id
	r.lifetime.mu.Unlock()
}

// SetOwnerGeneration binds automatic handover to this daemon incarnation.
// The host installs it before accepting any connections.
func (r *Runtime) SetOwnerGeneration(generation string) {
	r.lifetime.mu.Lock()
	r.lifetime.ownerGeneration = generation
	r.lifetime.mu.Unlock()
}

// SetLifetimePolicy records the daemon mode reported by core.status and the
// callback invoked after an accepted core.shutdown. The callback must be
// asynchronous with respect to the Runtime (it normally cancels a context).
func (r *Runtime) SetLifetimePolicy(server bool, grace time.Duration, shutdown func()) {
	r.lifetime.mu.Lock()
	r.lifetime.server, r.lifetime.grace, r.lifetime.shutdown = server, grace, shutdown
	if r.lifetime.started.IsZero() {
		r.lifetime.started = time.Now()
	}
	r.lifetime.mu.Unlock()
}

// inspect runs fn on the workspace's serialized actor goroutine.
func (a *actor) inspect(ctx context.Context, fn func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan struct{})
	// Cancellation may abandon a queued inspection, but cannot let a running
	// callback write its caller's captured result after that caller returns.
	// 0: queued, 1: executing/complete, 2: cancelled before execution.
	var state atomic.Uint32
	command := actorCommand{inspect: func() {
		defer close(done)
		if state.CompareAndSwap(0, 1) {
			fn()
		}
	}}
	select {
	case a.commands <- command:
	case <-ctx.Done():
		return ctx.Err()
	case <-a.stop:
		return errors.New("workspace closed")
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		if !state.CompareAndSwap(0, 2) {
			<-done
		}
		return ctx.Err()
	case <-a.stop:
		if !state.CompareAndSwap(0, 2) {
			<-done
		}
		return errors.New("workspace closed")
	}
}

func (r *Runtime) actors() []*actor {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*actor, 0, len(r.workspaces))
	for _, a := range r.workspaces {
		out = append(out, a)
	}
	slices.SortFunc(out, func(x, y *actor) int { return strings.Compare(x.id, y.id) })
	return out
}

// Each runs fn for every retained workspace on that workspace's actor goroutine,
// the only context in which workspace state may be mutated.
func (r *Runtime) Each(ctx context.Context, fn func(*workspace.Workspace)) error {
	var errs []error
	for _, a := range r.actors() {
		if err := a.inspect(ctx, func() { fn(a.ws) }); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Workspaces returns the retained workspace pointers. Callers may use only
// methods documented as goroutine-safe (for example event-bus publication).
func (r *Runtime) Workspaces() []*workspace.Workspace {
	actors := r.actors()
	out := make([]*workspace.Workspace, len(actors))
	for i, a := range actors {
		out[i] = a.ws
	}
	return out
}

// Status reports clients, workspaces and active work. Per-workspace facts are
// read on the owning actor so they are coherent with its serialized state.
func (r *Runtime) Status(ctx context.Context) (coreprotocol.CoreStatus, error) {
	return r.status(ctx, false)
}

func (r *Runtime) status(ctx context.Context, inspectPrograms bool) (coreprotocol.CoreStatus, error) {
	r.mu.Lock()
	status := coreprotocol.CoreStatus{PID: os.Getpid(), Clients: len(r.clients), Opening: len(r.creating), Draining: r.draining}
	r.mu.Unlock()
	status.Executable, _ = os.Executable()
	r.lifetime.mu.Lock()
	status.Server, status.GraceSeconds, status.StartedAt = r.lifetime.server, r.lifetime.grace.Seconds(), r.lifetime.started
	status.BuildID, status.Version = r.lifetime.buildID, buildinfo.Version
	if !r.lifetime.idleFrom.IsZero() {
		status.IdleForSeconds = time.Since(r.lifetime.idleFrom).Seconds()
	}
	r.lifetime.mu.Unlock()
	var errs []error
	for _, a := range r.actors() {
		ws := coreprotocol.WorkspaceStatus{ID: a.id}
		var terminals *terminalruntime.Manager
		readCtx, cancel := context.WithTimeout(ctx, diagnosticActorTimeout)
		err := a.inspect(readCtx, func() {
			ws = coreprotocol.WorkspaceStatus{ID: a.id, Root: a.ws.RootPath, Agents: a.ws.AgentMgr.Count(), Sessions: len(a.ws.Sessions), Operations: a.inFlight, Active: a.ws.ActiveWork()}
			if a.lifecycle {
				ws.Operations++
			}
			for _, agent := range a.ws.OpenAgents() {
				chat := coreprotocol.ChatStatus{Name: agent.Name}
				if agent.Work.Any() {
					chat.Work = agentWorkWords(agent.Work)
				}
				ws.Chats = append(ws.Chats, chat)
			}
			terminals = a.ws.TermMgr
		})
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("workspace %s did not answer: %w", shortID(a.id), err))
			status.Partial = true
			if a.ws != nil {
				ws.Root = a.ws.RootPath
			}
			ws.ObservationError = "owner observation unavailable: " + err.Error()
		} else if inspectPrograms {
			// Process inspection is not actor work. The manager samples live
			// candidates under its lock, then releases it before the OS query.
			for _, work := range terminals.RunningPrograms() {
				ws.TerminalWork = append(ws.TerminalWork, work.Error())
			}
		}
		status.Workspaces = append(status.Workspaces, ws)
	}
	return status, errors.Join(errs...)
}

// BusyWorkspaces lists the workspaces with active work or operations.
func BusyWorkspaces(status coreprotocol.CoreStatus) []coreprotocol.WorkspaceStatus {
	var out []coreprotocol.WorkspaceStatus
	for _, w := range status.Workspaces {
		if w.Busy() {
			out = append(out, w)
		}
	}
	return out
}

// OutsideServer is a server in the core for programs outside Crude, such as the
// MCP server for apps on the web.
type OutsideServer interface {
	// Serving reports whether programs can reach the server. The core then
	// stays, also when no window is open.
	Serving() bool
	// Release gives up what the server holds in the core for programs that
	// wait and run nothing. It reports whether there was something.
	Release() bool
}

// SetOutsideServer connects the server. An explicit stop and a restart for a
// new version ask it to release the core first.
func (r *Runtime) SetOutsideServer(server OutsideServer) {
	r.lifetime.mu.Lock()
	r.lifetime.outside = server
	r.lifetime.mu.Unlock()
}

func (r *Runtime) outsideServer() OutsideServer {
	r.lifetime.mu.Lock()
	defer r.lifetime.mu.Unlock()
	return r.lifetime.outside
}

// Idle evaluates the default lifetime policy once. It returns true only when
// there are no clients, no active work, no outside server and that state has
// lasted grace. A
// workspace that cannot be inspected counts as busy: lifetime decisions fail
// toward keeping work alive.
func (r *Runtime) Idle(ctx context.Context, grace time.Duration) (bool, error) {
	status, err := r.Status(ctx)
	r.lifetime.mu.Lock()
	defer r.lifetime.mu.Unlock()
	if err != nil || status.Clients > 0 || status.Opening > 0 || len(BusyWorkspaces(status)) > 0 || r.updateBusy() || r.lifetime.outside != nil && r.lifetime.outside.Serving() {
		r.lifetime.idleFrom = time.Time{}
		return false, err
	}
	if r.lifetime.idleFrom.IsZero() {
		r.lifetime.idleFrom = time.Now()
	}
	return time.Since(r.lifetime.idleFrom) >= grace, nil
}

// BeginDrain atomically refuses new connections if none are attached. After it
// returns true the runtime accepts no client, so idleness cannot be invalidated
// by a connection racing the shutdown.
func (r *Runtime) BeginDrain() bool {
	r.stopMu.Lock()
	defer r.stopMu.Unlock()
	r.mu.Lock()
	if r.closed || r.draining || r.stopping || len(r.clients) != 0 || len(r.creating) != 0 || len(r.storageGates) != 0 {
		r.mu.Unlock()
		return false
	}
	r.stopping = true
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release, err := r.reserveIdle(ctx, workspace.IdleAutomatic)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopping = false
	if err != nil {
		return false
	}
	r.idleRelease = release
	r.draining = true
	return true
}

// coreMethod serves core-level requests. The requesting connection is an
// administrative query, not an attached shell, so it is excluded from counts.
func (r *Runtime) coreMethod(ctx context.Context, caller *Connection, request coreprotocol.Request) coreprotocol.Response {
	if request.Method == coreprotocol.CoreStatusMethod {
		if err := rpccall.DecodeRequest(request, &coreprotocol.Empty{}); err != nil {
			return rpccall.Fault(request, "invalid_request", err.Error())
		}
		status, err := r.status(ctx, true)
		r.mu.Lock()
		peers := r.otherWindowsLocked(caller)
		r.mu.Unlock()
		status.Clients = len(peers)
		if len(peers) != 0 {
			status.WindowDetail = inspectWindows(peers).detail()
		}
		// Status() keeps its error for fail-closed lifetime callers. The read RPC
		// preserves healthy peers plus explicit per-owner failures instead of
		// discarding the evidence an operator needs to diagnose the stall.
		_ = err
		return rpccall.Respond(request, status)
	}
	var input coreprotocol.ShutdownRequest
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		return rpccall.Fault(request, "invalid_request", err.Error())
	}
	return rpccall.Respond(request, r.shutdown(ctx, caller, input))
}

func (r *Runtime) shutdown(ctx context.Context, caller *Connection, input coreprotocol.ShutdownRequest) coreprotocol.ShutdownResult {
	released := false
	if server := r.outsideServer(); server != nil && !input.Force {
		released = server.Release()
	}
	deadline := time.Now().Add(stopSettleWindow)
	for {
		result := r.tryShutdown(ctx, caller, input)
		// What the server released takes a moment to end.
		if result.Accepted || !released || !time.Now().Before(deadline) || retry.Wait(ctx, 50*time.Millisecond) != nil {
			return result
		}
	}
}

func (r *Runtime) tryShutdown(ctx context.Context, caller *Connection, input coreprotocol.ShutdownRequest) coreprotocol.ShutdownResult {
	r.stopMu.Lock()
	defer r.stopMu.Unlock()
	r.lifetime.mu.Lock()
	generation, hook := r.lifetime.ownerGeneration, r.lifetime.shutdown
	r.lifetime.mu.Unlock()
	if input.ExpectedOwner != "" && (input.Force || input.ExpectedOwner != generation) {
		return coreprotocol.ShutdownResult{Reason: "endpoint owner changed; handover refused"}
	}
	if hook == nil {
		return coreprotocol.ShutdownResult{Reason: "this core was not started as a stoppable daemon"}
	}
	r.mu.Lock()
	otherClients := len(r.clients)
	if caller != nil && r.clients[caller.Owner.ClientID] == caller {
		otherClients--
	}
	if r.closed || r.draining || r.stopping {
		r.mu.Unlock()
		return coreprotocol.ShutdownResult{Reason: "Crude is already closing. Wait for it to finish saving the profile."}
	}
	if !input.Force && (otherClients != 0 || len(r.creating) != 0 || len(r.storageGates) != 0) {
		others := r.otherWindowsLocked(caller)
		r.mu.Unlock()
		reason := "Cannot stop the core: a workspace is opening or saved data is being written. Wait for it to finish and try again."
		if otherClients != 0 {
			windows := inspectWindows(others)
			reason = "Cannot stop the core: " + windows.detail()
			if windows.connected != 0 {
				reason += " Close connected windows and try again."
			}
		}
		return coreprotocol.ShutdownResult{Reason: reason, Shells: otherClients}
	}
	r.stopping = true
	r.mu.Unlock()
	var release func()
	if !input.Force {
		var err error
		release, err = r.reserveStop(ctx)
		if err != nil {
			r.mu.Lock()
			r.stopping = false
			r.mu.Unlock()
			return coreprotocol.ShutdownResult{Reason: stopRefusal(err)}
		}
	}
	r.mu.Lock()
	if err := ctx.Err(); err != nil && !input.Force {
		r.mu.Unlock()
		release()
		r.mu.Lock()
		r.stopping = false
		r.mu.Unlock()
		return coreprotocol.ShutdownResult{Reason: "shutdown inspection cancelled; nothing stopped"}
	}
	r.idleRelease = release
	r.draining = true
	r.stopping = false
	r.mu.Unlock()
	// Delay lets this response reach the requester before connections close.
	time.AfterFunc(150*time.Millisecond, hook)
	return coreprotocol.ShutdownResult{Accepted: true}
}

// stopSettleWindow is how long an explicit stop waits for operations that are
// already finishing, such as a shell's detach cleanup, before it refuses.
const stopSettleWindow = 3 * time.Second

// reserveStop fences the core for an explicit stop. Idle shells do not block
// it; running programs, agent work and open views do. Operations that are
// finishing get a short time to settle instead of an immediate refusal.
func (r *Runtime) reserveStop(ctx context.Context) (func(), error) {
	return reserveStopLease(ctx, func() (func(), error) { return r.reserveIdle(ctx, workspace.IdleExplicitStop) })
}

func reserveStopLease(ctx context.Context, reserve func() (func(), error)) (func(), error) {
	deadline := time.Now().Add(stopSettleWindow)
	for {
		release, err := reserve()
		if err == nil || !errors.Is(err, conversation.ErrIdleSettling) || !time.Now().Before(deadline) {
			return release, err
		}
		if err := retry.Wait(ctx, 50*time.Millisecond); err != nil {
			return nil, err
		}
	}
}

func (r *Runtime) otherWindowsLocked(caller *Connection) []*Connection {
	others := make([]*Connection, 0, len(r.clients))
	for _, c := range r.clients {
		if c != caller {
			others = append(others, c)
		}
	}
	return others
}

// windowBlockers snapshots the same sessions that gate shutdown. Do not
// hold the runtime lock while inspecting a connection's carrier or views.
type windowBlockers struct {
	connected, waiting int
	until              time.Time
	roots              []string
}

func inspectWindows(clients []*Connection) windowBlockers {
	var out windowBlockers
	for _, c := range clients {
		c.carrierMu.Lock()
		deadline := c.graceDeadline
		c.carrierMu.Unlock()
		if deadline.IsZero() {
			out.connected++
		} else {
			out.waiting++
			if deadline.After(out.until) {
				out.until = deadline
			}
		}
		c.mu.Lock()
		for _, a := range c.attached {
			out.roots = append(out.roots, a.ws.RootPath)
		}
		c.mu.Unlock()
	}
	slices.Sort(out.roots)
	out.roots = slices.Compact(out.roots)
	return out
}

func (w windowBlockers) detail() string {
	count := func(n int, one, many string) string {
		if n == 1 {
			return one
		}
		return fmt.Sprintf(many, n)
	}
	var b strings.Builder
	if w.connected > 0 {
		b.WriteString(count(w.connected, "1 Crude window is connected.", "%d Crude windows are connected."))
	}
	if w.waiting > 0 {
		if w.connected > 0 {
			b.WriteString(" ")
		}
		b.WriteString(count(w.waiting, "1 Crude window lost its connection.", "%d Crude windows lost their connection."))
		fmt.Fprintf(&b, " Reopen the disconnected window or wait %s for the reconnect period to end.", graceWords(time.Until(w.until)))
	}
	if len(w.roots) != 0 {
		fmt.Fprintf(&b, " Open folders: %s.", strings.Join(w.roots, ", "))
	}
	return b.String()
}

// graceWords states a reconnect window in words: "15 minutes".
func graceWords(grace time.Duration) string {
	switch minutes := int((grace + time.Minute - 1) / time.Minute); {
	case grace < time.Minute:
		return "less than a minute"
	case minutes == 1:
		return "1 minute"
	default:
		return fmt.Sprintf("%d minutes", minutes)
	}
}

func stopRefusal(err error) string {
	return "Cannot stop the core: " + err.Error() + ". Finish or close it and try again."
}

// publishProgress sends request-scoped output to exactly the owning connection
// and epoch. It never blocks the worker producing it.
func (r *Runtime) publishProgress(owner coreprotocol.Owner, progress coreprotocol.Progress) {
	r.mu.Lock()
	c := r.clients[owner.ClientID]
	r.mu.Unlock()
	if c == nil || c.Owner != owner {
		return
	}
	c.reportProgress(progress.RequestID, progress.Text)
}
