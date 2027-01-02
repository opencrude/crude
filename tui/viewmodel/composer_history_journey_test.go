package viewmodel

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/internal/providersim"
	"crude/tui/input"
	"crude/types/setting"
	"crude/workspace"
)

func TestComposerSessionSwitchOwnsDraftAndReferenceLifecycle(t *testing.T) {
	app := newFullTestApp(t)
	first := workspace.NewSession("first", t.TempDir(), nil, nil)
	second := workspace.NewSession("second", t.TempDir(), nil, nil)
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"first": first, "second": second}
	app.AddOrchestrator("first")
	if app.composer.hydratedFor != first {
		t.Fatal("real session activation did not bind the composer lifecycle")
	}
	ref, err := first.RefStore.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "first exact attachment"})
	if err != nil {
		t.Fatal(err)
	}
	app.composer.input.InsertReference(ref)
	app.composer.input, _, _ = app.composer.input.Update(tea.PasteMsg{Content: " first draft"}, false, false)
	text := app.composer.input.Value()
	// Caret and selection sit in the prose after the chip; the chip itself
	// is one unit that a caret or selection edge cannot enter.
	chipEnd := len([]rune(ref.DisplayName()))
	app.composer.input.SetCursorFlat(chipEnd + 3)
	app.composer.input.SetSelection(chipEnd+1, chipEnd+3)
	app.AddOrchestrator("second")
	if app.composer.input.Value() != "" || len(app.composer.input.PromptReferences()) != 0 {
		t.Fatal("new session inherited another session's draft or attachments")
	}
	app.composer.input.SetInput("second draft")
	app.switchToAgentView("first")
	start, end := app.composer.input.InputSelectionRange()
	if app.composer.input.Value() != text || app.composer.input.CursorFlat() != chipEnd+3 || start != chipEnd+1 || end != chipEnd+3 || !slices.Equal(app.composer.input.ReferencedIDs(), []string{ref.ID}) {
		t.Fatalf("switch lost first draft state: text=%q cursor=%d selection=%d:%d refs=%v", app.composer.input.Value(), app.composer.input.CursorFlat(), start, end, app.composer.input.ReferencedIDs())
	}
	// Repaint and background tab synchronization must not load an older draft.
	app.syncAgentWindowTabs()
	app.paintShellFrame()
	if app.composer.input.Value() != text {
		t.Fatal("background sync replaced retained draft")
	}
	app.composer.input.ClearInputSelection()
	app.composer.input, _, _ = app.composer.input.Update(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}, false, false)
	if app.composer.input.Value() != ref.DisplayName() {
		t.Fatalf("session activation destroyed undo history: %q", app.composer.input.Value())
	}
	app.switchToAgentView("second")
	if app.composer.input.Value() != "second draft" {
		t.Fatal("returning lost the second draft")
	}
}

