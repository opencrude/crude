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
)

// remoteAccessState is the host's live view of remote access. A long poll
// keeps it current: a device asking to pair appears without a refresh.
type remoteAccessState struct {
	admin         shellport.RemoteAccessAdmin
	localHost     bool
	generation    uint64
	cancel        context.CancelFunc
	watching      context.CancelFunc
	watchSequence uint64
	busy          bool
	loaded        bool
	notice        string
	failed        bool // notice says why something did not work
	// allowing is the listen address that the owner allowed on the pairing
	// page, until the host listens there (continuePairing).
	allowing string
	view     coreprotocol.RemoteAccessView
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
	Removed      int
	View         coreprotocol.RemoteAccessView
	Err          error
	RefreshError error
	Certificates coreprotocol.RemoteCertificates
}

func (RemoteAccessResultMsg) String() string     { return "[remote access result redacted]" }
func (v RemoteAccessResultMsg) GoString() string { return v.String() }

// RemoteAccessWatchMsg carries a view that changed on the host.
type RemoteAccessWatchMsg struct {
	Sequence   uint64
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

func remoteListenPort(address string) string {
	first, _, _ := strings.Cut(address, ",")
	_, port, err := net.SplitHostPort(first)
	if err != nil || network.ValidateListenAddress(net.JoinHostPort("127.0.0.1", port)) != nil {
		_, port, _ = net.SplitHostPort(network.DefaultSettings().RemoteListenAddress)
	}
	return port
}

func remoteListenOptions(address string, interfaces []network.RemoteInterface) []ui.FormOption {
	port := remoteListenPort(address)
	option := func(host, label, detail string) ui.FormOption {
		return ui.FormOption{ID: net.JoinHostPort(host, port), Label: label, Detail: detail}
	}
	automatic := option(network.AutomaticHost, "Automatic", "No local network")
	if best, ok := network.AutomaticInterface(interfaces); ok {
		automatic.Detail = best.Name + " · " + best.Address
		automatic.CompactDetail = best.Name
	}
	options := []ui.FormOption{
		option("127.0.0.1", "Only this computer", "127.0.0.1"),
		automatic,
	}
	for _, item := range interfaces {
		detail := item.Address
		if item.Tunnel {
			detail = "Tunnel · " + detail
		} else if item.Virtual {
			detail = "Virtual · " + detail
		}
		adapter := option(network.InterfaceHost(item.Name), item.Name, detail)
		adapter.CompactDetail = item.Address
		options = append(options, adapter)
	}
	options = append(options, option("0.0.0.0", "All IPv4 interfaces", "0.0.0.0"))
	for _, choice := range network.ListenChoices(address) {
		if slices.ContainsFunc(options, func(o ui.FormOption) bool { return o.ID == choice }) {
			continue
		}
		host, _, _ := net.SplitHostPort(choice)
		if name, ok := network.InterfaceName(host); ok {
			options = append(options, option(host, name, "Offline"))
		} else {
			options = append(options, ui.FormOption{ID: choice, Label: choice})
		}
	}
	return options
}

func remoteListenField(address string) *ui.FieldState {
	value := ui.StringsValue(network.ListenChoices(address))
	return &ui.FieldState{ID: fieldRemoteListen, Label: "Reachable from", Type: ui.FieldMultiSelect, Value: value, Initial: value,
		Description:      "Choose one or more interfaces. The first online choice sets the pairing address.",
		AllowCustomValue: true, FilterPlaceholder: "Search or enter host:port",
		Validator: func(value ui.FieldValue) []string {
			if network.ValidateListenAddress(value.String()) != nil {
				return []string{"Choose an interface or enter a host and port, such as 192.168.1.5:7340."}
			}
			return nil
		},
	}
}

// An interface toggles independently. A preset or a typed host replaces the
// selection. Removing the last choice returns to loopback, never a wildcard.
func (m *Model) changeRemoteListen(field *ui.FieldState) {
	values := field.Value.Strings()
	if values == nil && field.Value.String() != "" {
		values = network.ListenChoices(field.Value.String())
	}
	if len(values) == 0 {
		values = []string{field.Options[0].ID}
	}
	last := values[len(values)-1]
	isInterface := func(id string) bool {
		host, _, _ := net.SplitHostPort(id)
		_, ok := network.InterfaceName(host)
		return ok
	}
	if isInterface(last) {
		values = slices.DeleteFunc(slices.Clone(values), func(id string) bool { return !isInterface(id) })
	} else {
		values = []string{last}
	}
	field.Value = ui.StringsValue(values)
	field.Dirty = !field.Value.Equal(field.Initial)
	field.Options = remoteListenOptions(field.Value.String(), m.remoteAccess.view.Interfaces)
	field.Validate()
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
		networkPositiveIntField(fieldRemoteGrace, "Wait for a device", "seconds", settings.SessionGraceSeconds, "How long Crude keeps a session for a device that lost its connection."),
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
	case v.ListenError != "":
		return "Not listening · " + v.ListenError
	case !v.Config.Enabled:
		return "Off. Pair a device to turn it on."
	case v.URL == "":
		return "Starting…"
	case v.Pairing.Open && len(v.Pairing.Requests) > 0:
		return "A device asks to pair"
	case v.Pairing.Open:
		return "Waiting for a device"
	}
	if u, err := url.Parse(v.URL); err == nil && (net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")) {
		return "Only this computer can connect. Pair a device to change this."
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
	draft[1].Options = remoteListenOptions(draft[1].Value.String(), v.Interfaces)
	fields := []*ui.FieldState{draft[0], draft[1], ui.ReadOnlyFieldState(fieldRemoteStatus, "Status", m.remoteStatus(), "")}
	if local && r.listening() {
		address, _, _ := strings.Cut(v.URL, "#")
		fields = append(fields, ui.ReadOnlyFieldState("remote-url", "Address", address, "Open this address on a paired device."))
		if len(v.AdditionalURLs) > 0 {
			fields = append(fields, ui.ReadOnlyFieldState("remote-other-urls", "Also available at", strings.Join(v.AdditionalURLs, "\n"), "Use an address on the same network as your device."))
		}
	}
	// Identities are for a person who wants to check them, so they are in
	// Advanced: pairing itself compares what counts.
	fields = append(fields, draft[2])
	if local && r.loaded && v.Fingerprint != "" {
		fields = append(fields, ui.ReadOnlyFieldState("remote-fingerprint", "This computer", remoteconn.DisplayHostIdentity(v.Fingerprint), "The identity that paired devices know. Pairing shows it in Details."))
	}
	if local && r.listening() && v.CertificateSHA256 != "" {
		fields = append(fields, ui.ReadOnlyFieldState("remote-tls-pin", "Certificate SHA-256", remoteconn.DisplayFingerprint(v.CertificateSHA256), "Your browser shows the same number for this address."))
	}
	fields = append(fields, draft[3:]...)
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
	r.notice, r.failed, r.allowing = "", false, ""
	r.pending = nil
	if r.scanning != nil {
		r.scanning()
		r.scanning = nil
	}
	r.scanned = false
	r.certificates = coreprotocol.RemoteCertificates{}
	r.latest = coreprotocol.RemoteAccessView{}
	r.loaded = false
	r.view = coreprotocol.RemoteAccessView{}
}

func (m *Model) beginRemoteAccess(operation, id string) tea.Cmd {
	r := &m.remoteAccess
	if r.busy || r.admin == nil || !r.localHost || m.Scope() != setting.ScopeApplication {
		return nil
	}
	if r.cancel != nil {
		r.cancel()
	}
	r.busy, r.failed = true, false
	switch operation {
	case "pair":
		r.notice = "Starting pairing…"
	case "stop-pairing":
		r.notice = "Stopping pairing…"
	case "revoke":
		r.notice = "Removing the device…"
	default:
		r.notice = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	r.cancel = cancel
	admin, generation := r.admin, r.generation
	var reviewed []coreprotocol.RemoteDevice
	if operation == "revoke" && r.pending != nil {
		reviewed = r.pending.remoteReview.Approved()
		r.pending = nil
	}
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
			if len(reviewed) == 0 {
				result.Err = errors.New("review the devices again")
				return result
			}
			for _, d := range reviewed {
				if result.Err = admin.RevokeRemoteDevice(ctx, d.ID); result.Err != nil {
					break
				}
				result.Removed++
			}
		}
		if result.Err == nil || result.Removed > 0 {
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
	sequence := r.watchSequence
	return func() tea.Msg {
		defer cancel()
		view, err := admin.WatchRemoteAccess(ctx, revision)
		return RemoteAccessWatchMsg{Target: m, Generation: generation, Sequence: sequence, View: view, Err: err}
	}
}

func (m *Model) applyRemoteAccessWatch(msg RemoteAccessWatchMsg) tea.Cmd {
	r := &m.remoteAccess
	if msg.Target != m || msg.Generation != r.generation || msg.Sequence != r.watchSequence || m.Scope() != setting.ScopeApplication {
		return nil
	}
	r.watching = nil
	if msg.Err != nil {
		// The core ended the watch, for example when it restarted. The next
		// Refresh starts it again.
		if !errors.Is(msg.Err, context.Canceled) {
			r.loaded = false
			r.notice, r.failed = "Crude stopped receiving updates. Select Refresh.", true
			m.rebuildRemoteAccessStatus()
		}
		return nil
	}
	if msg.View.Revision > r.latest.Revision {
		r.latest = msg.View
	}
	if !r.busy && msg.View.Revision >= r.view.Revision {
		r.notice, r.failed = "", false
		if r.view.Pairing.Open && !msg.View.Pairing.Open && !r.view.Pairing.ExpiresAt.After(time.Now()) {
			r.notice = "Pairing expired. Select Pair a device to try again."
		}
		r.view = msg.View
		r.view.Devices = slices.Clone(msg.View.Devices)
		m.rebuildRemoteAccessStatus()
	}
	return tea.Batch(m.continuePairing(), m.watchRemoteAccess())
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
	r.notice, r.failed = "", result.Err != nil || result.RefreshError != nil
	if result.Err != nil {
		what := "Could not read the remote device list"
		switch result.Operation {
		case "pair":
			what = "Could not start pairing"
		case "stop-pairing":
			what = "Could not stop pairing"
		case "accept", "refuse":
			what = "Could not answer the device"
		case "revoke":
			what = "Could not remove the device"
			if result.Removed > 0 {
				what = fmt.Sprintf("Removed %d. Could not remove the next device", result.Removed)
				if result.RefreshError == nil {
					r.view = result.View
					if r.latest.Revision > r.view.Revision {
						r.view = r.latest
					}
				} else {
					r.loaded = false
				}
			}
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
			if result.Removed > 1 {
				r.notice = fmt.Sprintf("Removed %d devices.", result.Removed)
			}
		}
	} else {
		r.loaded = false
		r.notice = "Crude could not reload the device list. Select Refresh."
	}
	m.rebuildRemoteAccessStatus()
	return tea.Batch(m.continuePairing(), m.watchRemoteAccess())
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
			r.watchSequence++
		}
		// A refresh trusts the host's answer, also after the core restarted
		// and began its revisions again.
		r.latest = coreprotocol.RemoteAccessView{}
		result.Cmd = m.beginRemoteAccess("refresh", "")
	case id == "settings.remote.pair":
		if r.loaded && r.view.ListenError == "" && !s.remoteDetail() {
			s.remote.detail = pairDetail
			s.remote.pair.Clear()
			if r.listening() && !r.view.Pairing.Open {
				result.Cmd = m.beginRemoteAccess("pair", "")
			}
			s.refreshForm()
			// The pairing controls mount in the next layout. Let the host
			// register them before moving focus off the Access footer.
			result.Action = &ui.Action{ID: "ui.focus", Payload: s.remote.pair.EnterFocus(false)}
			return result
		}
	case id == "settings.remote.stop-pairing":
		if r.loaded && r.view.Pairing.Open {
			result.Cmd = m.beginRemoteAccess("stop-pairing", "")
		}
	case strings.HasPrefix(id, remoteRevokePrefix):
		return s.reviewDeviceRows([]ui.TableRow{{ID: strings.TrimPrefix(id, remoteRevokePrefix)}})
	case id == "settings.remote.confirm-revoke":
		device, _ := action.Payload.(string)
		if r.pending != nil && r.pending.ID == device && s.remoteRevokeRelevant(*r.pending) {
			review := r.pending.remoteReview
			if !review.Decide(true) {
				return s.askDeviceRemoval(review)
			}
			for _, d := range review.Approved() {
				if !r.hasDevice(d) {
					r.pending = nil
					return result
				}
			}
			result.Cmd = m.beginRemoteAccess("revoke", device)
		}
	}
	s.refreshForm()
	return result
}

