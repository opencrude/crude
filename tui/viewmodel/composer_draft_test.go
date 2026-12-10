package viewmodel

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"crude/agent/sessiondb"
	captypes "crude/types/capability"
	"crude/workspace"

	tea "charm.land/bubbletea/v2"
)

// TestMaybeHydrateComposerDraftClearsOnSwitch guards leak prevention: the
// moment the active-session pointer changes, the composer clears BEFORE any
// async load completes, so one session's draft can never flash into another.
func TestMaybeHydrateComposerDraftClearsOnSwitch(t *testing.T) {
	app := newFullTestApp(t)
	sessA := workspace.NewSession("a", t.TempDir(), nil, nil)
	sessB := workspace.NewSession("b", t.TempDir(), nil, nil)

	app.ActiveSession = sessA
	app.composer.input.SetInput("session A draft")
	app.maybeHydrateComposerDraft()
	if got := app.composer.input.Value(); got != "" {
		t.Fatalf("hydration must clear the composer on switch, got %q", got)
	}
	if app.composer.hydratedFor != sessA {
		t.Fatal("hydration watermark must track the active session")
	}

	app.maybeHydrateComposerDraft() // same pointer → no-op
	if got := app.composer.input.Value(); got != "" {
		t.Fatalf("repeated hydration must stay inert, got %q", got)
	}

	app.ActiveSession = sessB
	app.composer.input.SetInput("stale")
	app.maybeHydrateComposerDraft()
	if got := app.composer.input.Value(); got != "" {
		t.Fatalf("draft leaked across sessions: %q", got)
	}
}

