package core

import (
	"context"
	"crude/types/usertext"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace"
	"crude/workspace/terminalruntime"
)

// UpdateService finds and installs Crude releases for this core. The
// application owns it. The runtime routes requests to it, owns the restart
// into an installed version, and publishes the status to every workspace.
type UpdateService interface {
	Status() coreprotocol.UpdateStatus
	// Check and Install start their work and return at once. Check returns
	// its completion ID, or zero when it cannot start. The service calls
	// UpdateChanged on status changes.
	Check() uint64
	Install()
}

// An update restart waits for agents and terminal programs unless the user
// forces it. Then every local window closes and opens the installed version,
// and the core stops once they have detached. A window that does not close
// in updateRestartCloseWait ends the attempt; nothing else is stopped. A
// forced restart stops running work like a forced core stop; it still never
// interrupts an installation in progress.
const (
	updateRestartPoll      = time.Second
	updateRestartCloseWait = 10 * time.Second
	// updateBlockersMax bounds the published list; Waiting counts them all.
	updateBlockersMax = 200
)

type updateRuntime struct {
	mu       sync.Mutex
	service  UpdateService
	phase    string
	id       string
	waiting  string
	blockers []coreprotocol.UpdateBlocker
	force    bool
	// wake makes the supervisor act on a force at once.
	wake chan struct{}
	// note explains why the last restart ended without a restart.
	note   string
	cancel context.CancelFunc
	closed bool
	wg     sync.WaitGroup
}

func (u *updateRuntime) relaunching() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.phase == coreprotocol.UpdateRestartNow
}

// SetUpdateService installs the updater of this core.
func (r *Runtime) SetUpdateService(service UpdateService) {
	r.update.mu.Lock()
	r.update.service = service
	r.update.mu.Unlock()
	r.UpdateChanged()
}

// UpdateChanged republishes the update status in every workspace's status
// topic. It never waits for a workspace.
func (r *Runtime) UpdateChanged() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	actors := make([]*actor, 0, len(r.workspaces))
	for _, a := range r.workspaces {
		actors = append(actors, a)
	}
	if len(actors) == 0 {
		r.mu.Unlock()
		return
	}
	r.diagnosticWG.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.diagnosticWG.Done()
		for _, a := range actors {
			ctx, cancel := context.WithTimeout(context.Background(), diagnosticActorTimeout)
			_ = a.inspect(ctx, func() { a.broadcast(coreprotocol.Change{Status: true}) })
			cancel()
		}
	}()
}

// updateBusy keeps an in-flight update alive after the last window closes.
func (r *Runtime) updateBusy() bool {
	s := r.updateStatus()
	return s != nil && (s.Checking || s.State == coreprotocol.UpdateDownloading || s.State == coreprotocol.UpdateInstalling)
}

// closeUpdateRestart cancels and joins the restart's exact lifetime before
// Runtime.Close takes stopMu, which the supervisor's shutdown also uses.
func (r *Runtime) closeUpdateRestart() {
	r.update.mu.Lock()
	r.update.closed = true
	if r.update.cancel != nil {
		r.update.cancel()
	}
	r.update.mu.Unlock()
	r.update.wg.Wait()
}

// updateStatus merges the updater's status with the restart this runtime
// owns; nil when this core has no updater.
func (r *Runtime) updateStatus() *coreprotocol.UpdateStatus {
	if r == nil {
		return nil
	}
	r.update.mu.Lock()
	service, phase, id, waiting, note := r.update.service, r.update.phase, r.update.id, r.update.waiting, r.update.note
	blockers, forced := slices.Clone(r.update.blockers), r.update.force && phase != ""
	r.update.mu.Unlock()
	if service == nil {
		return nil
	}
	status := service.Status()
	status.Restart, status.RestartID, status.Waiting = phase, id, waiting
	status.Blockers, status.Forced = blockers, forced
	if note != "" && status.State == coreprotocol.UpdateReady && phase == "" {
		status.Message = note
	}
	return &status
}

