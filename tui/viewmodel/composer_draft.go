package viewmodel

import (
	"bytes"
	"encoding/json"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/clientstate"
	"crude/tui/input"
	"crude/workspace"
)

const composerDraftIOTimeout = 2 * time.Second

// composerDraftSnapshot is client-private full editor state. Its local edit
// revision is independent of the store's CAS record revision.
type composerDraftSnapshot = clientstate.Draft
type composerDraftRefSpan = clientstate.RefSpan

// composerDraftIOError identifies the draft affected by a read or a write.
// The record is immutable identity, not permission to read storage on Update.
type composerDraftIOError struct {
	record  *composerDraftRecord
	reading bool
	err     error
}

func (e *composerDraftIOError) Error() string { return e.err.Error() }
func (e *composerDraftIOError) Unwrap() error { return e.err }

type composerDraftOwner struct {
	record       *composerDraftRecord
	epoch        uint64
	loadRevision uint64
	loading      bool
	input        *input.Model
	persisted    []byte
	inFlight     []byte
	queued       []byte
}

// composerDraftLoadedMsg carries a hydrated draft back to Update.
type composerDraftLoadedMsg struct {
	session         *workspace.Session
	epoch           uint64
	err             error
	text            string
	cursor          int
	selectionFrom   int
	selectionTo     int
	scroll          int
	revision        uint64
	requestRevision uint64
	refIDs          []string
	spans           []composerDraftRefSpan
	binding         *composerDraftClient
}

// composerDraftSavedMsg closes one in-flight save; a coalesced dirty flag
// re-arms the next save from Update (single-writer, ordered).
type composerDraftSavedMsg struct {
	session *workspace.Session
	epoch   uint64
	err     error
	raw     []byte
	binding *composerDraftClient
}

// maybeHydrateComposerDraft runs at session activation/Init, never from Paint.
// Warm editors are retained whole; cold drafts bind the destination reference
// store immediately and load persisted text off Update.
func (m *App) maybeHydrateComposerDraft() {
	m.runDetachedAsyncCmd(m.hydrateComposerDraftCmd())
}

func (m *App) hydrateComposerDraftCmd() tea.Cmd {
	if m.ActiveSession == m.composer.hydratedFor {
		return nil
	}
	if previous := m.composer.hydratedFor; previous != nil {
		m.persistComposerDraftFor(previous)
		m.Input.SuspendDraft()
		retained := m.Input
		m.draftOwner(previous).input = &retained
	}
	m.composer.draftEpoch++
	epoch := m.composer.draftEpoch
	m.composer.hydratedFor = m.ActiveSession
	sess := m.ActiveSession
	if sess == nil {
		m.Input = m.Input.NewDraft()
		return nil
	}
	owner := m.draftOwner(sess)
	if owner.input != nil {
		m.Input = *owner.input
		owner.input = nil
		m.Input.SetTheme(m.Theme)
		if m.Prompts != nil {
			m.Input.SetHistory(m.Prompts.Entries())
		}
		if !owner.loading || m.Input.DraftRevision() != owner.loadRevision {
			owner.loading = false
			return nil
		}
	} else {
		m.Input = m.Input.NewDraft()
		if store := m.RefStore(); store != nil {
			m.Input.SetReferenceStore(store)
		}
	}
	if m.composer.draftClient == nil {
		return nil
	}
	if owner.epoch == 0 {
		owner.epoch = epoch // save lifetime, not each activation's load epoch
	}
	owner.loading = true
	owner.loadRevision = m.Input.DraftRevision()
	requestRevision := owner.loadRevision
	client := m.composer.draftClient
	return func() tea.Msg { return loadComposerDraft(client, owner.record, sess, epoch, requestRevision) }
}

func (m *App) draftOwner(sess *workspace.Session) *composerDraftOwner {
	if m.composer.draftOwners == nil {
		m.composer.draftOwners = make(map[string]*composerDraftOwner)
	}
	owner := m.composer.draftOwners[sess.SessionID]
	if owner == nil {
		owner = &composerDraftOwner{}
		if m.composer.draftClient != nil {
			owner.record = m.composer.draftClient.record(sess.SessionID)
		}
		m.composer.draftOwners[sess.SessionID] = owner
	}
	return owner
}

// composerSession is the session whose draft m.Input holds: the hydrated
// session, or the active session before its first hydration.
func (m *App) composerSession() *workspace.Session {
	if m.composer.hydratedFor != nil {
		return m.composer.hydratedFor
	}
	return m.ActiveSession
}