func TestComposerColdLoadAndInactiveFlushRespectLatestDraft(t *testing.T) {
	app := newFullTestApp(t)
	configureComposerDraftTest(t, app)
	db, err := sessiondb.OpenAndMigrate(filepath.Join(t.TempDir(), "draft.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.composer.draftWrites.Wait(); _ = db.Close() })
	if err := sessiondb.Create(db, sessiondb.SessionMeta{ID: "first", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	first := workspace.NewSession("first", t.TempDir(), db, nil)
	second := workspace.NewSession("second", t.TempDir(), nil, nil)
	saved, err := json.Marshal(composerDraftSnapshot{Text: "saved draft", Cursor: 4})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.composer.draftOwner(first).record.save(app.composer.draftClient, saved); err != nil {
		t.Fatal(err)
	}
	app.ActiveSession = first
	load := app.hydrateComposerDraftCmd()
	old := load().(composerDraftLoadedMsg)
	app.ActiveSession = second
	app.hydrateComposerDraftCmd()
	app.flushComposerDraft()
	raw, err := app.composer.draftOwner(first).record.load(app.composer.draftClient)
	if err != nil || !bytes.Equal(raw, saved) {
		t.Fatal("unresolved cold load overwrote the saved draft with an empty projection")
	}
	app.ActiveSession = first
	load = app.hydrateComposerDraftCmd()
	app.applyComposerDraft(old)
	if app.composer.input.Value() != "" {
		t.Fatal("previous activation's load overwrote replacement owner")
	}
	app.applyComposerDraft(load().(composerDraftLoadedMsg))
	if app.composer.input.Value() != "saved draft" {
		t.Fatal("cold load was not retried after returning to the session")
	}
	// Leave a newer save queued behind a completed but not UI-acknowledged write.
	acknowledgements := make(chan tea.Msg, 8)
	restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) { acknowledgements <- msg })
	defer restore()
	app.composer.input.SetInput("first edit")
	app.persistComposerDraftIfChanged()
	app.composer.draftWrites.Wait()
	app.composer.input.SetInput("latest exact edit")
	app.persistComposerDraftIfChanged()
	app.ActiveSession = second
	app.hydrateComposerDraftCmd()
	app.flushComposerDraft()
	raw, err = app.composer.draftOwner(first).record.load(app.composer.draftClient)
	var snapshot composerDraftSnapshot
	if err != nil || json.Unmarshal(raw, &snapshot) != nil || snapshot.Text != "latest exact edit" {
		t.Fatalf("teardown lost inactive queued edit: %s err=%v", raw, err)
	}
	select {
	case msg := <-acknowledgements:
		app.onComposerDraftSaved(msg.(composerDraftSavedMsg))
	default:
	}
	if len(app.composer.draftOwner(first).inFlight) != 0 || len(app.composer.draftOwner(first).queued) != 0 {
		t.Fatal("late acknowledgement restarted a flushed save")
	}
}

func TestComposerFailedSaveKeepsNewerQueuedSnapshot(t *testing.T) {
	app := newFullTestApp(t)
	sess := workspace.NewSession("owner", t.TempDir(), nil, nil)
	owner := app.composer.draftOwner(sess)
	owner.epoch, owner.inFlight, owner.queued = 1, []byte("old"), []byte("new")
	app.onComposerDraftSaved(composerDraftSavedMsg{session: sess, epoch: 1, raw: []byte("old"), err: errors.New("disk full")})
	if string(owner.queued) != "new" {
		t.Fatal("failed older save overwrote newer queued draft")
	}
}

func TestComposerSessionSwitchDoesNotConsumeAnotherPendingPaste(t *testing.T) {
	for _, oldFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(oldFirst), func(t *testing.T) {
			app := newFullTestApp(t)
			first := workspace.NewSession("first", t.TempDir(), nil, nil)
			second := workspace.NewSession("second", t.TempDir(), nil, nil)
			wsOf(app).SessionsByAgent = map[string]*workspace.Session{"first": first, "second": second}
			app.AddOrchestrator("first")
			app.composer.input.SetInput("old draft ")
			_, old := app.Update(tea.PasteMsg{Content: strings.Repeat("old paste\n", 600)})
			app.AddOrchestrator("second")
			app.composer.input.SetInput("keep this ")
			_, next := app.Update(tea.PasteMsg{Content: strings.Repeat("new paste\n", 600)})
			if old == nil || next == nil {
				t.Fatal("fixture did not produce independent pending pastes")
			}
			if oldFirst {
				_, _ = app.Update(old())
				_, _, event := app.composer.input.Update(tea.KeyPressMsg{Code: tea.KeyEnter}, false, false)
				if _, ok := event.(input.PastePendingEvent); !ok {
					t.Fatal("stale result consumed the new session's pending paste/send barrier")
				}
				_, _ = app.Update(next())
			} else {
				_, _ = app.Update(next())
				_, _ = app.Update(old())
			}
			refs := app.composer.input.PromptReferences()
			if len(refs) != 1 || refs[0].SessionID != "second" || !strings.HasPrefix(app.composer.input.Value(), "keep this ") {
				t.Fatalf("replacement paste lost its owner: text=%q refs=%+v", app.composer.input.Value(), refs)
			}
		})
	}
}

func TestPromptHistoryRecallFencesPointerEditsAndColdHydration(t *testing.T) {
	for _, kind := range []string{"cursor", "selection", "cold load"} {
		t.Run(kind, func(t *testing.T) {
			app := newFullTestApp(t)
			app.ActiveSession = workspace.NewSession("owner", t.TempDir(), nil, nil)
			app.hydrateComposerDraftCmd()
			app.composer.input.SetInput("original draft")
			prior := composerDraftLoadedMsg{session: app.ActiveSession, epoch: app.composer.draftEpoch, requestRevision: app.composer.input.DraftRevision(), text: "old saved draft"}
			app.composer.draftOwner(app.ActiveSession).loadRevision = prior.requestRevision
			entry := prompthistory.Entry{Text: "[notes]", Attachments: []prompthistory.Attachment{{Start: 0, End: 7, Reference: sessiondb.Reference{ID: "notes", Kind: sessiondb.KindPastedText, Label: "[notes]", Content: "exact notes"}}}}
			cmd := app.recallPrompt(app.composer.input.RecallPrompt(entry))
			result := cmd().(promptHistoryRestoredMsg)
			switch kind {
			case "cursor":
				app.composer.input.SetCursorFlat(2)
			case "selection":
				app.composer.input.SetSelection(1, 4)
			case "cold load":
				app.applyComposerDraft(prior)
			}
			app.applyPromptHistory(result)
			if kind == "cold load" {
				if len(app.composer.input.PromptReferences()) != 1 {
					t.Fatal("old disk hydration cancelled the explicit history recall")
				}
			} else if app.composer.input.Value() != "original draft" {
				t.Fatal("late recall overwrote pointer-modified draft")
			}
		})
	}
}

