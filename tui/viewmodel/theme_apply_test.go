package viewmodel

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"crude/tui/filetree"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/shelltree"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/setting"
	"crude/workspace/subpane"
)

func TestApplyThemePreset_UpdatesAllRegisteredConsumers(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.renderCtx = wm.NewRenderContext(app.Theme)

	proj := app.subPaneProjections.Get("pane-1", subpane.PaneAgent)
	if proj == nil || proj.renderer == nil {
		t.Fatal("expected subpane projection with renderer")
	}
	oldRendererTheme := proj.renderer.Theme()

	app.openWorkspaceSettings()
	fw := app.activeSettingsPage()
	if fw == nil {
		t.Fatal("settings window not open")
	}
	frame := settingsHostForTest(app, fw)
	if frame == nil {
		t.Fatalf("settings content type=%T", fw)
	}
	oldOverlayTheme := frame.Theme()
	if theme.PresetName(oldOverlayTheme) != "dark" {
		t.Fatalf("overlay started on %q", theme.PresetName(oldOverlayTheme))
	}

	app.ApplyThemePreset("midnight")

	if theme.PresetName(app.Theme) != "midnight" {
		t.Fatalf("app.Theme=%q", theme.PresetName(app.Theme))
	}
	if theme.PresetName(app.renderCtx.Theme) != "midnight" {
		t.Fatalf("renderCtx.Theme=%q — gap (a) regress", theme.PresetName(app.renderCtx.Theme))
	}
	if theme.PresetName(app.subPaneProjections.Theme()) != "midnight" {
		t.Fatalf("subPane registry theme=%q — gap (b) regress", theme.PresetName(app.subPaneProjections.Theme()))
	}
	if theme.PresetName(proj.renderer.Theme()) != "midnight" {
		t.Fatalf("existing renderer theme=%q (was %q) — gap (b) regress",
			theme.PresetName(proj.renderer.Theme()), theme.PresetName(oldRendererTheme))
	}
	if theme.PresetName(frame.Theme()) != "midnight" {
		t.Fatalf("open overlay host theme=%q (was %q) — gap (c) regress",
			theme.PresetName(frame.Theme()), theme.PresetName(oldOverlayTheme))
	}

	snapshots := app.themeConsumerSnapshots()
	for _, id := range requiredThemeConsumerIDs {
		got := snapshots[id]
		if got == nil {
			t.Errorf("required consumer %q missing from snapshot", id)
			continue
		}
		if theme.PresetName(got) != "midnight" {
			t.Errorf("consumer %q still holds %q", id, theme.PresetName(got))
		}
	}

	// Every non-nil Host on App must hold the new theme (direct field access;
	// reflection cannot Interface unexported fields).
	for _, h := range appHostHolders(app) {
		if h.host == nil {
			continue
		}
		if theme.PresetName(h.host.Theme()) != "midnight" {
			t.Errorf("host %s still holds %q", h.name, theme.PresetName(h.host.Theme()))
		}
	}

	// Anti-regression: App struct *ui.Host field names must match appHostHolders.
	// If someone adds a new *ui.Host field and forgets to wire it into
	// themeConsumers()/appHostHolders, this fails.
	structHosts := hostFieldNames(app)
	holderNames := map[string]bool{}
	for _, h := range appHostHolders(app) {
		holderNames[h.name] = true
	}
	for _, name := range structHosts {
		if !holderNames[name] {
			t.Errorf("App.%s is a *ui.Host field but is missing from appHostHolders/themeConsumers — wire it so theme switches cannot leave it stale", name)
		}
	}
	for name := range holderNames {
		found := slices.Contains(structHosts, name)
		if !found {
			t.Errorf("appHostHolders lists %q but App has no such *ui.Host field — update the helper", name)
		}
	}
}

func TestApplyThemePreset_ConfigHotReloadPath(t *testing.T) {
	app := newFullTestApp(t)
	app.renderCtx = wm.NewRenderContext(app.Theme)
	app.applyThemePreset("warm")
	if theme.PresetName(app.Theme) != "warm" {
		t.Fatalf("hot-reload path left theme=%q", theme.PresetName(app.Theme))
	}
	if theme.PresetName(app.renderCtx.Theme) != "warm" {
		t.Fatalf("hot-reload did not update renderCtx: %q", theme.PresetName(app.renderCtx.Theme))
	}
}

