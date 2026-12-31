package viewmodel

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	remotesscreen "crude/tui/screens/remotes"
	settingsui "crude/tui/screens/settingspages"
	"crude/types/setting"
	"crude/types/usertext"
)

// remoteHostState is the Pair a device section: this computer's remote
// access, read from the attached core. It binds to one workspace attachment;
// a long poll keeps it current while the section is open, so a device that
// asks to pair appears without a refresh.
type remoteHostState struct {
	body       *remotesscreen.PairDevice
	owner      shellport.Workspace
	generation uint64
	sequence   uint64
	admin      shellport.InlinePairingAdmin
	active     bool // one show per expansion, including after expiry or a decision
	closeAt    time.Time
	local      bool
	busy       bool
	loaded     bool
	notice     string
	failed     bool
	view       coreprotocol.RemoteAccessView
	cancel     context.CancelFunc
	watching   context.CancelFunc
	// watch names the running long poll; an older poll's answer is stale.
	watch uint64
}

type remoteHostResultMsg struct {
	state     *remoteManagerState
	sequence  uint64
	operation string
	view      coreprotocol.RemoteAccessView
	err       error
	readErr   error
}

type remoteHostWatchMsg struct {
	state    *remoteManagerState
	sequence uint64
	watch    uint64
	view     coreprotocol.RemoteAccessView
	err      error
}

func (remoteHostResultMsg) String() string { return "[remote access result redacted]" }
func (remoteHostWatchMsg) String() string  { return "[remote access view redacted]" }

// A brief collapse is reversible without destroying a request, extending
// the window, or spawning a timer per click. The shell's idle tick owns it.
const remoteCollapseGrace = 2 * time.Second

// resetRemoteHost retires this attachment. The core releases its inline
// window when the owning session ends, even if a show was still in flight.
func (m *App) resetRemoteHost(s *remoteManagerState) {
	h := &s.host
	if h.cancel != nil {
		h.cancel()
	}
	if h.watching != nil {
		h.watching()
	}
	*h = remoteHostState{body: h.body, sequence: h.sequence + 1, watch: h.watch + 1}
	if h.body != nil {
		h.body.SetState(remotesscreen.PairState{}, time.Now())
	}
}

// syncRemoteHost binds the section to the current attachment and starts to
// read remote access when the section is open. It runs with the projection,
// so it only starts work when nothing is loaded or running.
func (m *App) syncRemoteHost(now time.Time) {
	s := m.remotes
	if s == nil || s.stopped || s.host.body == nil {
		return
	}
	h := &s.host
	if generation := m.workspaces.switchGen.Load(); h.owner != m.ws || h.generation != generation {
		m.resetRemoteHost(s)
		h.owner, h.generation = m.ws, generation
		h.admin, _ = m.ws.(shellport.InlinePairingAdmin)
		authority, ok := m.ws.(shellport.LocalHostAuthority)
		h.local = ok && authority.LocalHost() && h.admin != nil
		m.publishRemoteHost()
	}
	if !h.local {
		return
	}
	open := s.open == remotePagePair && (s.guide != nil || m.activity.view == activityRemotes && m.sidebarContentVisible())
	if open {
		h.closeAt = time.Time{}
		if !h.active && !h.busy {
			h.active = true
			m.runDetachedAsyncCmd(m.beginRemoteHost("pair", ""))
		}
		return
	}
	if !h.active {
		return
	}
	if h.closeAt.IsZero() {
		h.closeAt = now.Add(remoteCollapseGrace)
	}
	if h.busy || now.Before(h.closeAt) {
		return
	}
	h.active = false
	h.closeAt = time.Time{}
	if s.open == remotePagePair {
		s.open = ""
	}
	if h.view.Pairing.Open || h.failed {
		m.runDetachedAsyncCmd(m.beginRemoteHost("hide", ""))
	}
}

func (m *App) publishRemoteHost() {
	h := &m.remotes.host
	newRequest := h.body.SetState(remotesscreen.PairState{Local: h.local, Loaded: h.loaded, Busy: h.busy, Notice: h.notice, Failed: h.failed, View: h.view}, time.Now())
	if m.rootHost != nil {
		host := m.rootHost
		if guide := m.remotes.guide; guide != nil {
			host = guide.frame.Host()
		}
		host.MarkLayout()
		// An incoming question does not start on They match.
		if newRequest && h.active && h.closeAt.IsZero() && strings.HasPrefix(string(host.Focused()), string(h.body.ID())+"/") {
			m.remotes.focus = h.body.EnterFocus(false)
		}
		if m.remotes.guide != nil {
			m.markRemoteGuide()
		} else {
			host.MarkComponentPaint(h.body.ID())
		}
	}
}

