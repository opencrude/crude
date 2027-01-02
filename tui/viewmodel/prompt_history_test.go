package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/tui/input"
	"crude/tui/ui"
	"crude/workspace"
)

// TestRecordPromptPersistsGlobalHistory verifies the full submit → record →
// save chain: submitting a prompt folds it into the global store, refreshes
// composer recall, and the returned command writes the file to disk.
func TestRecordPromptPersistsGlobalHistory(t *testing.T) {
	app := newFullTestApp(t)
	store := prompthistory.New()
	app.SetPromptHistory(store)
	path := filepath.Join(t.TempDir(), "history.json")
	app.composer.historyPath = path
	agentID := addBackendTestOrchestrator(t, app)
	app.ActiveSession = app.ws.SessionsByAgent()[agentID]
	app.composer.input.SetInput("check the async deck now")

	_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if command == nil {
		t.Fatal("expected a persistence cmd from submit")
	}
	runAppCommand(t, app, command)
	if got := app.composer.history.Recall(); len(got) != 1 || got[0] != "check the async deck now" {
		t.Fatalf("recall after submit = %v", got)
	}
	if app.composer.input.History()[0].Text != "check the async deck now" {
		t.Fatalf("input recall = %v", app.composer.input.History())
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("history file not written: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("history file is empty")
	}
}

// TestRecordPromptFoldsRepeats verifies that resubmitting the same prompt
// does not grow the recall list; it folds into one entry.
func TestRecordPromptFoldsRepeats(t *testing.T) {
	app := newTestApp(t)
	app.SetPromptHistory(prompthistory.New())
	app.composer.historyPath = filepath.Join(t.TempDir(), "history.json")

	for range 3 {
		if cmd := app.recordInputPrompt(provider.InputWithRefs("hello", nil)); cmd != nil {
			cmd()
		}
	}
	if app.composer.history.Len() != 1 {
		t.Fatalf("repeats should fold to 1 entry, got %d", app.composer.history.Len())
	}
	if app.composer.history.Entries()[0].Count != 3 {
		t.Fatalf("count = %d, want 3", app.composer.history.Entries()[0].Count)
	}
}

// TestRecordPromptSkipsBlank verifies blank submits don't touch history.
func TestRecordPromptSkipsBlank(t *testing.T) {
	app := newTestApp(t)
	app.SetPromptHistory(prompthistory.New())
	app.composer.historyPath = filepath.Join(t.TempDir(), "history.json")

	if cmd := app.recordInputPrompt(provider.InputWithRefs("   \n\t ", nil)); cmd != nil {
		t.Fatal("blank prompt must not schedule persistence")
	}
	if app.composer.history.Len() != 0 {
		t.Fatalf("blank prompt recorded: %v", app.composer.history.Recall())
	}
}

func TestPromptHistoryRecallsAttachmentsAcrossSessionsAndRestoresDraft(t *testing.T) {
	app := newFullTestApp(t)
	app.SetPromptHistory(prompthistory.New())
	app.composer.historyPath = filepath.Join(t.TempDir(), "history.json")
	agentID := addBackendTestOrchestrator(t, app)
	app.ActiveSession = app.ws.SessionsByAgent()[agentID]
	app.composer.input.SetReferenceStore(app.RefStore())
	path := filepath.Join(t.TempDir(), "image.png")
	if err := os.WriteFile(path, []byte("retained image"), 0600); err != nil {
		t.Fatal(err)
	}
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, FilePath: path, Mime: "image/png"})
	if err != nil {
		t.Fatal(err)
	}
	app.composer.input.SetInput("inspect " + ref.DisplayName())
	_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if command == nil {
		t.Fatal("attachment submit did not schedule admission")
	}
	runAppCommand(t, app, command)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	app.ActiveSession = workspace.NewSession("second", t.TempDir(), nil, stubLogger{})
	app.composer.input.SetReferenceStore(app.RefStore())
	app.composer.input.SetInput("inspect")
	updated, _, event := app.composer.input.Update(tea.KeyPressMsg{Code: tea.KeyUp}, false, false)
	app.composer.input = updated
	commands := app.handleInputEvent(event)
	if len(commands) != 1 || commands[0] == nil {
		t.Fatal("multimodal recall must run outside Update")
	}
	result := commands[0]()
	_, _ = app.Update(result)
	refs := app.composer.input.PromptReferences()
	if len(refs) != 1 || refs[0].ID == ref.ID || refs[0].SessionID != "second" {
		t.Fatalf("recall did not restore a destination-owned attachment: %+v", refs)
	}
	data, err := os.ReadFile(refs[0].FilePath)
	if err != nil || string(data) != "retained image" {
		t.Fatalf("recall lost image bytes: %q %v", data, err)
	}
	app.composer.input, _, _ = app.composer.input.Update(tea.KeyPressMsg{Code: tea.KeyDown}, false, false)
	if app.composer.input.Value() != "inspect" || len(app.composer.input.PromptReferences()) != 0 {
		t.Fatalf("Down did not restore the draft: %q", app.composer.input.Value())
	}
	// A late result must not replace a newer edit, even in the same session.
	cmd := app.recallPrompt(app.composer.input.RecallPrompt(app.composer.history.Entries()[0]))
	result = cmd()
	app.composer.input.SetInput("newer draft")
	_, _ = app.Update(result)
	if app.composer.input.Value() != "newer draft" {
		t.Fatal("stale history result overwrote an edit")
	}
}

