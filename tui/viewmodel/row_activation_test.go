package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
)

const languageToolRowsID ui.ComponentID = "settings/language-servers/table"
const languageToolFilterID ui.ComponentID = "settings/language-servers/search"

func rowJourneyClick(t *testing.T, app *App, x, y int, button tea.MouseButton) {
	t.Helper()
	_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: button})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: button})
	runAppCommand(t, app, cmd)
	app.View()
}

func rowJourneyKey(t *testing.T, app *App, code rune) {
	t.Helper()
	_, cmd := app.Update(tea.KeyPressMsg{Code: code})
	runAppCommand(t, app, cmd)
	app.View()
}

func newLanguageToolRowsJourney(t *testing.T, w, h int) (*App, *languageToolRowsJourney) {
	t.Helper()
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	wsOf(app).Logger = stubLogger{}
	app.Update(tea.WindowSizeMsg{Width: w, Height: h})
	body, _ := app.openSettingsAt(setting.ScopeWorkspace, settingsui.PageLanguageTools, "")
	window := body
	if body == nil {
		t.Fatal("Settings did not open")
	}
	frame := settingsHostForTest(app, window)
	frame.MarkLayout()
	app.View()
	table, ok := frame.Component(body.ControlID(languageToolRowsID)).(*ui.Table)
	if !ok || len(table.Rows()) < 2 {
		t.Fatal("Language Tools did not mount its catalog")
	}
	return app, &languageToolRowsJourney{window: window, body: body, host: frame, table: table}
}

type languageToolRowsJourney struct {
	window *settingsui.WorkspaceSettingsSurface
	body   *settingsui.WorkspaceSettingsSurface
	host   *ui.Host
	table  *ui.Table
}

func (j *languageToolRowsJourney) rect(id ui.ComponentID) (ui.Rect, bool) {
	r, ok := j.host.ScreenRect(j.body.ControlID(id))
	return r, ok && !r.Empty()
}

func (j *languageToolRowsJourney) selected(id string) error {
	if _, ok := j.body.LanguageToolsTableBounds(j.host); !ok {
		return fmt.Errorf("a selection press opened details")
	}
	row, ok := j.table.Selected()
	if !ok || row.ID != id || j.host.Focused() != j.body.ControlID(languageToolRowsID) {
		return fmt.Errorf("selection = %q, focus = %q; want row %q focused", row.ID, j.host.Focused(), id)
	}
	return nil
}

func TestLanguageToolRowsSelectContextAndOpen(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}, {50, 22}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app, j := newLanguageToolRowsJourney(t, size[0], size[1])
			r, ok := j.rect(languageToolRowsID)
			if !ok || r.H < 3 {
				t.Fatalf("two rows must be visible: %+v", r)
			}
			if err := checkLanguageToolWorkspaceControls(ansi.Strip(app.View().RenderContent())); err != nil {
				t.Fatal(err)
			}
			t.Logf("second tool cell: %d,%d", r.X+5, r.Y+2)
			first, _ := j.table.ItemAtRow(1)
			second, _ := j.table.ItemAtRow(2)
			rowJourneyClick(t, app, r.X+5, r.Y, tea.MouseLeft) // header
			if err := j.selected(first.ID); err != nil {
				t.Fatal(err)
			}
			rowJourneyClick(t, app, r.X+5, r.Y+2, tea.MouseRight)
			if menu := app.LastContextMenu; menu == nil || menu.Title != second.Cells[0].Text ||
				!strings.Contains(ansi.Strip(app.View().RenderContent()), "Set start priority") {
				t.Fatal("right-click on a nonselected tool did not open its actions")
			}
			if row, _ := j.table.Selected(); row.ID != first.ID {
				t.Fatal("right-click changed the table selection")
			}
			rowJourneyKey(t, app, tea.KeyEsc)
			rowJourneyClick(t, app, r.X+5, r.Y+2, tea.MouseLeft)
			if err := j.selected(second.ID); err != nil {
				t.Fatal(err)
			}
			filter, ok := j.rect(languageToolFilterID)
			if !ok {
				t.Fatal("tool search is not mounted")
			}
			rowJourneyClick(t, app, filter.X+1, filter.Y, tea.MouseLeft)
			if j.host.Focused() == languageToolRowsID {
				t.Fatal("the filter did not take focus from the table")
			}
			rowJourneyClick(t, app, r.X+5, r.Y+2, tea.MouseLeft)
			if err := j.selected(second.ID); err != nil {
				t.Fatal(err)
			}
			rowJourneyClick(t, app, r.X+5, r.Y+2, tea.MouseLeft)
			if _, ok := j.body.LanguageToolsTableBounds(j.host); ok || !strings.Contains(ansi.Strip(app.View().RenderContent()), "Overview") {
				t.Fatal("the focused selected row did not open its overview")
			}
			rowJourneyKey(t, app, tea.KeyEsc)
			if err := j.selected(second.ID); err != nil {
				t.Fatal(err)
			}
			rowJourneyKey(t, app, tea.KeyUp)
			if err := j.selected(first.ID); err != nil {
				t.Fatal(err)
			}
			rowJourneyKey(t, app, tea.KeyEnter)
			if _, ok := j.body.LanguageToolsTableBounds(j.host); ok {
				t.Fatal("Enter did not open the focused tool")
			}
		})
	}
}