func TestTreeSettingsReachMountedRenderer(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 160, 40)
	app.Tree.Visible = true
	root := app.Tree.Model.Root
	app.Tree.Model.NodeByPath(filepath.Join(root.Path, "main.go")).GitStatus = filetree.GitModified
	app.Tree.Model.SetDiagnostics(filepath.Join(root.Path, "main.go"), 9, 0, 0)
	assertTree := func(icons, git, problems, hidden bool) {
		t.Helper()
		_ = app.View()
		tree := app.rootHost.Theme().Tree.Config
		if tree.ShowIcons != icons || app.Tree.Model.ShowHidden() != hidden {
			t.Fatalf("file icons=%t and hidden files=%t; want %t and %t", tree.ShowIcons, app.Tree.Model.ShowHidden(), icons, hidden)
		}
		bounds, ok := app.rootHost.ScreenRect(shelltree.ScreenID)
		if !ok {
			t.Fatal("file tree search row is not mounted")
		}
		bounds.H = 1
		text := paneJourneyText(app, bounds)
		if strings.Contains(text, " M") || strings.Contains(text, "9E") || strings.Contains(text, "9\uf00d") {
			t.Fatalf("decorations moved into search: %q", text)
		}
		rows, ok := app.rootHost.ScreenRect(shelltree.TreeID)
		if !ok {
			t.Fatal("tree rows not mounted")
		}
		text = paneJourneyText(app, rows)
		if tree.ShowGitStatus != git || tree.ShowDiagnostics != problems || strings.Contains(text, " M") != git || (strings.Contains(text, "9E") || strings.Contains(text, "9\uf00d")) != problems {
			t.Fatalf("file rows %q do not match Git status=%t and Problems=%t", text, git, problems)
		}
	}
	assertTree(true, true, true, true)

	defaults := ws.AppDefaults()
	if err := ws.SaveWorkspaceSettings(setting.WorkspaceOverrides{UI: []byte(`{
		"show_icons": false, "show_git_status": false, "show_diagnostics": false,
		"show_hidden_files": false, "use_nerd_font": false
	}`)}); err != nil {
		t.Fatal(err)
	}
	app.ApplyThemePreset("midnight")
	_ = app.applyTreeHiddenSetting()
	assertTree(false, false, false, false)
	if font := app.Theme.Tree.Config.UseNerdFont; font == nil || *font {
		t.Fatal("explicit Nerd Font Off did not reach the shell")
	}

	defaults.UI.SidebarWidth++
	ws.SetAppDefaults(defaults)
	app.ApplyThemePreset("warm")
	assertTree(false, false, false, false)

	if err := ws.SaveWorkspaceSettings(setting.WorkspaceOverrides{}); err != nil {
		t.Fatal(err)
	}
	app.ApplyThemePreset("dark")
	_ = app.applyTreeHiddenSetting()
	assertTree(true, true, true, true)
	if app.Theme.Tree.Config.UseNerdFont != nil {
		t.Fatal("reset stored a font choice instead of using terminal detection")
	}
}

func TestApplyThemePreset_PreservesExplicitNerdFontPreference(t *testing.T) {
	app := newFullTestApp(t)
	settings := app.ws.AppDefaults()
	settings.UI.UseNerdFont = new(true)
	wsOf(app).SetAppDefaults(settings)

	app.ApplyThemePreset("midnight")

	if app.Theme.Tree.Config.UseNerdFont == nil || !*app.Theme.Tree.Config.UseNerdFont {
		t.Fatal("explicit Nerd Font preference was lost while rebuilding the theme")
	}
	if got := app.rootHost.Theme().Tree.Config.UseNerdFont; got == nil || !*got {
		t.Fatal("root host did not receive the explicit Nerd Font preference")
	}

	_ = app.View()
	for _, button := range []struct{ id, icon string }{
		{activitybar.ViewAgents.ID(), activitybar.ViewAgents.Icon(app.rootHost.Tokens())},
		{"settings", activitybar.SettingsIcon(true)},
	} {
		bounds, ok := app.rootHost.ScreenRect(ui.NewID(activitybar.ScreenID, button.id))
		if !ok {
			t.Fatalf("rail button %s is not mounted", button.id)
		}
		if got := paneJourneyText(app, bounds); !strings.Contains(got, button.icon) {
			t.Fatalf("rail button %s did not paint its Nerd Font icon: %q", button.id, got)
		}
	}
}

type namedHost struct {
	name string
	host *ui.Host
}

// appHostHolders enumerates every App-owned *ui.Host that must receive themes.
// The root host owns the whole shell tree (Host.SetTheme propagates to every
// mounted screen via applyTokenSet); per-session deckHosts live on
// sessionProjections and are covered by the sessionProjections consumer.
// Keep in sync with App struct fields of type *ui.Host (enforced by test).
func appHostHolders(app *App) []namedHost {
	return []namedHost{
		{"rootHost", app.rootHost},
		// Borrowed routing alias; ApplyThemePreset clears it before updating
		// the owning root/window Host, never writes a second copy of theme state.
		{"wheelHost", app.wheelHost},
	}
}

func hostFieldNames(app *App) []string {
	var names []string
	v := reflect.ValueOf(app).Elem()
	ty := v.Type()
	hostType := reflect.TypeFor[*ui.Host]()
	for i := 0; i < v.NumField(); i++ {
		if ty.Field(i).Type == hostType {
			names = append(names, ty.Field(i).Name)
		}
	}
	return names
}

// requiredThemeConsumerIDs is the enumerable contract for theme propagation.
// Adding a new persistent theme-holding surface requires registering it in
// themeConsumers() AND listing it here (or covering it via openOverlays /
// Host-field reflection in the anti-regression test).
var requiredThemeConsumerIDs = []themeConsumerID{
	themeConsumerAppTheme,
	themeConsumerRenderCtx,
	themeConsumerRootHost,
	themeConsumerSessionProjections,
	themeConsumerSubPaneProjections,
	themeConsumerInputModel,
	themeConsumerEditorTokens,
	themeConsumerComparisons,
	themeConsumerOpenOverlays,
	themeConsumerPictures,
}

// themeConsumerSnapshots returns the theme each registered consumer currently
// holds. Used by the anti-regression test after ApplyThemePreset.
func (m *App) themeConsumerSnapshots() map[themeConsumerID]*theme.Theme {
	out := make(map[themeConsumerID]*theme.Theme, len(m.themeConsumers()))
	for _, c := range m.themeConsumers() {
		if c.read != nil {
			out[c.id] = c.read()
		}
	}
	return out
}