// TestComposerDraftRoundTripWithDB exercises save→load→apply against a real
// SQLite session DB: text plus chip spans persist. Missing backing references
// remain visible with their exact IDs/spans until explicit repair or detach.
func TestComposerDraftRoundTripWithDB(t *testing.T) {
	db, err := sessiondb.OpenAndMigrate(filepath.Join(t.TempDir(), "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sessiondb.Create(db, sessiondb.SessionMeta{ID: "roundtrip", ProjectPath: t.TempDir(), ProjectName: "test", Model: "test", Provider: "test", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}

	app := newFullTestApp(t)
	configureComposerDraftTest(t, app)
	sess := workspace.NewSession("roundtrip", t.TempDir(), db, nil)
	app.ActiveSession = sess
	app.composer.input.SetReferenceStore(sess.RefStore)

	refKeep, err := sess.RefStore.CreateReference(sessiondb.CreateRequest{
		Kind:  sessiondb.KindSelectedFile,
		Title: "keep.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	refGhost, err := sess.RefStore.CreateReference(sessiondb.CreateRequest{
		Kind:  sessiondb.KindSelectedFile,
		Title: "ghost.txt",
	})
	if err != nil {
		t.Fatal(err)
	}

	draft := refKeep.DisplayName() + " mid " + refGhost.DisplayName() + " tail"
	app.composer.input.SetInput(draft)
	request, err := sessiondb.NewCapabilityMention(captypes.MentionTarget{
		Kind: captypes.KindSkill, ID: "review", Scope: captypes.ScopeWorkspace, Revision: strings.Repeat("a", 64),
	}, "review")
	if err != nil {
		t.Fatal(err)
	}
	mention, err := sess.RefStore.CreateReference(request)
	if err != nil {
		t.Fatal(err)
	}
	app.composer.input.AttachReference(mention)
	draft = app.composer.input.Value()
	snap, err := json.Marshal(composerDraftSnapshot{
		Text:   app.composer.input.Value(),
		RefIDs: app.composer.input.ReferencedIDs(),
		Cursor: 4,
		Spans:  composerDraftRefSpans(app.composer.input.RefRanges()),
	})
	if err != nil {
		t.Fatal(err)
	}
	app.composer.draftEpoch = 1
	app.composer.hydratedFor = sess
	app.composer.draftOwner(sess).epoch = 1
	app.composer.draftOwner(sess).loadRevision = app.composer.input.DraftRevision()
	if _, ok := app.composer.saveDraftMsg(sess, 1, snap).(composerDraftSavedMsg); !ok {
		t.Fatal("save must acknowledge with composerDraftSavedMsg")
	}

	// The ghost attachment is deleted elsewhere before rehydration.
	if err := sess.RefStore.DeleteReference(refGhost.ID); err != nil {
		t.Fatal(err)
	}

	loaded := app.composer.loadDraftMsg(sess, 1, app.composer.input.DraftRevision())
	lm, ok := loaded.(composerDraftLoadedMsg)
	if !ok {
		t.Fatalf("load returned %T, want composerDraftLoadedMsg", loaded)
	}
	app.applyComposerDraft(lm)

	want := draft
	if got := app.composer.input.Value(); got != want {
		t.Fatalf("hydrated draft = %q, want exact unresolved text %q", got, want)
	}
	// Snapshot IDs are a sorted set; random reference IDs carry no creation order.
	ids := app.composer.input.SnapshotReferenceIDs()
	wantIDs := []string{refKeep.ID, refGhost.ID, mention.ID}
	slices.Sort(wantIDs)
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("hydrated references = %v, want exact original IDs", ids)
	}
	if cursor := app.composer.input.CursorFlat(); cursor < 0 || cursor > len([]rune(want)) {
		t.Fatalf("hydrated caret %d out of bounds for %d runes", cursor, len([]rune(want)))
	}
}

func TestComposerDraftLateSaveAndLoadCannotCrossOwnerEpoch(t *testing.T) {
	app := newFullTestApp(t)
	first := workspace.NewSession("first", t.TempDir(), nil, nil)
	second := workspace.NewSession("second", t.TempDir(), nil, nil)
	app.ActiveSession = second
	app.composer.hydratedFor = second
	app.composer.draftEpoch = 2
	app.composer.draftOwner(first).epoch = 1
	app.composer.draftOwner(first).inFlight = []byte("old")
	app.composer.input.SetInput("new owner draft")

	app.onComposerDraftSaved(composerDraftSavedMsg{session: first, epoch: 1, raw: []byte("other")})
	if len(app.composer.draftOwner(first).inFlight) == 0 || app.composer.input.Value() != "new owner draft" {
		t.Fatal("stale save result mutated replacement owner state")
	}
	app.applyComposerDraft(composerDraftLoadedMsg{session: first, epoch: 1, text: "old owner draft", revision: 1})
	if app.composer.input.Value() != "new owner draft" {
		t.Fatal("stale load result overwrote replacement owner draft")
	}
}

func TestComposerDraftHydrationRejectsEditClearABA(t *testing.T) {
	app := newFullTestApp(t)
	sess := workspace.NewSession("owner", t.TempDir(), nil, nil)
	app.ActiveSession = sess
	app.composer.hydratedFor = sess
	app.composer.draftEpoch = 4
	owner := app.composer.draftOwner(sess)
	owner.epoch = 4
	owner.loadRevision = app.composer.input.DraftRevision()
	requestRevision := owner.loadRevision
	app.composer.input.SetInput("typed then cleared")
	app.composer.input.ClearInput()
	app.applyComposerDraft(composerDraftLoadedMsg{session: sess, epoch: 4, requestRevision: requestRevision, text: "stale"})
	if app.composer.input.Value() != "" {
		t.Fatal("late hydration overwrote an explicit edit/clear ABA")
	}
}

func TestComposerDraftCursorSelectionScrollOnlyChangesPersistAndFlush(t *testing.T) {
	db, err := sessiondb.OpenAndMigrate(filepath.Join(t.TempDir(), "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sessiondb.Create(db, sessiondb.SessionMeta{ID: "owner", ProjectPath: t.TempDir(), ProjectName: "test", Model: "test", Provider: "test", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	app := newFullTestApp(t)
	configureComposerDraftTest(t, app)
	sess := workspace.NewSession("owner", t.TempDir(), db, nil)
	app.ActiveSession, app.composer.hydratedFor, app.composer.draftEpoch = sess, sess, 1
	app.composer.draftOwner(sess).epoch = 1
	app.composer.input.SetInput("one two three four five")
	app.composer.input.SetCursorFlat(7)
	app.composer.input.SetSelection(4, 7)
	app.composer.input.SetScrollOffset(1)
	app.flushComposerDraft()
	raw, err := app.composer.draftOwner(sess).record.load(app.composer.draftClient)
	if err != nil {
		t.Fatal(err)
	}
	var got composerDraftSnapshot
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != app.composer.input.Value() || got.Cursor != 7 || got.SelectionFrom != 4 || got.SelectionTo != 7 {
		t.Fatalf("incomplete full-editor snapshot: %+v", got)
	}
}

// loadDraftMsg reads one session's persisted draft. Split from the
// async wrapper so tests can exercise the DB round-trip synchronously.
func (c *composerFeature) loadDraftMsg(sess *workspace.Session, epoch, requestRevision uint64) tea.Msg {
	if sess == nil || c.draftClient == nil {
		return nil
	}
	return loadComposerDraft(c.draftClient, c.draftOwner(sess).record, sess, epoch, requestRevision)
}

// saveDraftMsg writes one draft snapshot. Split from the async
// wrapper so tests can exercise the write synchronously.
func (c *composerFeature) saveDraftMsg(sess *workspace.Session, epoch uint64, snap []byte) tea.Msg {
	return saveComposerDraft(c.draftClient, c.draftOwner(sess).record, sess, epoch, snap)
}
