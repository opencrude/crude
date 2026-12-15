package viewmodel

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/tui/screens/connectionpopover"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"github.com/charmbracelet/x/ansi"
)

// integrationRemoteHost is a local host whose remote access administrator
// keeps a small model of the core: one pairing window, requests, devices.
type integrationRemoteHost struct {
	shellport.Workspace
	local bool

	mu                                       sync.Mutex
	reads, opens, closes, decisions, revokes int
	view                                     coreprotocol.RemoteAccessView
}

const integrationRemoteURL = "https://192.168.1.25:7340/#pair=abcdefghijklmnopqrstuvwxyz234567"

func integrationListeningView(devices ...coreprotocol.RemoteDevice) coreprotocol.RemoteAccessView {
	return coreprotocol.RemoteAccessView{
		Revision:    1,
		Config:      coreprotocol.RemoteAccessConfig{Enabled: true, ListenAddress: "0.0.0.0:7340"},
		URL:         integrationRemoteURL,
		Fingerprint: "abcdefghijklmnopqrstuvwxyz234567",
		Devices:     devices,
	}
}

func (h *integrationRemoteHost) RemoteCertificates(context.Context) (coreprotocol.RemoteCertificates, error) {
	return coreprotocol.RemoteCertificates{Items: []coreprotocol.RemoteCertificate{{ID: strings.Repeat("AB12", 16), Name: "Home server", Names: []string{"192.168.1.25", "home.local"}, Store: "Personal", Issuer: "Home CA", Algorithm: "RSA 2048", ValidFrom: time.Now().AddDate(0, -1, 0), Expires: time.Now().AddDate(1, 0, 0)}, {ID: strings.Repeat("CD34", 16), Name: "Office", Store: "Personal", Names: []string{"office.example"}, Issuer: "Work CA", Algorithm: "ECDSA P-256", Expires: time.Now().AddDate(0, 6, 0)}}}, nil
}
func (h *integrationRemoteHost) LocalHost() bool { return h.local }
func (h *integrationRemoteHost) BackendStatus() shellport.RemoteStatus {
	return shellport.RemoteStatus{State: "connected", Carrier: "web", RTT: 12 * time.Millisecond}
}
func (h *integrationRemoteHost) snapshot() coreprotocol.RemoteAccessView {
	v := h.view
	v.Devices = slices.Clone(v.Devices)
	v.Pairing.Requests = slices.Clone(v.Pairing.Requests)
	return v
}
func (h *integrationRemoteHost) RemoteAccess(context.Context) (coreprotocol.RemoteAccessView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reads++
	return h.snapshot(), nil
}

// WatchRemoteAccess answers at once with a newer view. With no change it ends
// as a cancelled watch would, so a test's command journey settles.
func (h *integrationRemoteHost) WatchRemoteAccess(_ context.Context, revision uint64) (coreprotocol.RemoteAccessView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.view.Revision == revision {
		return coreprotocol.RemoteAccessView{}, context.Canceled
	}
	return h.snapshot(), nil
}
func (h *integrationRemoteHost) OpenRemotePairing(context.Context) (coreprotocol.RemotePairing, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opens++
	h.view.Revision++
	h.view.Pairing = coreprotocol.RemotePairing{Open: true, ExpiresAt: time.Now().Add(5 * time.Minute)}
	return h.view.Pairing, nil
}
func (h *integrationRemoteHost) CloseRemotePairing(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closes++
	h.view.Revision++
	h.view.Pairing = coreprotocol.RemotePairing{}
	return nil
}

