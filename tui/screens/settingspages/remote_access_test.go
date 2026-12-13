package settingspages

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/internal/network"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/setting"
)

// remoteAdminStub is the host's remote access service. Each call records
// itself; WatchRemoteAccess returns the next view sent on changes.
type remoteAdminStub struct {
	mu                   sync.Mutex
	view                 coreprotocol.RemoteAccessView
	err                  error
	reads, opens, closes int
	decided              map[string]bool
	revoked              string
	changes              chan coreprotocol.RemoteAccessView
}

func (a *remoteAdminStub) RemoteAccess(context.Context) (coreprotocol.RemoteAccessView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reads++
	return a.view, a.err
}

func (a *remoteAdminStub) WatchRemoteAccess(ctx context.Context, revision uint64) (coreprotocol.RemoteAccessView, error) {
	select {
	case v := <-a.changes:
		return v, nil
	case <-ctx.Done():
		return coreprotocol.RemoteAccessView{}, ctx.Err()
	}
}

func (a *remoteAdminStub) OpenRemotePairing(context.Context) (coreprotocol.RemotePairing, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.opens++
	if a.err == nil {
		a.view.Revision++
		a.view.Pairing = coreprotocol.RemotePairing{Open: true, ExpiresAt: time.Now().Add(5 * time.Minute)}
	}
	return a.view.Pairing, a.err
}

func (a *remoteAdminStub) CloseRemotePairing(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closes++
	a.view.Revision++
	a.view.Pairing = coreprotocol.RemotePairing{}
	return a.err
}

func (a *remoteAdminStub) DecideRemotePairing(_ context.Context, id string, accept bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.decided == nil {
		a.decided = map[string]bool{}
	}
	a.decided[id] = accept
	a.view.Revision++
	a.view.Pairing.Requests = nil
	return a.err
}

func (a *remoteAdminStub) RevokeRemoteDevice(_ context.Context, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.revoked = id
	a.view.Revision++
	a.view.Devices[0].RevokedAt = time.Now()
	return a.err
}

const remoteSettingsFingerprint = "abcdefghijklmnopqrstuvwxyz234567"

func remoteSettingsView() coreprotocol.RemoteAccessView {
	return coreprotocol.RemoteAccessView{
		Revision:    1,
		Config:      coreprotocol.RemoteAccessConfig{Enabled: true, ListenAddress: "127.0.0.1:7340"},
		URL:         "https://laptop.example.ts.net#pair=" + remoteSettingsFingerprint,
		Fingerprint: remoteSettingsFingerprint,
		Devices:     []coreprotocol.RemoteDevice{{ID: "device-1", Name: "Laptop", LastSeen: time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)}},
	}
}

func remoteSettingsFixture(t *testing.T) (*Model, *WorkspaceSettingsSurface, *remoteAdminStub) {
	t.Helper()
	m := New(theme.DefaultDark(), setting.App{}, nil)
	m.SelectCategory(catNetworkRemoteAccess)
	s := NewSurface(theme.DefaultDark(), m)
	a := &remoteAdminStub{view: remoteSettingsView(), changes: make(chan coreprotocol.RemoteAccessView, 4)}
	cmd := s.SetRemoteAccessAdmin(a, true)
	if cmd == nil || a.reads != 0 || !m.remoteAccess.busy {
		t.Fatal("binding did I/O on Update or did not load")
	}
	remoteSettingsRun(t, m, s, cmd)
	t.Cleanup(s.CancelRemoteAccess)
	return m, s, a
}

// remoteSettingsRun runs an operation's command as the program loop does and
// returns the long poll that the result starts, without running it.
func remoteSettingsRun(t *testing.T, m *Model, s *WorkspaceSettingsSurface, cmd tea.Cmd) tea.Cmd {
	t.Helper()
	if cmd == nil {
		t.Fatal("no command")
	}
	_, watch := m.Update(cmd())
	s.SetModel(m)
	return watch
}

func remoteSettingsPlain(t *testing.T, s *WorkspaceSettingsSurface, size ui.Size) string {
	t.Helper()
	return strings.Join(strings.Fields(bufferPlain(paintAccountSurface(t, s, size.W, size.H))), " ")
}