func TestHistoryRecallToActualProviderRetainsMixedContent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	imagePath := filepath.Join(t.TempDir(), "source.png")
	if err := os.WriteFile(imagePath, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	entry := prompthistory.Entry{Text: "inspect [image] and [notes] with literal [Pasted IMG1]"}
	entry.Attachments = []prompthistory.Attachment{
		{Start: 8, End: 15, Reference: sessiondb.Reference{ID: "image", Kind: sessiondb.KindPastedImage, Label: "[image]", Mime: "image/png", FilePath: imagePath}},
		{Start: 20, End: 27, Reference: sessiondb.Reference{ID: "notes", Kind: sessiondb.KindPastedText, Label: "[notes]", Content: "EXACT-NOTES-CONTENT"}},
	}
	historyPath := filepath.Join(home, "history.json")
	store := prompthistory.New()
	store.Record(entry.Text, time.Now(), entry.Attachments...)
	if err := store.Save(historyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(imagePath); err != nil {
		t.Fatal(err)
	}
	store, err := prompthistory.LoadFile(historyPath)
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan providersim.Request, 2)
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		requests <- r
		return simulatedAnswer("Received exact media.")
	})
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	wsOf(app).RootPath, wsOf(app).WorkspaceDir = t.TempDir(), t.TempDir()
	wsOf(app).SessionsByID, wsOf(app).SessionsByAgent = make(map[string]*workspace.Session), make(map[string]*workspace.Session)
	wsOf(app).SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
	cfg := testAccountConfig()
	account := cfg.Accounts["test"]
	account.Connection.ProviderURL = server.BaseURL(providersim.Chat)
	cfg.Accounts["test"] = account
	cfg.Agents.Enabled = false
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	category := profile.Categories[session.CategoryDefault]
	category.ModelModalities = []string{provider.ModalityImage}
	profile.Categories[session.CategoryDefault] = category
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
	owner, err := wsOf(app).CreateSession(cfg, home)
	if err != nil {
		t.Fatal(err)
	}
	defer wsOf(app).CloseAllSessions()
	sender := &recoveryJourneySender{events: make(chan AgentMsg, 512)}
	orch, err := wsOf(app).StartOrchestrator(owner.SessionID, sender)
	if err != nil {
		t.Fatal(err)
	}
	defer app.ws.CloseAgent(orch.ID)
	app.AddOrchestrator(orch.ID)
	entries := store.Entries()
	for i := range entries {
		entries[i].Project = app.ws.RootPath()
	}
	store.InstallReplica(entries)
	app.SetPromptHistory(store)
	_, recall := app.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	runAppCommand(t, app, recall)
	app.paintShellFrame()
	if len(app.composer.input.PromptReferences()) != 2 {
		t.Fatal("history was not recalled through actual Up entry point")
	}
	_, edit := app.Update(tea.PasteMsg{Content: " edited"})
	runAppCommand(t, app, edit)
	_, send := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, send)
	var request providersim.Request
	select {
	case request = <-requests:
	case <-time.After(5 * time.Second):
		t.Fatal("recalled prompt did not reach the actual provider")
	}
	var text strings.Builder
	images := 0
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		text.WriteString(simulatedText(message.Parts))
		for _, part := range message.Parts {
			if part.Kind == providersim.PartImage {
				images++
				want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes())
				if part.ImageURL != want {
					t.Fatal("provider received altered media bytes")
				}
			}
		}
	}
	if images != 1 || !strings.Contains(text.String(), "EXACT-NOTES-CONTENT") || !strings.Contains(text.String(), "literal [Pasted IMG1] edited") {
		t.Fatalf("mixed-content submission degraded: images=%d exactNotes=%t", images, strings.Contains(text.String(), "EXACT-NOTES-CONTENT"))
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case event := <-sender.events:
			_, _ = app.Update(event)
			if event.Type == "done" {
				entries := app.composer.history.Entries()
				if len(entries[len(entries)-1].Attachments) != 2 {
					t.Fatal("accepted resubmission lost attachment history")
				}
				return
			}
		case <-deadline:
			t.Fatal("recalled request did not finish")
		}
	}
}