// ask is a device that opened the pairing address and waits for the owner.
func (h *integrationRemoteHost) ask(id, name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.view.Revision++
	h.view.Pairing.Requests = append(h.view.Pairing.Requests, coreprotocol.RemotePairingRequest{
		ID: id, Name: name, Fingerprint: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Emoji: []string{"🐶", "🔑", "🌵", "🎸", "🚲", "🍋", "⚓"}, EmojiNames: []string{"dog", "key", "cactus", "guitar", "bicycle", "lemon", "anchor"},
		ExpiresAt: h.view.Pairing.ExpiresAt,
	})
}
func (h *integrationRemoteHost) DecideRemotePairing(_ context.Context, id string, accept bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.decisions++
	i := slices.IndexFunc(h.view.Pairing.Requests, func(r coreprotocol.RemotePairingRequest) bool { return r.ID == id })
	if i < 0 {
		return fmt.Errorf("no pairing request %s", id)
	}
	request := h.view.Pairing.Requests[i]
	h.view.Revision++
	if !accept {
		// A refused device does not close the window.
		h.view.Pairing.Requests = slices.Delete(h.view.Pairing.Requests, i, i+1)
		return nil
	}
	h.view.Devices = append(h.view.Devices, coreprotocol.RemoteDevice{ID: "device-" + id, Name: request.Name, Fingerprint: request.Fingerprint, CreatedAt: time.Now()})
	h.view.Pairing = coreprotocol.RemotePairing{}
	return nil
}
func (h *integrationRemoteHost) RevokeRemoteDevice(_ context.Context, id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokes++
	h.view.Revision++
	for i := range h.view.Devices {
		if h.view.Devices[i].ID == id {
			h.view.Devices[i].RevokedAt = time.Now()
		}
	}
	return nil
}
func (h *integrationRemoteHost) counts() (reads, opens, closes, decisions, revokes int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reads, h.opens, h.closes, h.decisions, h.revokes
}
func integrationRemoteSettings(t *testing.T, app *App) (*settingsui.WorkspaceSettingsSurface, int) {
	t.Helper()
	body, _ := app.openSettingsPage("remote-access", "")
	if body == nil {
		t.Fatal("settings not mounted")
	}
	for i, c := range body.Model().Categories() {
		if c.Name == "Remote access" {
			return body, i
		}
	}
	t.Fatal("remote access page missing")
	return nil, 0
}
func integrationSettingsField(body *settingsui.WorkspaceSettingsSurface, index int, id string) *ui.FieldState {
	return body.Model().Categories()[index].Form.Field(id)
}

// integrationRemoteAct runs one Remote access action through the App, as a
// click does, and settles every command that follows from it.
func integrationRemoteAct(t *testing.T, app *App, body *settingsui.WorkspaceSettingsSurface, id string) {
	t.Helper()
	result := body.HandleAction(ui.EventContext{}, ui.Action{ID: id})
	runAppCommand(t, app, result.Cmd)
}

func TestRemoteUIWordmarkDetailsAndPaletteUseRetainedRemotes(t *testing.T) {
	for _, size := range [][2]int{{160, 45}, {60, 20}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			app.ws = &integrationRemoteHost{Workspace: app.ws}
			manager := &fakeRemoteManager{}
			app.SetRemoteManager(manager, "local")
			app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			app.paintShellFrame()
			r, _ := app.rootHost.ScreenRect(shellheader.ScreenID)
			row := rowText(app, r.Y)
			if !strings.Contains(row, "Crude") || strings.Contains(row, "Local") || strings.Contains(row, "Web link") || strings.Contains(row, "12 ms") {
				t.Fatalf("header did not move link telemetry to the wordmark: %q", row)
			}
			anchor := app.headerActionRect(shellheader.ConnectionAction)
			app.Update(tea.MouseMotionMsg{X: anchor.X + 2, Y: r.Y})
			if text := connectionPopoverText(app); !strings.Contains(text, "Local") || !strings.Contains(text, "Web link") || !strings.Contains(text, "12 ms") {
				t.Fatalf("wordmark details lost live telemetry: %q", text)
			}
			fw := app.overlayHost.Window(ui.OverlayConnectionHealth)
			host := app.connectionHover.widget.Host()
			bar, ok := host.ScreenRect(connectionpopover.ActionsID)
			if !ok {
				t.Fatal("Connections action not mounted")
			}
			action, ok := host.Component(connectionpopover.ActionsID).(*ui.ActionBar).ButtonBounds("connections")
			if !ok {
				t.Fatal("Connections button not available")
			}
			x, y := fw.Position()
			_, cmd := app.Update(tea.MouseClickMsg{X: x + bar.X + action.X + 1, Y: y + bar.Y + action.Y, Button: tea.MouseLeft})
			runAppCommand(t, app, cmd)
			if app.activity.view != activityRemotes {
				t.Fatal("wordmark's Connections action did not open retained Remotes")
			}
			for _, id := range []string{"remote.connect", "remote.switch"} {
				found := false
				for _, entry := range paletteEntriesFromRegistry(app.actionRegistry) {
					if entry.ID == id {
						found = true
					}
				}
				if !found {
					t.Fatalf("palette missing %s", id)
				}
				runAppCommand(t, app, app.executePaletteCommand(id))
				if app.activity.view != activityRemotes {
					t.Fatal("palette used another navigation path")
				}
			}
			if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "Add connection") {
				t.Fatalf("retained rail missing: %s", paint)
			}
		})
	}
}

