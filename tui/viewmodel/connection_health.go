package viewmodel

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/internal/buildinfo"
	"crude/tui/screens/connectionpopover"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/tui/wm"
)

// This is a responsiveness cue, not a claim about packet loss, bandwidth or the
// model provider. RTT belongs to the existing transport heartbeat observation.
const (
	fastCoreRoundTrip = 80 * time.Millisecond
	slowCoreRoundTrip = 250 * time.Millisecond
)

type connectionHealth struct {
	name       string
	status     shellport.RemoteStatus
	brand      shellheader.ConnectionState
	remote     bool // the shell works on another computer's core
	paired     bool // a paired device shows this shell, for example a phone
	tuiBuildID string
	tuiVersion string
	tuiStarted time.Time
	now        time.Time
}

func (m *App) connectionHealth() connectionHealth {
	h := connectionHealth{
		name: m.remoteBackendName(), status: shellport.RemoteStatus{State: "connected", Carrier: "local"},
		tuiBuildID: m.tuiBuildID, tuiVersion: buildinfo.Version, tuiStarted: m.tuiStartedAt, now: time.Now(),
	}
	if link, ok := m.ws.(shellport.BackendLink); ok {
		h.status = link.BackendStatus()
	}
	if h.status.Carrier == "web" {
		h.remote = true
	}
	// The selection stays attached through reconnect, even when the carrier has
	// no current sample. A pending workspace switch does not select a new link.
	if m.remotes != nil && m.remotes.current != "" && m.remotes.current != remoteconn.Local {
		h.remote = true
	}
	if hosted := m.viewer.hosted; hosted != nil {
		// The person feels the way to this device too. A shell that the core
		// hosts runs beside it, so its own link adds what little it measures.
		// A shell in the browser has only its own link, the whole way.
		h.paired = true
		if !h.remote && m.viewer.computer != "" {
			h.name = m.viewer.computer // "Local" is the other side of this link
		}
		h.status.Carrier = "web"
		if rtt := hosted.RoundTrip(); rtt > 0 {
			h.status.RTT += rtt
		} else if !h.remote {
			h.status.RTT = 0 // no sample yet
		}
	}
	switch h.status.State {
	case "connected":
		if h.status.RTT >= slowCoreRoundTrip {
			h.brand = shellheader.ConnectionSlow
		}
	case "connecting":
		h.brand = shellheader.ConnectionConnecting
	case "reconnecting":
		h.brand = shellheader.ConnectionReconnecting
	default:
		h.brand = shellheader.ConnectionOffline
	}
	if m.workspaces.attachPending {
		h.brand = shellheader.ConnectionConnecting
	}
	return h
}

// away reports a connection that leaves this computer: the header shows its
// signal and the remote color.
func (h connectionHealth) away() bool { return h.remote || h.paired }

func (h connectionHealth) signal(nerdFont bool) shellheader.Segment {
	level, role := 0, ui.ColorMuted
	switch {
	case h.brand == shellheader.ConnectionOffline:
		role = ui.ColorError
	case h.brand == shellheader.ConnectionReconnecting:
		role = ui.ColorWarning
	case h.brand == shellheader.ConnectionConnecting || h.status.RTT <= 0:
		// No current round trip. Do not show a strong signal yet.
	case h.status.RTT >= slowCoreRoundTrip:
		level, role = 1, ui.ColorWarning
	case h.status.RTT >= fastCoreRoundTrip:
		level, role = 2, ui.ColorFg
	default:
		level, role = 3, ui.ColorSuccess
	}
	glyphs := [...]string{"...", "|..", "||.", "|||"}
	if nerdFont {
		glyphs = [...]string{"\U000f08bf", "\U000f08bc", "\U000f08bd", "\U000f08be"}
	}
	return shellheader.Segment{Text: glyphs[level], Role: role, Tooltip: "Connection", Action: shellheader.ConnectionSignalAction, Priority: -1}
}

