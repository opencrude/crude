package settingspages

import (
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

func TestSettingsFooterSpacingAcrossPlacements(t *testing.T) {
	for _, placement := range []string{"tab", "pane window", "settings window", "bottom panel"} {
		for _, size := range []ui.Size{{W: 132, H: 36}, {W: 80, H: 14}, {W: 42, H: 19}, {W: 38, H: 15}} {
			t.Run(fmt.Sprintf("%s/%dx%d", placement, size.W, size.H), func(t *testing.T) {
				th := theme.DefaultDark()
				model := New(th, setting.App{}, nil)
				model.SelectCategory(catEditor)
				page := NewSurface(th, model)
				var root ui.Component = page
				switch placement {
				case "pane window", "settings window":
					frame := ui.NewWindowFrame("test/settings-frame", ui.FrameWindow, ui.NewTokenSet(th))
					frame.SetContent(page)
					root = frame
					page.SetWindowNavigation(placement == "settings window", size.W > 60)
				case "bottom panel":
					page.SetDockHeaderInset(12)
				}
				host := ui.NewHost(th, root)
				page.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
				host.SetCoarsePointer(size.W <= 60)
				host.Resize(size.W, size.H)
				paint := func() *surface.CellBuffer {
					host.MarkLayout()
					buffer := surface.NewCellBuffer(size.W, size.H)
					host.Paint(buffer)
					return buffer
				}
				screenRect := func(component ui.Component) ui.Rect {
					r, ok := host.ScreenRect(component.ID())
					if !ok || r.Empty() {
						t.Fatalf("%s is not visible", component.ID())
					}
					return r
				}
				buffer := paint()
				bounds := screenRect(page)
				form := screenRect(page.form)
				pageEnd := bounds.Y + bounds.H
				if form.Y+form.H != pageEnd-1 || page.footer().bar != nil {
					t.Fatalf("page without buttons needs one bottom row: page=%+v form=%+v", bounds, form)
				}
				assertSettingsBlankRow(t, buffer, bounds, pageEnd-1)
				if placement == "settings window" {
					assertSettingsBlankRow(t, buffer, bounds, bounds.Y+1)
				}

				model.SelectCategory(catAccounts)
				if err := model.beginAccountEdit(true, "openai"); err != nil {
					t.Fatal(err)
				}
				page.refreshForm()
				for _, notice := range []string{"", "Account could not be saved."} {
					model.accountError = notice
					buffer = paint()
					form = screenRect(page.form)
					buttons := screenRect(page.accountEditorBar)
					buttonEnd := pageEnd - 1
					if placement == "settings window" || bounds.W <= 60 && bounds.H <= shortPageRows {
						buttonEnd = pageEnd
					}
					if buttons.Y+buttons.H != buttonEnd {
						t.Fatalf("actions left the bottom of the page: page=%+v buttons=%+v", bounds, buttons)
					}
					gapY := buttons.Y - 1
					end := form.Y + form.H
					if notice != "" {
						if y := bufferRow(buffer, notice); y != end {
							t.Fatalf("notice must follow the form: row=%d form=%+v", y, form)
						}
						end++
					}
					if end != gapY {
						t.Fatalf("want exactly one row before the action bar: content ends at %d, buttons start at %d", end, buttons.Y)
					}
					assertSettingsBlankRow(t, buffer, bounds, gapY)
					if y := bufferRow(buffer, "Cancel"); y < buttons.Y || y >= buttons.Y+buttons.H {
						t.Fatalf("Cancel did not paint in the footer:\n%s", bufferPlain(buffer))
					}
				}
				y := bufferRow(buffer, "Cancel")
				x := bufferIndexOnRow(buffer, y, "Cancel")
				// Touch can reach a nearby button through the host's shared slop.
				if size.W > 60 {
					gapY := screenRect(page.accountEditorBar).Y - 1
					host.Handle(tea.MouseClickMsg{X: x, Y: gapY, Button: tea.MouseLeft})
					if edit := model.accountEditor; edit == nil || edit.connecting {
						t.Fatal("footer gap ran an action")
					}
				}
				host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
				if model.accountEditor != nil {
					t.Fatal("painted Cancel did not return to the account list")
				}
				model.SelectCategory(catEditor)
				page.refreshForm()
				buffer = paint()
				form = screenRect(page.form)
				if form.Y+form.H != pageEnd-1 {
					t.Fatal("the previous editor left its footer gap behind")
				}
				assertSettingsBlankRow(t, buffer, bounds, pageEnd-1)
			})
		}
	}
}

func TestSettingsCollectionFooterSpacing(t *testing.T) {
	const notice = "Check your settings."
	for _, size := range []ui.Size{{W: 132, H: 36}, {W: 80, H: 14}, {W: 42, H: 19}} {
		for _, name := range []string{"accounts", "agents", "language tools", "skills", "MCP", "sources", "paired devices"} {
			t.Run(fmt.Sprintf("%dx%d/%s", size.W, size.H, name), func(t *testing.T) {
				th := theme.DefaultDark()
				model := New(th, accountSettingsFixture(), nil)
				page := NewSurface(th, model)
				var viewport ui.Component
				var firstAction func() *ui.ActionBar
				var statusRows func() int
				switch name {
				case "accounts":
					model.SelectCategory(catAccounts)
					model.accountError = notice
					viewport, firstAction = page.accounts, func() *ui.ActionBar { return page.accountAdd }
					statusRows = func() int { return 1 }
				case "agents":
					model.SelectCategory(catAgents)
					page.agents.notice = notice
					viewport, firstAction = page.agents.table, func() *ui.ActionBar { return page.agents.bar }
					statusRows = func() int { return 1 }
				case "language tools":
					model.SelectCategory(catLanguageServers)
					viewport, firstAction = page.lsp.table, func() *ui.ActionBar { return page.lsp.bar }
					statusRows = func() int { return 0 }
				case "skills", "MCP", "sources":
					model.SelectCategory(map[string]int{"skills": catSkills, "MCP": catMCP, "sources": catSources}[name])
					page.refreshForm()
					catalog := page.capCatalog
					catalog.switchKind(map[string]captypes.Kind{"skills": captypes.KindSkill, "MCP": captypes.KindMCP, "sources": kindSource}[name])
					capabilityAction(catalog, "show-browse")
					viewport, firstAction = catalog.store, func() *ui.ActionBar { return catalog.bar }
					statusRows = func() int { return 0 }
					if name == "sources" {
						// Its table ends at the last row. The text about the
						// selected row is below it.
						viewport = catalog.table
						statusRows = func() int {
							return max(0, catalog.bar.Bounds().Y-footerGap-catalog.table.Bounds().Y-catalog.table.Bounds().H)
						}
					}
				case "paired devices":
					_, page, _ = remoteSettingsFixture(t)
					page.switchRemoteTab("devices", false)
					viewport, firstAction = page.remote.table, func() *ui.ActionBar { return page.remote.actions }
					statusRows = func() int { return page.remote.preview.H }
				}
				page.refreshForm()
				host := ui.NewHost(th, page)
				host.Resize(size.W, size.H)
				host.SetCoarsePointer(size.W <= 60)
				buffer := surface.NewCellBuffer(size.W, size.H)
				host.Paint(buffer)
				visible, vok := host.ScreenRect(viewport.ID())
				buttons, bok := host.ScreenRect(firstAction().ID())
				if !vok || !bok || visible.Empty() || buttons.Empty() || visible.Y+visible.H+statusRows() != buttons.Y-1 {
					t.Fatalf("want one gap row between the collection and actions: list=%+v buttons=%+v\n%s", visible, buttons, bufferPlain(buffer))
				}
				assertSettingsBlankRow(t, buffer, page.Bounds(), buttons.Y-1)
				if name == "accounts" || name == "agents" {
					if y := bufferRow(buffer, notice); y != buttons.Y-2 {
						t.Fatalf("notice at row %d, want %d:\n%s", y, buttons.Y-2, bufferPlain(buffer))
					}
				}
			})
		}
	}
}

func TestSettingsCapabilityOperationsAndDecisionsUseOneFooterGap(t *testing.T) {
	_, page, host := capabilityFixture(t, captypes.KindMCP)
	catalog := page.capCatalog
	capabilityAction(catalog, "inspect")
	capabilityAction(catalog, "edit")
	for _, size := range []ui.Size{{W: 132, H: 36}, {W: 80, H: 14}, {W: 42, H: 19}} {
		host.Resize(size.W, size.H)
		buffer := surface.NewCellBuffer(size.W, size.H)
		host.Paint(buffer)
		form, _ := host.ScreenRect(catalog.form.ID())
		save, test := bufferRow(buffer, "Save"), bufferRow(buffer, "Test")
		if form.Empty() || save != form.Y+form.H+1 || test != save {
			t.Fatalf("%+v: the commands must follow one gap: form=%+v\n%s", size, form, bufferPlain(buffer))
		}
		assertSettingsBlankRow(t, buffer, page.Bounds(), save-1)
	}
}

func assertSettingsBlankRow(t *testing.T, buffer *surface.CellBuffer, bounds ui.Rect, y int) {
	t.Helper()
	for x := bounds.X; x < bounds.X+bounds.W; x++ {
		if c := buffer.Get(x, y); c.Char != 0 && c.Char != ' ' {
			t.Fatalf("row %d is not blank:\n%s", y, bufferPlain(buffer))
		}
	}
}
