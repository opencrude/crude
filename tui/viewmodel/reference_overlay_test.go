package viewmodel

import (
	"testing"
	"time"

	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/ui"
	"crude/workspace"
)

type heldReferenceRead struct {
	promptrefs.SessionStore
	started chan struct{}
	release chan struct{}
}

func (s *heldReferenceRead) ReadReferenceContent(id string) (string, bool, error) {
	close(s.started)
	<-s.release
	return s.SessionStore.ReadReferenceContent(id)
}

func TestReferenceOverlayRunningReadCannotCrossCloseOrReplacement(t *testing.T) {
	for _, boundary := range []string{"close", "reopen", "workspace", "session", "pane"} {
		t.Run(boundary, func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "STALE SECRET"})
			if err != nil {
				t.Fatal(err)
			}
			held := &heldReferenceRead{SessionStore: app.RefStore(), started: make(chan struct{}), release: make(chan struct{})}
			app.ActiveSession.RefStore = held
			command := app.beginReferencePreview(ref)
			result := make(chan tea.Msg, 1)
			go func() { result <- command() }()
			select {
			case <-held.started:
			case <-time.After(2 * time.Second):
				t.Fatal("reference read did not start")
			}
			screen := app.sessionTextOverlay()
			switch boundary {
			case "close":
				app.overlayHost.Close(ui.OverlayTextOverlay)
			case "reopen":
				app.beginReferencePreview(ref)
			case "workspace":
				app.workspaces.switchGen.Add(1)
			case "session":
				app.ActiveSession = workspace.NewSession("replacement", t.TempDir(), nil, stubLogger{})
			case "pane":
				app.AddOrchestrator("replacement-pane")
				app.switchToAgentView("replacement-pane")
			}
			close(held.release)
			select {
			case msg := <-result:
				_, _ = app.Update(msg)
			case <-time.After(2 * time.Second):
				t.Fatal("cancelled bounded read did not settle")
			}
			if screen.Value() == ref.Content {
				t.Fatal("running stale read changed replacement owner")
			}
		})
	}
}

func TestReferenceOverlayForeignComposerReferenceCannotOpen(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	ref := sessiondb.Reference{ID: "foreign", SessionID: "other", Kind: sessiondb.KindPastedText, Content: "foreign content"}
	app.RefStore().AddExisting(ref)
	if app.beginReferencePreview(ref) != nil || app.overlayHost.IsOpen(ui.OverlayTextOverlay) {
		t.Fatal("foreign composer reference opened")
	}
}