// TestRemoteUISettingsAuthorityAndResultLifecycle walks the owner's whole
// journey through the App: load, open the window, see the device's emoji,
// refuse one device, admit another, and remove a device after confirmation.
func TestRemoteUISettingsAuthorityAndResultLifecycle(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	host := &integrationRemoteHost{Workspace: app.ws, local: true, view: integrationListeningView(coreprotocol.RemoteDevice{ID: "device-1", Name: "Laptop"})}
	app.ws = host
	app.openApplicationSettings()
	body, index := integrationRemoteSettings(t, app)
	if reads, _, _, _, _ := host.counts(); reads != 0 {
		t.Fatal("opening Settings performed I/O")
	}
	_, cmd := app.Update(struct{}{})
	runAppCommand(t, app, cmd)
	if reads, _, _, _, _ := host.counts(); reads != 1 || !strings.Contains(integrationSettingsField(body, index, "remote-access-status").Value.String(), "1 paired") {
		t.Fatal("initial load not forwarded to mounted model")
	}
	if field := integrationSettingsField(body, index, "remote-url"); field == nil || field.Value.String() != "https://192.168.1.25:7340/" {
		t.Fatal("pairing address is not shown while listening")
	}

	integrationRemoteAct(t, app, body, "settings.remote.pair")
	paint := ansi.Strip(app.View().RenderContent())
	if _, opens, _, _, _ := host.counts(); opens != 1 || !body.HasParent() || !strings.Contains(paint, "Copy link") || !strings.Contains(paint, "Pairing closes in") || strings.Contains(paint, "Allow remote access") {
		t.Fatalf("pairing detail did not replace Access:\n%s", paint)
	}
	// No input, new host view or pairing-specific timer is needed.
	deadline := host.snapshot().Pairing.ExpiresAt
	app.Update(TickMsg(deadline.Add(-73 * time.Second)))
	if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "Pairing closes in 1:13") {
		t.Fatalf("the idle shell did not repaint the countdown:\n%s", paint)
	}

	// Two devices ask. The emoji appear for each so the owner can compare.
	host.ask("r1", "Hallway TV")
	host.ask("r2", "Phone")
	integrationRemoteAct(t, app, body, "settings.remote.refresh")
	app.View()
	form := app.hostFor(body.ID()).Component(body.ControlID(settingsui.WorkspaceSettingsFormID)).(*ui.Form)
	for _, id := range []string{"r1", "r2"} {
		emoji := form.Field("remote-emoji/" + id)
		if form.Field("remote-request/"+id) == nil || emoji == nil || !strings.Contains(emoji.FieldState().Value.String(), "🐶") || !strings.Contains(emoji.FieldState().Description, "anchor") {
			t.Fatalf("pairing request %s not shown with its emoji", id)
		}
	}
	if form.Field("remote-pair-link") != nil || strings.Contains(ansi.Strip(app.View().RenderContent()), "Copy link") {
		t.Fatal("link remains beside requests")
	}
	integrationRemoteAct(t, app, body, "settings.remote.refuse/r1")
	if form.Field("remote-request/r1") != nil || form.Field("remote-request/r2") == nil || !strings.Contains(ansi.Strip(app.View().RenderContent()), "Stop pairing") {
		t.Fatal("refusing one device changed more than that request")
	}
	integrationRemoteAct(t, app, body, "settings.remote.accept/r2")
	if _, _, _, decisions, _ := host.counts(); decisions != 2 || body.HasParent() || !strings.Contains(ansi.Strip(app.View().RenderContent()), "Pair a device") || integrationSettingsField(body, index, "remote-access-status").Value.String() != "Device paired" {
		t.Fatal("admitted device did not close the window and join the device list")
	}
	// A decision for a request that is no longer on screen does nothing.
	integrationRemoteAct(t, app, body, "settings.remote.accept/r2")
	if _, _, _, decisions, _ := host.counts(); decisions != 2 {
		t.Fatal("stale decision reached the core")
	}

	body.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: "devices"})
	app.View()
	if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "Phone") || !strings.Contains(paint, "Laptop") {
		t.Fatalf("paired devices missing: %s", paint)
	}
	integrationRemoteAct(t, app, body, "settings.remote.remove")
	if _, _, _, _, revokes := host.counts(); app.settings.prompt == nil || revokes != 0 {
		t.Fatal("revoke bypassed confirmation")
	}
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if _, _, _, _, revokes := host.counts(); revokes != 0 {
		t.Fatal("Cancel default revoked device")
	}
	integrationRemoteAct(t, app, body, "settings.remote.remove")
	runAppCommand(t, app, app.activateSettingsPrompt(0))
	if _, _, _, _, revokes := host.counts(); revokes != 1 || strings.Contains(ansi.Strip(app.View().RenderContent()), "Laptop") || integrationSettingsField(body, index, "remote-access-status").Value.String() != "Device removed" {
		t.Fatal("confirmed revoke not forwarded")
	}
	// Close fences a result even though it retains the same model pointer.
	result := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"})
	late := result.Cmd()
	closeSettingsForTest(app)
	app.openApplicationSettings()
	replacement, _ := integrationRemoteSettings(t, app)
	runAppCommand(t, app, func() tea.Msg { return late })
	if replacement.Model() == body.Model() {
		t.Fatal("reopened form reused closed authority")
	}
	host.local = false
	closeSettingsForTest(app)
	app.openApplicationSettings()
	readonly, ri := integrationRemoteSettings(t, app)
	if !integrationSettingsField(readonly, ri, "remote-access-enabled").ReadOnly {
		t.Fatal("remote attachment gained host authority from local backend label")
	}
	runAppCommand(t, app, app.settings.drainSurfaceCommands())
	if strings.Contains(ansi.Strip(app.View().RenderContent()), "Pair a device") {
		t.Fatal("a remote attachment can open a pairing window")
	}
	app.cancelRemoteSettings()
}

