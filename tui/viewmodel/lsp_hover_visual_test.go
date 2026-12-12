package viewmodel

import (
	"encoding/base64"
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/ui"
	"crude/types/insight"
)

// TestSymbolDocumentationVisualAcceptance runs the real editor, hover card
// and palette in scripts/tuishot. Alt+K opens documentation at the caret;
// Ctrl+Alt+P opens the palette; F9 exits the fixture.
func TestSymbolDocumentationVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_HOVER") != "1" {
		t.Skip("requires the repository terminal capture workflow")
	}
	app, service := symbolHoverTestApp(t, 125, 35)
	app.EditorState.Editor.SetCursorPosition(2, 16)
	nerd := os.Getenv("CRUDE_VISUAL_NERD") == "1"
	app.Theme.Tree.Config.UseNerdFont = &nerd
	const icon = `<svg width="18" height="10" viewBox="0 0 18 10" xmlns="http://www.w3.org/2000/svg"><path fill="#22965d" d="M1 5l4-4 4 4-4 4z"/><path fill="#68c48e" d="M9 5l4-4 4 4-4 4z"/></svg>`
	service.hover = insight.LSPHover{
		Markdown: true,
		Text: "Answer returns a value.\n\n![Baseline icon](data:image/svg+xml;base64," +
			base64.StdEncoding.EncodeToString([]byte(icon)) + ") _Widely available across major browsers_\n\nSee the symbol documentation for examples.",
	}
	model := &symbolDocumentationVisual{captureShell: captureShell{App: app}, blocks: os.Getenv("CRUDE_VISUAL_BLOCKS") == "1"}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	defer installDetachedMessageSinkForTest(app, program.Send)()
	_, err := program.Run()
	app.StopAsyncIO()
	if err != nil {
		t.Fatal(err)
	}
	if !model.sawHover || !model.sawPalette {
		t.Fatalf("capture did not open both surfaces: hover=%t palette=%t", model.sawHover, model.sawPalette)
	}
}

type symbolDocumentationVisual struct {
	captureShell
	blocks, sawHover, sawPalette bool
}

func (m *symbolDocumentationVisual) Init() tea.Cmd {
	if m.blocks {
		return tickCmd()
	}
	return tea.Batch(tickCmd(), m.App.probeTerminalImages())
}

func (m *symbolDocumentationVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyF9 {
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	m.sawHover = m.sawHover || m.App.overlayHost.IsOpen(ui.OverlaySymbolHover)
	m.sawPalette = m.sawPalette || m.App.overlayHost.IsOpen(ui.OverlayCommandPalette)
	return m, cmd
}
