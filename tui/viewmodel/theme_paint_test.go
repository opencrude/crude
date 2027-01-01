package viewmodel

import (
	"errors"
	"image/color"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/filetree"
	"crude/tui/rendering"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestSettingsPasteReachesTheFocusedPage(t *testing.T) {
	for _, floating := range []bool{false, true} {
		app := newPaintableThemeApp(t)
		page, _ := app.openSettingsAt(setting.ScopeApplication, "editor", "")
		if floating {
			floatSettingsForTest(app)
		}
		app.View()
		page.FocusField("tab-size")
		_, cmd := app.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		runAppCommand(t, app, cmd)
		_, cmd = app.Update(tea.PasteMsg{Content: "7"})
		runAppCommand(t, app, cmd)
		if page.Model().AppSettings().Editor.TabSize != 7 || page.Model().SaveDue() || app.composer.input.Value() != "" {
			t.Fatalf("paste with floating=%t did not edit only the focused Settings page", floating)
		}
	}
}

// TestApplyThemePreset_PaintedCellsLeaveOldPalette asserts on actual painted
// cell backgrounds, not theme pointers. A pointer-only check previously
// passed while live screenshots still showed dark voids / half-themed UI.
func TestApplyThemePreset_PaintedCellsLeaveOldPalette(t *testing.T) {
	app := newPaintableThemeApp(t)
	app.openWorkspaceSettings()

	dark := theme.DefaultDark()
	light := theme.DefaultLight()
	darkSig := exclusiveSignatureColors(dark, light)

	app.ApplyThemePreset("dark")
	darkBuf := paintThemeFrame(t, app)
	if n := countBGMatches(darkBuf, darkSig); n == 0 {
		t.Fatal("sanity: dark frame must paint dark-signature backgrounds")
	}

	app.ApplyThemePreset("light")
	lightBuf := paintThemeFrame(t, app)

	leftover := countBGMatches(lightBuf, darkSig)
	if leftover > 0 {
		t.Fatalf("after switch to light, %d cells still carry dark-only signature backgrounds %v — propagation/cache gap",
			leftover, darkSig)
	}
	lightBG := rendering.ThemeColorToCell(light.Colors.Bg)
	if n := countExactBG(lightBuf, lightBG); n == 0 {
		t.Fatalf("light theme bg %v does not appear — root/layer fill missing", lightBG)
	}

	// PROOF the assertion fails when propagation is broken: paint with the
	// old theme still installed on hosts after we only flip app.Theme.
	broken := newPaintableThemeApp(t)
	broken.openWorkspaceSettings()
	broken.ApplyThemePreset("dark")
	_ = paintThemeFrame(t, broken)
	broken.Theme = light // pretend switch without walking consumers / filling caches
	brokenBuf := paintThemeFrameSkippingApply(t, broken)
	if n := countBGMatches(brokenBuf, darkSig); n == 0 {
		t.Fatal("proof harness broken: expected dark signature leftovers when ApplyThemePreset is skipped")
	}
}

func TestAppearanceAutosaveStaysAppliedAfterClose(t *testing.T) {
	app := newPaintableThemeApp(t)
	appearance, _ := app.openSettingsPage("appearance", "")
	model := appearance.Model()
	model.SetValueForTest(model.SelectedCategory(), "preset", "light")
	runAppCommand(t, app, app.settings.drainSurfaceCommands())
	runAppCommand(t, app, appearance.RequestClose().Cmd)
	if theme.PresetName(app.Theme) != "light" || app.settingsOwner(model) != nil {
		t.Fatal("closing a saved Appearance tab reverted the theme or kept the tab")
	}
}

func TestApplyThemePreset_SidebarTreeStillPainted(t *testing.T) {
	app := newPaintableThemeApp(t)
	app.ApplyThemePreset("dark")
	_ = paintThemeFrame(t, app)

	for _, preset := range []string{"light", "high-contrast", "warm", "midnight"} {
		app.ApplyThemePreset(preset)
		buf := paintThemeFrame(t, app)
		// Sidebar is the left Tree.Width+1 columns.
		sideW := app.Tree.Width + 1
		chars := 0
		for y := 2; y < buf.Height()-2; y++ {
			for x := 0; x < sideW && x < buf.Width(); x++ {
				c := buf.Get(x, y)
				if c.Char != 0 && c.Char != ' ' && c.Char != '│' {
					chars++
				}
			}
		}
		if chars < 5 {
			t.Fatalf("preset %q sidebar has only %d content cells — tree blanked", preset, chars)
		}
	}
}

func newPaintableThemeApp(t *testing.T) *App {
	t.Helper()
	th := theme.DefaultDark()
	w, h := 100, 28

	treeModel := filetree.NewFileTreeModel(t.TempDir())
	tree := NewTreeState(treeModel, 24)
	tree.Visible = true

	app := newFullTestApp(t)
	app.width = w
	app.height = h
	app.Theme = th
	app.Tree = tree
	app.tree.screen.SetModel(treeModel)
	app.launcher.screen.SetData(t.TempDir(), nil)
	app.chat.areaHeight = h - 6
	app.paintShellFrame()
	return app
}

func paintThemeFrame(t *testing.T, app *App) *surface.CellBuffer {
	t.Helper()
	_ = app.View() // full pipeline including root theme-bg fill + overlays
	// Re-paint into an inspectable buffer mirroring the same surfaces.
	return capturePaintedShell(t, app)
}

func paintThemeFrameSkippingApply(t *testing.T, app *App) *surface.CellBuffer {
	t.Helper()
	// Intentionally paint chrome using whatever theme each screen still holds,
	// while filling the root from app.Theme (the broken half-theme pattern).
	return capturePaintedShell(t, app)
}

func capturePaintedShell(t *testing.T, app *App) *surface.CellBuffer {
	t.Helper()
	app.renderShellToSurface()
	// Reconstruct the composited frame: theme-bg fill at the bottom, then
	// the shell surface's painted (non-transparent) cells on top, exactly
	// what the compositor produces from the root fill + mainSurf.
	buf := surface.NewCellBuffer(app.width, app.height)
	bg := cell.BlankCell(rendering.ThemeColorToCell(app.Theme.Colors.Bg))
	buf.Fill(bg)
	surface.Blit(buf, 0, 0, app.mainSurf.Buffer(), nil)
	if app.windowManager != nil {
		app.windowManager.Render(app.compositor.Root(), app.renderCtx)
		for _, fw := range app.windowManager.Windows() {
			if fw == nil {
				continue
			}
			// Floating window paints into its own surfaces; sample via Content host.
			if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok && frame.Host() != nil {
				host := frame.Host()
				hw, hh := fw.Size()
				if hw < 1 || hh < 1 {
					continue
				}
				host.Resize(hw, hh)
				host.MarkLayout()
				host.Layout()
				tmp := surface.NewCellBuffer(hw, hh)
				host.Paint(tmp)
				x, y := fw.Position()
				for yy := range hh {
					for xx := range hw {
						c := tmp.Get(xx, yy)
						if c.Transparent {
							continue
						}
						buf.Set(x+xx, y+yy, c)
					}
				}
			}
		}
	}
	return buf
}

func exclusiveSignatureColors(oldTh, newTh *theme.Theme) []cell.Color {
	oldSet := map[cell.Color]bool{}
	newSet := map[cell.Color]bool{}
	for _, c := range []color.Color{oldTh.Colors.Bg, oldTh.Colors.PopupBg, oldTh.Colors.SubPaneBg, oldTh.Colors.Code.Bg} {
		oldSet[rendering.ThemeColorToCell(c)] = true
	}
	for _, c := range []color.Color{newTh.Colors.Bg, newTh.Colors.PopupBg, newTh.Colors.SubPaneBg, newTh.Colors.Code.Bg, newTh.Colors.Fg, newTh.Colors.Selection, newTh.Colors.Hover} {
		newSet[rendering.ThemeColorToCell(c)] = true
	}
	var out []cell.Color
	for c := range oldSet {
		if !newSet[c] {
			out = append(out, c)
		}
	}
	return out
}

func countBGMatches(buf *surface.CellBuffer, colors []cell.Color) int {
	want := map[cell.Color]bool{}
	for _, c := range colors {
		want[c] = true
	}
	n := 0
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Transparent {
				continue
			}
			if want[c.BG] {
				n++
			}
		}
	}
	return n
}

