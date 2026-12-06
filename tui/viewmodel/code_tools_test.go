package viewmodel

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/insight"
	"github.com/charmbracelet/x/ansi"
)

type integrationCodeToolsHost struct {
	shellport.Workspace
	reads, previews, removes int
	tool                     insight.CodeTool
	targets                  []string
}

func (h *integrationCodeToolsHost) ReadCodeToolInventory(context.Context, int, int) (insight.CodeToolInventory, error) {
	h.reads++
	out := insight.CodeToolInventory{TotalBytes: 120}
	if h.removes == 0 {
		out.Tools = []insight.CodeTool{h.tool}
	}
	return out, nil
}
func (h *integrationCodeToolsHost) PreviewCodeToolRemoval(_ context.Context, ids []string, _ bool) (insight.CodeToolRemovalPreview, error) {
	h.previews++
	h.targets = ids
	return insight.CodeToolRemovalPreview{Tools: []insight.CodeTool{h.tool}, Paths: []string{h.tool.Dir}, Bytes: 128, Token: "one-native-preview"}, nil
}
func (h *integrationCodeToolsHost) RemoveCodeTools(context.Context, insight.CodeToolRemovalPreview) error {
	h.removes++
	return nil
}

func integrationCodeToolsSettings(t *testing.T, app *App) *settingsui.WorkspaceSettingsSurface {
	t.Helper()
	body := app.settingsSurface(app.overlayHost.Window(ui.OverlayWorkspaceSettings))
	if body == nil {
		t.Fatal("Settings not mounted")
	}
	for i, c := range body.Model().Categories() {
		if c.Name == "Language Tools" {
			body.Model().SelectCategory(i)
			body.SetModel(body.Model())
			return body
		}
	}
	t.Fatal("Language Tools page absent")
	return nil
}

func TestCodeToolsMountedSettingsJourneyAndSafeConfirmation(t *testing.T) {
	for _, size := range [][2]int{{160, 45}, {80, 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			host := &integrationCodeToolsHost{Workspace: app.ws, tool: insight.CodeTool{ID: "fixture", Package: "fixture", Version: "v1", Dir: "C:/managed/fixture", Size: 120, Source: "fixture registry", FileEntries: []insight.CodeToolFile{{Path: "files/server", Size: 120, Kind: "file"}}}}
			app.ws = host
			app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			app.openApplicationSettings()
			body := integrationCodeToolsSettings(t, app)
			if host.reads != 0 {
				t.Fatal("opening settings did blocking I/O")
			}
			runAppCommand(t, app, app.settings.drainSurfaceCommands())
			body.FocusForm()
			for _, r := range "fixture" {
				app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			paint := ansi.Strip(app.View().RenderContent())
			if !strings.Contains(paint, "Language Tools") || !strings.Contains(paint, "fixture v1") || !strings.Contains(paint, "Crude") {
				t.Fatalf("mounted inventory unavailable:\n%s", paint)
			}
			win := app.overlayHost.Window(ui.OverlayWorkspaceSettings)
			frame := win.Content.(*ui.WindowFrameWidget)
			r, mounted := body.LanguageToolsTableBounds(frame.Host())
			if !mounted || r.H < 2 {
				t.Fatal("tool row is not mounted")
			}
			x, y := win.Position()
			_, cmd := app.Update(tea.MouseClickMsg{X: x + r.X + 1, Y: y + r.Y + 1, Button: tea.MouseRight})
			runAppCommand(t, app, cmd)
			if app.LastContextMenu == nil || !strings.Contains(ansi.Strip(app.View().RenderContent()), "Review removal") {
				t.Fatal("right click did not offer the exact installation review")
			}
			menu := app.LastContextMenu
			for range menu.FlatItems {
				i, j, ok := menu.FlatItemAt(menu.Cursor)
				if ok && menu.Sections[i].Items[j].Label == "Review removal…" {
					break
				}
				_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
				runAppCommand(t, app, cmd)
			}
			_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			runAppCommand(t, app, cmd)
			if host.removes != 0 || host.previews != 1 || len(host.targets) != 1 || host.targets[0] != host.tool.ID {
				t.Fatalf("menu should only preview %q; previews=%d removals=%d targets=%v", host.tool.ID, host.previews, host.removes, host.targets)
			}
			runAppCommand(t, app, body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.remove"}).Cmd)
			if app.settings.prompt == nil {
				t.Fatal("native confirmation not mounted")
			}
			_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			runAppCommand(t, app, cmd)
			if host.removes != 0 {
				t.Fatal("safe default removed tools")
			}
			runAppCommand(t, app, body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.remove"}).Cmd)
			runAppCommand(t, app, app.activateSettingsPrompt(0))
			if host.removes != 1 {
				t.Fatal("explicit native removal not routed")
			}
			late := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.refresh"}).Cmd()
			app.overlayHost.Close(ui.OverlayWorkspaceSettings)
			app.openApplicationSettings()
			replacement := integrationCodeToolsSettings(t, app)
			runAppCommand(t, app, func() tea.Msg { return late })
			if replacement.Model() == body.Model() {
				t.Fatal("reopened Settings reused old owner")
			}
		})
	}
}
