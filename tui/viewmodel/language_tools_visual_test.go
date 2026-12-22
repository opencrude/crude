package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
)

// TestLanguageToolActionsVisualAcceptance drives Language Tools in a real
// terminal. F4 checks the list actions and focuses the tool rows. Shift+F10
// opens the first suggestion's menu; Enter chooses Remove. F5 checks the footer
// feedback. Enter opens the tool; F6 checks its page. F9 exits.
func TestLanguageToolActionsVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_LANGUAGE_TOOL_ACTIONS") != "1" {
		t.Skip("dedicated native capture")
	}
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	app, j := newLanguageToolRowsJourney(t, w, h)
	model := &languageToolActionsVisual{App: app, journey: j}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	_, err = program.Run()
	app.StopAsyncIO()
	if err != nil || model.failure != nil || model.phase != 3 {
		t.Fatalf("language tool actions stopped at phase %d: %v %v", model.phase, model.failure, err)
	}
	if path := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); path != "" {
		if err := os.WriteFile(path, fmt.Appendf(nil, "PASS language tool actions %dx%d\n%s\n", w, h, model.disabled), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

type languageToolActionsVisual struct {
	captureShell
	journey  *languageToolRowsJourney
	phase    int
	disabled string
	failure  error
}

func (*languageToolActionsVisual) Init() tea.Cmd { return tickCmd() }

func (m *languageToolActionsVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF4, tea.KeyF5, tea.KeyF6:
			if want := tea.KeyF4 + rune(m.phase); key.Code != want {
				m.failure = fmt.Errorf("check %v came out of order", key.Code)
				return m, tea.Quit
			}
			if m.failure = m.observe(); m.failure != nil {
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

func (m *languageToolActionsVisual) observe() error {
	j := m.journey
	frame := ansi.Strip(m.App.View().RenderContent())
	switch m.phase {
	case 0:
		if err := checkLanguageToolWorkspaceControls(frame); err != nil {
			return err
		}
		row, ok := j.table.Selected()
		if !ok {
			return fmt.Errorf("no tool is selected")
		}
		m.disabled = row.Cells[0].Text
		j.host.Focus(j.body.ControlID(languageToolRowsID))
	case 1:
		want := "Removed " + m.disabled + ". To use it again, choose All, then Enable."
		if footer := footerText(m.App); !strings.Contains(footer, want) {
			return fmt.Errorf("footer %q does not report %q", footer, want)
		}
		if _, ok := j.body.LanguageToolsTableBounds(j.host); !ok {
			return fmt.Errorf("Remove left the tool list")
		}
	case 2:
		if _, ok := j.body.LanguageToolsTableBounds(j.host); ok || !strings.Contains(frame, "Details") {
			return fmt.Errorf("Enter did not open the tool page")
		}
		for _, gone := range []string{"Overview", "Launch", "Enable all configured languages", "Edit language configurations"} {
			if strings.Contains(frame, gone) {
				return fmt.Errorf("the tool page still shows %q", gone)
			}
		}
		if !strings.Contains(frame, "Enable ]") {
			return fmt.Errorf("the tool page has no Enable action:\n%s", frame)
		}
	}
	return nil
}
