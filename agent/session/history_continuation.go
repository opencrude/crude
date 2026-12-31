package session

import (
	"context"
	"errors"
	"os"
	"strings"

	"crude/agent/harness"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/sessionimport"
	"crude/agent/turnloop"
	"crude/types/setting"
)

var errOriginalUnavailable = errors.New("the original session cannot be verified")

// ContinueHistory changes only the root connection. A settings change cannot
// interleave with turn admission, queued input or another route decision.
func (s *Session) ContinueHistory(ctx context.Context, index *sessionimport.Index, dir, root, account, model string, original bool, revision uint64) (SettingsSnapshotSet, error) {
	if account == "" || model == "" {
		return SettingsSnapshotSet{}, errOriginalUnavailable
	}
	// A shutdown lease also excludes unrelated background work, including
	// the initial collaboration scan. Reserve only the settings lifetime,
	// input admission and turn gates required by this mutation.
	if err := s.beginSessionControlOperation(); err != nil {
		return SettingsSnapshotSet{}, err
	}
	defer s.endSettingsOperation()
	release, err := s.BeginHistoryRestoreLease(ctx)
	if err != nil {
		return SettingsSnapshotSet{}, err
	}
	defer release()
	if !s.turnGate.TryLock() {
		return SettingsSnapshotSet{}, errors.New("a turn is active")
	}
	defer s.turnGate.Unlock()
	if len(s.QueuedInputs()) != 0 {
		return SettingsSnapshotSet{}, errors.New("queued input awaits admission")
	}
	if s.closing.Load() != 0 || s.db == nil {
		return SettingsSnapshotSet{}, ErrSettingsSessionClosing
	}
	source, ok, err := sessiondb.LoadImported(ctx, s.db)
	if err != nil {
		return SettingsSnapshotSet{}, err
	}
	if !ok {
		return SettingsSnapshotSet{}, errOriginalUnavailable
	}
	s.mu.Lock()
	current := s.settingsSnapshotSetLocked()
	cfg := s.cfg
	s.mu.Unlock()
	if current.Revision != revision {
		return SettingsSnapshotSet{}, errors.New("the session settings changed")
	}
	p, err := cfg.providerForCategory(CategoryConfig{AccountID: account, Model: model})
	if err != nil {
		return SettingsSnapshotSet{}, err
	}
	if p.IsDriven() || original && !p.IsExternalAgent() {
		return SettingsSnapshotSet{}, errOriginalUnavailable
	}
	if !original && p.IsExternalAgent() {
		addr, err := p.AgentAddress()
		if err != nil {
			return SettingsSnapshotSet{}, err
		}
		if sourceProgram(source.Source, addr) {
			return SettingsSnapshotSet{}, errOriginalUnavailable
		}
	}
	var undo func() error
	if original {
		if !sessionimport.SameFolder(source.Workspace, root) {
			return SettingsSnapshotSet{}, errOriginalUnavailable
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			return SettingsSnapshotSet{}, errOriginalUnavailable
		}
		store, err := historyStore(dir, source)
		if err != nil || store == "" {
			return SettingsSnapshotSet{}, errOriginalUnavailable
		}
		e, err := index.ImportedEntry(source.Source, store, source.SourceSessionID)
		if err != nil {
			return SettingsSnapshotSet{}, err
		}
		addr, err := p.AgentAddress()
		if err != nil {
			return SettingsSnapshotSet{}, err
		}
		last, err := importedLastMessage(ctx, dir, s.sessionID)
		if err != nil {
			return SettingsSnapshotSet{}, err
		}
		bindings := harness.Default().Bindings
		b, exists := bindings.Get(s.sessionID, "", addr.ID())
		if !exists {
			b = harness.Binding{Agent: addr.ID(), Cwd: root, Session: e.ID, Imported: true, Synced: last, Original: &harness.Original{Source: e.Source, Store: e.Store, Locator: e.Locator, AccountID: account, Digest: source.Digest}}
		}
		if b.Original == nil || b.Original.Store != store || b.Original.Locator != e.Locator || b.Session != e.ID || b.Cwd != root {
			return SettingsSnapshotSet{}, errOriginalUnavailable
		}
		digest, err := harness.VerifyOriginal(ctx, b, p)
		if err != nil {
			return SettingsSnapshotSet{}, err
		}
		if digest != b.Original.Digest {
			return SettingsSnapshotSet{}, sessionimport.ErrSourceChanged
		}
		undo, err = bindings.ClaimOriginal(s.sessionID, b)
		if err != nil {
			return SettingsSnapshotSet{}, err
		}
	}
	fail := func(err error) (SettingsSnapshotSet, error) {
		if undo != nil {
			err = errors.Join(err, undo())
		}
		return SettingsSnapshotSet{}, err
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if err := s.invalidateGoalHandover("Session settings or inherited controls changed."); err != nil {
		return fail(err)
	}
	s.delegationMu.Lock()
	defer s.delegationMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing.Load() != 0 || s.settingsRevision != revision {
		return fail(ErrSettingsSessionClosing)
	}
	form := current.Effective
	form.SessionOverrides = current.Overrides
	if form.SessionOverrides == nil {
		form.SessionOverrides = map[string]setting.Category{}
	}
	key := CategoryDefault
	if form.SessionMainAgent != "" {
		key = "root/" + form.SessionMainAgent
	}
	category := form.SessionOverrides[key]
	category.AccountID = account
	category.Model = model
	category.PersistentFor = ""
	form.SessionOverrides[key] = category
	if err := s.saveSettingsLocked(form); err != nil {
		return fail(err)
	}
	return s.settingsSnapshotSetLocked(), nil
}

func historyStore(dir string, source sessiondb.ImportedSource) (string, error) {
	ledger, err := readImportLedger(dir)
	if err != nil {
		return "", err
	}
	prefix := importKey(source.Source, source.SourceSessionID) + "\x00"
	store := ""
	for key, entry := range ledger.Entries {
		if entry.Session != source.SessionID || entry.Pending || entry.Digest != source.Digest || !strings.HasPrefix(key, prefix) {
			continue
		}
		if store != "" {
			return "", errOriginalUnavailable
		}
		store = strings.TrimPrefix(key, prefix)
	}
	return store, nil
}

// sourceProgram uses the same registry IDs and explicit store overrides as
// discovery. A display label or an unrelated ACP account proves nothing.
func sourceProgram(id string, addr provider.AgentAddress) bool {
	source, ok := sessionimport.SourceByID(id)
	if !ok {
		return false
	}
	catalog := &sessionimport.Catalog{Sources: []sessionimport.Source{source}}
	return len(harness.ProgramHomes(catalog, "", addr)) != 0
}

// A lost link, changed program or a missing settings file must not turn an
// explicit request for the original into a brand new ACP session.
type historyRunner struct {
	session *Session
	next    turnloop.ExternalRunner
}

func (r historyRunner) RunTurn(ctx context.Context, turn *turnloop.ExternalTurn) (turnloop.ExternalStop, error) {
	s := r.session
	source, imported, err := sessiondb.LoadImported(ctx, s.db)
	if err != nil {
		return "", err
	}
	if imported && turn.Agent.ParentID == "" {
		addr, err := turn.Agent.Provider.AgentAddress()
		if err != nil {
			return "", err
		}
		if sourceProgram(source.Source, addr) {
			bindings := harness.Default().Bindings
			b, ok := bindings.Get(s.sessionID, "", addr.ID())
			if !ok || b.Session != source.SourceSessionID || b.Original == nil {
				// A legacy imported session may still have the original adopted link.
				// Do not infer consent from an ACP account setting alone.
				if bindings.OwnsOriginal(s.sessionID) {
					return "", errOriginalUnavailable
				}
				if !ok {
					b, ok = bindings.Get(s.sessionID, string(turn.Agent.AgentID), addr.ID())
				}
				if !ok || b.Session != source.SourceSessionID {
					return "", errOriginalUnavailable
				}
			}
		}
	}
	return r.next.RunTurn(ctx, turn)
}
