package settingspages

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/core/coreprotocol"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestRemoteAccessWindowHeader(t *testing.T) {
	_, s, _ := remoteSettingsFixture(t)
	for _, w := range []int{110, 42} {
		s.SetWindowNavigation(true, w > 60)
		buf := paintAccountSurface(t, s, w, 22)
		if !s.backButton.Bounds().Empty() || strings.TrimSpace(settingsRow(buf, 1, w)) != "" || bufferRow(buf, "Access") != 2 {
			t.Errorf("root needs one empty row and no Back:\n%s", bufferPlain(buf))
		}
	}
}

func TestRemoteAccessEmptyStoreAndLateScan(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	remoteSettingsRun(t, m, s, s.switchRemoteTab("https", true).Cmd)
	plain := remoteSettingsPlain(t, s, ui.Size{W: 46, H: 18})
	if !strings.Contains(plain, "No system certificates") || !strings.Contains(plain, "Use Automatic or choose PEM files.") {
		t.Fatalf("no guidance for an empty store: %s", plain)
	}
	admin.certs.Items = []coreprotocol.RemoteCertificate{{Name: "Previous host"}}
	result := m.scanCertificates()()
	s.CancelRemoteAccess()
	m.Update(result)
	if m.remoteAccess.scanned || len(m.remoteAccess.certificates.Items) != 0 {
		t.Fatal("late scan repopulated a closed certificate browser")
	}
}

func TestRemoteAccessCatalogKeyboardAndCertificateSelection(t *testing.T) {
	m, s, admin := remoteSettingsFixture(t)
	exp := time.Now().AddDate(1, 0, 0)
	leaf := strings.Repeat("12AB", 16)
	admin.certs.Items = []coreprotocol.RemoteCertificate{{ID: leaf, Name: "Studio", Names: []string{"127.0.0.1"}, Issuer: "Personal CA", Store: "Keychain", Expires: exp, Algorithm: "RSA 2048"}, {ID: strings.Repeat("34CD", 16), Name: "Studio", Names: []string{"other.example"}, Issuer: "Company CA", Store: "Current user", Expires: exp}}
	h := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
	h.Resize(118, 34)
	h.Layout()
	h.Focus(s.form.ID())
	key := func(code rune) ui.EventResult {
		res := h.Handle(tea.KeyPressMsg{Code: code})
		h.MarkLayout()
		h.Layout()
		return res
	}
	s.form.FocusFirst()
	key(tea.KeyUp)
	key(tea.KeyRight)
	if s.remoteTab() != "devices" || len(s.remote.table.Rows()) != 1 {
		t.Fatalf("device tab not keyboard reachable %s %s", s.remoteTab(), h.Focused())
	}
	res := key(tea.KeyRight)
	remoteSettingsRun(t, m, s, res.Cmd)
	h.MarkLayout()
	h.Layout()
	if s.remoteTab() != "https" || len(s.remote.table.Rows()) != 2 {
		t.Fatal("certificate choices missing")
	}
	key(tea.KeyDown)
	h.Handle(tea.PasteMsg{Content: "Personal"})
	key(tea.KeyDown)
	if len(s.remote.table.Rows()) != 1 || h.Focused() != s.remote.table.ID() {
		t.Fatalf("filter: %v %s", s.remote.table.Rows(), h.Focused())
	}
	key(tea.KeyEnter)
	if !s.remote.actions.ActionEnabled("settings.remote.use/"+leaf) || len(m.Edits()) != 0 {
		t.Fatal("details must not choose a certificate")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.use/" + leaf})
	if !s.remoteList() || m.AppSettings().Network.RemoteCertificateID != leaf || len(m.Edits()) != 1 {
		t.Fatal("selection was not saved by exact fingerprint")
	}
	s.remote.search.SetValue("")
	s.refreshRemoteRows()
	s.remote.table.SelectIndex(1)
	s.remoteCatalogAction(ui.Action{ID: "settings.remote.details"})
	if s.form.Field("problem") == nil || s.remote.actions.ActionEnabled("settings.remote.use/"+admin.certs.Items[1].ID) {
		t.Fatal("offered a certificate for another host")
	}
	s.cancelSettings()
	s.remoteCatalogAction(ui.Action{ID: "settings.remote.files"})
	pick := func(id string) CertificateFileMsg {
		return s.HandleAction(ui.EventContext{}, ui.Action{ID: pickCertificatePrefix + id}).Cmd().(CertificateFileMsg)
	}
	cert := pick(fieldRemoteCertificate)
	s.ApplyCertificateFile(cert, "/test/leaf.pem")
	s.ApplyCertificateFile(pick(fieldRemoteKey), "/test/key.pem")
	if m.AppSettings().Network.RemoteCertificateID != leaf {
		t.Fatal("file browsing replaced the configured identity")
	}
	s.remoteCatalogAction(ui.Action{ID: "settings.remote.use-files"})
	got := m.AppSettings().Network
	if got.RemoteCertificateID != "" || got.RemoteCertificateFile != "/test/leaf.pem" || got.RemoteKeyFile != "/test/key.pem" || s.AcceptsCertificateFile(cert) {
		t.Fatal("stale picker or non-atomic switch")
	}
	s.remoteCatalogAction(ui.Action{ID: "settings.remote.automatic"})
	if len(m.Edits()) != 0 {
		t.Fatal("automatic kept a previous certificate")
	}
}
