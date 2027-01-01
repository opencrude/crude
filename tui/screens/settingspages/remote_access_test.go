package settingspages

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/internal/network"
	"crude/tui/screens/remotes"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/setting"
)

// remoteAdminStub is the host's remote access service. Each call records
// itself; WatchRemoteAccess returns the next view sent on changes.
type remoteAdminStub struct {
	certs                coreprotocol.RemoteCertificates
	mu                   sync.Mutex
	view                 coreprotocol.RemoteAccessView
	err                  error
	reads, opens, closes int
	decided              map[string]bool
	revoked              string
	changes              chan coreprotocol.RemoteAccessView
}

func (a *remoteAdminStub) RemoteCertificates(context.Context) (coreprotocol.RemoteCertificates, error) {
	return a.certs, a.err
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
	for i, d := range a.view.Devices {
		if d.ID == id {
			a.view.Devices[i].RevokedAt = time.Now()
		}
	}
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
	configured.ProxyURL = "socks5://user:password@proxy.invalid:1080"
	configured.KeepAliveIntervalSeconds = 42
	configured.HTTP2PingTimeoutSeconds = 33
	for _, tc := range []struct {
		category        int
		id, value, path string
	}{
		{catNetworkConnection, fieldNetworkConnectTimeout, "51", "network.connect_timeout_seconds"},
		{catNetworkProxy, fieldNoProxy, "localhost", "network.no_proxy"},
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

func TestRemoteAccessListenChoicesKeepCustomPort(t *testing.T) {
	m, s, _ := remoteSettingsFixture(t)
	remoteSettingsPlain(t, s, ui.Size{W: 110, H: 30})
	if !s.form.FocusField(fieldRemoteListen) {
		t.Fatal("listen address is unreachable")
	}
	key := func(code rune) {
		s.form.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: code}))
	}
	key(tea.KeyEnter)
	for _, ch := range "192.168.1.25:8443" {
		s.form.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: ch, Text: string(ch)}))
	}
	key(tea.KeyEnter)
	if address := m.AppSettings().Network.RemoteListenAddress; address != "192.168.1.25:8443" {
		t.Fatalf("custom address = %q", address)
	}
	key(tea.KeyEsc) // Clear the filter. Multi-select keeps the picker open.
	key(tea.KeyUp)  // All interfaces is immediately above the custom address.
	key(tea.KeyEnter)
	if address := m.AppSettings().Network.RemoteListenAddress; address != "0.0.0.0:8443" {
		t.Fatalf("network choice = %q", address)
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
		for _, id := range []string{fieldRemoteEnabled, fieldRemoteListen, fieldRemoteFamily, fieldRemotePublicURL, fieldRemoteCertificate, fieldRemoteKey, fieldRemoteGrace} {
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

func TestRemotePairingPage(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	s.SetWindowNavigation(true, true)
	admin.view.CertificateSHA256 = strings.Repeat("AB12", 16)
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	const w, h = 88, 32
	root := paintAccountSurface(t, s, w, h)
	if row := bufferRow(root, "Pair a device"); row != h-1 {
		t.Fatalf("Pair a device at row %d instead of the footer:\n%s", row, bufferPlain(root))
	}
	if bufferRow(root, "abcd efgh") >= 0 {
		t.Fatal("host identity appeared before expanding Advanced")
	}
	s.form.ToggleSection("advanced")
	root = paintAccountSurface(t, s, w, h)
	if row := bufferRow(root, "abcd efgh"); row < 0 || bufferRow(root, "🐴") != row+1 {
		t.Fatalf("host emoji must follow the fingerprint:\n%s", bufferPlain(root))
	}
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"}).Cmd)
	scan := paintAccountSurface(t, s, w, h)
	text := bufferPlain(scan)
	if !s.HasParent() || s.backButton.Bounds().Empty() || bufferRow(scan, "Remote access") != 0 || bufferRow(scan, "Pair a device") != 0 ||
		strings.TrimSpace(settingsRow(scan, 1, w)) != "" || bufferRow(scan, "Code expires in") < 0 {
		t.Fatalf("missing pairing breadcrumb, Back, gap or timer:\n%s", text)
	}
	for _, unwanted := range []string{"Paired devices", "Allow remote access", "Reachable from", "Status", "Pairing until"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("pairing detail contains %q:\n%s", unwanted, text)
		}
	}
	if bufferRow(scan, "Copy link") < 0 || bufferRow(scan, "Cancel") < 0 || bufferRow(scan, "Certificate SHA-256") >= 0 ||
		strings.Count(text, strings.Repeat("█", 41)) != 4 || !strings.Contains(text, "Dark QR") || strings.Contains(text, strings.Repeat("█", 42)) {
		t.Fatalf("expected complete scan, verification and footer:\n%s", text)
	}
	before := admin.view.Pairing.ExpiresAt
	s.remote.pair.HandleAction(ui.EventContext{}, ui.Action{ID: ui.ActionQRColors})
	if bufferRow(paintAccountSurface(t, s, w, h), "Light QR") < 0 || before != s.remote.pair.State().View.Pairing.ExpiresAt || admin.opens != 1 || admin.closes != 0 {
		t.Fatal("changing the scan colors must preserve the open pairing session")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.breadcrumb.back", Payload: 0})
	root = paintAccountSurface(t, s, w, h)
	if s.HasParent() || bufferRow(root, "Resume pairing") != h-1 || strings.Contains(bufferPlain(root), "██") || admin.closes != 0 {
		t.Fatalf("breadcrumb did not return to Access:\n%s", bufferPlain(root))
	}
	if result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"}); result.Cmd != nil || admin.opens != 1 || !s.HasParent() {
		t.Fatal("resuming pairing restarted the clock or did not reopen the page")
	}
	s.HistoryBack()
	if s.HasParent() || !m.remoteAccess.view.Pairing.Open {
		t.Fatal("Back must only leave the detail")
	}
}

func TestRemotePairingControlsAndClock(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	s.SetWindowNavigation(true, false)
	h := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
	var copied string
	h.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	h.Resize(40, 18)
	h.Layout()
	h.Focus(s.form.ID())
	s.form.FocusLast()
	h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if h.Focused() != s.remote.actions.ID() {
		t.Fatal("cannot reach Pair a device from the last setting")
	}
	open := h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	remoteSettingsRun(t, m, s, open.Cmd)
	h.MarkLayout()
	h.Layout()
	if !s.HasParent() || !s.remote.tabs.Bounds().Empty() || !s.findLink.Bounds().Empty() {
		t.Fatal("the pairing detail kept the settings toolbar")
	}
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if copied != admin.view.URL || admin.closes != 0 {
		t.Fatalf("Enter should copy the complete link, not stop pairing: %q", copied)
	}
	width := s.remote.pair.GridWidth()
	end := admin.view.Pairing.ExpiresAt
	for _, step := range []struct {
		left time.Duration
		want string
	}{
		{time.Minute + time.Millisecond, "1:01"},
		{time.Minute, "1:00"},
		{time.Millisecond, "0:01"},
		{0, "The code expired"},
	} {
		now := end.Add(-step.left)
		if !s.TickPairing(now) || s.TickPairing(now) || width != s.remote.pair.GridWidth() {
			t.Fatal("the clock must change only the displayed second")
		}
		buf := paintAccountSurface(t, s, 40, 18)
		if bufferRow(buf, step.want) < 0 || bufferRow(buf, "Cancel") < 0 || bufferRow(buf, "██") != -1 {
			t.Fatalf("bad short-screen countdown at %s:\n%s", step.want, bufferPlain(buf))
		}
	}
	closed := admin.view
	closed.Revision++
	closed.Pairing = coreprotocol.RemotePairing{}
	m.Update(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, Sequence: m.remoteAccess.watchSequence, View: closed})
	s.SetModel(m)
	if !s.HasParent() || s.remote.pair.GridWidth() != 0 || s.remote.pair.Link() != "" || !strings.Contains(remoteSettingsPlain(t, s, ui.Size{W: 40, H: 18}), "New code") {
		t.Fatal("the host closed pairing but the expired link remained or retry was unavailable")
	}
}

