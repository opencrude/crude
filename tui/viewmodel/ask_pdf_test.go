package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/ui"
)

// The user marks a part of a page and types the question in the chat beside
// it. The page stays on screen, and the agent can find the same part.
func TestAskCrudeAttachesAPartOfAPDFPage(t *testing.T) {
	app := askCrudeApp(t, 160, 40, nil)
	path := writePDFFixture(t, app.ws.RootPath(), "book.pdf", 3)
	sink := openPDFFromTree(t, app, path)
	view := app.activePDFView()
	pumpPDF(t, app, sink, func() bool { return view.State().State == "ready" })
	group := app.Win.ActiveGroup()

	pressAskCrude(t, app)
	if !strings.Contains(app.View().RenderContent(), "Drag over a part") || app.Win.TabCount() != 1 {
		t.Fatal("the user is not told how to mark a part")
	}
	pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})

	chat := askChat(t, app)
	if chat.Group == group || app.Win.Neighbor(group, ui.Horizontal, false) != chat.Group || app.focusTarget() != FocusInput {
		t.Fatal("the chat is not beside the page with the caret in it")
	}
	ref := askComposerRef(t, app)
	if ref.Kind != sessiondb.KindPastedImage || ref.Mime != "image/png" || ref.DisplayName() != "[book.pdf page 1]" {
		t.Fatalf("attachment %+v", ref)
	}
	asked := view.State().Asked
	if len(asked) != 1 || asked[0].Page != 1 || asked[0].Area[2] <= asked[0].Area[0] {
		t.Fatalf("the agent cannot find the part again: %+v", asked)
	}
	if doc, err := app.pickReader(0); err != nil || doc.pdf != view {
		t.Fatalf("the agent's document is not the page beside the chat: %v", err)
	}
}