// draftModel is the composer that holds the draft of the session with this ID:
// m.Input for the composer session, otherwise the retained composer, if any.
func (m *App) draftModel(sessionID string) *input.Model {
	if current := m.composerSession(); current != nil && current.SessionID == sessionID {
		return &m.Input
	}
	if owner := m.composer.draftOwners[sessionID]; owner != nil {
		return owner.input
	}
	return nil
}

// loadComposerDraftMsg reads one session's persisted draft. Split from the
// async wrapper so tests can exercise the DB round-trip synchronously.
func (m *App) loadComposerDraftMsg(sess *workspace.Session, epoch, requestRevision uint64) tea.Msg {
	if sess == nil || m.composer.draftClient == nil {
		return nil
	}
	return loadComposerDraft(m.composer.draftClient, m.draftOwner(sess).record, sess, epoch, requestRevision)
}

func loadComposerDraft(client *composerDraftClient, record *composerDraftRecord, sess *workspace.Session, epoch, requestRevision uint64) tea.Msg {
	raw, err := record.load(client)
	if err != nil {
		return composerDraftLoadedMsg{session: sess, epoch: epoch, requestRevision: requestRevision, binding: client, err: err}
	}
	var snap composerDraftSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return composerDraftLoadedMsg{session: sess, epoch: epoch, requestRevision: requestRevision, err: err, binding: client}
	}
	return composerDraftLoadedMsg{
		session:         sess,
		binding:         client,
		epoch:           epoch,
		text:            snap.Text,
		cursor:          snap.Cursor,
		selectionFrom:   snap.SelectionFrom,
		selectionTo:     snap.SelectionTo,
		scroll:          snap.Scroll,
		revision:        snap.Revision,
		refIDs:          snap.RefIDs,
		spans:           snap.Spans,
		requestRevision: requestRevision,
	}
}

// applyComposerDraft restores a loaded draft for the unchanged active owner.
// Missing references retain their exact IDs; no label-based repair is inferred.
func (m *App) applyComposerDraft(msg composerDraftLoadedMsg) {
	if msg.binding != m.composer.draftClient || msg.session == nil || m.ActiveSession != msg.session || msg.epoch != m.composer.draftEpoch {
		return
	}
	owner := m.draftOwner(msg.session)
	if owner.loadRevision != msg.requestRevision || m.Input.DraftRevision() != msg.requestRevision {
		return
	}
	if msg.err != nil {
		m.composer.draftErr = &composerDraftIOError{record: owner.record, reading: true, err: msg.err}
		m.flushAskChips(msg.session, true)
		return
	}
	if prior, ok := m.composer.draftErr.(*composerDraftIOError); ok && prior.record == owner.record && prior.reading {
		m.composer.draftErr = nil
	}
	owner.loading = false
	defer m.flushAskChips(msg.session, false)
	store := m.RefStore()
	text := msg.text
	if store != nil {
		m.Input.SetReferenceStore(store)
	}
	m.Input.SetValuePreserveReferences(text)
	m.Input.UseReferenceIDs(msg.refIDs)
	cursor := msg.cursor
	if n := len([]rune(text)); cursor < 0 || cursor > n {
		cursor = n
	}
	m.Input.SetCursorFlat(cursor)
	m.Input.SetSelection(msg.selectionFrom, msg.selectionTo)
	m.Input.SetScrollOffset(msg.scroll)
	if raw, err := json.Marshal(composerDraftSnapshot{Text: msg.text, RefIDs: msg.refIDs, Cursor: msg.cursor, SelectionFrom: msg.selectionFrom, SelectionTo: msg.selectionTo, Scroll: msg.scroll, Revision: msg.revision, Spans: msg.spans}); err == nil {
		owner.persisted = raw
	}
}

// persistComposerDraftIfChanged saves the draft asynchronously whenever the
// composer text diverges from the last persisted snapshot. At most one save
// is in flight; edits during flight coalesce into one follow-up save, so
// writes stay ordered without ever blocking the UI thread on SQLite.
func (m *App) persistComposerDraftIfChanged() {
	m.persistComposerDraftFor(m.ActiveSession)
}

func (m *App) persistComposerDraftFor(sess *workspace.Session) {
	if sess == nil || m.composer.draftClient == nil {
		return
	}
	// Save the session's own composer, never another session's text.
	model := m.draftModel(sess.SessionID)
	if model == nil {
		return
	}
	owner := m.draftOwner(sess)
	if owner.loading && model.DraftRevision() == owner.loadRevision {
		return // an unmodified loading projection is not an empty saved draft
	}
	snap, err := marshalComposerDraft(*model)
	if err != nil {
		m.composer.draftErr = &composerDraftIOError{record: owner.record, err: err}
		return
	}
	if bytes.Equal(snap, owner.persisted) || bytes.Equal(snap, owner.inFlight) {
		return
	}
	if len(owner.inFlight) != 0 {
		owner.queued = snap
		return
	}
	if bytes.Equal(snap, owner.queued) {
		owner.queued = nil
	}
	m.startComposerDraftSave(sess, owner, snap)
}