func countExactBG(buf *surface.CellBuffer, bg cell.Color) int {
	n := 0
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if !c.Transparent && c.BG.Equal(bg) {
				n++
			}
		}
	}
	return n
}

func TestThemePreviewDoesNotReplayOrRebuildOnSave(t *testing.T) {
	app := newPaintableThemeApp(t)
	saved := app.ws.AppDefaults()
	wsOf(app).OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		err := setting.ApplyEdits(&saved, edits)
		return saved, err
	}
	body, _ := app.openSettingsAt(setting.ScopeApplication, "appearance", "")
	model := body.Model()
	model.SetValueForTest(model.SelectedCategory(), "preset", "dusk")
	preview := settingsui.ThemePreviewMsg{Target: model, Preset: "dusk", Change: model.ChangeSequence()}
	_, save := app.Update(preview)
	live := app.Theme
	if theme.PresetName(live) != "dusk" {
		t.Fatal("preview missing")
	}
	app.Update(settingsui.ThemePreviewMsg{Target: model, Preset: "light", Change: preview.Change})
	if app.Theme != live {
		t.Error("a delayed preview replaced Dusk")
	}
	runAppCommand(t, app, save)
	if saved.Theme.Preset != "dusk" || app.ws.AppDefaults().Theme.Preset != "dusk" || model.Saving() || model.SaveDue() {
		t.Fatalf("Dusk did not save: %s", model.SaveError())
	}
	app.Update(preview)
	if model.SaveError() != "" {
		t.Fatal(model.SaveError())
	}
	if app.Theme != live {
		t.Error("save invalidated the same palette")
	}
	preview.Change = model.ChangeSequence()
	app.Update(preview)
	if app.Theme != live {
		t.Error("confirming the current theme invalidated the window")
	}
	if countExactBG(paintThemeFrame(t, app), rendering.ThemeColorToCell(live.Colors.Bg)) == 0 {
		t.Fatal("Dusk disappeared from the window")
	}
	runAppCommand(t, app, body.RequestClose().Cmd)
	if app.Theme != live || app.settingsOwner(model) != nil {
		t.Fatal("Dusk did not survive close")
	}
}

