package settingspages

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestWorkspaceSettingsPaintGeneralOnFirstFrame(t *testing.T) {
	th := theme.DefaultDark()
	app := setting.App{
		Agents: setting.Agents{Categories: map[string]setting.Category{"default": {AccountID: "work", Model: "selected-model"}}}}
	model := NewScoped(th, app, nil, setting.ScopeWorkspace, app, setting.WorkspaceOverrides{})
	if model.SelectedCategory() != catUI {
		t.Fatalf("workspace did not initially select General %d", model.SelectedCategory())
	}
	s := NewSurface(th, model)
	host := ui.NewHost(th, s)
	host.Resize(104, 28)
	host.Layout()
	buf := surface.NewCellBuffer(104, 28)
	host.Paint(buf)
	painted := bufferPlain(buf)
	if strings.Contains(painted, "General") || !strings.Contains(painted, "Application only") {
		t.Fatalf("first workspace settings frame omitted General fields:\n%s", painted)
	}
}

func TestWorkspaceScopeSaveEmitsOverridesWithoutAPIKeys(t *testing.T) {
	th := theme.DefaultDark()
	app := setting.App{
		Theme:  setting.Theme{Preset: "dark"},
		Editor: setting.Editor{TabSize: 4},

		Agents: setting.Agents{Categories: map[string]setting.Category{"default": {Model: "app-model"}}},
	}
	working := app
	working.Editor.TabSize = 8
	working.Agents = setting.Agents{Categories: map[string]setting.Category{"default": {Model: "ws-model"}}}
	model := NewScoped(th, working, nil, setting.ScopeWorkspace, app, setting.WorkspaceOverridesFromDiff(app, working))
	got := model.Overrides()
	if !strings.Contains(string(got.Editor), `"tab_size":8`) {
		t.Fatalf("editor override missing: %s", got.Editor)
	}
	if !strings.Contains(string(got.Agents), "ws-model") {
		t.Fatalf("workspace Main Agent model overlay missing: %s", got.Agents)
	}
	if encoded, _ := json.Marshal(got); strings.Contains(strings.ToLower(string(encoded)), "api_key") {
		t.Fatalf("workspace overrides carry account secrets: %s", encoded)
	}
}

// A Workspace page offers "Use Application settings" at the right of its
// title only when the workspace changes something on it. Application pages
// offer "Restore defaults". The link asks for the exact page and scope.
func TestPageResetLinkMatchesScopeAndOverrides(t *testing.T) {
	th := theme.DefaultDark()
	overridden := setting.App{Editor: setting.Editor{TabSize: 2}}
	for _, tc := range []struct {
		name      string
		scope     setting.Scope
		overrides setting.WorkspaceOverrides
		label     string
	}{
		{"application", setting.ScopeApplication, setting.WorkspaceOverrides{}, "Restore defaults"},
		{"workspace", setting.ScopeWorkspace, setting.WorkspaceOverridesFromDiff(setting.App{}, overridden), "Use Application settings"},
		{"workspace without changes", setting.ScopeWorkspace, setting.WorkspaceOverrides{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			working := setting.MergeAppWorkspace(setting.App{}, tc.overrides)
			model := NewScoped(th, working, nil, tc.scope, setting.App{}, tc.overrides)
			model.SelectCategory(catEditor)
			root := NewSurface(th, model)
			host := ui.NewHost(th, root)
			root.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
			host.Resize(120, 24)
			host.Layout()
			buf := surface.NewCellBuffer(120, 24)
			host.Paint(buf)
			titleY := root.descriptionRow()
			if tc.label == "" {
				if bufferContains(buf, "Use Application settings") || bufferContains(buf, "Restore defaults") {
					t.Fatalf("a page without workspace changes offers a reset:\n%s", bufferPlain(buf))
				}
				return
			}
			x := bufferIndexOnRow(buf, titleY, tc.label)
			if x < 0 || x+len(tc.label) != root.contentRect.X+root.contentRect.W {
				t.Fatalf("%q is not at the right of the title row:\n%s", tc.label, bufferPlain(buf))
			}
			result := host.Handle(tea.MouseClickMsg{X: x + 1, Y: titleY, Button: tea.MouseLeft})
			if result.Cmd == nil {
				t.Fatal("the reset link did not ask for the reset")
			}
			request, ok := result.Cmd().(ResetSectionMsg)
			if !ok || request.Target != model || request.Scope != tc.scope || request.Category != catEditor || len(request.Edits) == 0 {
				t.Fatalf("the reset asked for the wrong page or scope: %+v", request)
			}
		})
	}
}