func TestRemoteAccessSettingsSparseRoundTripAndOtherPages(t *testing.T) {
	configured := network.DefaultSettings()
	configured.RemoteAccessEnabled = true
	configured.RemoteListenAddress = "[::]:7440"
	configured.RemotePublicURL = "https://laptop.example.ts.net"
	configured.SessionGraceSeconds = 1200
	configured.ProxyMode = network.ProxyModeCustom
	configured.ProxyURL = "socks5h://user:password@proxy.invalid:1080"
	configured.KeepAliveIntervalSeconds = 42
	configured.HTTP2PingTimeoutSeconds = 33
	for _, tc := range []struct {
		category        int
		id, value, path string
	}{
		{catNetworkConnection, fieldNetworkConnectTimeout, "51", "network.connect_timeout_seconds"},
		{catNetworkProxy, fieldNetworkNoProxy, "localhost", "network.no_proxy"},
		{catNetworkCertificates, fieldNetworkTLSMinimumVersion, "1.3", "network.tls_minimum_version"},
		{catNetworkRemoteAccess, fieldRemoteListen, "[::1]:7442", "network.remote_listen_address"},
		{catNetworkRemoteAccess, fieldRemotePublicURL, "https://crude.example.com/me", "network.remote_public_url"},
		{catNetworkRemoteAccess, fieldRemoteCertificate, "/etc/crude/cert.pem", "network.remote_certificate_file"},
		{catNetworkRemoteAccess, fieldRemoteKey, "/etc/crude/key.pem", "network.remote_key_file"},
		{catNetworkRemoteAccess, fieldRemoteGrace, "1800", "network.session_grace_seconds"},
		{catNetworkRemoteAccess, fieldRemoteEnabled, "off", "network.remote_access_enabled"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			m := New(theme.DefaultDark(), setting.App{Network: configured}, nil)
			s := NewSurface(theme.DefaultDark(), m)
			s.SetRemoteAccessAdmin(nil, true)
			if m.AppSettings().Network != configured {
				t.Fatalf("initial collector lost network fields: %+v", m.AppSettings().Network)
			}
			m.SetValueForTest(tc.category, tc.id, tc.value)
			edits := m.Edits()
			if len(edits) != 1 || strings.Join(edits[0].Path, ".") != tc.path {
				t.Fatalf("not one sparse leaf: %+v", edits)
			}
			request, ok := m.PrepareSave()
			if tc.id == fieldRemoteCertificate || tc.id == fieldRemoteKey {
				// A certificate needs its key and the other way round.
				if ok {
					t.Fatal("half a certificate pair saved")
				}
				return
			}
			if !ok {
				t.Fatal("valid preference save unavailable")
			}
			saved := setting.App{Network: configured}
			if err := setting.ApplyEdits(&saved, request.Edits); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(saved.Network, m.AppSettings().Network) {
				t.Fatalf("sparse save differs from complete collector: %+v %+v", saved.Network, m.AppSettings().Network)
			}
		})
	}
}

func TestRemoteAccessWorkspaceAndRemoteHostReadOnly(t *testing.T) {
	app := setting.App{Network: network.DefaultSettings()}
	app.Network.RemoteAccessEnabled = true
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		m := NewScoped(theme.DefaultDark(), app, nil, scope, app, setting.WorkspaceOverrides{})
		m.SelectCategory(catNetworkRemoteAccess)
		s := NewSurface(theme.DefaultDark(), m)
		a := &remoteAdminStub{}
		if cmd := s.SetRemoteAccessAdmin(a, false); cmd != nil {
			t.Fatal("remote host initiated administration")
		}
		for _, id := range []string{fieldRemoteEnabled, fieldRemoteListen, fieldRemotePublicURL, fieldRemoteCertificate, fieldRemoteKey, fieldRemoteGrace} {
			if !m.fieldAt(catNetworkRemoteAccess, id).ReadOnly {
				t.Fatalf("%s %s editable", scope, id)
			}
		}
		m.SetValueForTest(catNetworkRemoteAccess, fieldRemoteEnabled, "off")
		if !m.AppSettings().Network.RemoteAccessEnabled || len(m.Edits()) != 0 {
			t.Fatal("read-only edit escaped scope")
		}
		if cmd := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"}).Cmd; cmd != nil {
			t.Fatal("remote host opened pairing")
		}
		if scope == setting.ScopeWorkspace {
			if cmd := s.SetRemoteAccessAdmin(a, true); cmd != nil {
				t.Fatal("workspace initiated admin")
			}
		}
		if a.reads+a.opens != 0 {
			t.Fatalf("%s did administration", scope)
		}
	}
}

