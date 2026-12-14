package settingspages

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/internal/network"
	"crude/internal/qrcode"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

const (
	fieldRemoteEnabled     = "remote-access-enabled"
	fieldRemoteListen      = "remote-listen-address"
	fieldRemotePublicURL   = "remote-public-url"
	fieldRemoteCertificate = "remote-certificate-file"
	fieldRemoteKey         = "remote-key-file"
	fieldRemoteGrace       = "remote-session-grace"
	fieldRemoteStatus      = "remote-access-status"
	remoteRevokePrefix     = "settings.remote.revoke/"
	remoteAcceptPrefix     = "settings.remote.accept/"
	remoteRefusePrefix     = "settings.remote.refuse/"
)

// remoteAccessState is the host's live view of remote access. A long poll
// keeps it current: a device asking to pair appears without a refresh.
type remoteAccessState struct {
	admin      shellport.RemoteAccessAdmin
	localHost  bool
	generation uint64
	cancel     context.CancelFunc
	watching   context.CancelFunc
	busy       bool
	loaded     bool
	notice     string
	view       coreprotocol.RemoteAccessView
	// latest is the newest view that the long poll returned, also while an
	// operation was running and the form could not show it. The next poll
	// waits for a change after it, so a busy form does not ask in a loop.
	latest  coreprotocol.RemoteAccessView
	pending *PromptMsg
}

// RemoteAccessResultMsg is the result of one administrative operation.
type RemoteAccessResultMsg struct {
	Target       *Model
	Generation   uint64
	Operation    string
	View         coreprotocol.RemoteAccessView
	Err          error
	RefreshError error
}

func (RemoteAccessResultMsg) String() string     { return "[remote access result redacted]" }
func (v RemoteAccessResultMsg) GoString() string { return v.String() }

// RemoteAccessWatchMsg carries a view that changed on the host.
type RemoteAccessWatchMsg struct {
	Target     *Model
	Generation uint64
	View       coreprotocol.RemoteAccessView
	Err        error
}

// String hides the device list from logs and %v output.
func (RemoteAccessWatchMsg) String() string { return "[remote access view redacted]" }

// GoString hides the device list from %#v output.
func (v RemoteAccessWatchMsg) GoString() string { return v.String() }

func remoteInfo(id, label, text, help string) *ui.FieldState {
	// A non-editable nav presentation has no text editor or clipboard endpoint.
	return &ui.FieldState{ID: id, Label: label, Type: ui.FieldNav, Columns: []string{text}, ReadOnly: true, Description: help}
}

func remoteOperation(id, label, text, help string, disabled bool) *ui.FieldState {
	return &ui.FieldState{ID: id, Label: label, Type: ui.FieldNav, Target: id, Columns: []string{text}, Description: help, Disabled: disabled}
}

func (m *Model) buildRemoteAccessForm(settings network.Settings) *ui.FormModel {
	settings = m.networkDisplaySettings(settings)
	fields := []*ui.FieldState{
		ui.SeparatorFieldState("remote-listeners", "Web access"),
		ui.BoolFieldState(fieldRemoteEnabled, "Allow remote access", settings.RemoteAccessEnabled, "Serve the browser client and end-to-end links to paired devices; Save applies listener changes on this host."),
		ui.TextFieldState(fieldRemoteListen, "Listen address", settings.RemoteListenAddress, "TCP host:port. Keep 127.0.0.1 behind Tailscale serve or nginx, or listen on another interface with a certificate."),
		ui.TextFieldState(fieldRemotePublicURL, "Public address", settings.RemotePublicURL, "The https address devices open, for example https://laptop.example.ts.net. Required behind a proxy."),
		ui.TextFieldState(fieldRemoteCertificate, "Certificate file", settings.RemoteCertificateFile, "Optional PEM certificate. With a key file, Crude serves HTTPS itself."),
		ui.TextFieldState(fieldRemoteKey, "Key file", settings.RemoteKeyFile, "Optional PEM private key for the certificate file."),
		networkPositiveIntField(fieldRemoteGrace, "Session grace", "seconds", settings.SessionGraceSeconds, "Keep disconnected sessions resumable for this long; default 900 seconds (15 minutes)."),
	}
	fields[3].Placeholder = "https://laptop.example.ts.net"
	if !m.remoteAccess.localHost {
		for _, field := range fields {
			if field.Type != ui.FieldSeparator {
				field.ReadOnly = true
			}
		}
	}
	return m.remoteAccessForm(fields)
}

