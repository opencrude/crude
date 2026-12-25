package viewmodel

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"crude/internal/clientstate"
	"crude/workspace"
)

func configureComposerDraftTest(t *testing.T, app *App) {
	t.Helper()
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "client.db"))
	if err != nil {
		t.Fatal(err)
	}
	attachment, err := store.Acquire(t.Context(), "test", clientstate.AcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Bind the attached workspace's own key, as the shell does at startup, so
	// a later switch back reads the same record. Bare test apps have none.
	workspaceID := "workspace"
	if app.ws != nil {
		if id := draftWorkspaceID(app.ws); id != "" {
			workspaceID = id
		}
	}
	if err := app.ConfigureComposerDrafts(store, attachment, workspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		app.StopAsyncIO()
		app.composer.draftClient = nil
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
}

func TestComposerPrivateClientsSameSession(t *testing.T) {
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "clients.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sess := workspace.NewSession("same-session", t.TempDir(), nil, nil)
	for _, id := range []string{"one", "two"} {
		app := newFullTestApp(t)
		attachment, err := store.Acquire(t.Context(), id, clientstate.AcquireOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := app.ConfigureComposerDrafts(store, attachment, "same-workspace"); err != nil {
			t.Fatal(err)
		}
		app.ActiveSession = sess
		cmd := app.hydrateComposerDraftCmd()
		app.applyComposerDraft(cmd().(composerDraftLoadedMsg))
		app.composer.input.SetInput(id + " private draft")
		app.composer.input.UseReferenceIDs([]string{id + "-ref"})
		app.composer.input.SetCursorFlat(len(id))
		app.flushComposerDraft()
		if app.composer.draftErr != nil {
			t.Fatal(app.composer.draftErr)
		}
		// Prevent test cleanup from accessing the externally-owned closed Store.
		app.composer.draftClient = nil
	}
	for _, id := range []string{"one", "two"} {
		record, err := store.Load(id, 1, clientstate.Key{ClientID: id, WorkspaceID: "same-workspace", SessionID: sess.SessionID})
		if err != nil {
			t.Fatal(err)
		}
		if record.Draft.Text != id+" private draft" || record.Draft.Cursor != len(id) || len(record.Draft.RefIDs) != 1 || record.Draft.RefIDs[0] != id+"-ref" {
			t.Fatalf("cross-client state: %+v", record)
		}
	}
}

func TestComposerPrivateCASConflictPreservesExternalDraft(t *testing.T) {
	app := newFullTestApp(t)
	configureComposerDraftTest(t, app)
	c := app.composer.draftClient
	r := c.record("session")
	if _, err := r.load(c); err != nil {
		t.Fatal(err)
	}
	_, err := c.store.Save(t.Context(), clientstate.Put{ClientID: c.attachment.ClientID, Epoch: c.attachment.Epoch, RequestID: "other", Key: r.key, Draft: clientstate.Draft{Text: "external"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(clientstate.Draft{Text: "local"})
	if err := r.save(c, raw); !errors.Is(err, clientstate.ErrConflict) {
		t.Fatalf("save = %v", err)
	}
	if err := r.save(c, raw); !errors.Is(err, clientstate.ErrConflict) {
		t.Fatalf("retry silently overwrote conflict: %v", err)
	}
	record, err := c.store.Load(c.attachment.ClientID, c.attachment.Epoch, r.key)
	if err != nil || record.Draft.Text != "external" {
		t.Fatalf("external draft lost: %+v %v", record, err)
	}
}

// A core restart can publish a session again as a new object with the same ID.
// The draft keeps one owner and one store record, so leaving the workspace
// saves it and never conflicts with this client's own earlier save.
func TestComposerDraftSwitchFlushAfterSessionIsPublishedAgain(t *testing.T) {
	app := newFullTestApp(t)
	configureComposerDraftTest(t, app)
	dir := t.TempDir()
	before := workspace.NewSession("restarted", dir, nil, nil)
	app.ActiveSession = before
	app.applyComposerDraft(app.hydrateComposerDraftCmd()().(composerDraftLoadedMsg))
	app.composer.input.SetInput("typed before the restart")
	app.flushComposerDraft()
	if err := app.composer.draftErr; err != nil {
		t.Fatal(err)
	}

	after := workspace.NewSession(before.SessionID, dir, nil, nil)
	app.ActiveSession = after
	if cmd := app.hydrateComposerDraftCmd(); cmd != nil {
		app.applyComposerDraft(cmd().(composerDraftLoadedMsg))
	}
	if got := app.composer.input.Value(); got != "typed before the restart" {
		t.Fatalf("composer after the restart = %q", got)
	}
	app.composer.input.SetInput("typed after the restart")
	app.flushComposerDraft()
	if err := app.composer.draftErr; err != nil {
		t.Fatalf("draft flush after the restart: %v", err)
	}
	flush, err := app.prepareRemoteDraftFlush()
	if err != nil {
		t.Fatal(err)
	}
	if err := flush(); err != nil {
		t.Fatalf("workspace switch could not save the drafts: %v", err)
	}
	c := app.composer.draftClient
	record, err := c.store.Load(c.attachment.ClientID, c.attachment.Epoch, clientstate.Key{ClientID: c.attachment.ClientID, WorkspaceID: c.workspaceID, SessionID: before.SessionID})
	if err != nil || record.Draft.Text != "typed after the restart" {
		t.Fatalf("saved draft = %+v, %v", record.Draft, err)
	}
}

// Saving one session's draft uses that session's composer. The active
// composer's text is never written under another session.
func TestComposerDraftSaveForOtherSessionKeepsItsOwnText(t *testing.T) {
	app := newFullTestApp(t)
	configureComposerDraftTest(t, app)
	active := workspace.NewSession("active", t.TempDir(), nil, nil)
	other := workspace.NewSession("other", t.TempDir(), nil, nil)
	app.ActiveSession = active
	app.applyComposerDraft(app.hydrateComposerDraftCmd()().(composerDraftLoadedMsg))
	app.composer.input.SetInput("text for the active session")
	app.persistComposerDraftFor(other)
	app.composer.draftWrites.Wait()
	c := app.composer.draftClient
	record, err := c.store.Load(c.attachment.ClientID, c.attachment.Epoch, clientstate.Key{ClientID: c.attachment.ClientID, WorkspaceID: c.workspaceID, SessionID: other.SessionID})
	if err == nil && record.Draft.Text != "" {
		t.Fatalf("other session saved the active composer's text: %q", record.Draft.Text)
	}
	if err != nil && !errors.Is(err, clientstate.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestComposerPrivateBindingRejectsOldLoadAndEpoch(t *testing.T) {
	app := newFullTestApp(t)
	configureComposerDraftTest(t, app)
	sess := workspace.NewSession("same", t.TempDir(), nil, nil)
	app.ActiveSession = sess
	cmd := app.hydrateComposerDraftCmd()
	old := cmd().(composerDraftLoadedMsg)
	app.applyComposerDraft(old)
	app.composer.input.SetInput("old workspace")
	if err := app.ChangeComposerDraftWorkspace("new-workspace"); err != nil {
		t.Fatal(err)
	}
	cmd = app.hydrateComposerDraftCmd()
	app.applyComposerDraft(cmd().(composerDraftLoadedMsg))
	app.composer.input.SetInput("new workspace")
	app.applyComposerDraft(old)
	if app.composer.input.Value() != "new workspace" {
		t.Fatal("old namespace load overwrote new draft")
	}
	c := app.composer.draftClient
	if _, err := c.store.Acquire(t.Context(), c.attachment.ClientID, clientstate.AcquireOptions{Takeover: true, ExpectedEpoch: c.attachment.Epoch}); err != nil {
		t.Fatal(err)
	}
	app.flushComposerDraft()
	if !errors.Is(app.composer.draftErr, clientstate.ErrStaleEpoch) {
		t.Fatalf("stale attachment saved: %v", app.composer.draftErr)
	}
	app.composer.draftClient = nil
}
