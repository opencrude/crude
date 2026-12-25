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
	remotesscreen "crude/tui/screens/remotes"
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
func (h *integrationRemoteHost) ShowRemotePairing(ctx context.Context) (coreprotocol.RemoteAccessView, error) {
	v, err := h.RemoteAccess(ctx)
	if err == nil && v.Config.Enabled && v.URL != "" && !v.Pairing.Open {
		v.Pairing, err = h.OpenRemotePairing(ctx)
		v.Revision++
	}
	return v, err
}
func (h *integrationRemoteHost) HideRemotePairing(ctx context.Context) error {
	return h.CloseRemotePairing(ctx)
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
		Emoji: []string{"🐶", "🔑", "🌵", "🎸"}, EmojiNames: []string{"dog", "key", "cactus", "guitar"},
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
			if !strings.Contains(row, "Crude") || strings.Contains(row, "Local") || strings.Contains(row, "Encrypted web link") || strings.Contains(row, "12 ms") {
				t.Fatalf("header did not move link telemetry to the wordmark: %q", row)
			}
			anchor := app.headerActionRect(shellheader.ConnectionAction)
			app.Update(tea.MouseMotionMsg{X: anchor.X + 2, Y: r.Y})
			if text := connectionPopoverText(app); !strings.Contains(text, "Local") || !strings.Contains(text, "Encrypted web link") || !strings.Contains(text, "12 ms") {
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
			if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "Add a connection") {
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
	if _, opens, _, _, _ := host.counts(); opens != 1 || !body.HasParent() || !strings.Contains(paint, "Copy link") || !strings.Contains(paint, "Code expires in") || strings.Contains(paint, "Allow remote access") {
		t.Fatalf("pairing detail did not replace Access:\n%s", paint)
	}
	// No input, new host view or pairing-specific timer is needed.
	deadline := host.snapshot().Pairing.ExpiresAt
	app.Update(TickMsg(deadline.Add(-73 * time.Second)))
	if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "Code expires in 1:13") {
		t.Fatalf("the idle shell did not repaint the countdown:\n%s", paint)
	}

	// Only the named device and its decision are shown. A refusal advances
	// to the next request without closing the host's pairing window.
	host.ask("r1", "Hallway TV")
	host.ask("r2", "Phone")
	integrationRemoteAct(t, app, body, "settings.remote.refresh")
	app.View()
	pair := app.hostFor(body.ID()).Component(body.ControlID("settings/remote/pair")).(*remotesscreen.PairDevice)
	act := func(id string) { runAppCommand(t, app, pair.HandleAction(ui.EventContext{}, ui.Action{ID: id}).Cmd) }
	for _, device := range []struct{ id, name, other, action string }{
		{"r1", "Hallway TV", "Phone", remotesscreen.ActionHostRefuse},
		{"r2", "Phone", "Hallway TV", remotesscreen.ActionHostAccept},
	} {
		frame := strings.Join(strings.Fields(ansi.Strip(app.View().RenderContent())), " ")
		if pair.RequestID() != device.id || !strings.Contains(frame, device.name) || strings.Contains(frame, device.other) ||
			!strings.Contains(frame, "🐶 🔑 🌵 🎸") || !strings.Contains(frame, "guitar") || strings.Contains(frame, "Copy link") {
			t.Fatalf("wrong comparison for %s: %s", device.id, frame)
		}
		time.Sleep(time.Second) // wait out the guard against a click meant for the previous page
		act(device.action + device.id)
	}
	if _, _, _, decisions, _ := host.counts(); decisions != 2 || host.snapshot().Pairing.Open || !strings.Contains(ansi.Strip(app.View().RenderContent()), "Phone is paired") {
		t.Fatal("admitted device did not close the window and join the device list")
	}
	act(remotesscreen.ActionHostAccept + "r2")
	if _, _, _, decisions, _ := host.counts(); decisions != 2 {
		t.Fatal("stale decision reached the core")
	}
	act(remotesscreen.ActionHostDone)
	if body.HasParent() {
		t.Fatal("Done did not return to Access")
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

// remoteHostPair runs one Pair a device action through the App, as a click
// does, and settles what follows.
func remoteHostPair(t *testing.T, app *App, action, request string) {
	t.Helper()
	time.Sleep(time.Second) // the question must settle before the person can answer
	result := app.remotes.host.body.HandleAction(ui.EventContext{}, ui.Action{ID: action + request})
	runAppCommand(t, app, result.Cmd)
}

// remoteHostSettle applies the section's own reads until it is idle.
func remoteHostSettle(t *testing.T, app *App, results chan tea.Msg) {
	t.Helper()
	for app.remotes.host.busy {
		select {
		case msg := <-results:
			_, cmd := app.Update(msg)
			runAppCommand(t, app, cmd)
		case <-time.After(5 * time.Second):
			t.Fatal("pairing did not settle")
		}
	}
}

// TestRemoteUIPairADeviceInline is the host owner's journey in the Remotes
// view: open the pairing window, see the countdown and link, then accept a
// device after comparing its code.
func TestRemoteUIPairADeviceInline(t *testing.T) {
	for _, size := range [][2]int{{160, 48}, {72, 30}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			host := &integrationRemoteHost{Workspace: app.ws, local: true, view: integrationListeningView()}
			app.ws = host
			app.SetRemoteManager(&fakeRemoteManager{}, remoteconn.Local)
			app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			results := make(chan tea.Msg, 16)
			restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg })
			defer restore()
			runAppCommand(t, app, app.OpenRemotes())
			app.paintShellFrame()
			app.showRemoteSection(remoteSectionPair)
			app.paintShellFrame()
			remoteHostSettle(t, app, results)
			app.paintShellFrame()
			screen := bufferPlain(app.mainSurf.Buffer())
			if reads, _, _, _, _ := host.counts(); reads != 1 || !strings.Contains(screen, "Pair a device") || strings.Contains(screen, "[ Pair a device ]") {
				t.Fatalf("opening should start pairing once:\n%s", screen)
			}
			if size[0] >= 100 && !strings.Contains(screen, strings.Repeat("█", 41)) {
				t.Fatalf("missing QR grid:\n%s", screen)
			}
			if _, opens, _, _, _ := host.counts(); opens != 1 || !strings.Contains(screen, "Code expires in") || !strings.Contains(screen, "Copy link") || app.remotes.host.body.Link() != integrationRemoteURL {
				t.Fatalf("the pairing window did not show its countdown and link:\n%s", screen)
			}
			host.ask("request-1", "Crude on laptop")
			app.Update(remoteHostWatchMsg{state: app.remotes, sequence: app.remotes.host.sequence, watch: app.remotes.host.watch, view: host.snapshot()})
			app.paintShellFrame()
			screen = bufferPlain(app.mainSurf.Buffer())
			for _, text := range []string{"Crude on laptop", "🐶 🔑 🌵 🎸", "They match", "They don't match", "Details"} {
				if !strings.Contains(strings.Join(strings.Fields(screen), " "), text) {
					t.Fatalf("the request does not show %q:\n%s", text, screen)
				}
			}
			remoteHostPair(t, app, remotesscreen.ActionHostAccept, "request-1")
			remoteHostSettle(t, app, results)
			app.paintShellFrame()
			if _, _, _, decisions, _ := host.counts(); decisions != 1 || !strings.Contains(bufferPlain(app.mainSurf.Buffer()), "Crude on laptop is paired") {
				t.Fatalf("Accept did not admit the device:\n%s", bufferPlain(app.mainSurf.Buffer()))
			}
			app.StopRemotes()
		})
	}
}