// TestRemoteAccessPairingJourney follows the owner's side of one pairing: open
// the window, see the device's request arrive by the long poll, compare the
// emoji and accept.
func TestRemoteAccessPairingJourney(t *testing.T) {
	m, s, a := remoteSettingsFixture(t)
	plain := remoteSettingsPlain(t, s, ui.Size{W: 124, H: 40})
	for _, want := range []string{"Listening · 1 paired devices", "abcd efgh ijkl", "laptop.example.ts.net", "Pair a device"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
	if effect, human, _ := s.ControlMetadata(ui.NewID(s.form.ID(), "settings.remote.pair"), "settings.remote.pair"); effect != control.Authority || !human {
		t.Fatal("pairing is not a human decision")
	}
	watch := remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	if watch == nil {
		t.Fatal("no long poll after a refresh")
	}
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"})
	if result.Cmd == nil || a.opens != 0 {
		t.Fatal("pairing ran on Update")
	}
	if again := remoteSettingsRun(t, m, s, result.Cmd); again != nil {
		t.Fatal("a second long poll started beside the first")
	}
	if a.opens != 1 || !m.remoteAccess.view.Pairing.Open {
		t.Fatal("window not open")
	}
	if m.fieldAt(catNetworkRemoteAccess, "remote-qr") == nil || m.fieldAt(catNetworkRemoteAccess, "remote-waiting") == nil {
		t.Fatal("open window lacks the QR code and the waiting line")
	}
	if !m.fieldAt(catNetworkRemoteAccess, "remote-qr").ReadOnly {
		t.Fatal("QR code is editable")
	}

	// The device asks; the long poll delivers its request without a refresh.
	next := a.view
	next.Revision++
	next.Pairing.Requests = []coreprotocol.RemotePairingRequest{{ID: "req-1", Name: "Phone", Emoji: []string{"🐶", "🌵", "🚲", "🎈", "🍋", "🔑", "🌙"}, EmojiNames: []string{"dog", "cactus", "bicycle", "balloon", "lemon", "key", "moon"}}}
	a.changes <- next
	reads := a.reads
	watch = remoteSettingsRun(t, m, s, watch)
	if a.reads != reads || watch == nil {
		t.Fatal("the long poll read again or stopped")
	}
	if m.fieldAt(catNetworkRemoteAccess, remoteAcceptPrefix+"req-1") == nil || m.fieldAt(catNetworkRemoteAccess, "remote-waiting") != nil {
		t.Fatal("request did not appear")
	}
	plain = remoteSettingsPlain(t, s, ui.Size{W: 124, H: 90})
	if !strings.Contains(plain, "Phone") || !strings.Contains(plain, "🐶") || !strings.Contains(plain, "They match") || !strings.Contains(plain, "They don't match") {
		t.Fatalf("request not shown:\n%s", plain)
	}
	if cmd := s.HandleAction(ui.EventContext{}, ui.Action{ID: remoteAcceptPrefix + "unknown"}).Cmd; cmd != nil {
		t.Fatal("accepted a request that is not on screen")
	}
	result = s.HandleAction(ui.EventContext{}, ui.Action{ID: remoteAcceptPrefix + "req-1"})
	if result.Cmd == nil || len(a.decided) != 0 {
		t.Fatal("accept ran on Update")
	}
	remoteSettingsRun(t, m, s, result.Cmd)
	if accept, ok := a.decided["req-1"]; !ok || !accept {
		t.Fatalf("decision %v", a.decided)
	}
	if !strings.Contains(strings.Join(m.fieldAt(catNetworkRemoteAccess, fieldRemoteStatus).Columns, " "), "Device paired") {
		t.Fatal("no confirmation")
	}

	// Stop pairing closes the window.
	a.view.Pairing.Open = true
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	result = s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.stop-pairing"})
	remoteSettingsRun(t, m, s, result.Cmd)
	if a.closes != 1 || m.remoteAccess.view.Pairing.Open || m.fieldAt(catNetworkRemoteAccess, "remote-qr") != nil {
		t.Fatal("stop pairing left the window open")
	}
}

func TestRemoteAccessRefuseAndStaleWatch(t *testing.T) {
	m, s, a := remoteSettingsFixture(t)
	a.view.Pairing = coreprotocol.RemotePairing{Open: true, ExpiresAt: time.Now().Add(time.Minute), Requests: []coreprotocol.RemotePairingRequest{{ID: "req-2", Name: "Stranger", Emoji: []string{"🐶"}}}}
	a.view.Revision = 5
	watch := remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: remoteRefusePrefix + "req-2"})
	remoteSettingsRun(t, m, s, result.Cmd)
	if accept, ok := a.decided["req-2"]; !ok || accept {
		t.Fatalf("refusal %v", a.decided)
	}
	// An older view from a poll that started before the refusal changes nothing.
	stale := a.view
	stale.Revision = 4
	stale.Pairing.Requests = []coreprotocol.RemotePairingRequest{{ID: "req-2", Name: "Stranger"}}
	m.Update(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, View: stale})
	s.SetModel(m)
	if m.fieldAt(catNetworkRemoteAccess, remoteAcceptPrefix+"req-2") != nil {
		t.Fatal("a stale view brought back a decided request")
	}
	if watch == nil {
		t.Fatal("no long poll")
	}
	// A watch that ends with an error asks for a refresh.
	m.Update(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, Err: errors.New("core restarted")})
	s.SetModel(m)
	if m.remoteAccess.loaded || !strings.Contains(strings.Join(m.fieldAt(catNetworkRemoteAccess, fieldRemoteStatus).Columns, " "), "Select Refresh") {
		t.Fatal("ended watch did not ask for a refresh")
	}
}

