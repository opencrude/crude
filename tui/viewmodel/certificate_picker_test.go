package viewmodel

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/filepicker"
	"crude/tui/ui"
)

func TestRemoteCertificatePickerReturnsToOwner(t *testing.T) {
	t.Setenv("CRUDE_VISUAL_REMOTE_ACCESS", "1")
	for _, window := range []string{"0", "1"} {
		t.Run(window, func(t *testing.T) {
			t.Setenv("CRUDE_VISUAL_SETTINGS_WINDOW", window)
			app := settingsJourney(t, 144, 36)
			body, _ := integrationRemoteSettings(t, app)
			runAppCommand(t, app, app.settings.drainSurfaceCommands())
			app.View()
			body.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: "devices"})
			app.markSettingsChanged(body)
			app.View()
			host := settingsHostForTest(app, body)
			box, ok := host.ScreenRect(body.ControlID("settings/remote/table"))
			if !ok || box.H < 3 {
				t.Fatalf("devices not mounted: %v", box)
			}
			if window == "0" {
				rowJourneyClick(t, app, box.X+6, box.Y+2, tea.MouseRight)
				if menu := app.LastContextMenu; menu == nil || menu.Title != "Studio laptop" {
					t.Fatal("wrong right-click target")
				}
				rowJourneyKey(t, app, tea.KeyEsc)
			}
			res := body.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: "https"})
			runAppCommand(t, app, res.Cmd)
			integrationRemoteAct(t, app, body, "settings.remote.files")
			app.markSettingsChanged(body)
			app.View()
			body.FocusField("remote-certificate-file")
			rowJourneyKey(t, app, tea.KeyEnter)
			if !app.FilePicker.IsOpen() || app.settings.fileChoice == nil {
				t.Fatal("file row did not open the shared picker")
			}
			root := app.ws.RootPath()
			path := filepath.Join(root, "server.crt")
			entries := []filepicker.Entry{{Name: "server.crt", Path: path}}
			if !app.FilePicker.CompleteAsyncDirectoryLoad(root, entries) {
				app.FilePicker.SetDirectory(root, entries)
			}
			app.View()
			cmd := app.FilePicker.ConfirmSelection().Cmd
			if cmd == nil {
				t.Fatal("Choose file unavailable")
			}
			runAppCommand(t, app, cmd)
			paint := ansi.Strip(app.View().RenderContent())
			if app.FilePicker.IsOpen() || app.settings.fileChoice != nil || !strings.Contains(paint, "server.crt") || body.Model().AppSettings().Network.RemoteCertificateFile != "" {
				t.Fatalf("file selection bypassed draft: %s", paint)
			}
		})
	}
}