func (m *Model) remoteAccessForm(fields []*ui.FieldState) *ui.FormModel {
	r := &m.remoteAccess
	v := r.view
	status := r.notice
	if status == "" {
		switch {
		case m.Scope() == setting.ScopeWorkspace:
			status = "Application-owned; workspace access is read-only"
		case !r.localHost:
			status = "Unavailable: remote access administration requires the local host"
		case r.admin == nil:
			status = "Unavailable: this core has no remote access administrator"
		case !r.loaded && r.busy:
			status = "Loading remote access…"
		case !r.loaded:
			status = "Refresh to load paired devices"
		case !v.Config.Enabled:
			status = "Off · turn on Allow remote access and save"
		case v.ListenError != "":
			status = "Not listening · " + v.ListenError
		case v.URL == "":
			status = "Starting the listener…"
		default:
			status = fmt.Sprintf("Listening · %d paired devices", activeDevices(v.Devices))
		}
	}
	fields = append(fields, ui.SeparatorFieldState("remote-devices", "Devices"), remoteInfo(fieldRemoteStatus, "Status", status, "Only the local host can pair or remove devices."))
	unavailable := m.Scope() != setting.ScopeApplication || !r.localHost || r.admin == nil || r.busy
	if v.Fingerprint != "" {
		fields = append(fields, remoteInfo("remote-fingerprint", "Host identity", spacedFingerprint(v.Fingerprint), "Devices pin this identity when they pair; it is part of the pairing address."))
	}
	listening := r.loaded && v.Config.Enabled && v.URL != "" && v.ListenError == ""
	if listening {
		fields = append(fields, remoteInfo("remote-url", "Pairing address", v.URL, "Open this address in a browser on the device, or paste it in Connections on another computer."))
	}
	fields = append(fields, remoteOperation("settings.remote.refresh", "Refresh devices", "Refresh", "Show paired devices and who can connect.", unavailable))
	switch {
	case v.Pairing.Open:
		fields = append(fields, remoteOperation("settings.remote.stop-pairing", "Pairing window", "Stop pairing", "Open until "+v.Pairing.ExpiresAt.Local().Format(time.TimeOnly)+". One device can pair in this window.", unavailable))
		if code, err := qrcode.Encode(v.URL); err == nil && v.URL != "" {
			fields = append(fields, &ui.FieldState{ID: "remote-qr", Label: "Scan on the device", Type: ui.FieldTextArea, ReadOnly: true, Rows: (code.Size() + 5) / 2, Value: ui.StringValue(code.String(2)), Initial: ui.StringValue(code.String(2)), Description: "Scan with the device's camera to open the pairing address."})
		}
		if len(v.Pairing.Requests) == 0 {
			fields = append(fields, remoteInfo("remote-waiting", "Waiting", "Open the pairing address on the device", "The device then shows seven emoji. They appear here too, to compare."))
		}
		for _, request := range v.Pairing.Requests {
			name := request.Name
			fields = append(fields,
				remoteInfo("remote-request/"+request.ID, "Device asking", name, "Compare the emoji with the device's screen. Accept only if all seven match in the same order."),
				remoteInfo("remote-emoji/"+request.ID, "Emoji", strings.Join(request.Emoji, "  "), strings.Join(request.EmojiNames, " · ")),
				remoteOperation(remoteAcceptPrefix+request.ID, "Accept "+name, "They match", "Admit this device. It can then open workspaces on this computer until you remove it.", unavailable),
				remoteOperation(remoteRefusePrefix+request.ID, "Refuse "+name, "They don't match", "Refuse this device. A different set of emoji means someone may be in between.", unavailable),
			)
		}
	default:
		fields = append(fields, remoteOperation("settings.remote.pair", "Pair a device", "Pair a device", "Open a five-minute window in which one device can ask to pair.", unavailable || !listening))
	}
	if r.loaded && len(v.Devices) == 0 {
		fields = append(fields, remoteInfo("remote-no-devices", "Paired devices", "None", "Choose Pair a device to add one."))
	}
	for _, device := range v.Devices {
		seen := "Never connected"
		if !device.LastSeen.IsZero() {
			seen = "Last seen " + device.LastSeen.Local().Format(time.DateTime)
		}
		if !device.RevokedAt.IsZero() {
			seen += " · Removed"
		}
		fields = append(fields, remoteOperation(remoteRevokePrefix+device.ID, "Remove "+device.Name, seen, "Remove this device after confirmation; its sessions end and it must pair again to reconnect.", unavailable || !r.loaded || !device.RevokedAt.IsZero()))
	}
	return m.networkForm("remote-access", fields...)
}