func (m *App) startComposerDraftSave(sess *workspace.Session, owner *composerDraftOwner, snap []byte) {
	if m.composer.draftStopping.Load() {
		owner.queued = append([]byte(nil), snap...)
		return
	}
	owner.inFlight = append([]byte(nil), snap...)
	client, record, epoch := m.composer.draftClient, owner.record, owner.epoch
	m.composer.draftWrites.Add(1)
	m.runDetachedAsyncCmd(func() tea.Msg {
		defer m.composer.draftWrites.Done()
		return saveComposerDraft(client, record, sess, epoch, snap)
	})
}

// saveComposerDraftMsg writes one draft snapshot. Split from the async
// wrapper so tests can exercise the write synchronously.
func (m *App) saveComposerDraftMsg(sess *workspace.Session, epoch uint64, snap []byte) tea.Msg {
	return saveComposerDraft(m.composer.draftClient, m.draftOwner(sess).record, sess, epoch, snap)
}

func saveComposerDraft(client *composerDraftClient, record *composerDraftRecord, sess *workspace.Session, epoch uint64, snap []byte) tea.Msg {
	err := record.save(client, snap)
	return composerDraftSavedMsg{session: sess, epoch: epoch, raw: snap, err: err, binding: client}
}

func (m *App) onComposerDraftSaved(msg composerDraftSavedMsg) {
	if msg.session == nil {
		return
	}
	owner := m.composer.draftOwners[msg.session.SessionID]
	if msg.binding != m.composer.draftClient || owner == nil || owner.epoch != msg.epoch || !bytes.Equal(owner.inFlight, msg.raw) {
		return
	}
	owner.inFlight = nil
	if msg.err != nil {
		m.composer.draftErr = &composerDraftIOError{record: owner.record, err: msg.err}
		if len(owner.queued) == 0 {
			owner.queued = append([]byte(nil), msg.raw...)
		}
		return
	}
	// A save for another session does not fix a failed read or write.
	if prior, ok := m.composer.draftErr.(*composerDraftIOError); ok && prior.record == owner.record && !prior.reading {
		m.composer.draftErr = nil
	}
	owner.persisted = append(owner.persisted[:0], msg.raw...)
	next := owner.queued
	owner.queued = nil
	if len(next) != 0 && !bytes.Equal(next, owner.persisted) {
		m.startComposerDraftSave(msg.session, owner, next)
	}
}

// flushComposerDraft is the teardown barrier. It waits for ordered async
// writes, then commits the latest full editor snapshot before the DB closes.
func (m *App) flushComposerDraft() {
	m.composer.draftStopping.Store(true)
	defer m.composer.draftStopping.Store(false)
	m.composer.draftWrites.Wait()
	if current := m.composerSession(); current != nil {
		m.draftOwner(current)
	}
	for id, owner := range m.composer.draftOwners {
		model := m.draftModel(id)
		if m.composer.draftClient == nil || model == nil || owner.loading && model.DraftRevision() == owner.loadRevision {
			continue
		}
		snap, err := marshalComposerDraft(*model)
		if err != nil {
			m.composer.draftErr = &composerDraftIOError{record: owner.record, err: err}
			return
		}
		if bytes.Equal(snap, owner.persisted) {
			continue
		}
		err = owner.record.save(m.composer.draftClient, snap)
		if err != nil {
			m.composer.draftErr = &composerDraftIOError{record: owner.record, err: err}
			return
		}
		owner.persisted = append(owner.persisted[:0], snap...)
		owner.inFlight, owner.queued = nil, nil
	}
	m.composer.draftErr = nil
}

func marshalComposerDraft(model input.Model) ([]byte, error) {
	from, to := model.InputSelectionRange()
	return json.Marshal(composerDraftSnapshot{Text: model.Value(), RefIDs: model.SnapshotReferenceIDs(),
		Cursor: model.CursorFlat(), SelectionFrom: from, SelectionTo: to, Scroll: model.ScrollOffset(),
		Revision: model.DraftRevision(), Spans: composerDraftRefSpans(model.RefRanges())})
}

// composerDraftRefSpans converts live chip ranges into persisted spans.
func composerDraftRefSpans(ranges []input.RefRange) []composerDraftRefSpan {
	if len(ranges) == 0 {
		return nil
	}
	out := make([]composerDraftRefSpan, len(ranges))
	for i, rr := range ranges {
		out[i] = composerDraftRefSpan{ID: rr.ID, Start: rr.Start, End: rr.End}
	}
	return out
}
