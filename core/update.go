package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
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

// An update restart waits for agents and terminal programs; it never stops
// them. Then every local window closes and opens the installed version,
// and the core stops once they have detached. A window that does not close
// in updateRestartCloseWait ends the attempt; nothing else is stopped.
const (
	updateRestartPoll      = time.Second
	updateRestartCloseWait = 10 * time.Second
)

type updateRuntime struct {
	mu      sync.Mutex
	service UpdateService
	phase   string
	id      string
	waiting string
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
	r.update.mu.Unlock()
	if service == nil {
		return nil
	}
	status := service.Status()
	status.Restart, status.RestartID, status.Waiting = phase, id, waiting
	if note != "" && status.State == coreprotocol.UpdateReady && phase == "" {
		status.Message = note
	}
	return &status
}

func (r *Runtime) updateMethod(caller *Connection, request coreprotocol.Request) coreprotocol.Response {
	if err := rpccall.DecodeRequest(request, &coreprotocol.Empty{}); err != nil {
		return rpccall.Fault(request, "invalid_request", err.Error())
	}
	r.update.mu.Lock()
	service := r.update.service
	r.update.mu.Unlock()
	if service == nil {
		return rpccall.Fault(request, "update_unavailable", "This Crude core does not install updates.")
	}
	if request.Method != coreprotocol.UpdateCheckMethod && caller != nil {
		caller.mu.Lock()
		local := caller.localHost
		caller.mu.Unlock()
		if !local {
			return rpccall.Fault(request, "forbidden", "Only a Crude window on the core's computer can install updates or restart Crude.")
		}
	}
	var checkRequest uint64
	switch request.Method {
	case coreprotocol.UpdateCheckMethod:
		checkRequest = service.Check()
	case coreprotocol.UpdateInstallMethod:
		service.Install()
	case coreprotocol.UpdateRestartMethod:
		r.requestUpdateRestart()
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

func (r *Runtime) requestUpdateRestart() {
	r.update.mu.Lock()
	if r.update.closed || r.update.service == nil || r.update.phase != "" || r.update.service.Status().State != coreprotocol.UpdateReady {
		r.update.mu.Unlock()
		return
	}
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	ctx, cancel := context.WithCancel(context.Background())
	id := hex.EncodeToString(raw[:])
	r.update.phase, r.update.id, r.update.waiting, r.update.note, r.update.cancel = coreprotocol.UpdateRestartWaiting, id, "", "", cancel
	r.update.wg.Add(1)
	r.update.mu.Unlock()
	r.updateLog("INFO", "restart_requested", "restart", id)
	r.UpdateChanged()
	go func() { defer r.update.wg.Done(); r.superviseUpdateRestart(ctx, id) }()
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
	r.update.mu.Unlock()
	r.updateLog("WARN", "restart_ended", "restart", id, "reason", note)
	r.UpdateChanged()
}

// setUpdateRestart records the phase and what it waits for; it publishes
// only a change.
func (r *Runtime) setUpdateRestart(id, phase, waiting string) {
	r.update.mu.Lock()
	if r.update.id != id || r.update.phase == phase && r.update.waiting == waiting {
		r.update.mu.Unlock()
		return
	}
	r.update.phase, r.update.waiting = phase, waiting
	r.update.mu.Unlock()
	r.updateLog("INFO", "restart_phase", "restart", id, "phase", phase, "waiting", waiting)
	r.UpdateChanged()
}

func (r *Runtime) superviseUpdateRestart(ctx context.Context, id string) {
	ticker := time.NewTicker(updateRestartPoll)
	defer ticker.Stop()
	var closing time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if closing.IsZero() {
			if waiting := r.updateRestartBlocker(ctx); waiting != "" {
				r.setUpdateRestart(id, coreprotocol.UpdateRestartWaiting, waiting)
				continue
			}
			closing = time.Now()
			r.setUpdateRestart(id, coreprotocol.UpdateRestartNow, "")
			continue
		}
		r.mu.Lock()
		clients := len(r.clients)
		r.mu.Unlock()
		if clients > 0 {
			if time.Since(closing) > updateRestartCloseWait {
				r.endUpdateRestart(id, "A Crude window did not close, so Crude did not restart. Close that window or save its files, then restart again.")
				return
			}
			continue
		}
		result := r.shutdown(ctx, nil, coreprotocol.ShutdownRequest{})
		if result.Accepted {
			r.updateLog("INFO", "restart_core_stopping", "restart", id)
			return
		}
		r.endUpdateRestart(id, result.Reason)
		return
	}
}

// updateRestartBlocker says in user words what a restart waits for, or ""
// when nothing that a restart would interrupt runs.
func (r *Runtime) updateRestartBlocker(ctx context.Context) string {
	if r.updateBusy() {
		return "Waiting for the update to finish."
	}
	r.mu.Lock()
	clients := r.otherWindowsLocked(nil)
	r.mu.Unlock()
	// A disconnected window cannot receive RestartNow. Keep the current
	// window usable, with Cancel restart, while its peer can still resume.
	if windows := inspectWindows(clients); windows.waiting != 0 {
		return fmt.Sprintf("A Crude window disconnected. Reopen it or wait %s for the reconnect period to end.", graceWords(time.Until(windows.until)))
	}
	for _, c := range clients {
		c.mu.Lock()
		remote := !c.localHost && len(c.attached) > 0
		c.mu.Unlock()
		if remote {
			return "Close remote Crude windows before restarting."
		}
	}
	status, err := r.status(ctx, true)
	if status.Opening > 0 {
		return "Waiting for a workspace to open."
	}
	for _, ws := range status.Workspaces {
		active := ws.Active
		name := filepath.Base(ws.Root)
		switch {
		case ws.ObservationError != "":
			if ws.Root == "" {
				return "Waiting for a workspace to answer."
			}
			return fmt.Sprintf("Waiting for %s to answer.", name)
		case active.Turns+active.Children > 0:
			return fmt.Sprintf("Waiting for agents in %s. Check Running agents in Recent Workspaces.", name)
		case active.AsyncCommands > 0:
			return fmt.Sprintf("Waiting for agent commands in %s.", name)
		case active.Goals+active.Loops > 0:
			return fmt.Sprintf("Waiting for goals or loops in %s.", name)
		case active.Compaction > 0:
			return fmt.Sprintf("Waiting for conversation summaries in %s.", name)
		case active.MemoryJobs > 0:
			return fmt.Sprintf("Waiting for memory updates in %s.", name)
		case len(ws.TerminalWork) > 0:
			return fmt.Sprintf("%s: %s. Check Open terminals in Recent Workspaces.", name, ws.TerminalWork[0])
		case ws.Operations > 0:
			return fmt.Sprintf("Waiting for background work in %s.", name)
		}
	}
	if err != nil {
		return "Waiting for a workspace to answer."
	}
	return ""
}