func TestRemoteAccessDeviceRemovalRequiresConfirmationAndIsAsync(t *testing.T) {
	m, s, a := remoteSettingsFixture(t)
	if !s.form.FocusField(fieldRemoteGrace) {
		t.Fatal("cannot focus scalar control")
	}
	m.SetValueForTest(catNetworkRemoteAccess, fieldRemoteGrace, "1800")
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"})
	if a.reads != 1 || result.Cmd == nil {
		t.Fatal("refresh did I/O on Update")
	}
	remoteSettingsRun(t, m, s, result.Cmd)
	if s.form.HelpField().ID != fieldRemoteGrace || m.value(catNetworkRemoteAccess, fieldRemoteGrace) != "1800" || len(m.Edits()) != 1 {
		t.Fatal("refresh replaced focus/draft")
	}
	result = s.HandleAction(ui.EventContext{}, ui.Action{ID: remoteRevokePrefix + "device-1"})
	prompt := result.Cmd().(PromptMsg)
	if a.revoked != "" || prompt.Kind != PromptRevokeRemoteDevice || !s.PromptRelevant(prompt) {
		t.Fatal("removal did not require exact prompt")
	}
	if cmd := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.confirm-revoke", Payload: "wrong"}).Cmd; cmd != nil {
		t.Fatal("wrong confirmation admitted")
	}
	result = s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.confirm-revoke", Payload: prompt.ID})
	if a.revoked != "" || result.Cmd == nil {
		t.Fatal("removal did I/O on Update")
	}
	remoteSettingsRun(t, m, s, result.Cmd)
	if a.revoked != "device-1" || s.PromptRelevant(prompt) || !m.fieldAt(catNetworkRemoteAccess, remoteRevokePrefix+"device-1").Disabled {
		t.Fatal("confirmed removal did not settle device")
	}
}

func TestRemoteAccessClosedFormNeverStartsQueuedAdministration(t *testing.T) {
	for _, operation := range []string{"refresh", "pair", "stop-pairing", "accept", "revoke"} {
		t.Run(operation, func(t *testing.T) {
			m, s, a := remoteSettingsFixture(t)
			cmd := m.beginRemoteAccess(operation, "device-1")
			if cmd == nil {
				t.Fatal("expected queued operation")
			}
			s.CancelRemoteAccess()
			result := cmd().(RemoteAccessResultMsg)
			if !errors.Is(result.Err, context.Canceled) {
				t.Fatalf("result error=%v", result.Err)
			}
			if a.reads != 1 || a.opens != 0 || a.closes != 0 || len(a.decided) != 0 || a.revoked != "" {
				t.Fatalf("closed form performed administration: %+v", a)
			}
			m.Update(result)
			if m.remoteAccess.busy {
				t.Fatal("cancelled result left the form busy")
			}
		})
	}
}

