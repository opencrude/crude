package settingspages

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/network"
	"crude/tui/screens/remotes"
	"crude/tui/ui"
)

// Pair a device is a page inside Remote access. It mounts the screen that the
// Remotes sidebar shows too; this file only gives it the host's state and
// carries out its decisions.
const pairDetail = "pair"

func (s *WorkspaceSettingsSurface) pairingPage() bool {
	return s.remoteTab() == "access" && s.remote.detail == pairDetail
}

func (s *WorkspaceSettingsSurface) initPairing() {
	s.remote.pair = remotes.NewPairDevice(nil, s.controlID("settings/remote/pair"))
	s.remote.pair.SetTokens(s.tokens)
	s.remote.pair.SetPage(s.decidePairing)
}

// SetLargeText tells whether the terminal draws text at twice the size.
func (s *WorkspaceSettingsSurface) SetLargeText(on bool) { s.remote.pair.SetLargeText(on) }

// TickPairing advances the countdown on the shell's ordinary clock. It does
// not need a fast animation tick, a network read or a new form every second.
func (s *WorkspaceSettingsSurface) TickPairing(now time.Time) bool {
	return s.remoteTab() == "access" && s.remote.pair.Counting() && s.remote.pair.Tick(now) && s.finder == nil
}

func (s *WorkspaceSettingsSurface) syncPairing() {
	state := &s.model.remoteAccess
	if problem := s.model.SaveError(); problem != "" && state.allowing != "" {
		state.allowing, state.notice, state.failed = "", problem, true
	}
	newRequest := s.remote.pair.SetState(remotes.PairState{
		Local: true, Loaded: state.loaded, Busy: state.busy || state.allowing != "", Notice: state.notice, Failed: state.failed, View: state.view,
	}, time.Now())
	if newRequest && s.pairingPage() && s.finder == nil {
		s.focusID(s.remote.pair.EnterFocus(false))
	}
}

// allowRemoteAccess turns remote access on for the network. The page saves
// the two settings as it saves every edit, and pairing starts when the host
// listens (continuePairing).
func (m *Model) allowRemoteAccess() {
	enabled, listen := m.fieldAt(catNetworkRemoteAccess, fieldRemoteEnabled), m.fieldAt(catNetworkRemoteAccess, fieldRemoteListen)
	config := m.remoteAccess.view.Config
	config.ListenAddress = listen.Value.String()
	config.PublicURL = strings.TrimSpace(m.value(catNetworkRemoteAccess, fieldRemotePublicURL))
	address := remotes.NetworkAddress(config)
	// One edit: no save may turn access on for this computer alone.
	enabled.Value, listen.Value = ui.StringValue("on"), ui.StringsValue(network.ListenChoices(address))
	syncRemoteListen(listen, m.fieldAt(catNetworkRemoteAccess, fieldRemoteFamily), m.remoteAccess.view.Interfaces)
	for _, f := range []*ui.FieldState{enabled, listen} {
		f.Dirty = !f.Value.Equal(f.Initial)
		f.Validate()
	}
	m.remoteAccess.allowing = address
	m.remoteAccess.notice, m.remoteAccess.failed = "", false
	m.changed(false)
}

// continuePairing opens the pairing window once the host listens where the
// owner allowed it.
func (m *Model) continuePairing() tea.Cmd {
	r := &m.remoteAccess
	// The host can use another port when the usual one is taken.
	same := network.WithListenPort(r.view.Config.ListenAddress, network.ListenPort(r.allowing)) == network.WithListenPort(r.allowing, network.ListenPort(r.allowing))
	if r.busy || r.allowing == "" || !r.view.Config.Enabled || !same || r.view.URL == "" && r.view.ListenError == "" {
		return nil
	}
	r.allowing = ""
	if !r.listening() || r.view.Pairing.Open {
		return nil
	}
	return m.beginRemoteAccess("pair", "")
}

func (s *WorkspaceSettingsSurface) accessContent(form *ui.FormModel) *ui.FormModel {
	r := &s.remote
	state := &s.model.remoteAccess
	v := state.view
	r.actions.SetExitActions("actionbar.exit.forward", "actionbar.exit.backward")
	s.syncPairing()
	if s.pairingPage() {
		r.actions.SetButtons()
		return formModel()
	}
	pair := ui.ActionBarButton{Label: "Pair a device", Action: "settings.remote.pair", Variant: ui.VariantPrimary, Enabled: !state.busy}
	refresh := ui.ActionBarButton{Label: "Refresh", Action: "settings.remote.refresh", Enabled: !state.busy}
	switch {
	case !state.loaded && !state.busy:
		r.actions.SetButtons(refresh)
	case v.ListenError != "":
		r.actions.SetButtons(refresh)
	case v.Pairing.Open:
		pair.Label = "Resume pairing"
		if len(v.Pairing.Requests) > 0 {
			pair.Label = "Answer the device"
		}
		r.actions.SetButtons(pair, ui.ActionBarButton{Label: "Stop pairing", Action: "settings.remote.stop-pairing", Enabled: !state.busy, Variant: ui.VariantSecondary})
	default:
		r.actions.SetButtons(pair, refresh)
	}
	return form.View(accessFields(form)...)
}

// decidePairing carries out one decision of the pairing page.
func (s *WorkspaceSettingsSurface) decidePairing(ctx ui.EventContext, action, request string) ui.EventResult {
	m := s.model
	result := remoteChanged(nil)
	if !s.pairingPage() || m.locked() {
		return result
	}
	leave := false
	switch action {
	case remotes.ActionHostCopy:
		if link := s.remote.pair.Link(); link != "" {
			result.Cmd = ctx.CopyText(link)
		}
		return result
	case remotes.ActionHostAllow:
		m.allowRemoteAccess()
	case remotes.ActionHostPair, remotes.ActionHostRetry:
		m.remoteAccess.notice, m.remoteAccess.failed = "", false
		switch {
		case !m.remoteAccess.loaded:
			result.Cmd = m.beginRemoteAccess("refresh", "")
		case m.remoteAccess.listening():
			result.Cmd = m.beginRemoteAccess("pair", "")
		}
	case remotes.ActionHostStop:
		result.Cmd, leave = m.beginRemoteAccess("stop-pairing", ""), true
	case remotes.ActionHostDone, remotes.ActionHostSettings:
		s.remote.pair.Clear()
		leave = true
	case remotes.ActionHostAccept:
		result.Cmd = m.beginRemoteAccess("accept", request)
	case remotes.ActionHostRefuse:
		result.Cmd = m.beginRemoteAccess("refuse", request)
	}
	if leave {
		return s.leavePairing(result)
	}
	s.refreshForm()
	return result
}

// leavePairing goes back to Access, with the focus on the button that opened
// the page.
func (s *WorkspaceSettingsSurface) leavePairing(result ui.EventResult) ui.EventResult {
	s.remote.detail = ""
	s.refreshForm()
	s.remote.actions.FocusFirst()
	s.FocusActions()
	return result
}
