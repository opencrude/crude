package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/ui"
	"crude/types/statuscenter"
)

const languageToolActionsID ui.ComponentID = "settings/language-servers/actions"

func footerText(app *App) string {
	var footer []string
	for _, segment := range app.footerHelpSegments() {
		footer = append(footer, segment.Text)
	}
	return strings.Join(footer, " ")
}

// chooseMenuItem moves the open menu's cursor to label and presses Enter.
func chooseMenuItem(t *testing.T, app *App, label string) {
	t.Helper()
	menu := app.LastContextMenu
	if menu == nil {
		t.Fatal("no menu is open")
	}
	// A menu that a finger opened has no cursor: the first Down selects
	// the first row.
	for range len(menu.FlatItems) + 1 {
		if i, j, ok := menu.FlatItemAt(menu.Cursor); ok && menu.Sections[i].Items[j].Label == label {
			rowJourneyKey(t, app, tea.KeyEnter)
			return
		}
		rowJourneyKey(t, app, tea.KeyDown)
	}
	t.Fatalf("menu has no %q", label)
}

// A right-click action changes the tool at once and says what changed.
func TestLanguageToolMenuActionReportsInTheFooter(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {50, 22}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app, j := newLanguageToolRowsJourney(t, size[0], size[1])
			r, ok := j.rect(languageToolRowsID)
			if !ok {
				t.Fatal("tool rows are not mounted")
			}
			first, _ := j.table.ItemAtRow(1)
			rowJourneyClick(t, app, r.X+5, r.Y+1, tea.MouseRight)
			// The fixture rows are catalog suggestions: Remove turns one off
			// and takes it out of This project.
			chooseMenuItem(t, app, "Remove")
			want := "Removed " + first.Cells[0].Text + "."
			if got := footerText(app); !strings.Contains(got, want) {
				t.Fatalf("footer = %q, want %q", got, want)
			}
			if _, ok := j.body.LanguageToolsTableBounds(j.host); !ok {
				t.Fatal("Remove opened another page")
			}
		})
	}
}

// Language-server health updates rebuild the page. Add server must stay
// open with the typed text until the person adds or cancels it.
func TestAddServerStaysOpenAcrossHealthUpdates(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {50, 22}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app, j := newLanguageToolRowsJourney(t, size[0], size[1])
			bar, ok := j.host.Component(j.body.ControlID(languageToolActionsID)).(*ui.ActionBar)
			barRect, mounted := j.rect(languageToolActionsID)
			if !ok || !mounted {
				t.Fatal("Language Tools actions are not mounted")
			}
			button, shown := bar.ButtonBounds("lsp.add")
			if !shown {
				t.Fatal("Add server is not visible")
			}
			rowJourneyClick(t, app, barRect.X+button.X+1, barRect.Y+button.Y, tea.MouseLeft)
			if !strings.Contains(ansi.Strip(app.View().RenderContent()), "Identifier") {
				t.Fatal("Add server did not open its editor")
			}
			for i := range 3 {
				app.syncSettingsLanguageServers([]statuscenter.LSPServerHealth{{ID: "fixture", InstanceID: fmt.Sprint(i), WorkspaceRoot: app.ws.RootPath(), Connected: i%2 == 0}})
				frame := ansi.Strip(app.View().RenderContent())
				if !strings.Contains(frame, "Identifier") || !strings.Contains(frame, "Add server") {
					t.Fatalf("health update %d closed Add server:\n%s", i, frame)
				}
			}
		})
	}
}

// Selecting all tools and choosing a joint action reports one result.
func TestLanguageToolJointActionReportsInTheFooter(t *testing.T) {
	app, j := newLanguageToolRowsJourney(t, 120, 30)
	r, ok := j.rect(languageToolRowsID)
	if !ok {
		t.Fatal("tool rows are not mounted")
	}
	rows := j.table.Rows()
	j.table.Marks().SelectAll(len(rows), func(i int) string { return rows[i].ID })
	rowJourneyClick(t, app, r.X+5, r.Y+1, tea.MouseRight)
	if menu := app.LastContextMenu; menu == nil || menu.Title != fmt.Sprintf("%d selected", len(rows)) {
		t.Fatalf("right-click on a selection did not open the joint menu: %+v", app.LastContextMenu)
	}
	chooseMenuItem(t, app, "Remove")
	want := "Removed "
	if got := footerText(app); !strings.Contains(got, want) {
		t.Fatalf("footer = %q, want %q", got, want)
	}
}

// Shift+F10 and "Actions for N" open their menu below the control that
// asked, over the Settings page. The menu never opens beside the far end
// of the row, outside the page.
func TestSettingsRowMenusOpenInsideThePage(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app, j := newLanguageToolRowsJourney(t, size[0], size[1])
			table, ok := j.rect(languageToolRowsID)
			if !ok {
				t.Fatal("tool rows are not mounted")
			}
			page, _ := app.screenRectOf(j.body.ID())
			check := func(what string, below ui.Rect) {
				t.Helper()
				fw := app.windowManager.Window(string(ui.OverlayContextMenu))
				if fw == nil {
					t.Fatalf("%s did not open a menu", what)
				}
				x, y := fw.Position()
				w, _ := fw.Size()
				if x < page.X || x+w > page.X+page.W {
					t.Fatalf("%s menu x=%d..%d is outside the page %+v", what, x, x+w, page)
				}
				if y != below.Y+below.H && y+1 > below.Y {
					t.Fatalf("%s menu y=%d is not below its control %+v", what, y, below)
				}
				app.closeContextMenuLevels(0)
				app.overlayHost.Close(ui.OverlayContextMenu)
			}
			rowJourneyClick(t, app, table.X+6, table.Y+1, tea.MouseLeft)
			_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyF10, Mod: tea.ModShift})
			runAppCommand(t, app, cmd)
			app.View()
			check("Shift+F10", ui.Rect{X: table.X, Y: table.Y + 1, W: table.W, H: 1})

			rows := j.table.Rows()
			j.table.Marks().SelectAll(len(rows), func(i int) string { return rows[i].ID })
			j.host.MarkLayout()
			app.View()
			link, ok := j.host.ScreenRect(ui.NewID(j.body.ID(), "group"))
			if !ok || link.Empty() {
				t.Fatal(`"Actions for N" is not shown`)
			}
			rowJourneyClick(t, app, link.X+1, link.Y, tea.MouseLeft)
			check("Actions for N", link)
		})
	}
}