func (r *Runtime) updateMethod(caller *Connection, request coreprotocol.Request) coreprotocol.Response {
	if err := rpccall.DecodeRequest(request, &coreprotocol.Empty{}); err != nil {
		return rpccall.FaultOf(request, "invalid_request", err)
	}
	r.update.mu.Lock()
	service := r.update.service
	r.update.mu.Unlock()
	if service == nil {
		return rpccall.FaultOf(request, "update_unavailable", usertext.InputError("This Crude core does not install updates."))
	}
	if request.Method != coreprotocol.UpdateCheckMethod && caller != nil {
		caller.mu.Lock()
		local := caller.localHost
		caller.mu.Unlock()
		if !local {
			return rpccall.FaultOf(request, "forbidden", usertext.InputError("Only a Crude window on the core's computer can install updates or restart Crude."))
		}
	}
	var checkRequest uint64
	switch request.Method {
	case coreprotocol.UpdateCheckMethod:
		checkRequest = service.Check()
	case coreprotocol.UpdateInstallMethod:
		service.Install()
	case coreprotocol.UpdateRestartMethod:
		r.requestUpdateRestart(false)
	case coreprotocol.UpdateRestartForceMethod:
		r.requestUpdateRestart(true)
	case coreprotocol.UpdateRestartCancelMethod:
		r.cancelUpdateRestart()
	}
	status := *r.updateStatus()
	status.CheckRequest = checkRequest
	return rpccall.Respond(request, status)
}

func (r *Runtime) updateLog(level, msg string, pairs ...any) {
	log := r.logger()
	if log == nil {
		return
	}
	if level == "INFO" {
		log.Info("UPDATE", msg, pairs...)
	} else {
		log.Warn("UPDATE", msg, pairs...)
	}
}

// requestUpdateRestart starts a restart into the installed version. force
// also stops running work: it starts a forced restart, or forces the one
// that already waits or closes windows.
func (r *Runtime) requestUpdateRestart(force bool) {
	r.update.mu.Lock()
	if r.update.closed || r.update.service == nil {
		r.update.mu.Unlock()
		return
	}
	if r.update.phase != "" {
		forced := force && !r.update.force
		if forced {
			r.update.force = true
			select {
			case r.update.wake <- struct{}{}:
			default:
			}
		}
		id := r.update.id
		r.update.mu.Unlock()
		if forced {
			r.updateLog("INFO", "restart_forced", "restart", id)
			r.UpdateChanged()
		}
		return
	}
	if r.update.service.Status().State != coreprotocol.UpdateReady {
		r.update.mu.Unlock()
		return
	}
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	ctx, cancel := context.WithCancel(context.Background())
	id := hex.EncodeToString(raw[:])
	wake := make(chan struct{}, 1)
	r.update.phase, r.update.id, r.update.waiting, r.update.note, r.update.cancel = coreprotocol.UpdateRestartWaiting, id, "", "", cancel
	r.update.blockers, r.update.force, r.update.wake = nil, force, wake
	r.update.wg.Add(1)
	r.update.mu.Unlock()
	r.updateLog("INFO", "restart_requested", "restart", id, "forced", force)
	r.UpdateChanged()
	go func() { defer r.update.wg.Done(); r.superviseUpdateRestart(ctx, id, wake) }()
}

func (r *Runtime) cancelUpdateRestart() {
	r.update.mu.Lock()
	if r.update.phase != coreprotocol.UpdateRestartWaiting {
		r.update.mu.Unlock()
		return
	}
	id := r.update.id
	r.update.cancel()
	r.update.phase, r.update.id, r.update.waiting, r.update.cancel = "", "", "", nil
	r.update.blockers, r.update.force = nil, false
	r.update.mu.Unlock()
	r.updateLog("INFO", "restart_cancelled", "restart", id)
	r.UpdateChanged()
}

// endUpdateRestart ends restart id without a restart and keeps note.
func (r *Runtime) endUpdateRestart(id, note string) {
	r.update.mu.Lock()
	if r.update.id != id {
		r.update.mu.Unlock()
		return
	}
	if r.update.cancel != nil {
		r.update.cancel()
	}
	r.update.phase, r.update.id, r.update.waiting, r.update.note, r.update.cancel = "", "", "", note, nil
	r.update.blockers, r.update.force = nil, false
	r.update.mu.Unlock()
	r.updateLog("WARN", "restart_ended", "restart", id, "reason", note)
	r.UpdateChanged()
}

