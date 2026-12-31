package viewmodel

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitpanel"
	"crude/workspace/gitrepo"
)

// A tall bottom panel leaves the chat a few rows. The composer keeps one line
// of text there, so that the person sees what the keys write.
func TestLowChatPaneShowsTheDraft(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Git = gitrepo.New(t.TempDir()) // the state of this checkout does not matter
	id := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	for _, height := range []int{42, 28, 22} {
		paneJourneySize(app, 92, height)
		app.switchToAgentView(id)
		runAppCommand(t, app, app.openGitPanel(gitpanel.ModeChanges))
		app.composer.input.SetInput("keep this draft")
		_ = app.View()
		if text := ansi.Strip(app.View().RenderContent()); !strings.Contains(text, "keep this draft") {
			t.Errorf("%d rows hide the draft:\n%s", height, text)
		}
	}
}
