package viewmodel

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	captypes "crude/types/capability"
)

// TestCapabilityMentionVisualAcceptance uses the native shell input path.
// F2 types @, Down/Tab pick the MCP row, and F9 checks the resulting chip.
func TestCapabilityMentionVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_CAPABILITY_MENTION") != "1" {
		t.Skip("requires the repository terminal capture workflow")
	}
	app := newTranscriptAttachmentApp(t)
	makeEntry := func(id, name, desc, state string, kind captypes.Kind) captypes.Entry {
		return captypes.Entry{ID: id, Name: name, Description: desc, State: state,
			Kind: kind, Installed: true, Origin: captypes.ScopeApplication, MentionRevision: strings.Repeat("a", 64)}
	}
	app.capabilities.snapshot = captypes.Snapshot{Generation: 1, Entries: []captypes.Entry{
		makeEntry("review-skill", "review", "Check the recorded evidence before changing a file.", "available", captypes.KindSkill),
		makeEntry("review-server", "review", "Search the team's reference library.", "not started", captypes.KindMCP),
		makeEntry("workspace-notes", "workspace notes", "Read the workspace notes.", "disabled", captypes.KindMCP),
		makeEntry("diagram-review", "diagram review", "Check diagrams and labels.", "available", captypes.KindSkill),
		makeEntry("log-browser", "log browser", "Inspect service logs.", "setup required", captypes.KindMCP),
	}}
	app.launcher.capabilityAt = time.Now().Add(time.Hour) // Keep the fixture catalog deterministic.
	app.composer.input.SetReferenceDraft("Use ", nil)
	app.setFocusInput()
	model := &mentionVisualModel{captureShell: captureShell{App: app}}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if app.composer.input.Value() != "Use [review · MCP] " || len(app.composer.input.ReferenceTargets()) != 1 {
		t.Fatalf("native picker did not replace only the token: %q", app.composer.input.Value())
	}
}

type mentionVisualModel struct{ captureShell }

func (m *mentionVisualModel) Init() tea.Cmd { return tickCmd() }

func (m *mentionVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			_, cmd := m.App.Update(tea.KeyPressMsg{Code: '@', Text: "@"})
			return m, cmd
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