// setUpdateRestart records the phase and what it waits for; it publishes
// only a change.
func (r *Runtime) setUpdateRestart(id, phase, waiting string, blockers []coreprotocol.UpdateBlocker) {
	r.update.mu.Lock()
	if r.update.id != id || r.update.phase == phase && r.update.waiting == waiting && slices.Equal(r.update.blockers, blockers) {
		r.update.mu.Unlock()
		return
	}
	logged := r.update.phase != phase || r.update.waiting != waiting
	r.update.phase, r.update.waiting, r.update.blockers = phase, waiting, blockers
	r.update.mu.Unlock()
	if logged {
		r.updateLog("INFO", "restart_phase", "restart", id, "phase", phase, "waiting", waiting, "items", len(blockers))
	}
	r.UpdateChanged()
}

// updateRestartForced reports whether restart id stops running work.
func (r *Runtime) updateRestartForced(id string) bool {
	r.update.mu.Lock()
	defer r.update.mu.Unlock()
	return r.update.id == id && r.update.force
}

func (r *Runtime) superviseUpdateRestart(ctx context.Context, id string, wake <-chan struct{}) {
	ticker := time.NewTicker(updateRestartPoll)
	defer ticker.Stop()
	var closing time.Time
	// The first check runs at once, so a window can show the work without
	// a blank wait.
	for first := true; ; first = false {
		if !first {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-wake:
			}
		}
		forced := r.updateRestartForced(id)
		if server := r.outsideServer(); server != nil {
			server.Release()
		}
		if closing.IsZero() {
			if waiting, blockers := r.updateRestartBlockers(ctx, forced); len(blockers) > 0 {
				if ctx.Err() != nil {
					return
				}
				r.setUpdateRestart(id, coreprotocol.UpdateRestartWaiting, waiting, blockers)
				continue
			}
			closing = time.Now()
			r.setUpdateRestart(id, coreprotocol.UpdateRestartNow, "", nil)
			continue
		}
		if r.windowsToClose(forced) > 0 {
			if time.Since(closing) > updateRestartCloseWait {
				r.endUpdateRestart(id, "A Crude window did not close, so Crude did not restart. Close that window or save its files, then restart again.")
				return
			}
			continue
		}
		result := r.shutdown(ctx, nil, coreprotocol.ShutdownRequest{Force: forced})
		if result.Accepted {
			r.updateLog("INFO", "restart_core_stopping", "restart", id, "forced", forced)
			return
		}
		r.endUpdateRestart(id, result.Reason)
		return
	}
}

// windowsToClose counts the windows a restart waits to detach. A forced
// restart waits only for connected local windows, which reopen the new
// version; the forced stop disconnects remote and reconnecting windows.
func (r *Runtime) windowsToClose(forced bool) int {
	r.mu.Lock()
	clients := r.otherWindowsLocked(nil)
	r.mu.Unlock()
	if !forced {
		return len(clients)
	}
	count := 0
	for _, c := range clients {
		c.carrierMu.Lock()
		reconnecting := !c.graceDeadline.IsZero()
		c.carrierMu.Unlock()
		c.mu.Lock()
		local := c.localHost
		c.mu.Unlock()
		if local && !reconnecting {
			count++
		}
	}
	return count
}