func TestRemoteAccessStatesAndErrors(t *testing.T) {
	m, s, a := remoteSettingsFixture(t)
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 70, H: 18}} {
		plain := remoteSettingsPlain(t, s, size)
		if !strings.Contains(plain, "Allow remote acce") || strings.Contains(plain, "[ Save ]") {
			t.Fatalf("unexpected Remote access content at %+v:\n%s", size, plain)
		}
	}
	for _, tc := range []struct {
		change func(v *coreprotocol.RemoteAccessView)
		status string
		pair   bool
	}{
		{func(v *coreprotocol.RemoteAccessView) { v.Config.Enabled = false; v.URL = "" }, "Off · turn on Allow remote access", false},
		{func(v *coreprotocol.RemoteAccessView) { v.URL = ""; v.ListenError = "address already in use" }, "Not listening · address already in use", false},
		{func(v *coreprotocol.RemoteAccessView) { v.URL = "" }, "Starting the listener", false},
		{func(v *coreprotocol.RemoteAccessView) { v.Devices = nil }, "Listening · 0 paired devices", true},
	} {
		a.view = remoteSettingsView()
		tc.change(&a.view)
		remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
		status := strings.Join(m.fieldAt(catNetworkRemoteAccess, fieldRemoteStatus).Columns, " ")
		if !strings.Contains(status, tc.status) {
			t.Errorf("status %q, want %q", status, tc.status)
		}
		if pair := !m.fieldAt(catNetworkRemoteAccess, "settings.remote.pair").Disabled; pair != tc.pair {
			t.Errorf("%q: pair available=%v", tc.status, pair)
		}
		if (m.fieldAt(catNetworkRemoteAccess, "remote-url") != nil) != tc.pair {
			t.Errorf("%q: pairing address shown while not listening", tc.status)
		}
	}
	a.err = &coreprotocol.Fault{Code: "forbidden", Message: "this operation requires an authenticated local host session"}
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	status := strings.Join(m.fieldAt(catNetworkRemoteAccess, fieldRemoteStatus).Columns, " ")
	if m.remoteAccess.busy || !strings.Contains(status, "Open Remote access on the host computer") ||
		strings.Contains(status, "forbidden") || !m.fieldAt(catNetworkRemoteAccess, "settings.remote.pair").Disabled {
		t.Fatalf("failed refresh did not explain the restriction: %q", status)
	}
}

func TestRemoteAccessValidationFocusAndStaleRemovalPrompt(t *testing.T) {
	m, s, a := remoteSettingsFixture(t)
	for _, tc := range []struct{ id, value, valid string }{{fieldRemoteListen, "host:65536", "127.0.0.1:7340"}, {fieldRemotePublicURL, "ftp://example.com", ""}} {
		id := tc.id
		m.SetValueForTest(catNetworkRemoteAccess, id, tc.value)
		if _, ok := m.PrepareSave(); ok {
			t.Fatalf("invalid %s emitted Save", id)
		}
		if m.SelectedCategory() != catNetworkRemoteAccess || !m.fieldAt(catNetworkRemoteAccess, id).HasErrors() {
			t.Fatalf("invalid %s did not retain page and mark the field", id)
		}
		m.SetValueForTest(catNetworkRemoteAccess, id, tc.valid)
	}
	request := s.HandleAction(ui.EventContext{}, ui.Action{ID: remoteRevokePrefix + "device-1"})
	prompt := request.Cmd().(PromptMsg)
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	if !s.PromptRelevant(prompt) {
		t.Fatal("a refresh that shows the same device cancelled the question")
	}
	// The device paired again under another name: the question named the
	// old record, so it no longer applies.
	a.view.Devices[0].Name, a.view.Devices[0].CreatedAt = "Laptop (new)", time.Now()
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	if s.PromptRelevant(prompt) {
		t.Fatal("old removal decision applied to a device paired again")
	}
	if cmd := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.confirm-revoke", Payload: prompt.ID}).Cmd; cmd != nil {
		t.Fatal("stale confirmation removed the new record")
	}
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 70, H: 18}} {
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(size.W, size.H)
		host.Layout()
		if !s.form.FocusField(remoteRevokePrefix + "device-1") {
			t.Fatal("device action is not keyboard reachable")
		}
		plain := remoteSettingsPlain(t, s, size)
		if !strings.Contains(plain, "Remove Laptop (new)") || !strings.Contains(plain, "Last seen") {
			t.Fatalf("device identity/last-seen not rendered at %+v:\n%s", size, plain)
		}
	}
}

// TestRemoteAccessBusyFormDoesNotPollInALoop checks that a view which arrives
// while an operation runs moves the long poll on, and that the form shows it
// once the operation ends if it is newer than the operation's own answer.
func TestRemoteAccessBusyFormDoesNotPollInALoop(t *testing.T) {
	m, s, a := remoteSettingsFixture(t)
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"})
	newer := remoteSettingsView()
	newer.Revision = 10
	newer.Pairing = coreprotocol.RemotePairing{Open: true, Requests: []coreprotocol.RemotePairingRequest{{ID: "req-9", Name: "Tablet"}}}
	_, watch := m.Update(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, View: newer})
	if watch == nil {
		t.Fatal("the long poll stopped")
	}
	if got := max(m.remoteAccess.view.Revision, m.remoteAccess.latest.Revision); got != 10 {
		t.Fatalf("next poll waits after revision %d, want 10", got)
	}
	remoteSettingsRun(t, m, s, result.Cmd)
	if a.opens != 1 || m.fieldAt(catNetworkRemoteAccess, remoteAcceptPrefix+"req-9") == nil {
		t.Fatal("the newer view from the poll was lost")
	}
}
