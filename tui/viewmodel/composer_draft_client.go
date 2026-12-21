package viewmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"

	"crude/internal/clientstate"
)

// composerDraftClient is this shell's private client profile bound to one
// workspace: composer drafts, editor recovery and view memory all live under
// it. The profile is the client's lifetime identity (its terminal or an
// explicit --client-profile) and is held exclusively, so concurrent shells
// never share it. The binding is immutable. Commands retain it rather than
// consulting mutable App state after a workspace/profile change. The caller
// owns Store lifetime.
type composerDraftClient struct {
	store       *clientstate.Store
	attachment  clientstate.Attachment
	workspaceID string

	// records has the one record for each session of this binding. Every
	// writer of a draft shares it, so the client never conflicts with its own
	// earlier save.
	recordsMu sync.Mutex
	records   map[string]*composerDraftRecord
}

type composerDraftRecord struct {
	// A new ordinary save cannot overtake the preceding privacy cleanup.
	clearPrevious func() error
	mu            sync.Mutex
	key           clientstate.Key
	known         bool
	forgotten     bool
	revision      uint64
	pending       *clientstate.Put
}

func (c *composerDraftClient) record(sessionID string) *composerDraftRecord {
	c.recordsMu.Lock()
	defer c.recordsMu.Unlock()
	if r := c.records[sessionID]; r != nil {
		return r
	}
	if c.records == nil {
		c.records = make(map[string]*composerDraftRecord)
	}
	r := &composerDraftRecord{key: clientstate.Key{ClientID: c.attachment.ClientID, WorkspaceID: c.workspaceID, SessionID: sessionID}}
	c.records[sessionID] = r
	return r
}

// privateBoundary publishes a fresh writer without waiting for an old disk
// operation on Update. Even if the switch is reversed before cleanup runs,
// the first save joins that same cleanup and old commands stay retired.
func (c *composerDraftClient) privateBoundary(old *composerDraftRecord) *composerDraftRecord {
	next := &composerDraftRecord{key: old.key, clearPrevious: sync.OnceValue(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), composerDraftIOTimeout)
		defer cancel()
		return old.forget(c, ctx)
	})}
	c.recordsMu.Lock()
	c.records[old.key.SessionID] = next
	c.recordsMu.Unlock()
	return next
}

// ConfigureComposerDrafts installs an explicitly acquired private profile. It
// never reads or converts session runtime state. Call off Update: rebinding is
// a teardown barrier and can perform bounded storage I/O.
func (m *App) ConfigureComposerDrafts(store *clientstate.Store, attachment clientstate.Attachment, workspaceID string) error {
	if store == nil || attachment.ClientID == "" || attachment.Epoch == 0 || workspaceID == "" {
		return clientstate.ErrInvalid
	}
	m.flushComposerDraft()
	if m.composer.draftErr != nil {
		return m.composer.draftErr
	}
	m.composer.draftClient = &composerDraftClient{store: store, attachment: attachment, workspaceID: workspaceID}
	m.composer.draftOwners = nil
	m.composer.hydratedFor = nil
	m.composer.draftEpoch++
	// The same private profile carries this client's view memory.
	m.loadViewMemoryNow()
	return nil
}

// ChangeComposerDraftWorkspace must precede destination session activation.
// A failed flush leaves the old binding intact; attachment release is the
// application owner's responsibility after its final StopAsyncIO barrier.
func (m *App) ChangeComposerDraftWorkspace(workspaceID string) error {
	c := m.composer.draftClient
	if c == nil {
		return nil
	}
	if workspaceID == c.workspaceID {
		return nil
	}
	return m.ConfigureComposerDrafts(c.store, c.attachment, workspaceID)
}

func (r *composerDraftRecord) read(c *composerDraftClient, ctx context.Context) (clientstate.Record, error) {
	record, err := c.store.LoadContext(ctx, c.attachment.ClientID, c.attachment.Epoch, r.key)
	if errors.Is(err, clientstate.ErrNotFound) {
		err = nil
	}
	if err == nil {
		r.known, r.revision = true, record.Revision
	}
	return record, err
}

// empty checks an unresolved private draft on the same lane as load and save.
func (r *composerDraftRecord) empty(ctx context.Context, c *composerDraftClient) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c == nil || r.pending != nil || r.forgotten {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, composerDraftIOTimeout)
	defer cancel()
	record, err := r.read(c, ctx)
	d := record.Draft
	return err == nil && d.Text == "" && len(d.RefIDs) == 0 && len(d.Spans) == 0
}

func (r *composerDraftRecord) load(c *composerDraftClient) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), composerDraftIOTimeout)
	defer cancel()
	record, err := r.read(c, ctx)
	if err != nil {
		return nil, err
	}
	return json.Marshal(record.Draft)
}

func (r *composerDraftRecord) save(c *composerDraftClient, raw []byte) error {
	if r == nil || c == nil {
		return clientstate.ErrInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.clearPrevious != nil {
		if err := r.clearPrevious(); err != nil {
			return err
		}
	}
	if r.forgotten {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), composerDraftIOTimeout)
	defer cancel()
	if !r.known {
		if _, err := r.read(c, ctx); err != nil {
			return err
		}
	}
	// Resolve an uncertain prior write with its original immutable request before
	// attempting newer text. Replaying the receipt cannot repeat the old effect.
	if r.pending != nil {
		record, err := c.store.Save(ctx, *r.pending)
		if err != nil {
			return err
		}
		prior, _ := json.Marshal(r.pending.Draft)
		r.revision, r.pending = record.Revision, nil
		if bytes.Equal(prior, raw) {
			return nil
		}
	}
	var draft clientstate.Draft
	if err := json.Unmarshal(raw, &draft); err != nil {
		return err
	}
	r.pending = &clientstate.Put{ClientID: c.attachment.ClientID, Epoch: c.attachment.Epoch,
		RequestID: fmt.Sprintf("composer-%016x%016x", rand.Uint64(), rand.Uint64()),
		Key:       r.key, ExpectedRevision: r.revision, Draft: draft}
	record, err := c.store.Save(ctx, *r.pending)
	if err != nil {
		return err
	}
	r.revision, r.pending = record.Revision, nil
	return nil
}

func (r *composerDraftRecord) forget(c *composerDraftClient, ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.clearPrevious != nil {
		_ = r.clearPrevious()
	}
	r.forgotten = true
	r.pending = nil
	return c.store.ForgetDraft(ctx, c.attachment.ClientID, c.attachment.Epoch, r.key)
}