func TestRemotePairingBackDuringOpen(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	s.form.ToggleSection("advanced")
	m.SetValueForTest(catNetworkRemoteAccess, fieldRemoteGrace, "1800")
	open := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"})
	s.HistoryBack()
	remoteSettingsRun(t, m, s, open.Cmd)
	if s.HasParent() || !s.remote.actions.ActionEnabled("settings.remote.stop-pairing") || s.form.Field(fieldRemoteGrace) == nil || m.AppSettings().Network.SessionGraceSeconds != 1800 {
		t.Fatal("the late result reopened the detail or lost the Access draft")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"})
	remoteSettingsRun(t, m, s, s.remote.pair.HandleAction(ui.EventContext{}, ui.Action{ID: remotes.ActionHostStop}).Cmd)
	if s.HasParent() || admin.opens != 1 || admin.closes != 1 || s.form.Field(fieldRemoteGrace) == nil {
		t.Fatal("Stop pairing did not close the original window and restore Access")
	}
}

func TestIncomingPairingRequestDoesNotInheritCopyFocus(t *testing.T) {
	t.Run("while copying", func(t *testing.T) { checkPairingFocus(t, true) })
	t.Run("before opening", func(t *testing.T) { checkPairingFocus(t, false) })
}

func checkPairingFocus(t *testing.T, open bool) {
	synctest.Test(t, func(t *testing.T) {
		m, s, admin := remoteSettingsFixture(t)
		h := ui.NewHost(theme.DefaultDark(), s)
		s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
		h.Resize(80, 24)
		h.Layout()
		h.Focus(s.remote.actions.ID())
		enter := tea.KeyPressMsg{Code: tea.KeyEnter}
		if open {
			remoteSettingsRun(t, m, s, h.Handle(enter).Cmd)
			h.MarkLayout()
			h.Layout()
		}
		view := admin.view
		view.Revision++
		view.Pairing.Open = true
		view.Pairing.ExpiresAt = time.Now().Add(time.Minute)
		view.Pairing.Requests = []coreprotocol.RemotePairingRequest{{
			ID: "incoming", Name: "Phone", Emoji: strings.Fields("🐶 🌵 🚲 🎈"),
		}}
		m.Update(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, Sequence: m.remoteAccess.watchSequence, View: view})
		s.SetModel(m)
		h.MarkLayout()
		h.Layout()
		time.Sleep(time.Second) // even after the click guard has elapsed
		if !open {
			if h.Focused() != s.remote.actions.ID() || h.Handle(enter).Cmd != nil {
				t.Fatal("the pending request displaced the Access footer or restarted pairing")
			}
		}
		before := remoteSettingsPlain(t, s, ui.Size{W: 80, H: 24})
		if !s.pairingPage() || s.remote.pair.RequestID() != "incoming" || h.Handle(enter).Cmd != nil || m.remoteAccess.busy {
			t.Fatal("Enter answered a question that the person did not choose an answer for")
		}
		if remoteSettingsPlain(t, s, ui.Size{W: 80, H: 24}) != before {
			t.Fatal("Enter changed the question")
		}
		// Tab chooses the first answer, and then Enter gives it.
		h.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		if h.Handle(enter); !m.remoteAccess.busy {
			t.Fatal("Tab and Enter did not give the answer They match")
		}
	})
}