func TestFailedThemeSaveRejectsLatePreview(t *testing.T) {
	app := newPaintableThemeApp(t)
	wsOf(app).OnAppPreferencesCommit = func([]setting.Edit) (setting.App, error) {
		return setting.App{}, errors.New("disk full")
	}
	body, _ := app.openSettingsAt(setting.ScopeApplication, "appearance", "")
	model := body.Model()
	model.SetValueForTest(model.SelectedCategory(), "preset", "dusk")
	preview := settingsui.ThemePreviewMsg{Target: model, Preset: "dusk", Change: model.ChangeSequence()}
	_, save := app.Update(preview)
	if theme.PresetName(app.Theme) != "dusk" {
		t.Fatal("Dusk did not apply before the save")
	}
	runAppCommand(t, app, save)
	app.Update(preview)
	if model.SaveError() == "" || theme.PresetName(app.Theme) != "dark" {
		t.Fatal("a failed choice must show the error and keep the stored theme")
	}
}

func TestSettingsPaletteAppliesFontChangesWithoutSwitchingTheme(t *testing.T) {
	app := newPaintableThemeApp(t)
	cfg := app.ws.AppDefaults()
	cfg.Theme.Preset = "dusk"
	cfg.UI.UseNerdFont = new(true)
	wsOf(app).SetAppDefaults(cfg)
	app.applySettingsPalette(app.ws.LoadAppSettings())
	live := app.Theme
	cfg.UI.UseNerdFont = new(true)
	wsOf(app).SetAppDefaults(cfg)
	app.applySettingsPalette(app.ws.LoadAppSettings())
	if app.Theme != live {
		t.Fatal("equivalent font choice invalidated the window")
	}
	cfg.UI.UseNerdFont = new(false)
	wsOf(app).SetAppDefaults(cfg)
	app.applySettingsPalette(app.ws.LoadAppSettings())
	if font := app.Theme.Tree.Config.UseNerdFont; font == nil || *font || app.rootHost.Theme() != app.Theme {
		t.Fatal("the window missed a new font choice under the same preset")
	}
}