// A page in a pane window has the same anatomy as in a tab: title, reset
// link and form, with no Save or Close of its own.
func TestSettingsPageInPaneWindowHasNoFooterActions(t *testing.T) {
	th := theme.DefaultDark()
	model := New(th, setting.App{}, nil)
	surfaceRoot := NewSurface(th, model)
	frame := ui.NewWindowFrameWidget(th, "settings-frame", ui.FrameWindow, "General", surfaceRoot, nil, true, 104, 28)
	surfaceRoot.SetFocusHandler(frame.Focus)
	host := frame.Host()
	host.Resize(104, 28)
	host.Layout()
	buf := surface.NewCellBuffer(104, 28)
	host.Paint(buf)
	if !bufferContains(buf, "Restore defaults") || bufferContains(buf, "Save") || bufferContains(buf, "[ Close ]") {
		t.Fatalf("framed settings page has the wrong actions:\n%s", bufferPlain(buf))
	}
}

// The scope is chosen in the Settings sidebar. A Workspace page names its
// workspace beside the title; an Application page needs no label.
func TestWorkspacePagesNameTheirWorkspace(t *testing.T) {
	th := theme.DefaultDark()
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		model := NewScoped(th, setting.App{}, nil, scope, setting.App{}, setting.WorkspaceOverrides{})
		root := NewPage(th, model, "settings/1", "crude")
		host := ui.NewHost(th, root)
		host.Resize(90, 24)
		host.Layout()
		buf := surface.NewCellBuffer(90, 24)
		host.Paint(buf)
		labelY := bufferRow(buf, "Workspace: crude")
		if (labelY == root.topPad()) != (scope == setting.ScopeWorkspace) || bufferContains(buf, "General") {
			t.Fatalf("scope %s labels the page wrongly:\n%s", scope, bufferPlain(buf))
		}
	}
}

func bufferRow(buf *surface.CellBuffer, want string) int {
	runes := []rune(want)
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x <= buf.Width()-len(runes); x++ {
			matched := true
			for i, r := range runes {
				if buf.Get(x+i, y).Char != r {
					matched = false
					break
				}
			}
			if matched {
				return y
			}
		}
	}
	return -1
}

func bufferIndex(buf *surface.CellBuffer, want string) int {
	for y := 0; y < buf.Height(); y++ {
		if x := bufferIndexOnRow(buf, y, want); x >= 0 {
			return x
		}
	}
	return -1
}

func bufferIndexOnRow(buf *surface.CellBuffer, y int, want string) int {
	runes := []rune(want)
	if y < 0 || y >= buf.Height() {
		return -1
	}
	for x := 0; x <= buf.Width()-len(runes); x++ {
		matched := true
		for i, r := range runes {
			if buf.Get(x+i, y).Char != r {
				matched = false
				break
			}
		}
		if matched {
			return x
		}
	}
	return -1
}