// TestRemoteAccessPairingJourney follows the owner's side of one pairing: open
// the window, see the device's request arrive by the long poll, compare the
// emoji and accept.
func TestRemoteAccessPairingJourney(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, s, a := remoteSettingsFixture(t)
		plain := remoteSettingsPlain(t, s, ui.Size{W: 124, H: 40})
		for _, want := range []string{"1 paired device", "Paired devices", "HTTPS", "laptop.example.ts.net", "[ Pair a device ]", "Advanced"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("missing %q:\n%s", want, plain)
			}
		}
		for _, hidden := range []string{"Certificate file", "Wait for a device", "Remove Laptop", "Public address", "#pair=", "abcd efgh", "🐴"} {
			if strings.Contains(plain, hidden) {
				t.Fatalf("unexpected %q on initial screen: %s", hidden, plain)
			}
		}
		if s.form.Field(fieldRemoteStatus).FieldState().Type != ui.FieldTextArea || s.form.Field("settings.remote.pair") != nil || !s.remote.actions.ActionEnabled("settings.remote.pair") {
			t.Fatal("pairing must be a footer action, not an inline setting")
		}
		if effect, human, _ := s.ControlMetadata(s.remote.actions.ID(), "settings.remote.pair"); effect != control.Authority || !human {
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
		if s.remote.pair.GridWidth() == 0 || s.remote.pair.Link() != a.view.URL {
			t.Fatal("missing QR code or pinned link")
		}

		plain = remoteSettingsPlain(t, s, ui.Size{W: 124, H: 48})
		if !strings.Contains(plain, "Cancel") || !strings.Contains(plain, "████████") || strings.Contains(plain, a.view.URL) || !strings.Contains(plain, "Scan the code with your phone") {
			t.Fatalf("missing scan or link: %s", plain)
		}
		plain = remoteSettingsPlain(t, s, ui.Size{W: 42, H: 19})
		if strings.Contains(plain, "██") || !strings.Contains(plain, "Cancel") || !strings.Contains(plain, "Copy link") || !strings.Contains(plain, "Open the link on the other device") {
			t.Fatalf("broken scan or missing stop: %s", plain)
		}
		// The device asks; the long poll delivers its request without a refresh.
		next := a.view
		next.Revision++
		next.Pairing.Requests = []coreprotocol.RemotePairingRequest{{ID: "req-1", Name: "Phone", Fingerprint: "phone-pin", ExpiresAt: next.Pairing.ExpiresAt, Emoji: []string{"🐶", "🌵", "🚲", "🎈"}, EmojiNames: []string{"dog", "cactus", "bicycle", "balloon"}}}
		a.changes <- next
		reads := a.reads
		watch = remoteSettingsRun(t, m, s, watch)
		if a.reads != reads || watch == nil {
			t.Fatal("the long poll read again or stopped")
		}
		if s.remote.pair.RequestID() != "req-1" || s.remote.pair.Link() != "" {
			t.Fatal("request did not appear")
		}
		for _, size := range []ui.Size{{W: 124, H: 40}, {W: 36, H: 16}} {
			plain = remoteSettingsPlain(t, s, size)
			if strings.Contains(plain, "████") {
				t.Fatalf("QR still visible during comparison at %+v", size)
			}
			for _, want := range []string{"Phone", "🐶 🌵 🚲 🎈", "They match", "Do not pair"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("missing %q at %+v:\n%s", want, size, plain)
				}
			}
		}
		if s.remote.pair.HandleAction(ui.EventContext{}, ui.Action{ID: remotes.ActionHostAccept + "req-1"}).Cmd != nil {
			t.Fatal("a click intended for the link accepted a new request")
		}
		time.Sleep(time.Second) // advance the comparison guard on the test clock
		if cmd := s.remote.pair.HandleAction(ui.EventContext{}, ui.Action{ID: remotes.ActionHostAccept + "unknown"}).Cmd; cmd != nil {
			t.Fatal("accepted a request that is not on screen")
		}
		result = s.remote.pair.HandleAction(ui.EventContext{}, ui.Action{ID: remotes.ActionHostAccept + "req-1"})
		if result.Cmd == nil || len(a.decided) != 0 {
			t.Fatal("accept ran on Update")
		}
		remoteSettingsRun(t, m, s, result.Cmd)
		if accept, ok := a.decided["req-1"]; !ok || !accept {
			t.Fatalf("decision %v", a.decided)
		}
		if plain := remoteSettingsPlain(t, s, ui.Size{W: 88, H: 32}); !strings.Contains(plain, "Waiting for the other device") || strings.Contains(plain, "Phone is paired") {
			t.Fatalf("acceptance is not confirmation from the device: %s", plain)
		}
		a.view.Devices = append(a.view.Devices, coreprotocol.RemoteDevice{ID: "phone", Name: "Phone", Fingerprint: "phone-pin", CreatedAt: time.Now()})
		a.view.Pairing = coreprotocol.RemotePairing{}
		a.view.Revision++
		a.changes <- a.view
		remoteSettingsRun(t, m, s, watch)
		if plain := remoteSettingsPlain(t, s, ui.Size{W: 88, H: 32}); !strings.Contains(plain, "Phone is paired") || !strings.Contains(plain, "Done") {
			t.Fatalf("no confirmation after device joined: %s", plain)
		}
		s.remote.pair.HandleAction(ui.EventContext{}, ui.Action{ID: remotes.ActionHostDone})

		// Stop pairing closes the window.
		remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"}).Cmd)
		result = s.remote.pair.HandleAction(ui.EventContext{}, ui.Action{ID: remotes.ActionHostStop})
		remoteSettingsRun(t, m, s, result.Cmd)
		if a.closes != 1 || m.remoteAccess.view.Pairing.Open || s.HasParent() || s.remote.pair.GridWidth() != 0 {
			t.Fatal("stop pairing left the window open")
		}
	})
}

func TestRemoteAccessRefuseAndStaleWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, s, a := remoteSettingsFixture(t)
		a.view.Pairing = coreprotocol.RemotePairing{Open: true, ExpiresAt: time.Now().Add(time.Minute), Requests: []coreprotocol.RemotePairingRequest{{ID: "req-2", Name: "Stranger", Emoji: []string{"🐶"}}}}
		a.view.Revision = 5
		watch := remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
		if !s.remote.actions.ActionEnabled("settings.remote.pair") || s.HasParent() {
			t.Fatal("opening Settings should offer to review the existing request")
		}
		s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"})
		time.Sleep(time.Second) // advance the comparison guard on the test clock
		result := s.remote.pair.HandleAction(ui.EventContext{}, ui.Action{ID: remotes.ActionHostRefuse + "req-2"})
		remoteSettingsRun(t, m, s, result.Cmd)
		if accept, ok := a.decided["req-2"]; !ok || accept {
			t.Fatalf("refusal %v", a.decided)
		}
		// An older view from a poll that started before the refusal changes nothing.
		stale := a.view
		stale.Revision = 4
		stale.Pairing.Requests = []coreprotocol.RemotePairingRequest{{ID: "req-2", Name: "Stranger"}}
		m.Update(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, Sequence: m.remoteAccess.watchSequence, View: stale})
		s.SetModel(m)
		if s.remote.pair.RequestID() != "" {
			t.Fatal("a stale view brought back a decided request")
		}
		if watch == nil {
			t.Fatal("no long poll")
		}
		// A watch that ends with an error asks for a refresh.
		m.Update(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, Sequence: m.remoteAccess.watchSequence, Err: errors.New("core restarted")})
		s.SetModel(m)
		if m.remoteAccess.loaded || !strings.Contains(m.value(catNetworkRemoteAccess, fieldRemoteStatus), "Select Refresh") {
			t.Fatal("ended watch did not ask for a refresh")
		}
	})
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
	if a.revoked != "device-1" || s.PromptRelevant(prompt) || m.fieldAt(catNetworkRemoteAccess, remoteRevokePrefix+"device-1") != nil {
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
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 70, H: 18}, {W: 36, H: 16}} {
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
		{func(v *coreprotocol.RemoteAccessView) { v.Config.Enabled = false; v.URL = "" }, "Pair a device to turn it on", true},
		{func(v *coreprotocol.RemoteAccessView) { v.URL = ""; v.ListenError = "address already in use" }, "Not listening · address already in use", false},
		{func(v *coreprotocol.RemoteAccessView) { v.URL = "" }, "Starting…", true},
		{func(v *coreprotocol.RemoteAccessView) { v.Devices = nil }, "Ready to pair", true},
	} {
		a.view = remoteSettingsView()
		tc.change(&a.view)
		remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
		status := m.value(catNetworkRemoteAccess, fieldRemoteStatus)
		if !strings.Contains(status, tc.status) {
			t.Errorf("status %q, want %q", status, tc.status)
		}
		if pair := s.remote.actions.ActionEnabled("settings.remote.pair"); pair != tc.pair {
			t.Errorf("%q: pair available=%v", tc.status, pair)
		}
		if (m.fieldAt(catNetworkRemoteAccess, "remote-url") != nil) != m.remoteAccess.listening() {
			t.Errorf("%q: pairing address shown while not listening", tc.status)
		}
	}
	a.err = &coreprotocol.Fault{Code: "forbidden", Message: "this operation requires an authenticated local host session"}
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	status := m.value(catNetworkRemoteAccess, fieldRemoteStatus)
	if m.remoteAccess.busy || !strings.Contains(status, "Open Remote access on the host computer") ||
		strings.Contains(status, "forbidden") || s.remote.actions.ActionEnabled("settings.remote.pair") || !s.remote.actions.ActionEnabled("settings.remote.refresh") {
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
	s.switchRemoteTab("devices", true)
	for _, size := range []ui.Size{{W: 124, H: 30}, {W: 70, H: 18}, {W: 36, H: 16}} {
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(size.W, size.H)
		host.Layout()
		host.Focus(s.remote.table.ID())
		if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyF10, Mod: tea.ModShift}); res.Cmd == nil || res.Cmd().(RowMenuMsg).ID != "device-1" {
			t.Fatal("device action is not keyboard reachable")
		}
		plain := remoteSettingsPlain(t, s, size)
		if !strings.Contains(plain, "Laptop (new)") || !strings.Contains(plain, "Last seen") {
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
	_, watch := m.Update(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, Sequence: m.remoteAccess.watchSequence, View: newer})
	if watch == nil {
		t.Fatal("the long poll stopped")
	}
	if got := max(m.remoteAccess.view.Revision, m.remoteAccess.latest.Revision); got != 10 {
		t.Fatalf("next poll waits after revision %d, want 10", got)
	}
	remoteSettingsRun(t, m, s, result.Cmd)
	if a.opens != 1 || s.remote.pair.RequestID() != "req-9" {
		t.Fatal("the newer view from the poll was lost")
	}
}