func activeDevices(devices []coreprotocol.RemoteDevice) int {
	n := 0
	for _, d := range devices {
		if d.RevokedAt.IsZero() {
			n++
		}
	}
	return n
}

// spacedFingerprint groups a fingerprint in fours for reading aloud.
func spacedFingerprint(s string) string {
	var parts []string
	for len(s) > 4 {
		parts, s = append(parts, s[:4]), s[4:]
	}
	return strings.Join(append(parts, s), " ")
}

// rebuildRemoteAccessStatus preserves scalar draft fields and their initial
// values when asynchronous administrative evidence changes.
func (m *Model) rebuildRemoteAccessStatus() {
	if len(m.categories) <= catNetworkRemoteAccess {
		return
	}
	old := m.categories[catNetworkRemoteAccess].Form
	var fields []*ui.FieldState
	for _, field := range old.Fields() {
		if field.ID == "remote-devices" {
			break
		}
		if strings.HasPrefix(field.ID, "network-remote-access-") {
			continue
		}
		fields = append(fields, field)
	}
	form := m.remoteAccessForm(fields)
	m.categories[catNetworkRemoteAccess].Form = form
	m.bindForm(catNetworkRemoteAccess)
}

// SetRemoteAccessAdmin binds a host service once per retained Settings model.
// localHost must come from the selected core's authenticated attachment, never
// from a user-editable backend label. False always leaves admission read-only.
func (s *WorkspaceSettingsSurface) SetRemoteAccessAdmin(admin shellport.RemoteAccessAdmin, localHost bool) tea.Cmd {
	m := s.model
	if m == nil {
		return nil
	}
	m.cancelRemoteAccess()
	m.remoteAccess.admin, m.remoteAccess.localHost = admin, localHost
	for _, id := range []string{fieldRemoteEnabled, fieldRemoteListen, fieldRemotePublicURL, fieldRemoteCertificate, fieldRemoteKey, fieldRemoteGrace} {
		if field := m.fieldAt(catNetworkRemoteAccess, id); field != nil {
			field.ReadOnly = !localHost || m.Scope() != setting.ScopeApplication
		}
	}
	m.rebuildRemoteAccessStatus()
	if admin == nil || !localHost || m.Scope() != setting.ScopeApplication {
		s.refreshForm()
		return nil
	}
	cmd := m.beginRemoteAccess("refresh", "")
	s.refreshForm()
	return cmd
}

// CancelRemoteAccess cancels the retained form's requests. The overlay host
// calls it when Settings closes or its workspace is replaced. An open pairing
// window stays open on the host until it expires or someone stops it.
func (s *WorkspaceSettingsSurface) CancelRemoteAccess() {
	if s.model != nil {
		s.model.cancelRemoteAccess()
		s.model.rebuildRemoteAccessStatus()
	}
}

func (m *Model) cancelRemoteAccess() {
	r := &m.remoteAccess
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	if r.watching != nil {
		r.watching()
		r.watching = nil
	}
	r.generation++
	r.busy = false
	r.notice = ""
	r.pending = nil
	r.latest = coreprotocol.RemoteAccessView{}
}

