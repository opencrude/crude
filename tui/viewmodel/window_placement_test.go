package viewmodel

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/tui/wm"
)

// One file decides where a menu, a prompt or a dialog opens. The files below
// place other things: a card at a place in the text, a tooltip, a notice, the
// Find strip, the drawer of a phone, or a window that a person moved.
var ownPlacement = []string{
	"agent_header.go", "command_palette.go", "connection_health.go", "context_menu_feature.go", "control_product.go",
	"diagnostic_details.go", "drawer.go", "editor_changes.go", "editor_popover.go", "errand_usage.go", "find_replace.go",
	"floating_panes.go", "git_lfs.go", "keyboard.go", "lsp_completion.go", "lsp_picker_geometry.go",
	"lsp_signature_automatic.go", "mouse.go", "plan_hover.go", "settings_field_help.go", "snackbar_feature.go",
	"tooltip.go", "touch_pick.go", "tree_operations.go", "view.go", "window_placement.go", "workspace_navigation.go",
}

func TestOneFilePlacesWindows(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	place := regexp.MustCompile(`\.SetPosition\(|CenterOnScreen\(`)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || slices.Contains(ownPlacement, name) {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if place.Match(data) {
			t.Errorf("%s chooses the place of a window. Use placeWindow, openMenuFor or openFormWindow", name)
		}
	}
}

// A window opens at the control that asked for it, and what it starts opens
// there too.
func TestWindowsOpenAtTheControlThatAskedForThem(t *testing.T) {
	app := frameApp(t, true)
	size := func(w, h int) *wm.FloatingWindow { return wm.NewFloatingWindow("probe", "", nil, w, h) }
	place := func(w, h int) (int, int) {
		fw := size(w, h)
		app.placeWindow(fw)
		return fw.Position()
	}
	encoding := app.headerActionRect("editor-encoding")
	if encoding.Empty() {
		t.Fatal("the header has no encoding")
	}
	app.noteOrigin(tea.MouseClickMsg{X: encoding.X + 1, Y: encoding.Y, Button: tea.MouseLeft})
	if x, y := place(30, 8); y != encoding.Y+1 || x > encoding.X || x+30 < encoding.X+encoding.W {
		t.Errorf("a prompt of %+v stands at %d,%d", encoding, x, y)
	}
	if x, y := place(100, 26); x != (app.width-100)/2 || y < app.shellTopRow() {
		t.Errorf("a large window stands at %d,%d", x, y)
	}

	// Keys in the menu keep the control of the menu.
	app.openMenuFor(ui.Rect{}, &ui.ContextMenuState{Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{{Label: "One"}}}}})
	origin := app.placement.origin
	app.noteOrigin(tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.placement.origin != origin {
		t.Errorf("a key in a menu moved the origin from %+v to %+v", origin, app.placement.origin)
	}
	app.overlayHost.Close(ui.OverlayContextMenu)

	// A right-click points at a place, also inside a large control.
	app.noteOrigin(tea.MouseClickMsg{X: 60, Y: 12, Button: tea.MouseRight})
	if x, y := place(30, 8); x != 60 || y != 13 {
		t.Errorf("the menu of a right-click at 60,12 stands at %d,%d", x, y)
	}

	// A key in a list acts on its row, so the question opens at that row.
	runAppCommand(t, app, app.Tree.Model.RefreshFromDisk())
	for _, view := range []struct {
		id    activitybar.View
		focus ui.ComponentID
	}{{activityFiles, shelltree.TreeID}, {activityAgents, activitylist.ListID}} {
		app.setActivity(view.id, true)
		app.paintShellFrame()
		if !app.rootHost.Focus(view.focus) {
			t.Fatalf("no focus on %s", view.focus)
		}
		rows, _ := app.rootHost.ScreenRect(view.focus)
		app.noteOrigin(tea.KeyPressMsg{Code: tea.KeyDelete})
		if origin := app.placement.origin; origin.Empty() || origin.X < rows.X || origin.Y < rows.Y || origin.Y >= rows.Y+rows.H {
			t.Errorf("%s: a key acts at %+v, want a row in %+v", view.focus, origin, rows)
		}
	}

	// A shortcut has no control: the window takes the middle.
	app.noteOrigin(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if x, _ := place(30, 8); x != (app.width-30)/2 {
		t.Errorf("the prompt of a shortcut stands at column %d", x)
	}
	if _, ok := app.rootHost.ScreenRect(shellheader.ScreenID); !ok {
		t.Fatal("no header")
	}
}