func TestCheckedDevicesReviewFrozenTargetsBeforeRemoval(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	admin.view.Devices = append(admin.view.Devices, coreprotocol.RemoteDevice{ID: "two", Name: "Desktop"}, coreprotocol.RemoteDevice{ID: "three", Name: "Phone"})
	remoteSettingsRun(t, m, s, m.beginRemoteAccess("refresh", ""))
	s.switchRemoteTab("devices", true)
	s.remote.table.SelectIndex(0)
	s.remote.table.Marks().Toggle("two")
	s.remote.table.Marks().Toggle("three")
	remoteSettingsPlain(t, s, ui.Size{W: 80, H: 22})
	click := func(id string, payload any) tea.Cmd {
		return s.HandleAction(ui.EventContext{}, ui.Action{ID: id, Payload: payload}).Cmd
	}
	ask := click("settings.remote.remove", nil)
	if ask == nil {
		t.Fatal("Remove ignored the checked devices")
	}
	first := ask().(PromptMsg)
	if first.ID != "two" || first.RelatedCount != 2 || !s.PromptRelevant(first) {
		t.Fatalf("wrong first question: %s", first.ID)
	}
	s.remote.table.Marks().Clear()
	s.remote.table.Marks().Toggle("device-1")
	second := click("settings.remote.confirm-revoke", first.ID)().(PromptMsg)
	if second.ID != "three" || s.PromptRelevant(first) || admin.revoked != "" {
		t.Fatal("review followed the cursor, or revoked before the last decision")
	}
	remoteSettingsRun(t, m, s, click("settings.remote.confirm-revoke", second.ID))
	if !admin.view.Devices[0].RevokedAt.IsZero() || admin.view.Devices[1].RevokedAt.IsZero() || admin.view.Devices[2].RevokedAt.IsZero() {
		t.Fatal("did not remove exactly the reviewed devices")
	}
}