// A shell attached to another computer cannot admit devices for it.
func TestRemoteUIPairADeviceNeedsTheHost(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.ws = &integrationRemoteHost{Workspace: app.ws, local: false, view: integrationListeningView()}
	app.SetRemoteManager(&fakeRemoteManager{}, remoteconn.Local)
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 44})
	runAppCommand(t, app, app.OpenRemotes())
	app.paintShellFrame()
	app.showRemoteSection(remoteSectionPair)
	app.paintShellFrame()
	if screen := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(screen, "Only the computer") || strings.Contains(screen, "[ Pair a device ]") {
		t.Fatalf("a remote shell offered to pair devices:\n%s", screen)
	}
	app.StopRemotes()
}

func TestPairingCollapseGraceAndLateResults(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	host := &integrationRemoteHost{Workspace: app.ws, local: true, view: integrationListeningView()}
	app.ws = host
	app.SetRemoteManager(&fakeRemoteManager{}, remoteconn.Local)
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	results := make(chan tea.Msg, 16)
	defer installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg })()
	runAppCommand(t, app, app.OpenRemotes())
	app.paintShellFrame()
	app.showRemoteSection(remoteSectionPair)
	for range 40 {
		app.toggleRemoteSection(remoteSectionPair)
		app.toggleRemoteSection(remoteSectionPair)
		app.paintShellFrame()
	}
	remoteHostSettle(t, app, results)
	h := &app.remotes.host
	stale := remoteHostWatchMsg{state: app.remotes, sequence: h.sequence, watch: h.watch, view: h.view}
	for range 40 {
		app.toggleRemoteSection(remoteSectionPair)
		app.toggleRemoteSection(remoteSectionPair)
		app.paintShellFrame()
	}
	if reads, opens, closes, _, _ := host.counts(); reads != 1 || opens != 1 || closes != 0 {
		t.Fatalf("rapid toggle: %d reads %d opens %d closes", reads, opens, closes)
	}
	app.toggleRemoteSection(remoteSectionAdd)
	if h.closeAt.IsZero() {
		t.Fatal("opening Add did not schedule cancellation")
	}
	app.tickRemoteHost(h.closeAt.Add(-time.Millisecond))
	if h.busy {
		t.Fatal("closed before grace elapsed")
	}
	app.tickRemoteHost(h.closeAt)
	app.Update(stale)
	app.toggleRemoteSection(remoteSectionPair) // re-open during the close
	remoteHostSettle(t, app, results)
	if _, opens, closes, _, _ := host.counts(); opens != 2 || closes != 1 || !h.body.Counting() {
		t.Fatalf("reopen raced close: %d opens %d closes", opens, closes)
	}
	app.toggleRemoteSection(remoteSectionPair)
	app.tickRemoteHost(h.closeAt)
	remoteHostSettle(t, app, results)
	app.Update(stale)
	app.paintShellFrame()
	if _, opens, closes, _, _ := host.counts(); opens != 2 || closes != 2 || h.body.Counting() || strings.Contains(bufferPlain(app.mainSurf.Buffer()), "Copy link") {
		t.Fatalf("late view revived closed pairing: %d opens %d closes", opens, closes)
	}
	app.StopRemotes()
}
