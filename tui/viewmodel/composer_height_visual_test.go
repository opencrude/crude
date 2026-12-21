package viewmodel

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
)

// Dedicated scripts/tuishot.sh fixture: F2 short prose, F3 tiny tall list,
// F4 long typed/restored draft, F5 substantial eight-line paste, F6 attachment,
// F7 theme, F8 exact-width caret setup, F9 quit. No real provider calls or saved user data.
func TestComposerSizingVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_COMPOSER_SIZE") != "1" {
		t.Skip("requires the dedicated terminal capture workflow")
	}
	app := newFullTestApp(t)
	// The capture starts at the same trust decision as a new workspace.
	// Give it an isolated store so choosing restricted mode can succeed.
	root := t.TempDir()
	db, err := workspace.OpenWorkspaceDB(root)
	if err != nil {
		t.Fatal(err)
	}
	w := wsOf(app)
	w.RootPath, w.WorkspaceDB = root, db
	setAttachmentDestination(t, app, setting.AttachmentOpenCrude)
	w.Logger = stubLogger{}
	app.AddOrchestrator("draft-owner")
	app.ActiveSession = workspace.NewSession("draft-owner", t.TempDir(), nil, stubLogger{})
	app.maybeHydrateComposerDraft()
	app.ws.AgentMgr().Node("draft-owner").State.Messages.AppendMessage(conversation.Message{
		Role:    conversation.RoleAssistant,
		Content: "The conversation stays readable while the composer grows a little, then scrolls internally. Small notes and lists stay inline; a substantial diagnostic becomes an attachment.",
	})
	app.syncAgentMessages("draft-owner", false)
	model := &composerSizingVisualModel{App: app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type composerSizingVisualModel struct {
	captureShell
	light bool
}

func (m *composerSizingVisualModel) Init() tea.Cmd { return tickCmd() }

func (m *composerSizingVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			m.App.composer.input.ClearInput()
			_, command := m.App.Update(tea.PasteMsg{Content: "A short note stays here.\nPlease check the context.\nThanks."})
			return m, command
		case tea.KeyF3:
			m.App.composer.input.ClearInput()
			_, command := m.App.Update(tea.PasteMsg{Content: strings.Repeat("- small item\n", 24)})
			return m, command
		case tea.KeyF4:
			m.App.composer.input.SetInput(strings.Repeat("This is a complete draft line, kept editable inside a compact viewport.\n", 59) + "FINAL DRAFT LINE")
			return m, nil
		case tea.KeyF5:
			m.App.composer.input.ClearInput()
			_, command := m.App.Update(tea.PasteMsg{Content: strings.Repeat("A substantial diagnostic line with complete context for inspection.\n", 8)})
			return m, command
		case tea.KeyF6:
			for _, ref := range m.App.RefStore().ListReferences() {
				return m, m.App.openAttachment(ref.ID, false)
			}
			return m, nil
		case tea.KeyF7:
			m.light = !m.light
			preset := "dark"
			if m.light {
				preset = "light"
			}
			m.App.ApplyThemePreset(preset)
			return m, nil
		case tea.KeyF8:
			textWidth := m.App.composer.rect.W - 2*m.App.Theme.Spacing.PadLR
			if textWidth > 15 {
				draft := "A long draft " + strings.Repeat("x", textWidth-1)
				m.App.composer.input.SetInput(draft)
				m.App.composer.input.SetCursorFlat(len(draft))
				m.App.setFocusInput()
			}
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, command := m.App.Update(msg)
	return m, command
}