func TestCancelCheckedDeviceReviewRejectsTheRemainingConfirmation(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	admin.view.Devices = append(admin.view.Devices, coreprotocol.RemoteDevice{ID: "two", Name: "Phone"})
	remoteSettingsRun(t, m, s, m.beginRemoteAccess("refresh", ""))
	s.switchRemoteTab("devices", true)
	s.remote.table.MarkAll()
	first := s.remoteCatalogAction(ui.Action{ID: "settings.remote.remove"}).Cmd().(PromptMsg)
	next := s.handleRemoteAccessAction(ui.Action{ID: "settings.remote.confirm-revoke", Payload: first.ID}).Cmd().(PromptMsg)
	s.CancelDeviceReview(next)
	if s.PromptRelevant(next) || s.handleRemoteAccessAction(ui.Action{ID: "settings.remote.confirm-revoke", Payload: next.ID}).Cmd != nil || admin.revoked != "" {
		t.Fatal("cancelled review could still remove a device")
	}
}

func TestRemoteAccessChoosesInterfacesAcrossWatchAndSave(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	admin.view.Interfaces = []network.RemoteInterface{{Name: "Wi-Fi", Address: "192.168.1.25"}, {Name: "Office VPN", Address: "10.0.0.2", Tunnel: true}}
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	size := ui.Size{W: 116, H: 32}
	remoteSettingsPlain(t, s, size)
	if !s.form.FocusField(fieldRemoteListen) {
		t.Fatal("picker not reachable")
	}
	key := func(code rune) { s.form.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: code})) }
	key(tea.KeyEnter)
	plain := remoteSettingsPlain(t, s, size)
	for _, text := range []string{"Automatic", "Wi-Fi", "192.168.1.25", "Office VPN", "10.0.0.2", "All interfaces", "0.0.0.0"} {
		if !strings.Contains(plain, text) {
			t.Fatalf("missing %s: %s", text, plain)
		}
	}
	key(tea.KeyDown)
	key(tea.KeyDown)
	key(tea.KeyEnter)
	if got := m.AppSettings().Network.RemoteListenAddress; got != "@if/Wi-Fi:7340" {
		t.Fatal(got)
	}
	admin.view.Revision++
	m.applyRemoteAccessWatch(RemoteAccessWatchMsg{Target: m, Generation: m.remoteAccess.generation, Sequence: m.remoteAccess.watchSequence, View: admin.view})
	s.SetModel(m)
	if !s.form.Field(fieldRemoteListen).SelectOpen() {
		t.Fatal("watch closed the picker")
	}
	key(tea.KeyDown)
	key(tea.KeyEnter)
	want := "@if/Wi-Fi:7340, @if/Office+VPN:7340"
	if got := m.AppSettings().Network.RemoteListenAddress; got != want {
		t.Fatalf("two interfaces: %q", got)
	}
	req, ok := m.PrepareSave()
	if !ok || len(req.Edits) != 1 {
		t.Fatalf("not a single save: %+v", req.Edits)
	}
	var app setting.App
	if err := setting.ApplyEdits(&app, req.Edits); err != nil {
		t.Fatal(err)
	}
	restored := New(theme.DefaultDark(), app, nil)
	if got := restored.AppSettings().Network.RemoteListenAddress; got != want {
		t.Fatal(got)
	}
	m.FinishSave(nil)
	key(tea.KeyDown)
	key(tea.KeyEnter)
	if got := m.AppSettings().Network.RemoteListenAddress; got != "0.0.0.0:7340" {
		t.Fatalf("wildcard not exclusive: %s", got)
	}
	key(tea.KeyEnter)
	if got := m.AppSettings().Network.RemoteListenAddress; got != "127.0.0.1:7340" {
		t.Fatalf("last unchecked: %s", got)
	}
}

// The host takes the next free port when another program has the usual one. A
// page that still held the old port wrote it back with its next edit.
func TestRemoteAccessKeepsThePortThatTheHostTook(t *testing.T) {
	m, _, admin := remoteSettingsFixture(t)
	m.remoteAccess.view = admin.view
	m.allowRemoteAccess()
	request, ok := m.PrepareSave()
	if !ok {
		t.Fatal("nothing to save")
	}
	saved := m.AppSettings()
	if err := setting.ApplyEdits(&saved, request.Edits); err != nil {
		t.Fatal(err)
	}
	saved.Network.RemoteListenAddress = network.WithListenPort(saved.Network.RemoteListenAddress, "7341")
	m.FinishSave(nil)
	m.AcceptLayers(saved, setting.WorkspaceOverrides{})
	if got := m.AppSettings().Network.RemoteListenAddress; got != saved.Network.RemoteListenAddress || m.SaveDue() {
		t.Fatalf("the page shows %q, stored %q", got, saved.Network.RemoteListenAddress)
	}
	m.SetValueForTest(catNetworkRemoteAccess, "remote-session-grace", "901")
	for _, edit := range m.Edits() {
		if strings.Contains(string(edit.After), "7340") {
			t.Fatalf("the next edit moves the host back: %s", edit.After)
		}
	}
}