func TestTextOnlyHistoryCannotCaptureAnotherSessionsAttachment(t *testing.T) {
	app, ref := newAttachmentTestApp(t)
	text := "Discuss the literal label " + ref.DisplayName()
	app.recallPrompt(app.composer.input.RecallPrompt(prompthistory.Entry{Text: text}))
	if len(app.composer.input.PromptReferences()) != 0 {
		t.Fatal("text-only recall captured a same-named attachment")
	}
	app.composer.input.SetReferenceStore(app.RefStore())
	app.composer.input, _, _ = app.composer.input.Update(tea.KeyPressMsg{Code: 'x', Text: "x"}, false, false)
	if len(app.composer.input.RefRanges()) != 0 {
		t.Fatal("editing or reconfiguring a recalled draft rebound a literal label")
	}
	// Explicitly attaching a reference still works in a pinned draft.
	app.composer.input.InsertReference(ref)
	if len(app.composer.input.PromptReferences()) != 1 {
		t.Fatal("pinned history draft rejected an explicit attachment")
	}
}

func TestPromptHistoryRecallBindsDestinationStoreBeforeSubmitting(t *testing.T) {
	app := newFullTestApp(t)
	app.ActiveSession = workspace.NewSession("destination", t.TempDir(), nil, stubLogger{})
	// A fresh session or launcher-to-session transition can still have the
	// shell input bound to the previous projection when recall begins.
	app.composer.input.SetReferenceStore(promptrefs.New("previous", t.TempDir(), nil))
	path := filepath.Join(t.TempDir(), "image.png")
	if err := os.WriteFile(path, []byte("image bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	entry := prompthistory.Entry{Text: "inspect [Pasted IMG2]", Attachments: []prompthistory.Attachment{{
		Start: 8, End: 21, Reference: sessiondb.Reference{ID: "source-image", Kind: sessiondb.KindPastedImage,
			Label: "[Pasted IMG2]", FilePath: path, Mime: "image/png"},
	}}}
	cmd := app.recallPrompt(app.composer.input.RecallPrompt(entry))
	if cmd == nil {
		t.Fatal("missing import command")
	}
	app.applyPromptHistory(cmd().(promptHistoryRestoredMsg))
	refs := app.composer.input.PromptReferences()
	if len(refs) != 1 || refs[0].SessionID != "destination" {
		t.Fatalf("imported image was not bound to composer: %+v", refs)
	}
	updated, _, event := app.composer.input.Update(tea.KeyPressMsg{Code: tea.KeyEnter}, false, false)
	app.composer.input = updated
	submitted, ok := event.(input.SubmitEvent)
	if !ok || len(submitted.ReferenceIDs) != 1 || submitted.ReferenceIDs[0] != refs[0].ID {
		t.Fatalf("recall submitted literal text instead of selected image: %+v", event)
	}
}

