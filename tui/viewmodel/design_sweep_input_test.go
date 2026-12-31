package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// Whatever a mouse can do in a window, the keys can do too, and the other way
// round. These two checks run on every screen that the design sweep opens.

// sweepKeys walks the window on top with Tab. Every row of buttons must get the
// focus, and a question must show buttons at all.
func sweepKeys(t *testing.T, app *App, seen map[string]bool) []sweepFind {
	t.Helper()
	windows := shownWindows(app)
	if len(windows) == 0 {
		return nil
	}
	fw := windows[len(windows)-1]
	content, ok := fw.Content.(interface{ Host() *ui.Host })
	_, pane := paneGroupFromOverlay(ui.OverlayID(fw.ID))
	if !ok || pane || seen[fw.ID] || app.focusedPopup() != fw || app.phoneChrome() {
		return nil
	}
	if app.FilePicker != nil && app.FilePicker.AsyncDirectoryLoading() {
		return nil // its keys wait for the folder
	}
	seen[fw.ID] = true
	host := content.Host()
	var bars []ui.ComponentID
	choices := false
	sweepComponents(host, func(c ui.Component) {
		switch c := c.(type) {
		case *ui.ActionBar:
			if !c.Empty() {
				bars = append(bars, c.ID())
			}
		case *ui.Button, *ui.List, *ui.VirtualList, *ui.Table, *ui.Tree:
			choices = true
		}
	})
	if len(bars) == 0 {
		if !choices && fw.Modal() {
			return []sweepFind{{rule: "a question without a button", text: fw.ID}}
		}
		return nil
	}
	reached := map[ui.ComponentID]bool{host.Focused(): true}
	for range 40 {
		_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		runAppCommand(t, app, command)
		if app.focusedPopup() != fw {
			break
		}
		reached[host.Focused()] = true
	}
	var out []sweepFind
	for _, bar := range bars {
		if !reached[bar] {
			out = append(out, sweepFind{rule: "buttons that Tab does not reach", text: fw.ID + ": " + string(bar)})
		}
	}
	return out
}

type checkedRows interface {
	ui.Component
	HasRowActions() bool
	Marks() *ui.RowMarks
}

// sweepChecks checks one row of each list and clicks another one. The click
// checks that row too, and opens nothing.
func sweepChecks(t *testing.T, app *App, seen map[string]bool) []sweepFind {
	t.Helper()
	if len(shownWindows(app)) > 0 || app.phoneChrome() {
		return nil
	}
	var lists []checkedRows
	sweepComponents(app.rootHost, func(c ui.Component) {
		if list, ok := c.(checkedRows); ok && list.HasRowActions() && !seen[string(list.ID())] {
			lists = append(lists, list)
		}
	})
	var out []sweepFind
	for _, list := range lists {
		r, visible := app.rootHost.ScreenRect(list.ID())
		if !visible || r.W < 20 {
			continue
		}
		rows := sweepRows(list, r.H)
		if len(rows) < 2 {
			continue
		}
		seen[string(list.ID())] = true
		press := func(y int, mod tea.KeyMod) {
			for _, msg := range []tea.Msg{tea.MouseClickMsg{X: r.X + 12, Y: r.Y + y, Button: tea.MouseLeft, Mod: mod}, tea.MouseReleaseMsg{X: r.X + 12, Y: r.Y + y, Button: tea.MouseLeft, Mod: mod}} {
				_, command := app.Update(msg)
				runAppCommand(t, app, command)
				_ = app.View()
			}
		}
		tabs, windows := app.Win.TabCount(), len(shownWindows(app))
		press(rows[0], tea.ModCtrl)
		if list.Marks().Count() != 1 {
			list.Marks().Clear()
			continue // the pointer is over another control of the row
		}
		press(rows[1], 0)
		if list.Marks().Count() != 2 || app.Win.TabCount() != tabs || len(shownWindows(app)) != windows {
			out = append(out, sweepFind{rule: "a click does not check a row while one is checked", text: string(list.ID())})
		}
		list.Marks().Clear()
		app.rootHost.MarkLayout()
		_ = app.View()
	}
	return out
}

// sweepRows are the first screen rows of two rows that can be checked.
func sweepRows(list checkedRows, height int) []int {
	var rows []int
	last := ""
	for y := range height {
		id := ""
		switch list := list.(type) {
		case *ui.List:
			if item, ok := list.ItemAtRow(y); ok && item.Selectable() && !item.Command {
				id = item.ID
			}
		case *ui.Table:
			if row, ok := list.ItemAtRow(y); ok {
				id = row.ID
			}
		case *ui.VirtualList:
			if item, ok := list.ItemAtViewportRow(y); ok && !item.Disabled && !item.Command {
				id = item.ID
			}
		}
		if id != "" && id != last && !strings.HasPrefix(id, "header") {
			rows = append(rows, y)
			last = id
		}
		if len(rows) == 2 {
			break
		}
	}
	return rows
}

func sweepComponents(host *ui.Host, look func(ui.Component)) {
	var visit func(ui.Component)
	visit = func(c ui.Component) {
		if c == nil {
			return
		}
		if r, mounted := host.ScreenRect(c.ID()); mounted && !r.Empty() {
			look(c)
		}
		if parent, ok := c.(ui.Parent); ok {
			for _, child := range parent.Children() {
				visit(child)
			}
		}
	}
	visit(host.Root())
}