func TestRemoteUISettingsSaveAndResetRebindExactReplacement(t *testing.T) {
	for _, reset := range []bool{false, true} {
		t.Run(fmt.Sprint(reset), func(t *testing.T) {
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			host := &integrationRemoteHost{Workspace: app.ws, local: true}
			app.ws = host
			app.openApplicationSettings()
			body, index := integrationRemoteSettings(t, app)
			runAppCommand(t, app, app.settings.drainSurfaceCommands())
			old := body.Model()
			if reset {
				app.applySettingsShortcut(settingsShortcutResultMsg{owner: host, generation: app.workspaces.switchGen.Load(), reset: old, category: index})
			} else {
				old.SetValueForTest(index, "remote-session-grace", "1800")
				runAppCommand(t, app, app.settings.drainSurfaceCommands())
				if body.Model() != old {
					t.Fatal("save rebuilt Remote access")
				}
				return
			}
			if body.Model() == old {
				t.Fatal("save/reset did not replace model")
			}
			runAppCommand(t, app, app.settings.drainSurfaceCommands())
			if reads, _, _, _, _ := host.counts(); reads != 2 {
				t.Fatalf("replacement admin was not rebound: reads=%d", reads)
			}
			app.Update(settingsui.RemoteAccessResultMsg{Target: old, Generation: 1, View: coreprotocol.RemoteAccessView{Devices: []coreprotocol.RemoteDevice{{ID: "stale"}}}})
			app.Update(settingsui.RemoteAccessWatchMsg{Target: old, Generation: 1, View: coreprotocol.RemoteAccessView{Revision: 9, Devices: []coreprotocol.RemoteDevice{{ID: "stale"}}}})
			if strings.Contains(integrationSettingsField(body, index, "remote-access-status").Value.String(), "1 paired") {
				t.Fatal("stale old-model result changed replacement")
			}
		})
	}
}