func TestRemotePairingUsesAutomaticLANOnlyFromLoopback(t *testing.T) {
	m, _, _ := remoteSettingsFixture(t)
	m.allowRemoteAccess()
	if got := m.AppSettings().Network.RemoteListenAddress; got != "@lan:7340" {
		t.Fatalf("pairing widened to %q", got)
	}
	for _, choice := range []string{"@if/Wi-Fi:7340, @if/Office+VPN:7340", "0.0.0.0:7340", "192.168.1.12:8443"} {
		if got := remotes.NetworkAddress(coreprotocol.RemoteAccessConfig{ListenAddress: choice}); got != choice {
			t.Fatalf("pairing changed %q to %q", choice, got)
		}
	}
}

func TestRemoteAccessPickerFitsShortAndTouchScreens(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	admin.view.Interfaces = []network.RemoteInterface{{Name: "Wi-Fi", Address: "192.168.1.25"}, {Name: "vEthernet (Default Switch)", Address: "172.20.16.1", Virtual: true}}
	admin.view.AdditionalURLs = []string{"https://172.20.16.1:7340/"}
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	if got := m.value(catNetworkRemoteAccess, "remote-other-urls"); got != admin.view.AdditionalURLs[0] {
		t.Fatalf("secondary address %q", got)
	}
	h := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
	paint := func(w, height int) string {
		h.Resize(w, height)
		h.MarkLayout()
		h.Layout()
		buf := newTestBuffer(w, height)
		h.Paint(buf)
		return bufferPlain(buf)
	}
	paint(40, 18)
	h.Focus(s.form.ID())
	s.form.FocusField(fieldRemoteListen)
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if text := paint(40, 18); !strings.Contains(text, "172.20.16.1") || !strings.Contains(text, "192.168.1.25") {
		t.Fatalf("short screen lost an address:\n%s", text)
	}
	h.SetCoarsePointer(true)
	h.SetViewer(true)
	if text := paint(46, 16); !strings.Contains(text, "Reachable from") || !strings.Contains(text, "Only this computer") || !s.remote.actions.Bounds().Empty() {
		t.Fatalf("short touch picker:\n%s", text)
	}
	text := paint(46, 42)
	row := -1
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "192.168.1.25") {
			row = i
		}
	}
	if row < 0 {
		t.Fatal(text)
	}
	tap := func(x, y int) {
		h.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		h.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		h.Layout()
	}
	tap(10, row)
	if got := m.value(catNetworkRemoteAccess, fieldRemoteListen); got != "@if/Wi-Fi:7340" {
		t.Fatalf("tap chose %q, row %d:\n%s", got, row, text)
	}
	tap(10, s.form.Bounds().Y)
	if s.form.Field(fieldRemoteListen).SelectOpen() || s.remote.actions.Bounds().Empty() {
		t.Fatal("tap outside did not restore the page")
	}
}

func TestRemoteAccessIPVersionKeepsSelections(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	admin.view.Interfaces = []network.RemoteInterface{{Name: "Wi-Fi", Address: "192.168.1.25"}, {Name: "Ethernet", Address: "192.168.2.5"}, {Name: "Wi-Fi", Address: "2001:db8:bad:face:4:ffff:fe01:2345"}, {Name: "Ethernet", Address: "fd00::7"}}
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	remoteSettingsPlain(t, s, ui.Size{W: 116, H: 36})
	key := func(code rune) { s.form.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: code})) }
	if !s.form.FocusField(fieldRemoteListen) {
		t.Fatal("no interface picker")
	}
	key(tea.KeyEnter)
	key(tea.KeyDown)
	key(tea.KeyDown)
	key(tea.KeyEnter)
	key(tea.KeyDown)
	key(tea.KeyEnter)
	key(tea.KeyEsc)
	if !s.form.FocusField(fieldRemoteFamily) {
		t.Fatal("no IP version picker")
	}
	check := func(family, want string) {
		t.Helper()
		if got := m.AppSettings().Network.RemoteListenAddress; got != want {
			t.Fatalf("version %q got %q want %q", family, got, want)
		}
		if got := m.value(catNetworkRemoteAccess, fieldRemoteFamily); got != family {
			t.Fatalf("wrong version %q", got)
		}
		listen := m.fieldAt(catNetworkRemoteAccess, fieldRemoteListen)
		if len(listen.Options) != 5 {
			t.Fatalf("duplicate rows: %+v", listen.Options)
		}
		if err := network.ValidateListenAddress(want); err != nil {
			t.Fatal(err)
		}
	}
	check("", "@if/Wi-Fi:7340, @if/Ethernet:7340")
	key(tea.KeyRight)
	check(network.IPv4, "@4/if/Wi-Fi:7340, @4/if/Ethernet:7340")
	key(tea.KeyRight)
	check(network.IPv6, "@6/if/Wi-Fi:7340, @6/if/Ethernet:7340")
	key(tea.KeyRight)
	check(network.BothFamilies, "@both/if/Wi-Fi:7340, @both/if/Ethernet:7340")
	req, ok := m.PrepareSave()
	if !ok || len(req.Edits) != 1 {
		t.Fatalf("not one saved preference: %+v", req.Edits)
	}
	var saved setting.App
	if err := setting.ApplyEdits(&saved, req.Edits); err != nil {
		t.Fatal(err)
	}
	restored := New(theme.DefaultDark(), saved, nil)
	if got := restored.value(catNetworkRemoteAccess, fieldRemoteFamily); got != network.BothFamilies {
		t.Fatalf("lost IP version on reopen: %q", got)
	}
}