func TestPromptHistoryRecallMixedReferencesThroughEditAndResubmit(t *testing.T) {
	for _, steering := range []bool{false, true} {
		t.Run(map[bool]string{false: "send", true: "steer"}[steering], func(t *testing.T) {
			app := newFullTestApp(t)
			app.ActiveSession = workspace.NewSession("destination", t.TempDir(), nil, stubLogger{})
			app.composer.input.SetReferenceStore(nil)
			kinds := []sessiondb.Kind{sessiondb.KindPastedImage, sessiondb.KindPastedText,
				sessiondb.KindPastedTextFile, sessiondb.KindSelectedFile, sessiondb.KindMCPTool, sessiondb.KindMCPContext}
			entry := prompthistory.Entry{Text: "inspect "}
			for i, kind := range kinds {
				ref := sessiondb.Reference{ID: string(kind), Kind: kind, Label: "[source " + string(kind) + "]",
					Title: "exact source", Mime: "text/plain", Content: "captured content"}
				if kind == sessiondb.KindPastedImage || kind == sessiondb.KindPastedTextFile || kind == sessiondb.KindSelectedFile {
					path := filepath.Join(t.TempDir(), "media.bin")
					if err := os.WriteFile(path, []byte("immutable media"), 0600); err != nil {
						t.Fatal(err)
					}
					ref.FilePath, ref.Content = path, ""
					if i == 0 {
						ref.Mime = "image/png"
					}
				}
				start := len([]rune(entry.Text))
				entry.Text += ref.Label
				entry.Attachments = append(entry.Attachments, prompthistory.Attachment{Start: start, End: len([]rune(entry.Text)), Reference: ref})
				entry.Text += " "
			}
			// A generated-looking literal must not acquire an imported reference.
			entry.Text += "literal [Pasted IMG1] and array[0]"
			store := prompthistory.New()
			store.Record(entry.Text, time.Now(), entry.Attachments...)
			path := filepath.Join(t.TempDir(), "history.json")
			if err := store.Save(path); err != nil {
				t.Fatal(err)
			}
			loaded, err := prompthistory.LoadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			app.SetPromptHistory(loaded)
			app.composer.historyPath = path
			cmd := app.recallPrompt(app.composer.input.RecallPrompt(loaded.Entries()[0]))
			app.applyPromptHistory(cmd().(promptHistoryRestoredMsg))
			if len(app.composer.input.ReferenceChips(160)) == 0 || len(app.composer.input.PromptReferences()) != len(kinds) {
				t.Fatalf("recalled mixed attachments did not render as chips: %+v", app.composer.input.PromptReferences())
			}
			if !strings.Contains(app.composer.input.Value(), "literal [Pasted IMG1] and array[0]") {
				t.Fatalf("literal prose changed: %q", app.composer.input.Value())
			}
			app.composer.input.SetCursorFlat(len([]rune(app.composer.input.Value())))
			app.composer.input, _, _ = app.composer.input.Update(tea.PasteMsg{Content: " edited"}, false, false)
			updated, _, event := app.composer.input.Update(tea.KeyPressMsg{Code: tea.KeyEnter}, steering, false)
			app.composer.input = updated
			var text string
			var ids []string
			switch submitted := event.(type) {
			case input.SubmitEvent:
				text, ids = submitted.Text, submitted.ReferenceIDs
			case input.SteeringSubmitEvent:
				text, ids = submitted.Text, submitted.ReferenceIDs
			default:
				t.Fatalf("no submit event: %+v", event)
			}
			if len(ids) != len(kinds) || !strings.HasSuffix(text, " edited") {
				t.Fatalf("editing/resubmitting lost attachments: %+v", event)
			}
			for _, id := range ids {
				ref, ok := app.RefStore().Reference(id)
				if !ok || ref.SessionID != "destination" {
					t.Fatalf("submission ID not owned by destination: %s", id)
				}
			}
			// Capture from precisely the selected IDs, never every session label.
			cmd = app.recordInputPrompt(provider.InputWithRefs(text, ids))
			if cmd == nil {
				t.Fatal("missing save command")
			}
			if saved := cmd().(promptHistorySavedMsg); saved.err != nil {
				t.Fatal(saved.err)
			}
			entries := loaded.Entries()
			if len(entries[len(entries)-1].Attachments) != len(kinds) {
				t.Fatal("resubmission lost mixed attachment snapshots")
			}
		})
	}
}