func TestRemoteUISettingsMountedRenderAndCancelledPairAtBothSizes(t *testing.T) {
	for _, size := range [][2]int{{160, 45}, {60, 20}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			host := &integrationRemoteHost{Workspace: app.ws, local: true, view: integrationListeningView(coreprotocol.RemoteDevice{ID: "device-1", Name: "Laptop"})}
			app.ws = host
			app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			app.openApplicationSettings()
			body, _ := integrationRemoteSettings(t, app)
			runAppCommand(t, app, app.settings.drainSurfaceCommands())
			paint := ansi.Strip(app.View().RenderContent())
			if !strings.Contains(paint, "Remote access") || !strings.Contains(paint, "Allow ") || strings.Contains(paint, "[ Save ]") {
				t.Fatalf("mounted remote Settings page is not usable: %s", paint)
			}
			result := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.pair"})
			late := result.Cmd().(settingsui.RemoteAccessResultMsg)
			app.cancelRemoteSettings()
			app.Update(late)
			if strings.Contains(ansi.Strip(app.View().RenderContent()), "Stop pairing") {
				t.Fatal("cancelled pairing result changed the form")
			}
			closeSettingsForTest(app)
			app.openApplicationSettings()
			replacement, _ := integrationRemoteSettings(t, app)
			runAppCommand(t, app, app.settings.drainSurfaceCommands())
			if !strings.Contains(ansi.Strip(app.View().RenderContent()), "Resume pairing") {
				t.Fatal("reopened form does not show the window the core holds open")
			}
			// A late view for the closed form cannot close the replacement's window.
			app.Update(settingsui.RemoteAccessWatchMsg{Target: body.Model(), Generation: late.Generation, View: integrationListeningView()})
			if !strings.Contains(ansi.Strip(app.View().RenderContent()), "Stop pairing") {
				t.Fatal("stale old-form view hid the replacement's open window")
			}
			integrationRemoteAct(t, app, replacement, "settings.remote.stop-pairing")
			if _, _, closes, _, _ := host.counts(); closes != 1 || !strings.Contains(ansi.Strip(app.View().RenderContent()), "Pair a device") {
				t.Fatal("Stop pairing did not close the window")
			}
		})
	}
}

type integrationInstallOffer struct {
	calls   int
	install func(context.Context) error
}

func (*integrationInstallOffer) Error() string { return "matching install required" }
func (*integrationInstallOffer) RemoteInstallSummary() string {
	return "Host build.example, linux/amd64, exact build abc123 in /private/.crude/remote-bin"
}
func (o *integrationInstallOffer) InstallRemote(ctx context.Context) error {
	o.calls++
	if o.install != nil {
		return o.install(ctx)
	}
	return nil
}