func (h connectionHealth) projection() connectionpopover.Projection {
	p := connectionpopover.Projection{Connection: h.name, State: "Connected", StateRole: ui.ColorSuccess}
	tag, guidance := "Normal", ""
	if h.status.RTT <= 0 {
		tag = "Not measured yet"
	} else if h.status.RTT >= fastCoreRoundTrip {
		tag = "A little slow"
	}
	switch h.brand {
	case shellheader.ConnectionConnecting:
		p.State, p.StateRole = "Connecting", ui.ColorAccent
		tag = "Connecting"
		guidance = "The current workspace stays open until the new connection is ready."
	case shellheader.ConnectionReconnecting:
		p.State, p.StateRole = "Reconnecting", ui.ColorWarning
		tag = "Reconnecting"
		guidance = "State can be out of date. Core work continues."
	case shellheader.ConnectionSlow:
		p.State, p.StateRole = "Slow", ui.ColorWarning
		tag = "Slow"
	case shellheader.ConnectionOffline:
		p.State, p.StateRole = "Unavailable", ui.ColorError
		tag = "Offline"
		guidance = "Open Connections to inspect or choose a connection."
	}
	carrier := "Not connected"
	switch h.status.Carrier {
	case "local":
		carrier = "This computer"
	case "web":
		carrier = "Encrypted web link"
	}
	rtt := ""
	if h.status.RTT > 0 {
		if h.status.RTT < time.Millisecond {
			rtt = " <1 ms"
		} else {
			rtt = fmt.Sprintf(" %d ms", h.status.RTT.Milliseconds())
		}
		if h.status.State != "connected" {
			rtt += " · last sample"
		}
	}
	coreBuild := formatConnectionBuild(h.status.CoreVersion, h.status.CoreBuildID)
	if coreBuild == "" {
		coreBuild = "Not known yet"
	} else if h.status.State != "connected" {
		coreBuild += " · last connection"
	}
	coreUptime := "Not known yet"
	if !h.status.CoreStartedAt.IsZero() {
		coreUptime = formatUptime(h.now.Sub(h.status.CoreStartedAt))
		if h.status.State != "connected" {
			coreUptime += " · last connection"
		}
	}
	tuiUptime := "Not available"
	if !h.tuiStarted.IsZero() {
		tuiUptime = formatUptime(h.now.Sub(h.tuiStarted))
	}
	tuiBuild := firstNonempty(formatConnectionBuild(h.tuiVersion, h.tuiBuildID), "Not available")
	reply := tag
	if rtt != "" {
		reply = strings.TrimSpace(rtt)
		if h.status.State == "connected" {
			reply += " · " + tag
		}
	}
	p.Detail = fmt.Sprintf("Reached by   %s\nReply time   %s\nThis window  %s\nOpen for     %s\nCore         %s\nRunning for  %s", carrier, reply, tuiBuild, tuiUptime, coreBuild, coreUptime)
	if guidance != "" {
		p.Detail += "\n\n" + guidance
	}
	if h.status.Notice != "" {
		p.Detail += "\n\n" + h.status.Notice
	}
	return p
}

// connectionProjection reads update state only for the visible connection
// reader. Header and tick-cadence consumers need only transport health.
func (m *App) connectionProjection() connectionpopover.Projection {
	health := m.connectionHealth()
	p := health.projection()
	m.projectRunOn(&p)
	if status, ok := m.updateStatus(); ok {
		view := describeUpdate(status)
		if view.Row != "" {
			p.Detail += "\n\nUpdates: " + view.Row
		}
		p.UpdateHint = view.Hint
		p.UpdateLabel, p.UpdateAction, p.UpdateEnabled = view.Button, view.Action, view.Enabled
		if view.Button != "" && view.Action == "" {
			// A step in progress shows its name on a disabled button.
			p.UpdateAction = "update.busy"
		}
	}
	return p
}

func formatConnectionBuild(version, hash string) string {
	if version == "" && hash == "" {
		return ""
	}
	return firstNonempty(version, "Version not available") + " / " + firstNonempty(hash, "Hash not available")
}

type connectionHoverState struct {
	owner      shellport.Workspace
	generation uint64
	body       *connectionpopover.Screen
	widget     *ui.WindowFrameWidget
	action     string
	anchor     ui.Rect
	width      int
	height     int
}

func (m *App) clearConnectionHover() {
	if m.overlayHost != nil {
		m.overlayHost.Close(ui.OverlayConnectionHealth)
	}
	m.connectionHover = nil
}

func (m *App) routeConnectionHoverMotion(msg tea.MouseMotionMsg) bool {
	if m.windowManager == nil || m.overlayHost == nil || m.rootHost == nil {
		return false
	}
	if m.readerCoveredByMenu(ui.OverlayConnectionHealth) {
		return false
	}
	if h := m.connectionHover; h != nil && h.widget.Host().HasPointerCapture() {
		if fw := m.overlayHost.Window(ui.OverlayConnectionHealth); fw != nil && m.windowManager.TopWindow() == fw {
			m.forwardEventToWindowContent(fw, msg)
			return true
		}
	}
	if msg.Button != tea.MouseNone {
		m.clearConnectionHover()
		return false
	}
	if top := m.windowManager.TopWindow(); top != nil && top.ID != string(ui.OverlayConnectionHealth) {
		m.clearConnectionHover()
		return false
	}
	if m.connectionHover != nil {
		m.syncConnectionHover()
		if h := m.connectionHover; h != nil {
			if fw := m.overlayHost.Window(ui.OverlayConnectionHealth); fw != nil && fw.ContainsPoint(msg.X, msg.Y) {
				m.forwardEventToWindowContent(fw, msg)
				return true
			}
			if h.anchor.Contains(msg.X, msg.Y) {
				return false
			}
		}
		m.clearConnectionHover()
	}
	for _, action := range [...]string{shellheader.ConnectionAction, shellheader.ConnectionSignalAction} {
		if m.headerActionRect(action).Contains(msg.X, msg.Y) {
			m.openConnectionHover(action)
			break
		}
	}
	return false
}