func (m *Model) beginRemoteAccess(operation, id string) tea.Cmd {
	r := &m.remoteAccess
	if r.busy || r.admin == nil || !r.localHost || m.Scope() != setting.ScopeApplication {
		return nil
	}
	if r.cancel != nil {
		r.cancel()
	}
	r.busy = true
	switch operation {
	case "pair":
		r.notice = "Opening the pairing window…"
	case "stop-pairing":
		r.notice = "Closing the pairing window…"
	case "accept":
		r.notice = "Admitting the device…"
	case "refuse":
		r.notice = "Refusing the device…"
	case "revoke":
		r.notice = "Removing the device…"
	default:
		r.notice = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	r.cancel = cancel
	admin, generation := r.admin, r.generation
	m.rebuildRemoteAccessStatus()
	return func() tea.Msg {
		defer cancel()
		result := RemoteAccessResultMsg{Target: m, Generation: generation, Operation: operation}
		if err := ctx.Err(); err != nil {
			result.Err = err
			return result
		}
		switch operation {
		case "pair":
			_, result.Err = admin.OpenRemotePairing(ctx)
		case "stop-pairing":
			result.Err = admin.CloseRemotePairing(ctx)
		case "accept", "refuse":
			result.Err = admin.DecideRemotePairing(ctx, id, operation == "accept")
		case "revoke":
			result.Err = admin.RevokeRemoteDevice(ctx, id)
		}
		if result.Err == nil {
			result.View, result.RefreshError = admin.RemoteAccess(ctx)
			if operation == "refresh" {
				result.Err = result.RefreshError
			}
		}
		return result
	}
}

// watchRemoteAccess waits for the next change after the shown revision.
func (m *Model) watchRemoteAccess() tea.Cmd {
	r := &m.remoteAccess
	if r.watching != nil || r.admin == nil || !r.loaded || !r.localHost || m.Scope() != setting.ScopeApplication {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.watching = cancel
	admin, generation, revision := r.admin, r.generation, max(r.view.Revision, r.latest.Revision)
	return func() tea.Msg {
		defer cancel()
		view, err := admin.WatchRemoteAccess(ctx, revision)
		return RemoteAccessWatchMsg{Target: m, Generation: generation, View: view, Err: err}
	}
}

func (m *Model) applyRemoteAccessWatch(msg RemoteAccessWatchMsg) tea.Cmd {
	r := &m.remoteAccess
	if msg.Target != m || msg.Generation != r.generation || m.Scope() != setting.ScopeApplication {
		return nil
	}
	r.watching = nil
	if msg.Err != nil {
		// The core ended the watch, for example when it restarted. The next
		// Refresh starts it again.
		if !errors.Is(msg.Err, context.Canceled) {
			r.loaded = false
			r.notice = "Crude stopped receiving updates. Select Refresh."
			m.rebuildRemoteAccessStatus()
		}
		return nil
	}
	if msg.View.Revision > r.latest.Revision {
		r.latest = msg.View
	}
	if !r.busy && msg.View.Revision >= r.view.Revision {
		r.view = msg.View
		r.view.Devices = slices.Clone(msg.View.Devices)
		m.rebuildRemoteAccessStatus()
	}
	return m.watchRemoteAccess()
}

func (m *Model) applyRemoteAccessResult(result RemoteAccessResultMsg) tea.Cmd {
	r := &m.remoteAccess
	if result.Target != m || result.Generation != r.generation || !r.busy || m.Scope() != setting.ScopeApplication {
		return nil
	}
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.busy = false
	r.notice = ""
	if result.Err != nil {
		what := "Could not read the remote device list"
		switch result.Operation {
		case "pair":
			what = "Could not open the pairing window"
		case "stop-pairing":
			what = "Could not close the pairing window"
		case "accept", "refuse":
			what = "Could not answer the device"
		case "revoke":
			what = "Could not remove the device"
		}
		r.notice = usertext.Failure(what, result.Err)
		if fault, ok := errors.AsType[*coreprotocol.Fault](result.Err); ok && fault.Code == "forbidden" {
			r.notice = usertext.Join(what, "Open Remote access on the host computer")
		}
		if result.Operation == "refresh" {
			r.loaded = false
		}
	} else if result.RefreshError == nil {
		r.loaded = true
		r.view = result.View
		if r.latest.Revision > r.view.Revision {
			// The long poll saw a newer view while the operation ran.
			r.view = r.latest
		}
		r.view.Devices = slices.Clone(r.view.Devices)
		switch result.Operation {
		case "revoke":
			r.notice = "Device removed"
		case "accept":
			r.notice = "Device paired"
		case "refuse":
			r.notice = "Device refused"
		}
	} else {
		r.notice = "Crude could not reload the device list. Select Refresh."
	}
	m.rebuildRemoteAccessStatus()
	return m.watchRemoteAccess()
}

func (s *WorkspaceSettingsSurface) handleRemoteAccessAction(action ui.Action) ui.EventResult {
	m := s.model
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	if m == nil || m.selected != catNetworkRemoteAccess || m.Scope() != setting.ScopeApplication {
		return result
	}
	r := &m.remoteAccess
	if !r.localHost || r.admin == nil || r.busy {
		return result
	}
	id := string(action.ID)
	switch {
	case id == "settings.remote.refresh":
		if r.watching != nil {
			r.watching()
			r.watching = nil
		}
		// A refresh trusts the host's answer, also after the core restarted
		// and began its revisions again.
		r.latest = coreprotocol.RemoteAccessView{}
		result.Cmd = m.beginRemoteAccess("refresh", "")
	case id == "settings.remote.pair":
		if r.loaded && r.view.Config.Enabled && !r.view.Pairing.Open {
			result.Cmd = m.beginRemoteAccess("pair", "")
		}
	case id == "settings.remote.stop-pairing":
		if r.loaded && r.view.Pairing.Open {
			result.Cmd = m.beginRemoteAccess("stop-pairing", "")
		}
	case strings.HasPrefix(id, remoteAcceptPrefix), strings.HasPrefix(id, remoteRefusePrefix):
		accept := strings.HasPrefix(id, remoteAcceptPrefix)
		request := strings.TrimPrefix(strings.TrimPrefix(id, remoteAcceptPrefix), remoteRefusePrefix)
		if r.loaded && slices.ContainsFunc(r.view.Pairing.Requests, func(p coreprotocol.RemotePairingRequest) bool { return p.ID == request }) {
			operation := "refuse"
			if accept {
				operation = "accept"
			}
			result.Cmd = m.beginRemoteAccess(operation, request)
		}
	case strings.HasPrefix(id, remoteRevokePrefix):
		if !r.loaded {
			return result
		}
		device := strings.TrimPrefix(id, remoteRevokePrefix)
		for _, d := range r.view.Devices {
			if d.ID == device && d.RevokedAt.IsZero() {
				copy := d
				prompt := PromptMsg{Target: m, Kind: PromptRevokeRemoteDevice, ID: device, Label: d.Name, remoteDevice: &copy, remoteGeneration: r.generation}
				r.pending = &prompt
				result.Cmd = func() tea.Msg { return prompt }
				break
			}
		}
	case id == "settings.remote.confirm-revoke":
		device, _ := action.Payload.(string)
		if r.pending != nil && r.pending.ID == device && s.remoteRevokeRelevant(*r.pending) {
			result.Cmd = m.beginRemoteAccess("revoke", device)
		}
	}
	s.refreshForm()
	return result
}

func (s *WorkspaceSettingsSurface) remoteRevokeRelevant(prompt PromptMsg) bool {
	m := s.model
	if m == nil || prompt.Target != m || m.selected != catNetworkRemoteAccess || m.Scope() != setting.ScopeApplication || !m.remoteAccess.localHost || m.remoteAccess.busy || prompt.remoteDevice == nil || prompt.remoteGeneration != m.remoteAccess.generation {
		return false
	}
	// The question stays valid while the device on screen is the one that
	// it named. Pairing it again makes another record, even with the same key.
	asked := prompt.remoteDevice
	return slices.ContainsFunc(m.remoteAccess.view.Devices, func(d coreprotocol.RemoteDevice) bool {
		return d.ID == asked.ID && d.Name == asked.Name && d.Fingerprint == asked.Fingerprint && d.CreatedAt.Equal(asked.CreatedAt) && d.RevokedAt.IsZero()
	}) && asked.RevokedAt.IsZero()
}