type integrationInstallManager struct {
	fakeRemoteManager
	offer *integrationInstallOffer
	tests int
}

func (f *integrationInstallManager) Test(context.Context, remoteconn.Connection) (shellport.RemoteStatus, error) {
	f.tests++
	if f.offer.calls == 0 {
		return shellport.RemoteStatus{}, f.offer
	}
	return shellport.RemoteStatus{State: "connected", Carrier: "ssh"}, nil
}

func TestRemoteUIInstallConsentCancelApproveAndStale(t *testing.T) {
	for _, action := range []string{"cancel", "narrow-cancel", "yes", "pointer-yes", "replacement", "changed", "stop", "queued-close", "manager", "generation"} {
		t.Run(action, func(t *testing.T) {
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			offer := &integrationInstallOffer{}
			manager := &integrationInstallManager{offer: offer}
			manager.err = offer
			app.SetRemoteManager(manager, "local")
			width, height := 100, 35
			if action == "narrow-cancel" {
				width, height = 60, 20
			}
			app.Update(tea.WindowSizeMsg{Width: width, Height: height})
			app.setActivity(activityRemotes, true)
			remoteClickItem(t, app, "remote.add")
			p := app.remotes.editor
			p.Model.SetValue("name", ui.StringValue("Retain draft"))
			p.Model.SetValue("host", ui.StringValue("build.example"))
			remoteAct(t, app, p, "save")
			if offer.calls != 0 || app.remotes.install == nil {
				t.Fatal("missing explicit install consent or eager installer")
			}
			paint := ansi.Strip(app.View().RenderContent())
			if !strings.Contains(paint, "abc123") || !strings.Contains(paint, "Cancel") {
				t.Fatalf("exact immutable preview missing: %s", paint)
			}
			switch action {
			case "cancel", "narrow-cancel":
				_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				runAppCommand(t, app, cmd)
			case "pointer-yes":
				fw := app.overlayHost.Window(remoteInstallOverlay)
				px, py := fw.Position()
				w, h := fw.Size()
				clicked := false
				for y := 0; y < h && !clicked; y++ {
					for x := range w {
						if confirmFrameButtonAt(fw, x, y) == 0 {
							_, cmd := app.Update(tea.MouseClickMsg{X: px + x, Y: py + y, Button: tea.MouseLeft})
							runAppCommand(t, app, cmd)
							clicked = true
							break
						}
					}
				}
				if !clicked {
					t.Fatal("install button not clickable")
				}
			case "yes":
				_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
				runAppCommand(t, app, cmd)
				_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				runAppCommand(t, app, cmd)
			case "replacement":
				app.openRemoteEditor(remoteconn.Connection{ID: "other", Name: "other", Host: "other", Kind: "ssh"}, false, "Replacement", "")
				runAppCommand(t, app, app.resolveRemoteInstall(true))
			case "changed":
				p.Model.SetValue("host", ui.StringValue("changed.example"))
				runAppCommand(t, app, app.resolveRemoteInstall(true))
			case "stop":
				app.StopRemotes()
				runAppCommand(t, app, app.resolveRemoteInstall(true))
			case "manager":
				app.SetRemoteManager(&fakeRemoteManager{}, "local")
				runAppCommand(t, app, app.resolveRemoteInstall(true))
			case "generation":
				app.workspaces.switchGen.Add(1)
				runAppCommand(t, app, app.resolveRemoteInstall(true))
			case "queued-close":
				cmd := app.resolveRemoteInstall(true)
				app.cancelRemoteEditor()
				runAppCommand(t, app, cmd)
			}
			want := 0
			if action == "yes" || action == "pointer-yes" {
				want = 1
			}
			if offer.calls != want || manager.saves != 1 || manager.attaches != 0 || len(manager.snapshot.Connections) != 0 {
				t.Fatalf("unexpected effects install=%d save=%d attach=%d", offer.calls, manager.saves, manager.attaches)
			}
			if (action == "yes" || action == "pointer-yes") && (manager.tests != 1 || app.remotes.editor != p) {
				t.Fatal("approved install did not only retest retained draft")
			}
		})
	}
}