func TestRemoteAccessIPv6Presets(t *testing.T) {
	m, _, _ := remoteSettingsFixture(t)
	for _, tc := range []struct{ address, version, want string }{
		{"0.0.0.0:8443", network.IPv6, "[::]:8443"}, {"[::]:8443", network.BothFamilies, ":8443"}, {":8443", network.IPv4, "0.0.0.0:8443"},
		{"127.0.0.1:8432", network.IPv6, "[::1]:8432"}, {"@lan:8443", network.IPv6, "@6/lan:8443"},
	} {
		m.SetValueForTest(catNetworkRemoteAccess, fieldRemoteListen, tc.address)
		m.SetValueForTest(catNetworkRemoteAccess, fieldRemoteFamily, tc.version)
		if got := m.AppSettings().Network.RemoteListenAddress; got != tc.want {
			t.Errorf("%q became %q want %q", tc.address, got, tc.want)
		}
	}
	if got := remotes.NetworkAddress(coreprotocol.RemoteAccessConfig{ListenAddress: "[::1]:8432"}); got != "@6/lan:8432" {
		t.Fatal(got)
	}
}

func TestRemoteAccessIPv6CertificateChecksConcreteAddresses(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	admin.view.Interfaces = []network.RemoteInterface{{Name: "Home", Address: "192.168.1.9"}, {Name: "Home", Address: "fd00::7"}}
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	cert := coreprotocol.RemoteCertificate{Names: []string{"192.168.1.9"}, Expires: time.Now().Add(time.Hour)}
	for _, address := range []string{":7340", "@both/if/Home:7340", "[::]:7340"} {
		m.SetValueForTest(catNetworkRemoteAccess, fieldRemoteListen, address)
		if got := s.certificateProblem(cert); !strings.Contains(got, "fd00::7") {
			t.Errorf("%q accepted a certificate missing IPv6: %q", address, got)
		}
		both := cert
		both.Names = append(both.Names, "fd00::7")
		if got := s.certificateProblem(both); got != "" {
			t.Errorf("valid certificate rejected: %s", got)
		}
	}
}

func TestRemoteAccessIPv6Layout(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	const ip = "2001:db8:abcd:9876:fe10:2222:3333:4444"
	const link = "https://[" + ip + "]:7340/"
	admin.view.URL = "https://192.168.1.25:7340/#pair=" + remoteSettingsFingerprint
	admin.view.AdditionalURLs = []string{link}
	admin.view.Interfaces = []network.RemoteInterface{{Name: "Wi-Fi", Address: "192.168.1.25"}, {Name: "Wi-Fi", Address: ip}, {Name: "Studio", Address: "fd12:3456:789a:1234:6789:abcd:fe01:2345"}}
	remoteSettingsRun(t, m, s, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd)
	m.SetValueForTest(catNetworkRemoteAccess, fieldRemoteListen, "@both/if/Wi-Fi:7340")
	if got := m.value(catNetworkRemoteAccess, "remote-other-urls"); got != link {
		t.Fatalf("selectable URL changed: %q", got)
	}
	for _, size := range []ui.Size{{W: 110, H: 35}, {W: 40, H: 27}} {
		plain := remoteSettingsPlain(t, s, size)
		for _, want := range []string{"IP version", "IPv4 address", "IPv6 address", "Both", "https://[2001:db8", "4444]:7340/"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("%+v missing %q in %s", size, want, plain)
			}
		}
		if !s.form.FocusField(fieldRemoteListen) {
			t.Fatal("cannot focus interface picker")
		}
		s.form.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
		plain = remoteSettingsPlain(t, s, size)
		if strings.Contains(plain, "…") || strings.Contains(plain, "@both/") || !strings.Contains(plain, "IPv6") {
			t.Fatalf("%+v clipped or leaked internal scope: %s", size, plain)
		}
		s.form.CloseOpenSelects()
	}
}