// updateRestartBlockers lists, in user words, what a restart waits for:
// nothing when no work that a restart would interrupt runs. waiting is the
// one-line summary. A forced restart waits only for an installation.
func (r *Runtime) updateRestartBlockers(ctx context.Context, forced bool) (waiting string, blockers []coreprotocol.UpdateBlocker) {
	if s := r.updateStatus(); s != nil && (s.State == coreprotocol.UpdateDownloading || s.State == coreprotocol.UpdateInstalling || !forced && s.Checking) {
		detail := "Crude is checking for a newer release."
		if s.State == coreprotocol.UpdateDownloading || s.State == coreprotocol.UpdateInstalling {
			detail = "Crude is installing " + s.Latest + "."
		}
		blocker := coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockUpdate, Name: "Update", Detail: detail}
		return "Waiting for the update to finish.", []coreprotocol.UpdateBlocker{blocker}
	}
	if forced {
		return "", nil
	}
	add := func(b coreprotocol.UpdateBlocker) {
		blockers = append(blockers, b)
	}
	r.mu.Lock()
	clients := r.otherWindowsLocked(nil)
	opening := len(r.creating)
	r.mu.Unlock()
	// A disconnected window cannot receive RestartNow. Keep the current
	// window usable, with Cancel, while its peer can still resume.
	if windows := inspectWindows(clients); windows.waiting != 0 {
		add(coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockWindow, Name: "Disconnected window",
			Detail: fmt.Sprintf("A Crude window disconnected. Reopen it or wait %s for the reconnect period to end.", graceWords(time.Until(windows.until)))})
	}
	remote := 0
	for _, c := range clients {
		c.mu.Lock()
		if !c.localHost && len(c.attached) > 0 {
			remote++
		}
		c.mu.Unlock()
	}
	if remote > 0 {
		add(coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockWindow, Name: countWords(remote, "Remote window", "remote windows"),
			Detail: "Close remote Crude windows before restarting."})
	}
	if opening > 0 {
		add(coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockWorkspace, Name: "Workspace", Detail: "A workspace is opening."})
	}
	for _, a := range r.actors() {
		var (
			root       string
			agents     []workspace.BusyAgent
			operations int
			terminals  *terminalruntime.Manager
		)
		readCtx, cancel := context.WithTimeout(ctx, diagnosticActorTimeout)
		err := a.inspect(readCtx, func() {
			root, agents, operations, terminals = a.ws.RootPath, a.ws.BusyAgents(), a.inFlight, a.ws.TermMgr
			if a.lifecycle {
				operations++
			}
		})
		cancel()
		if err != nil {
			if a.ws != nil {
				root = a.ws.RootPath
			}
			add(coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockWorkspace, Root: root, Name: workspaceWords(root),
				Detail: "The workspace does not answer, so Crude cannot check its work."})
			continue
		}
		for _, agent := range agents {
			add(coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockAgent, Root: root, ID: agent.AgentID, Name: agent.Name, Detail: agentWorkWords(agent.Work)})
		}
		for _, work := range terminals.RunningPrograms() {
			detail := "Crude cannot check whether it is idle."
			if work.Program != "" {
				detail = "Running " + work.Program + "."
			}
			add(coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockTerminal, Root: root, ID: work.ID, Name: work.Name, Detail: detail})
		}
		if operations > 0 && len(agents) == 0 {
			add(coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockWorkspace, Root: root, Name: workspaceWords(root), Detail: "Background work is running."})
		}
	}
	switch len(blockers) {
	case 0:
		return "", nil
	case 1:
		waiting = blockerWords(blockers[0])
	default:
		waiting = fmt.Sprintf("Waiting for %d items of running work.", len(blockers))
	}
	if len(blockers) > updateBlockersMax {
		blockers = blockers[:updateBlockersMax]
	}
	return waiting, blockers
}

func blockerWords(b coreprotocol.UpdateBlocker) string {
	switch b.Kind {
	case coreprotocol.UpdateBlockAgent:
		return fmt.Sprintf("Waiting for %s in %s.", b.Name, workspaceWords(b.Root))
	case coreprotocol.UpdateBlockTerminal:
		return fmt.Sprintf("Waiting for %s in %s. %s", b.Name, workspaceWords(b.Root), b.Detail)
	}
	return b.Detail
}

// agentWorkWords says what one conversation is doing.
func agentWorkWords(work workspace.ActiveWork) string {
	var parts []string
	if work.Turns > 0 {
		parts = append(parts, "Working")
	}
	if work.Children > 0 {
		parts = append(parts, countWords(work.Children, "1 subagent", "%d subagents")+" working")
	}
	if work.AsyncCommands > 0 {
		parts = append(parts, countWords(work.AsyncCommands, "1 background command", "%d background commands"))
	}
	if work.Goals > 0 {
		parts = append(parts, "Goal active")
	}
	if work.Loops > 0 {
		parts = append(parts, countWords(work.Loops, "1 loop scheduled", "%d loops scheduled"))
	}
	if work.Compaction > 0 {
		parts = append(parts, "Summarizing the conversation")
	}
	if work.MemoryJobs > 0 {
		parts = append(parts, "Updating memory")
	}
	if len(parts) == 0 {
		return "Working"
	}
	for i := 1; i < len(parts); i++ {
		parts[i] = strings.ToLower(parts[i][:1]) + parts[i][1:]
	}
	return strings.Join(parts, ", ")
}

func countWords(n int, one, many string) string {
	if n == 1 {
		return one
	}
	if strings.Contains(many, "%d") {
		return fmt.Sprintf(many, n)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func workspaceWords(root string) string {
	if root == "" {
		return "a workspace"
	}
	return filepath.Base(root)
}
