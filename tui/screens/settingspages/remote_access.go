package settingspages

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/internal/network"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

const (
	fieldRemoteCertificateID = "remote-certificate-id"
	fieldRemoteEnabled       = "remote-access-enabled"
	fieldRemoteListen        = "remote-listen-address"
	fieldRemotePublicURL     = "remote-public-url"
	fieldRemoteCertificate   = "remote-certificate-file"
	fieldRemoteKey           = "remote-key-file"
	fieldRemoteGrace         = "remote-session-grace"
	fieldRemoteStatus        = "remote-access-status"
	remoteRevokePrefix       = "settings.remote.revoke/"
	remoteAcceptPrefix       = "settings.remote.accept/"
	remoteRefusePrefix       = "settings.remote.refuse/"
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
	latest       coreprotocol.RemoteAccessView
	pending      *PromptMsg
	certificates coreprotocol.RemoteCertificates
	scanned      bool
	scanning     context.CancelFunc
}

// RemoteAccessResultMsg is the result of one administrative operation.
type RemoteAccessResultMsg struct {
	Target       *Model
	Generation   uint64
	Operation    string
	View         coreprotocol.RemoteAccessView
	Err          error
	RefreshError error
	Certificates coreprotocol.RemoteCertificates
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

func (r *remoteAccessState) listening() bool {
	return r.loaded && r.view.Config.Enabled && r.view.URL != "" && r.view.ListenError == ""
}

// Keep one listen address, whether the owner chose a preset or typed a bind.
func remoteListenOptions(address string) []ui.FormOption {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		_, port, _ = net.SplitHostPort(network.DefaultSettings().RemoteListenAddress)
	}
	options := []ui.FormOption{
		{ID: net.JoinHostPort("127.0.0.1", port), Label: "This computer only", Detail: "Loopback or a reverse proxy"},
		{ID: net.JoinHostPort("0.0.0.0", port), Label: "All interfaces", Detail: "Includes your local network"},
	}
	if address != options[0].ID && address != options[1].ID {
		options = append(options, ui.FormOption{ID: address, Label: address})
	}
	return options
}

func remoteListenField(address string) *ui.FieldState {
	f := ui.SelectFieldState(fieldRemoteListen, "Listen on", address, remoteListenOptions(address), "Turn access off before switching interfaces.")
	f.AllowCustomValue = true
	f.Placeholder = "Choose or enter host:port"
	return f
}

func (m *Model) buildRemoteAccessForm(settings network.Settings) *ui.FormModel {
	settings = m.networkDisplaySettings(settings)
	fields := []*ui.FieldState{
		ui.BoolFieldState(fieldRemoteEnabled, "Allow remote access", settings.RemoteAccessEnabled, "Let paired devices connect to Crude."),
		remoteListenField(settings.RemoteListenAddress),
		advancedSettings("Set the public address and reconnect time."),
		ui.TextFieldState(fieldRemotePublicURL, "Public address", settings.RemotePublicURL, "Use the address of your proxy. Leave blank for direct access."),
		certificateFileField(fieldRemoteCertificate, "Certificate file", settings.RemoteCertificateFile),
		certificateFileField(fieldRemoteKey, "Private key", settings.RemoteKeyFile),
		{ID: fieldRemoteCertificateID, Type: ui.FieldNav, Value: ui.StringValue(settings.RemoteCertificateID), Initial: ui.StringValue(settings.RemoteCertificateID)},
		networkPositiveIntField(fieldRemoteGrace, "Reconnect time", "seconds", settings.SessionGraceSeconds, "Keep a disconnected session open for this long."),
	}
	fields[3].Placeholder = "Automatic"
	return m.remoteAccessForm(fields)
}

func (m *Model) remoteStatus() string {
	r := &m.remoteAccess
	v := r.view
	switch {
	case m.Scope() == setting.ScopeWorkspace:
		return "Open Application settings to manage devices."
	case !r.localHost:
		return "Open Remote access on the host computer."
	case r.admin == nil:
		return "This host cannot manage devices."
	case r.notice != "":
		return r.notice
	case !r.loaded && r.busy:
		return "Loading devices…"
	case !r.loaded:
		return "Select Refresh to load devices."
	case !v.Config.Enabled:
		return "Turn on remote access to pair a device."
	case v.ListenError != "":
		return "Not listening · " + v.ListenError
	case v.URL == "":
		return "Starting…"
	case v.Pairing.Open && len(v.Pairing.Requests) > 0:
		return "Review the pairing request."
	case v.Pairing.Open:
		return "Waiting for a device"
	}
	if u, err := url.Parse(v.URL); err == nil && (net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")) {
		return "This computer only. For LAN access, turn access off and choose All interfaces."
	}
	switch count := activeDevices(v.Devices); count {
	case 0:
		return "Ready to pair"
	case 1:
		return "1 paired device"
	default:
		return fmt.Sprintf("%d paired devices", count)
	}
}