// Keep table order and freeze the identity of every target. Cancel at any
// question drops the entire review. No device is removed before the last yes.
func (s *WorkspaceSettingsSurface) reviewDeviceRows(rows []ui.TableRow) ui.EventResult {
	if !s.remoteAdmin() || len(rows) == 0 {
		return ui.EventResult{Handled: true}
	}
	r := &s.model.remoteAccess
	if r.busy || !r.loaded {
		return ui.EventResult{Handled: true}
	}
	devices := make([]coreprotocol.RemoteDevice, 0, len(rows))
	for _, row := range rows {
		i := slices.IndexFunc(r.view.Devices, func(d coreprotocol.RemoteDevice) bool { return d.ID == row.ID && d.RevokedAt.IsZero() })
		if i < 0 {
			return ui.EventResult{Handled: true}
		}
		devices = append(devices, r.view.Devices[i])
	}
	review := ui.NewBatchReview(devices)
	review.Start()
	return s.askDeviceRemoval(review)
}

func (s *WorkspaceSettingsSurface) askDeviceRemoval(review *ui.BatchReview[coreprotocol.RemoteDevice]) ui.EventResult {
	d := review.Current()
	index, total := review.Position()
	r := &s.model.remoteAccess
	prompt := PromptMsg{Target: s.model, Kind: PromptRevokeRemoteDevice, ID: d.ID, Label: d.Name, DeviceIndex: index, RelatedCount: total, remoteReview: review, remoteGeneration: r.generation}
	r.pending = &prompt
	return remoteChanged(func() tea.Msg { return prompt })
}