func checkLanguageToolWorkspaceControls(frame string) error {
	if !strings.Contains(frame, "1000") ||
		(!strings.Contains(frame, "Priority") && !strings.Contains(frame, "Start priority")) {
		return fmt.Errorf("start priority is not visible in the list")
	}
	for _, line := range strings.Split(frame, "\n") {
		if !strings.Contains(line, "[ Server limit:") {
			continue
		}
		if !strings.Contains(line, "[ Workspace servers ]") && !strings.Contains(line, "[ Servers ]") {
			return fmt.Errorf("server limit is not on the same row as Workspace servers")
		}
		return nil
	}
	return fmt.Errorf("server limit is not visible as an action button")
}

// TestLanguageToolRowVisualAcceptance uses real Windows Terminal pointer
// input. F4 observes the mounted list and later its details; F9 exits.
func TestLanguageToolRowVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_LANGUAGE_TOOL_ROW") != "1" {
		t.Skip("requires sequential terminal capture")
	}
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	app, j := newLanguageToolRowsJourney(t, w, h)
	model := &languageToolRowVisual{captureShell: captureShell{App: app}, journey: j}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if model.failure != nil || model.phase != 3 {
		t.Fatalf("language tool pointer journey stopped at phase %d: %v", model.phase, model.failure)
	}
}

type languageToolRowVisual struct {
	captureShell
	journey *languageToolRowsJourney
	frame   tea.View
	phase   int
	rowID   string
	failure error
}

func (m *languageToolRowVisual) Init() tea.Cmd { return tickCmd() }

func (m *languageToolRowVisual) View() tea.View {
	m.frame = m.App.View()
	return m.frame
}

func (m *languageToolRowVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF4:
			m.failure = m.observe()
			if m.failure != nil {
				return m, tea.Quit
			}
			m.phase++
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

func (m *languageToolRowVisual) observe() error {
	j := m.journey
	switch m.phase {
	case 0:
		if err := checkLanguageToolWorkspaceControls(ansi.Strip(m.frame.RenderContent())); err != nil {
			return err
		}
		row, ok := j.table.ItemAtRow(2)
		if !ok || j.table.SelectedIndex() != 0 {
			return fmt.Errorf("the second tool was not visible and unselected")
		}
		m.rowID = row.ID
	case 1:
		return j.selected(m.rowID)
	case 2:
		if _, ok := j.body.LanguageToolsTableBounds(j.host); ok || !strings.Contains(ansi.Strip(m.frame.RenderContent()), "Overview") {
			return fmt.Errorf("the second click did not paint the tool overview")
		}
	}
	return nil
}
