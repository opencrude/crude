package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/promptrefs"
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

// Captured text opens as an unnamed copy that the core creates. A read that
// is still running when the user closes, reopens or leaves the owner must not
// open the copy, and the core document that a late result created is released.
func TestAttachmentCopyRunningReadCannotCrossCloseOrReplacement(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(ws *workspace.Workspace) {
		app := ws.AppDefaults()
		app.UI.AttachmentOpen = setting.AttachmentOpenCrude
		ws.SetAppDefaults(app)
	})
	for _, boundary := range []string{"close", "reopen", "workspace", "session", "pane"} {
		t.Run(boundary, func(t *testing.T) {
			shell := newRemoteJourneyShell(t, runtime, t.TempDir())
			remoteJourneyCreate(t, shell)
			app := shell.app
			ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "STALE SECRET"})
			if err != nil {
				t.Fatal(err)
			}
			held := &heldReferenceRead{SessionStore: app.RefStore(), started: make(chan struct{}), release: make(chan struct{})}
			app.ActiveSession.RefStore = held
			command := app.openAttachmentWindow(ref)
			if command == nil {
				t.Fatal("captured text did not start to open a copy")
			}
			result := make(chan tea.Msg, 1)
			go func() { result <- command() }()
			select {
			case <-held.started:
			case <-time.After(5 * time.Second):
				t.Fatal("reference read did not start")
			}
			switch boundary {
			case "close":
				app.composer.cancelAttachmentOpen()
			case "reopen":
				app.openAttachmentWindow(ref)
			case "workspace":
				app.workspaces.switchGen.Add(1)
			case "session":
				app.ActiveSession = workspace.NewSession("replacement", t.TempDir(), nil, stubLogger{})
			case "pane":
				group := app.Win.SplitGroup(app.Win.ActiveGroup(), ui.Horizontal, false)
				if group == 0 {
					t.Fatal("could not split the opening pane")
				}
				app.focusMainGroup(group)
			}
			close(held.release)
			select {
			case msg := <-result:
				_, follow := app.Update(msg)
				runAppCommand(t, app, follow)
			case <-time.After(5 * time.Second):
				t.Fatal("cancelled bounded read did not settle")
			}
			if currentAttachmentWindow(app) != nil || strings.Contains(app.View().RenderContent(), "STALE SECRET") {
				t.Fatal("running stale read opened a copy for the replacement owner")
			}
		})
	}
}

func TestAttachmentWindowForeignComposerReferenceCannotOpen(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	ref := sessiondb.Reference{ID: "foreign", SessionID: "other", Kind: sessiondb.KindPastedText, Content: "foreign content"}
	app.RefStore().AddExisting(ref)
	if app.openAttachmentWindow(ref) != nil || currentAttachmentWindow(app) != nil {
		t.Fatal("foreign composer reference opened")
	}
}