func (r *remoteAccessState) hasDevice(asked coreprotocol.RemoteDevice) bool {
	return slices.ContainsFunc(r.view.Devices, func(d coreprotocol.RemoteDevice) bool {
		return d.ID == asked.ID && d.Name == asked.Name && d.Fingerprint == asked.Fingerprint && d.CreatedAt.Equal(asked.CreatedAt) && d.RevokedAt.IsZero()
	})
}

func (s *WorkspaceSettingsSurface) remoteRevokeRelevant(prompt PromptMsg) bool {
	if !s.remoteAdmin() || prompt.Target != s.model {
		return false
	}
	r := &s.model.remoteAccess
	if r.busy || !r.loaded || r.pending == nil || prompt.remoteReview == nil || r.pending.remoteReview != prompt.remoteReview || r.pending.ID != prompt.ID || prompt.remoteGeneration != r.generation {
		return false
	}
	return r.hasDevice(prompt.remoteReview.Current())
}

// CancelDeviceReview discards all prior answers to this exact confirmation.
func (s *WorkspaceSettingsSurface) CancelDeviceReview(prompt PromptMsg) {
	if s.model == nil || s.model != prompt.Target {
		return
	}
	r := &s.model.remoteAccess
	if r.pending != nil && r.pending.remoteReview == prompt.remoteReview && r.pending.ID == prompt.ID {
		r.pending = nil
	}
}