func TestPromptHistoryRecallDoesNotRebindStaleOrFailedOwner(t *testing.T) {
	for _, reason := range []string{"session switch", "edited draft", "missing media"} {
		t.Run(reason, func(t *testing.T) {
			app := newFullTestApp(t)
			owner := workspace.NewSession("owner", t.TempDir(), nil, stubLogger{})
			app.ActiveSession = owner
			previous := promptrefs.New("previous", t.TempDir(), nil)
			ref, err := previous.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "keep"})
			if err != nil {
				t.Fatal(err)
			}
			app.composer.input.SetReferenceStore(previous)
			app.composer.input.SetInput("keep " + ref.Label)
			path := filepath.Join(t.TempDir(), "image.png")
			if reason != "missing media" {
				if err := os.WriteFile(path, []byte("media"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			entry := prompthistory.Entry{Text: "[old]", Attachments: []prompthistory.Attachment{{Start: 0, End: 5,
				Reference: sessiondb.Reference{ID: "old", Label: "[old]", Kind: sessiondb.KindPastedImage, FilePath: path}}}}
			cmd := app.recallPrompt(app.composer.input.RecallPrompt(entry))
			result := cmd().(promptHistoryRestoredMsg)
			switch reason {
			case "session switch":
				app.ActiveSession = workspace.NewSession("other", t.TempDir(), nil, stubLogger{})
			case "edited draft":
				app.composer.input.ReplaceDraftText("newer " + ref.Label)
			}
			before := app.composer.input.Value()
			app.applyPromptHistory(result)
			refs := app.composer.input.PromptReferences()
			if app.composer.input.Value() != before || len(refs) != 1 || refs[0].ID != ref.ID {
				t.Fatalf("stale/failed import changed the existing draft or reference owner: %q %+v", app.composer.input.Value(), refs)
			}
		})
	}
}

// recordRemotePrompt returns handled=true even on invalid connected input:
// callers must not fall back to a local Record/Save writer.
func (m *App) recordRemotePrompt(text string, refs []sessiondb.Reference) (tea.Cmd, bool) {
	sessionID := ""
	if m.ActiveSession != nil {
		sessionID = m.ActiveSession.SessionID
	}
	return m.recordRemoteSessionPrompt(sessionID, text, refs)
}

// Up walks through the prompts of the open project only. Prompt History shows
// those of every project, and says whose each one is.
func TestPromptRecallStaysInItsProject(t *testing.T) {
	app := newFullTestApp(t)
	here, there := filepath.Join(t.TempDir(), "this-project"), filepath.Join(t.TempDir(), "other-project")
	wsOf(app).RootPath = here
	store := prompthistory.New()
	now := time.Now()
	store.RecordForSession(here, "a", "fix the parser", now.Add(-3*time.Hour))
	store.RecordForSession(there, "b", "deploy the website", now.Add(-2*time.Hour))
	store.Record("from an old version", now.Add(-time.Hour))
	app.SetPromptHistory(store)
	recalled := func() []string {
		var texts []string
		for range 3 {
			_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyUp})
			runAppCommand(t, app, cmd)
			texts = append(texts, app.composer.input.Value())
		}
		return slices.Compact(texts)
	}
	owner := workspace.NewSession("a", t.TempDir(), nil, stubLogger{})
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"a": owner}
	app.AddOrchestrator("a")
	if got := recalled(); !slices.Equal(got, []string{"fix the parser"}) {
		t.Fatalf("Up gave %q", got)
	}

	app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	app.renderPromptHistory()
	painted := ansi.Strip(app.View().RenderContent())
	for _, text := range []string{"deploy the website", "other-project", "Unknown project"} {
		if !strings.Contains(painted, text) {
			t.Errorf("Prompt History does not show %q", text)
		}
	}
	app.overlayHost.Close(ui.OverlayPromptHistory)

	// The other project has its own prompts, also in a chat without a draft.
	wsOf(app).RootPath = there
	app.composer.input = app.composer.input.NewDraft()
	app.syncPromptRecall()
	if got := recalled(); !slices.Equal(got, []string{"deploy the website"}) {
		t.Fatalf("Up in the other project gave %q", got)
	}
}
