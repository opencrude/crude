package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"crude/agent/session"
	"crude/agent/sessionimport"
	"crude/types/conversation"
	"crude/workspace/projectstore"
)

// HistoryOpening is read-only. No session exists until HistorySave returns.
type HistoryOpening struct {
	Entry    sessionimport.Entry
	Version  string
	Messages []conversation.Message
	Partial  bool
}

// HistorySaveRequest names the source version which the person opened. Newest
// saves the session as it is now, when nobody opened it before.
type HistorySaveRequest struct {
	Entry   sessionimport.Entry
	Version string
	Newest  bool
}

// HistorySaved identifies the complete saved session. Only normal session
// admission can open it or accept input; saving never starts an agent.
type HistorySaved struct {
	SessionID string
	Existing  bool
}

// PrepareHistoryLatest captures the selection and account snapshot on the actor.
func (w *Workspace) PrepareHistoryLatest(entry sessionimport.Entry) func(context.Context) (HistoryOpening, error) {
	discovery := w.HistoryDiscovery()
	dir := filepath.Join(w.WorkspaceDir, "sessions")
	return func(ctx context.Context) (HistoryOpening, error) {
		if discovery.index == nil {
			return HistoryOpening{}, errHistoryUnavailable
		}
		c := discovery.catalog(false)
		opened, err := discovery.index.Latest(ctx, c, entry)
		if err != nil {
			return HistoryOpening{}, err
		}
		rows, err := session.HistoryRows(opened.Record, opened.Partial)
		if err != nil {
			return HistoryOpening{}, err
		}
		entries := []sessionimport.Entry{opened.Entry}
		session.MarkImportedHistory(dir, entries)
		return HistoryOpening{Entry: entries[0], Version: opened.Version, Messages: ConvertMessagesForDisplay(rows), Partial: opened.Partial}, ctx.Err()
	}
}

// PrepareHistorySave captures the same workspace generation as a session
// open. The worker does not install a runtime or change the selected chat.
func (w *Workspace) PrepareHistorySave(in HistorySaveRequest) (func(context.Context) (HistorySaved, error), error) {
	if w.historyIndex == nil {
		return nil, errHistoryUnavailable
	}
	if in.Version == "" && !in.Newest || in.Entry.Store == "" {
		return nil, sessionimport.ErrSourceChanged
	}
	op, err := w.prepareSessionLifecycle("", w.sessionCfg, w.homeDir, false)
	if err != nil {
		return nil, err
	}
	discovery := w.HistoryDiscovery()
	return func(ctx context.Context) (HistorySaved, error) {
		c := discovery.catalog(false)
		var record *sessionimport.Session
		var err error
		if in.Newest {
			record, err = discovery.index.Newest(ctx, c, in.Entry)
		} else {
			record, err = discovery.index.Complete(ctx, c, in.Entry, in.Version)
		}
		if err != nil {
			return HistorySaved{}, err
		}
		dir := filepath.Join(op.directory, "sessions")
		id, existing, err := session.SaveOpenedHistory(ctx, op.cfg, op.home, dir, op.root, record, in.Entry)
		if err != nil {
			return HistorySaved{}, err
		}
		if err = op.database.registerSavedHistory(op.root, id); err != nil {
			return HistorySaved{}, err
		}
		return HistorySaved{SessionID: id, Existing: existing}, nil
	}, nil
}

func (wdb *DB) registerSavedHistory(root, id string) error {
	if wdb == nil || wdb.DB == nil {
		return errors.New("workspace database is unavailable")
	}
	// A replay can race with ordinary admission. Never reopen or close an
	// existing session: only insert missing rows, already marked closed.
	root = projectstore.CanonicalPath(root)
	now := time.Now().UnixNano()
	_, err := wdb.DB.Exec(`INSERT INTO workspace_sessions (session_id, project_dir, project_name, model, provider, created_at, closed_at)
 VALUES (?, ?, ?, '', '', ?, ?) ON CONFLICT(session_id) DO NOTHING`, id, root, filepath.Base(root), now, now)
	if err != nil {
		return err
	}
	return wdb.SyncSessionMeta(root, id)
}

// HistoryContinuationRequest selects a route for the same open chat, at a
// specific settings generation. Original requires the verified source agent.
type HistoryContinuationRequest struct {
	SessionID, AccountID, Model string
	Original                    bool
	ExpectedRevision            uint64
}

// HistoryContinuationResult confirms which session and revision were saved.
type HistoryContinuationResult struct {
	SessionID string
	Revision  uint64
}

// PrepareHistoryContinuation captures a session using the ordinary settings
// operation. The caller publishes the returned snapshot on the actor.
func (w *Workspace) PrepareHistoryContinuation(in HistoryContinuationRequest) (*SessionSettingsOperation, error) {
	if in.Original && w.historyIndex == nil {
		return nil, errHistoryUnavailable
	}
	op, err := w.prepareSessionSettings(in.SessionID)
	if err != nil {
		return nil, err
	}
	idx, dir, root := w.historyIndex, filepath.Join(w.WorkspaceDir, "sessions"), w.RootPath
	op.continueHistory = func(ctx context.Context) (session.SettingsSnapshotSet, error) {
		return op.backend.ContinueHistory(ctx, idx, dir, root, in.AccountID, in.Model, in.Original, in.ExpectedRevision)
	}
	return op, nil
}