func (m *App) openConnectionHover(action string) {
	anchor, sheet := m.headerActionRect(action), m.phoneChrome()
	if !sheet && (anchor.Empty() || m.width < 24 || m.height-anchor.Y < 9) {
		return
	}
	body := connectionpopover.New(m.Theme, m.connectionProjection())
	size := body.PreferredSize(m.width-2, m.height-anchor.Y-1)
	widget := ui.NewWindowFrameWidget(m.Theme, "connection-health/frame", ui.FramePopover, "Connection to core", body, nil, false, size.W, size.H)
	// A passive hover has no text caret. An explicit reader click or palette
	// activation may focus the TextArea without changing the shell's draft.
	widget.Focus(connectionpopover.ScreenID)
	fw := wm.NewFloatingWindow(string(ui.OverlayConnectionHealth), "", widget, size.W, size.H,
		wm.WithDecoration(true), wm.WithFocusable(true), wm.WithMovable(false), wm.WithResizable(false), wm.WithClosable(false), wm.WithModal(false))
	x, y := clampPopupPosition(anchor.X, anchor.Y+1, size.W, size.H, m.width, m.height)
	fw.SetPosition(x, y)
	policy := ui.PopoverPolicy(true)
	policy.Passive = true
	if sheet {
		// A finger has no hover: a tap opens the details as a sheet, and a
		// tap beside it only closes it.
		policy = ui.OverlayPolicy{Modal: true, Focusable: true, Outside: ui.OutsideCloseAndConsume}
		content, frame := phoneSheetFrame(fw)
		m.placePhoneSheet(fw, content, frame)
	}
	m.overlayHost.Open(ui.OverlayConnectionHealth, fw, policy, func() { m.connectionHover = nil })
	m.connectionHover = &connectionHoverState{owner: m.ws, generation: m.workspaces.switchGen.Load(), body: body, widget: widget, action: action, anchor: anchor, width: m.width, height: m.height}
}

func (m *App) syncConnectionHover() {
	h := m.connectionHover
	if h == nil {
		return
	}
	anchor := m.headerActionRect(h.action)
	fw := m.overlayHost.Window(ui.OverlayConnectionHealth)
	content, frame := phoneSheetFrame(fw)
	sheet := frame != nil && frame.IsSheet()
	if fw == nil || sheet != m.phoneChrome() || h.owner != m.ws || h.generation != m.workspaces.switchGen.Load() ||
		!sheet && (anchor.Empty() || m.width < 24 || m.height-anchor.Y < 9) ||
		m.windowManager.TopWindow() != fw && !m.readerCoveredByMenu(ui.OverlayConnectionHealth) {
		m.clearConnectionHover()
		return
	}
	// A metric sample must not replace the text the user selected to copy.
	if h.widget.Host().HasPointerCapture() || h.body.HasActiveSelection() {
		return
	}
	changed := h.body.SetProjection(m.connectionProjection())
	if !changed && h.anchor == anchor && h.width == m.width && h.height == m.height {
		return
	}
	h.body.SetTokens(m.rootHost.Tokens())
	if sheet {
		m.placePhoneSheet(fw, content, frame)
	} else {
		size := h.body.PreferredSize(m.width-2, m.height-anchor.Y-1)
		fw.SetSize(size.W, size.H)
		x, y := clampPopupPosition(anchor.X, anchor.Y+1, size.W, size.H, m.width, m.height)
		fw.SetPosition(x, y)
	}
	h.widget.Host().MarkLayout()
	fw.MarkContentDirty()
	h.anchor, h.width, h.height = anchor, m.width, m.height
}

func (m *App) handleConnectionHealthAction(msg connectionpopover.ActionMsg) tea.Cmd {
	if h := m.connectionHover; h == nil || msg.Screen != h.body || h.owner != m.ws || h.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	switch msg.Action {
	case "connections":
		m.clearConnectionHover()
		return m.OpenRemotes()
	case "close":
		m.clearConnectionHover()
		return nil
	case connectionpopover.ActionRunOn:
		m.clearConnectionHover()
		return m.openRunOnMenu()
	case connectionpopover.ActionReportBug:
		m.clearConnectionHover()
		m.openBugReport(bugReportDraft{})
		return nil
	case coreprotocol.UpdateRestartMethod, updateReviewAction:
		// Close this reader before checking the window's real blockers or
		// opening the list of running work.
		m.clearConnectionHover()
		return m.runUpdateAction(msg.Action)
	}
	// An update step keeps the popover open, so its progress stays in view.
	return m.runUpdateAction(msg.Action)
}

// formatUptime keeps the two largest units: "45s", "12m 4s", "3h 20m", "2d 5h".
func formatUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	seconds := int64(d / time.Second)
	days, hours, minutes := seconds/86400, seconds/3600%24, seconds/60%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%dm %ds", minutes, seconds%60)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}