var _ shellport.LocalHostAuthority = (*integrationRemoteHost)(nil)
var _ shellport.RemoteAccessAdmin = (*integrationRemoteHost)(nil)
var _ shellport.RemoteInstallOffer = (*integrationInstallOffer)(nil)

func TestRemoteUIInstallCancellationJoinsBoundedJob(t *testing.T) {
	app := newFullTestApp(t)
	started := make(chan struct{})
	offer := &integrationInstallOffer{install: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	manager := &integrationInstallManager{offer: offer}
	manager.err = offer
	app.SetRemoteManager(manager, "local")
	app.setActivity(activityRemotes, true)
	remoteClickItem(t, app, "remote.add")
	p := app.remotes.editor
	p.Model.SetValue("name", ui.StringValue("Keep draft"))
	p.Model.SetValue("host", ui.StringValue("build.example"))
	remoteAct(t, app, p, "save")
	cmd := app.resolveRemoteInstall(true)
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	<-started
	app.StopRemotes()
	if offer.calls != 1 || len(app.remotes.jobs) != 0 {
		t.Fatal("shutdown failed to join exact install owner")
	}
	runAppCommand(t, app, func() tea.Msg { return <-result })
	if manager.tests != 0 || manager.saves != 1 || manager.attaches != 0 {
		t.Fatal("cancelled installation retested or replayed an effect")
	}
}

func TestRemoteUISavedTestInstallOnlyRetestsSavedTarget(t *testing.T) {
	app := newFullTestApp(t)
	offer := &integrationInstallOffer{}
	manager := &integrationInstallManager{offer: offer}
	manager.snapshot.Connections = []remoteconn.Connection{{ID: "saved", Name: "Saved host", Kind: "ssh", Host: "build.example"}}
	app.SetRemoteManager(manager, "local")
	runAppCommand(t, app, app.OpenRemotes())
	remoteClickItem(t, app, "remote:saved")
	remoteClickItem(t, app, "remote:saved:test:")
	if app.remotes.install == nil || app.remotes.editor == nil || offer.calls != 0 {
		t.Fatal("saved Test failed to request exact install consent")
	}
	runAppCommand(t, app, app.resolveRemoteInstall(true))
	if offer.calls != 1 || manager.tests != 2 || manager.saves != 0 || manager.attaches != 0 {
		t.Fatal("saved install replayed Save/Open or did not retest")
	}
}

func TestRemoteUIFailedAddPreservesDraftAndRedactsSecret(t *testing.T) {
	app := newFullTestApp(t)
	manager := &fakeRemoteManager{err: fmt.Errorf("ssh: key %s rejected", "private-key-material")}
	app.SetRemoteManager(manager, "local")
	app.setActivity(activityRemotes, true)
	remoteClickItem(t, app, "remote.add")
	p := app.remotes.editor
	p.Model.SetValue("name", ui.StringValue("Keep draft"))
	p.Model.SetValue("host", ui.StringValue("build.example"))
	p.Model.SetValue("identity", ui.StringValue("~/.ssh/build"))
	remoteAct(t, app, p, "save")
	if p.Model.Field("identity").Value.String() != "~/.ssh/build" || p.Model.Field("name").Value.String() != "Keep draft" {
		t.Fatal("failed add discarded unsaved draft")
	}
	if strings.Contains(app.remotes.errors[app.remotes.editorID], "private-key-material") {
		t.Fatal("secret leaked into ordinary remote status")
	}
	if paint := ansi.Strip(app.View().RenderContent()); strings.Contains(paint, "private-key-material") {
		t.Fatal("secret leaked into rendered error")
	}
}