// The Access draft stays mounted in the model while the surface shows pairing.
func (m *Model) remoteAccessForm(draft []*ui.FieldState) *ui.FormModel {
	r := &m.remoteAccess
	v := r.view
	local := r.localHost && m.Scope() == setting.ScopeApplication
	for _, f := range draft {
		if !f.IsSection() {
			f.ReadOnly = !local
		}
	}
	fields := []*ui.FieldState{draft[0], draft[1], ui.ReadOnlyFieldState(fieldRemoteStatus, "Status", m.remoteStatus(), "")}
	if local && r.listening() {
		address, _, _ := strings.Cut(v.URL, "#")
		fields = append(fields, ui.ReadOnlyFieldState("remote-url", "Address", address, "Open this address on a paired device."))
	}
	if local && r.loaded && v.Fingerprint != "" {
		fields = append(fields, ui.ReadOnlyFieldState("remote-fingerprint", "Host identity", remoteconn.DisplayHostIdentity(v.Fingerprint), "Compare the full identity on both screens."))
	}
	if local && r.listening() && v.CertificateSHA256 != "" {
		fields = append(fields, ui.ReadOnlyFieldState("remote-tls-pin", "Certificate SHA-256", remoteconn.DisplayFingerprint(v.CertificateSHA256), "Check the browser’s certificate. Stop if the fingerprint differs."))
	}
	fields = append(fields, draft[2:]...)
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

// rebuildRemoteAccessStatus preserves scalar draft fields and their initial
// values when asynchronous administrative evidence changes.
func (m *Model) rebuildRemoteAccessStatus() {
	if len(m.categories) <= catNetworkRemoteAccess {
		return
	}
	old := m.categories[catNetworkRemoteAccess].Form
	fields := []*ui.FieldState{
		old.Field(fieldRemoteEnabled), old.Field(fieldRemoteListen), old.Field("advanced"),
		old.Field(fieldRemotePublicURL), old.Field(fieldRemoteCertificate), old.Field(fieldRemoteKey), old.Field(fieldRemoteCertificateID), old.Field(fieldRemoteGrace),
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
	if r.scanning != nil {
		r.scanning()
		r.scanning = nil
	}
	r.scanned = false
	r.certificates = coreprotocol.RemoteCertificates{}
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
		r.notice = ""
		if r.view.Pairing.Open && !msg.View.Pairing.Open && !r.view.Pairing.ExpiresAt.After(time.Now()) {
			r.notice = "Pairing expired. Select Pair a device to try again."
		}
		r.view = msg.View
		r.view.Devices = slices.Clone(msg.View.Devices)
		m.rebuildRemoteAccessStatus()
	}
	return m.watchRemoteAccess()
}

// Certificate browsing must not block a pending pairing decision or its watch.
func (m *Model) scanCertificates() tea.Cmd {
	r := &m.remoteAccess
	if r.scanning != nil || !r.localHost || r.admin == nil || m.Scope() != setting.ScopeApplication {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	r.scanning = cancel
	admin, generation := r.admin, r.generation
	return func() tea.Msg {
		defer cancel()
		result := RemoteAccessResultMsg{Target: m, Generation: generation, Operation: "certificates", Err: ctx.Err()}
		if result.Err == nil {
			result.Certificates, result.Err = admin.RemoteCertificates(ctx)
		}
		return result
	}
}

func (m *Model) applyRemoteAccessResult(result RemoteAccessResultMsg) tea.Cmd {
	r := &m.remoteAccess
	if result.Target != m || result.Generation != r.generation || m.Scope() != setting.ScopeApplication {
		return nil
	}
	if result.Operation == "certificates" {
		if r.scanning == nil {
			return nil
		}
		r.scanning()
		r.scanning = nil
		r.scanned = true
		r.certificates = result.Certificates
		if result.Err != nil {
			r.certificates.Notice = "Cannot read certificates. Unlock the store and refresh."
		}
		return nil
	}
	if !r.busy {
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
		r.loaded = false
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
	if s.remoteTab() == "devices" || s.remoteTab() == "https" {
		id := string(action.ID)
		if id != "settings.remote.refresh" && !strings.HasPrefix(id, remoteRevokePrefix) && id != "settings.remote.confirm-revoke" {
			return s.remoteCatalogAction(action)
		}
	}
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
		if r.listening() && !s.remoteDetail() {
			s.remote.detail = pairDetail
			if !r.view.Pairing.Open {
				result.Cmd = m.beginRemoteAccess("pair", "")
			}
			s.remote.actions.FocusFirst()
			s.focusID(s.remote.actions.ID())
		}
	case id == "settings.remote.stop-pairing":
		if r.loaded && r.view.Pairing.Open {
			result.Cmd = m.beginRemoteAccess("stop-pairing", "")
		}
	case strings.HasPrefix(id, remoteAcceptPrefix), strings.HasPrefix(id, remoteRefusePrefix):
		accept := strings.HasPrefix(id, remoteAcceptPrefix)
		request := strings.TrimPrefix(strings.TrimPrefix(id, remoteAcceptPrefix), remoteRefusePrefix)
		if s.pairingPage() && r.listening() && r.view.Pairing.Open && r.view.Pairing.ExpiresAt.After(time.Now()) && slices.ContainsFunc(r.view.Pairing.Requests, func(p coreprotocol.RemotePairingRequest) bool {
			return p.ID == request && (!accept || len(p.Emoji) == 7)
		}) {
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