func TestSettingsScrollbarsAppearOnlyOnOverflow(t *testing.T) {
	th := theme.DefaultDark()
	model := New(th, setting.App{}, nil)
	model.SelectCategory(catLSP)
	surfaceRoot := NewSurface(th, model)
	surfaceRoot.refreshForm()
	host := ui.NewHost(th, surfaceRoot)
	host.Resize(90, 12)
	host.Layout()
	if !surfaceRoot.formScroll.Needed() {
		t.Fatal("LSP form should overflow a 12-row panel and show a scrollbar")
	}
	bar := surfaceRoot.formScroll.Bounds()
	form := surfaceRoot.form.Bounds()
	if bar.W != ui.ScrollbarWidth || form.X+form.W != bar.X-ui.ScrollbarWidth {
		t.Fatalf("settings scrollbar has no leading empty column: form=%+v bar=%+v", form, bar)
	}

	model.SelectCategory(catHistory)
	surfaceRoot.refreshForm()
	host.Resize(90, 200)
	host.Layout()
	if surfaceRoot.formScroll.Needed() {
		t.Fatal("Local History form should fit a 200-row panel without a scrollbar")
	}
}

func TestSettingsFormScrollStaysInsidePage(t *testing.T) {
	th := theme.DefaultDark()
	model := New(th, setting.App{}, nil)
	model.SelectCategory(catLSP)
	surfaceRoot := NewSurface(th, model)
	surfaceRoot.refreshForm()
	host := ui.NewHost(th, surfaceRoot)
	const w, h = 90, 24
	host.Resize(w, h)
	host.Layout()
	if !surfaceRoot.formScroll.Needed() {
		t.Fatal("test needs an overflowing form")
	}
	paint := func() *surface.CellBuffer {
		buf := surface.NewCellBuffer(w, h)
		host.Paint(buf)
		return buf
	}
	form := surfaceRoot.form
	assertBelowClear := func(t *testing.T, buf *surface.CellBuffer) {
		t.Helper()
		bottom := form.Bounds().Y + form.Bounds().H
		if bottom != h-bottomPad {
			t.Fatalf("form did not reclaim the old hint row: bottom %d, want %d", bottom, h-bottomPad)
		}
		for y := bottom; y < h; y++ {
			if bufferIndexOnRow(buf, y, "Start this server") >= 0 || bufferIndexOnRow(buf, y, "gopls") >= 0 {
				t.Fatalf("form content leaked below the form on row %d:\n%s", y, bufferPlain(buf))
			}
		}
	}
	assertBelowClear(t, paint())
	form.Scroll().ScrollTo(form.Scroll().MaxOffset())
	form.Layout(ui.LayoutContext{}, form.Bounds())
	assertBelowClear(t, paint())
	form.Scroll().ScrollTo(1)
	form.Layout(ui.LayoutContext{}, form.Bounds())
	assertBelowClear(t, paint())
}

// The page and its scrollbar gutter use the main content background, the
// same as editor and chat tabs, never the popup fill.
func TestSettingsPageAndGutterUseTheContentBackground(t *testing.T) {
	th := theme.DefaultDark()
	popupBG := ui.NewTokenSet(th).Color(ui.ColorPopupBg)
	shellBG := ui.NewTokenSet(th).Color(ui.ColorBg)
	if popupBG.Equal(shellBG) {
		t.Fatal("harness: dark theme popup bg must differ from shell bg")
	}
	model := New(th, setting.App{}, nil)
	model.SelectCategory(catLSP)
	surfaceRoot := NewSurface(th, model)
	surfaceRoot.refreshForm()
	host := ui.NewHost(th, surfaceRoot)
	const w, h = 90, 24
	host.Resize(w, h)
	host.Layout()
	if !surfaceRoot.formScroll.Needed() {
		t.Fatal("LSP form should overflow to mount the form scrollbar")
	}
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if bg := buf.Get(x, y).BG; bg.Equal(popupBG) {
				t.Fatalf("cell (%d,%d) uses the popup fill:\n%s", x, y, bufferPlain(buf))
			}
		}
	}
	if bar := surfaceRoot.formScroll.Bounds(); bar.W < ui.ScrollbarWidth || bar.Empty() {
		t.Fatalf("form scrollbar not laid out: %+v", bar)
	}
}