func (m *App) beginRemoteHost(operation, id string) tea.Cmd {
	s := m.remotes
	h := &s.host
	if h.busy || !h.local || h.admin == nil {
		return nil
	}
	if h.cancel != nil {
		h.cancel()
	}
	// A core watch waits for a new revision or the end of the session.
	// Keep this one waiter across actions, including a collapse with no
	// listener. Cancelling and replacing it on every click would queue
	// abandoned reads until something on the host changed.
	h.busy, h.failed = true, false
	h.notice = ""
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	h.cancel = cancel
	h.sequence++
	admin, sequence := h.admin, h.sequence
	m.publishRemoteHost()
	return func() tea.Msg {
		defer cancel()
		result := remoteHostResultMsg{state: s, sequence: sequence, operation: operation}
		if err := ctx.Err(); err != nil {
			result.err = err
			return result
		}
		switch operation {
		case "pair":
			result.view, result.err = admin.ShowRemotePairing(ctx)
			return result
		case "hide":
			result.err = admin.HideRemotePairing(ctx)
			return result
		case "stop":
			result.err = admin.CloseRemotePairing(ctx)
		case "accept", "refuse":
			result.err = admin.DecideRemotePairing(ctx, id, operation == "accept")
		}
		if result.err == nil {
			result.view, result.readErr = admin.RemoteAccess(ctx)
		}
		return result
	}
}

func (m *App) watchRemoteHost() tea.Cmd {
	s := m.remotes
	h := &s.host
	if !h.active || h.busy || h.watching != nil || h.admin == nil || !h.loaded || !h.local {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.watching = cancel
	h.watch++
	admin, sequence, watch, revision := h.admin, h.sequence, h.watch, h.view.Revision
	return func() tea.Msg {
		defer cancel()
		view, err := admin.WatchRemoteAccess(ctx, revision)
		return remoteHostWatchMsg{state: s, sequence: sequence, watch: watch, view: view, err: err}
	}
}

func (m *App) applyRemoteHostResult(r remoteHostResultMsg) tea.Cmd {
	s := m.remotes
	if s == nil || s != r.state || s.stopped || s.host.owner != m.ws || s.host.generation != m.workspaces.switchGen.Load() || r.sequence != s.host.sequence {
		return nil
	}
	h := &s.host
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.busy, h.notice, h.failed = false, "", false
	if r.operation == "hide" {
		h.view, h.loaded = coreprotocol.RemoteAccessView{}, false
		if r.err != nil {
			m.Feedback.NotifyFailure("Could not stop pairing. Check Remote access", r.err)
		}
		m.publishRemoteHost()
		m.syncRemoteHost(time.Now())
		return nil
	}
	switch {
	case r.err != nil:
		what := map[string]string{"pair": "Could not start pairing", "stop": "Could not stop pairing",
			"accept": "Could not answer the device", "refuse": "Could not answer the device"}[r.operation]
		h.notice, h.failed = usertext.Failure(what, r.err), true
		if fault, ok := errors.AsType[*coreprotocol.Fault](r.err); ok && fault.Code == "forbidden" {
			h.notice = usertext.Join(what, "Pair devices on the computer that runs Crude")
		}
		if r.operation == "pair" {
			h.loaded = false
		}
	case r.readErr != nil:
		h.loaded, h.notice, h.failed = false, "Crude could not read remote access again. Try again.", true
	default:
		h.loaded = true
		h.view = r.view
		h.view.Devices = slices.Clone(h.view.Devices)
	}
	m.publishRemoteHost()
	return m.watchRemoteHost()
}

func (m *App) applyRemoteHostWatch(r remoteHostWatchMsg) tea.Cmd {
	s := m.remotes
	if s == nil || s != r.state || s.stopped || s.host.owner != m.ws || s.host.generation != m.workspaces.switchGen.Load() || r.watch != s.host.watch {
		return nil
	}
	h := &s.host
	h.watching = nil
	if !h.active || h.busy {
		return nil
	}
	if r.sequence != h.sequence {
		return m.watchRemoteHost()
	}
	if r.err != nil {
		// The core ended the watch, for example when it restarted. Reading
		// remote access again starts it once more.
		if !errors.Is(r.err, context.Canceled) {
			h.failed, h.notice = true, usertext.Failure("Could not read remote access", r.err)
			h.loaded = false
			m.publishRemoteHost()
		}
		return nil
	}
	if r.view.Revision > h.view.Revision {
		becameReady := !h.body.State().Listening() && r.view.Config.Enabled && r.view.URL != "" && r.view.ListenError == "" && !r.view.Pairing.Open
		h.view = r.view
		h.view.Devices = slices.Clone(r.view.Devices)
		if becameReady && h.closeAt.IsZero() {
			return m.beginRemoteHost("pair", "")
		}
		m.publishRemoteHost()
	}
	return m.watchRemoteHost()
}

// handleRemoteHostAction runs one decision of the Pair a device section.
func (m *App) handleRemoteHostAction(msg remotesscreen.PairMsg) tea.Cmd {
	h := &m.remotes.host
	if h.busy || !h.active || m.remotes.open != remotePagePair || !h.closeAt.IsZero() {
		return nil
	}
	v := h.view
	switch msg.Action {
	case remotesscreen.ActionHostCopy:
		if link := h.body.Link(); link != "" {
			m.copyToClipboard(link)
		}
	case remotesscreen.ActionHostSettings:
		if _, ok := m.openSettingsAt(setting.ScopeApplication, settingsui.PageRemoteAccess, ""); !ok {
			m.showOperationFailure("Could not open Remote access", "Open Settings, then Network and Remote access.")
		}
	case remotesscreen.ActionHostAllow:
		return m.allowRemoteAccess()
	case remotesscreen.ActionHostRetry:
		h.notice, h.failed = "", false
		return m.beginRemoteHost("pair", "")
	case remotesscreen.ActionHostDone:
		h.body.Clear()
		m.closeRemotePage()
	case remotesscreen.ActionHostPair:
		if h.loaded && !v.Pairing.Open {
			return m.beginRemoteHost("pair", "")
		}
	case remotesscreen.ActionHostStop:
		if h.loaded && v.Pairing.Open {
			return m.beginRemoteHost("stop", "")
		}
	case remotesscreen.ActionHostAccept, remotesscreen.ActionHostRefuse:
		accept := msg.Action == remotesscreen.ActionHostAccept
		if msg.Request != h.body.RequestID() || !v.Pairing.Open || !v.Pairing.ExpiresAt.After(time.Now()) || !slices.ContainsFunc(v.Pairing.Requests, func(p coreprotocol.RemotePairingRequest) bool {
			return p.ID == msg.Request && (!accept || remotesscreen.Comparable(p))
		}) {
			return nil
		}
		operation := "refuse"
		if accept {
			operation = "accept"
		}
		return m.beginRemoteHost(operation, strings.TrimSpace(msg.Request))
	}
	return nil
}

// allowRemoteAccess turns remote access on for the network of this computer
// and then starts pairing: one answer in place of a walk through Settings.
func (m *App) allowRemoteAccess() tea.Cmd {
	s := m.remotes
	h := &s.host
	h.busy, h.failed, h.notice = true, false, ""
	h.sequence++
	sequence := h.sequence
	m.publishRemoteHost()
	address, _ := json.Marshal(remotesscreen.NetworkAddress(h.view.Config))
	save := m.saveSettingsShortcut(setting.ScopeApplication, []setting.Edit{
		{Path: []string{"network", "remote_access_enabled"}, After: json.RawMessage("true")},
		{Path: []string{"network", "remote_listen_address"}, After: address},
	}, "", nil, 0)
	return func() tea.Msg {
		msg, ok := save().(settingsShortcutResultMsg)
		if !ok {
			return nil
		}
		msg.settled = func(err error) {
			if m.remotes != s || s.stopped || h.sequence != sequence {
				return
			}
			h.busy = false
			if err != nil {
				h.notice, h.failed = usertext.Failure("Could not turn on remote access", err), true
				m.publishRemoteHost()
				return
			}
			m.runDetachedAsyncCmd(m.beginRemoteHost("pair", ""))
		}
		return msg
	}
}

// tickRemoteHost advances the pairing countdown on the shell's clock.
func (m *App) tickRemoteHost(now time.Time) {
	s := m.remotes
	if s == nil || s.stopped || s.host.body == nil || !s.host.active && s.open != remotePagePair {
		return
	}
	m.syncRemoteHost(now)
	if s.open != remotePagePair || s.guide == nil && m.activity.view != activityRemotes {
		return
	}
	if s.host.body.Tick(now) && m.rootHost != nil {
		if s.guide != nil {
			m.markRemoteGuide()
		} else {
			m.rootHost.MarkComponentPaint(s.host.body.ID())
		}
	}
}
