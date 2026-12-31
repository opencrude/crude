package workspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"crude/internal/damagedsession"
	"crude/workspace/agentstate"
	"crude/workspace/workstatus"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/agent/worktree"
	"crude/internal/fileuri"
	"crude/internal/retry"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

const clearPendingPrefix = "session_clear:"
const incognitoPrefix = "incognito:"

// IncognitoSession finds the session that owns a file below a workspace's
// sessions folder, and reports whether that session is Incognito.
func IncognitoSession(ctx context.Context, path string) (id string, hidden bool) {
	folder, name := filepath.Split(filepath.Clean(path))
	for folder = filepath.Clean(folder); filepath.Base(folder) != "sessions"; folder = filepath.Dir(folder) {
		if filepath.Dir(folder) == folder {
			return "", false
		}
		name = filepath.Base(folder)
	}
	index := filepath.Join(filepath.Dir(folder), "workspace.db")
	if info, err := os.Stat(index); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	id, _, _ = strings.Cut(name, ".db")
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(index, "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1000)"))
	if err != nil {
		return id, false
	}
	defer db.Close()
	var found int
	return id, db.QueryRowContext(ctx, `SELECT 1 FROM workspace_metadata WHERE key=?`, incognitoPrefix+id).Scan(&found) == nil
}

// PrepareIncognito captures the exact open session. Only a new root can opt in.
func (w *Workspace) PrepareIncognito(id string, enabled bool) (func(context.Context) error, error) {
	owner := w.SessionsByID[id]
	if !validClearID(id) || owner == nil || !owner.CanIncognito || owner.Incognito == enabled || owner.backend == nil || SessionIsErrand(owner) || w.WorkspaceDB == nil || w.WorkspaceDir == "" {
		return nil, errors.New("start a new empty session to use Incognito")
	}
	backend, db := owner.backend, w.WorkspaceDB.DB
	return func(ctx context.Context) error { return setIncognito(ctx, db, backend, id, enabled) }, nil
}

// PrepareNewIncognito turns Incognito on for the root that a new-session
// lifecycle has just created, before the workspace installs it. So no shell
// ever sees the new agent as saved. ApplyIncognito publishes it after install.
func (w *Workspace) PrepareNewIncognito() (func(context.Context, SessionLifecycleResult) error, error) {
	if w.WorkspaceDB == nil || w.WorkspaceDir == "" {
		return nil, errors.New("this workspace cannot start an Incognito agent")
	}
	db := w.WorkspaceDB
	return func(ctx context.Context, result SessionLifecycleResult) error {
		owner := result.owner
		if result.Err != nil || owner == nil || !result.cold || !owner.CanIncognito || owner.backend == nil || SessionIsErrand(owner) || !validClearID(owner.SessionID) {
			return errors.New("start a new empty session to use Incognito")
		}
		if err := setIncognito(ctx, db.DB, owner.backend, owner.SessionID, true); err != nil {
			// This cold root has never been published. Close it on the worker
			// and prune its registration rather than downgrade its privacy.
			owner.backend.Close()
			if owner.backend.Pruned() {
				err = errors.Join(err, db.ForgetSession(owner.SessionID))
			}
			return fmt.Errorf("could not start an Incognito agent: %w", err)
		}
		owner.Incognito = true
		owner.installSettings(owner.backend.SettingsSnapshots())
		return nil
	}, nil
}

// setIncognito records or removes the crash-safe marker, then switches the
// backend. The conversation must still be empty.
func setIncognito(ctx context.Context, db *sql.DB, backend *session.Session, id string, enabled bool) error {
	// New roots can still be registering when the user clicks the switch.
	// Retry only a transient reservation, never an occupied conversation.
	deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	release, err := backend.BeginIncognito(deadline)
	for attempt := 1; errors.Is(err, conversation.ErrIdleSettling); attempt++ {
		if retry.Wait(deadline, retry.Exponential(attempt, 5*time.Millisecond, 100*time.Millisecond)) != nil {
			return errors.New("the session is still starting. Try Incognito again")
		}
		release, err = backend.BeginIncognito(deadline)
	}
	if err != nil {
		return err
	}
	defer release()
	if enabled {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err = tx.ExecContext(ctx, `INSERT INTO workspace_metadata(key,value) VALUES(?,?)`, incognitoPrefix+id, id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE workspace_sessions SET pinned=0 WHERE session_id=?`, id); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	} else {
		result, err := db.ExecContext(ctx, `DELETE FROM workspace_metadata WHERE key=? AND value=?`, incognitoPrefix+id, id)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return usertext.InputError("Incognito changed. Check the session before you continue.")
		}
	}
	backend.SetIncognito(enabled)
	return nil
}

// ApplyIncognito publishes privacy only after the backend has accepted it.
func (w *Workspace) ApplyIncognito(id string, enabled bool) {
	owner := w.SessionsByID[id]
	owner.Incognito = enabled
	owner.installSettings(owner.backend.SettingsSnapshots())
	w.agentRevision++
}

func (w *Workspace) incognitoClear(id string) *SessionClear {
	return &SessionClear{db: w.WorkspaceDB, history: w.LocalHistory, status: w.Status, root: w.RootPath, dir: filepath.Join(w.WorkspaceDir, "sessions"), id: id, incognito: true}
}

// The marker survives a crash or a failed removal. Transfer it atomically to
// the normal pending-clear journal after the owner has joined.
func (op *SessionClear) eraseIncognito(ctx context.Context) error {
	if err := op.commit(ctx); err != nil {
		return err
	}
	return op.finish(ctx, nil)
}

type sessionClearRetention struct {
	Keep     setting.SessionClear
	Sessions []string
}

// SessionClear captures the saved session and its exact open owner, if any.
// A worker may join that owner, but only the workspace may publish removal.
type SessionClear struct {
	db                   *DB
	history              *localhistory.Store
	status               *workstatus.Center
	root, dir, id, stamp string
	ownedAgentIDs        []string
	execution            *worktree.Service
	close                *AgentCloseOperation
	keep                 setting.SessionClear
	sessionIDs           []string
	closed               bool
	incognito            bool
}

func validClearID(id string) bool {
	if id == "" || len(id) > 192 || !filepath.IsLocal(id) {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// PrepareSessionClear does not stop or otherwise change the captured owner.
// Only the creating connection can request a private review.
func (w *Workspace) PrepareSessionClear(id string, creator bool) (*SessionClear, error) {
	if !validClearID(id) || w.WorkspaceDB == nil || w.WorkspaceDir == "" {
		return nil, usertext.InputError("Select an agent to delete.")
	}
	op := &SessionClear{db: w.WorkspaceDB, history: w.LocalHistory, status: w.Status, root: w.RootPath, dir: filepath.Join(w.WorkspaceDir, "sessions"), id: id, keep: w.AppDefaults().UI.SessionClear}
	if w.Executions != nil {
		op.execution = w.Executions.Service
	}
	if owner := w.SessionsByID[id]; owner != nil {
		if owner.Incognito {
			if !creator {
				return nil, usertext.InputError("Use /clear in the window that created this Incognito agent.")
			}
			// Never inherit a saved agent's retention policy. The cleanup
			// marker and the reviewed family both have to match at commit.
			op.incognito = true
			op.keep = setting.SessionClear{KeepPrompts: true}
		}
		if SessionIsErrand(owner) {
			return nil, usertext.InputError("Workspace Errand is permanent. Select a different agent.")
		}
		if owner.backend == nil {
			return nil, usertext.InputError("Wait for the session to open.")
		}
		activity := owner.backend.Activity()
		goals, loops := owner.backend.AutonomousWork()
		if owner.backend.IsTurnActive() || activity.Children+activity.AsyncCommands+activity.Compaction > 0 || goals+loops > 0 || len(owner.backend.QueuedInputs()) > 0 {
			return nil, usertext.InputError("Stop the agent’s work and remove its queued input first.")
		}
		root := w.AgentMgr.Node(owner.AgentID)
		if root == nil {
			return nil, usertext.InputError("Wait for the session to open.")
		}
		var scan func(*agentstate.Node) error
		scan = func(node *agentstate.Node) error {
			op.ownedAgentIDs = append(op.ownedAgentIDs, node.ID)
			if node.State != nil {
				if _, pending := node.State.ActionableRecovery(); pending {
					return usertext.InputError("Continue or cancel the stopped run first.")
				}
				if node.State.Messages != nil {
					op.stamp += fmt.Sprintf("%s:%d;", node.ID, node.State.Messages.Version())
				}
			}
			for _, child := range node.Children {
				if err := scan(child); err != nil {
					return err
				}
			}
			return nil
		}
		if err := scan(root); err != nil {
			return nil, err
		}
		op.close = &AgentCloseOperation{agentID: owner.AgentID, owner: owner, database: w.WorkspaceDB, root: w.RootPath}
	}
	return op, nil
}

// Incognito reports the privacy policy captured for the review.
func (op *SessionClear) Incognito() bool { return op.incognito }

// Preview returns the saved label, the application choices and an immutable
// token which becomes stale when the session or those choices change.
func (op *SessionClear) Preview(ctx context.Context) (label, token string, keep setting.SessionClear, err error) {
	keep = op.keep
	if err = damagedsession.Check(filepath.Join(op.dir, op.id+".db")); err != nil {
		return
	}
	var errand, closed, turns, messages, created int64
	var name string
	err = op.db.DB.QueryRowContext(ctx, `SELECT COALESCE(n.name,''),s.created_at,s.closed_at,s.turn_count,s.message_count,
 EXISTS(SELECT 1 FROM workspace_metadata WHERE key=? AND value=s.session_id) FROM workspace_sessions s
 LEFT JOIN workspace_agent_names n ON n.session_id=s.session_id WHERE s.session_id=?`, workspaceErrandSessionKey, op.id).Scan(&name, &created, &closed, &turns, &messages, &errand)
	if errors.Is(err, sql.ErrNoRows) {
		err = usertext.InputError("This session is no longer available. Select another agent.")
	}
	if err != nil {
		return
	}
	if errand != 0 {
		err = usertext.InputError("Workspace Errand is permanent. Select a different agent.")
		return
	}
	agentIDs, sessionIDs, familyErr := collaboration.SessionFamily(ctx, op.db.DB, op.id)
	if familyErr != nil {
		err = familyErr
		return
	}
	if err = op.checkExecutions(agentIDs); err != nil {
		return
	}
	if op.close == nil {
		dbPath := filepath.Join(op.dir, op.id+".db")
		if info, statErr := os.Lstat(dbPath); statErr == nil {
			if !info.Mode().IsRegular() {
				err = errors.New("the session database is not a regular file")
				return
			}
			db, openErr := sql.Open("sqlite", fileuri.SQLiteDSN(dbPath, "mode=ro&_pragma=busy_timeout(5000)"))
			if openErr != nil {
				err = openErr
				return
			}
			checkpoints, readErr := sessiondb.LoadOpenRecoveryCheckpoints(db, op.id)
			err = errors.Join(readErr, sessiondb.Close(db))
			if err != nil {
				return
			}
			if len(checkpoints) > 0 {
				err = usertext.InputError("Open this agent and continue or cancel the stopped run first.")
				return
			}
		} else if !os.IsNotExist(statErr) {
			err = statErr
			return
		}
	}
	label = name
	if label == "" {
		label = "Session"
	}
	op.sessionIDs = sessionIDs
	token = fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q:%q:%d:%d:%d:%d:%q:%q:%q:%+v:%t",
		op.root, op.id, created, closed, turns, messages, op.stamp, agentIDs, sessionIDs, op.keep, op.incognito)))
	return
}

func (op *SessionClear) checkExecutions(agentIDs []string) error {
	if op.execution == nil {
		return nil
	}
	ids := map[string]bool{}
	for _, id := range op.ownedAgentIDs {
		ids[id] = true
	}
	for _, id := range agentIDs {
		ids[id] = true
	}
	for _, execution := range op.execution.List() {
		if execution.Removed || execution.Mode != worktree.Isolated {
			continue
		}
		if ids[execution.Owner.AgentID] {
			return usertext.InputError("Review and close this agent’s managed worktrees first.")
		}
		for _, pin := range execution.Pins {
			if ids[pin.AgentID] {
				return usertext.InputError("A managed worktree still uses this session. Release it first.")
			}
		}
	}
	return nil
}

// Run validates the preview, joins the runtime, and commits the exact removal.
// The workspace transaction also journals any remaining file or app-store work.
func (op *SessionClear) Run(ctx context.Context, token string, clearPrompts func(context.Context, string) error) error {
	_, expected, _, err := op.Preview(ctx)
	if err != nil {
		return err
	}
	if token == "" || token != expected {
		return usertext.InputError("The agent or the delete settings changed. Review the conversation again.")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if op.close != nil {
		// The backend owns admission. Unfinished bookkeeping may briefly remain
		// after the answer is visible. Give it a bounded chance to finish without
		// cancelling a turn or its retained work.
		backend := op.close.owner.backend
		deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		for attempt := 1; ; attempt++ {
			if backend.IsTurnActive() {
				return usertext.InputError("This agent started work after the review opened. Stop it and review again.")
			}
			if err := backend.CloseIdle(deadline); err == nil {
				break
			}
			if err := retry.Wait(deadline, retry.Exponential(attempt, 10*time.Millisecond, 200*time.Millisecond)); err != nil {
				return usertext.InputError("Wait for the agent to finish its work.")
			}
		}
		// CloseIdle already joined the backend. A private conversation
		// must never be published as a saved agent, even briefly.
		if !op.incognito {
			op.close.Run()
		}
		op.closed = true
	}
	// Do not cancel once we have joined the captured owner. Each committed
	// cleanup remains retryable on restart, without reopening its conversation.
	ctx = context.WithoutCancel(ctx)
	if err := op.commit(ctx); err != nil {
		return err
	}
	if err := op.finish(ctx, clearPrompts); err != nil {
		return fmt.Errorf("the session was removed from the workspace. Some saved data could not be removed yet. Reopen the core after checking storage: %w", err)
	}
	return nil
}

func (op *SessionClear) commit(ctx context.Context) error {
	tx, err := op.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Serialize against collaboration and curator writers before observing rows.
	_, err = tx.ExecContext(ctx, `UPDATE collaboration_state SET last_sequence=last_sequence WHERE singleton=1`)
	if err != nil {
		return err
	}
	_, sessions, err := collaboration.SessionFamily(ctx, tx, op.id)
	if err != nil {
		return err
	}
	if (!op.incognito || op.close != nil) && !slices.Equal(sessions, op.sessionIDs) {
		return usertext.InputError("The subagents changed. Review the conversation again.")
	}
	if op.incognito {
		// Private prompts never enter application history. Do not touch unrelated
		// historical entries or require the optional global history service.
		op.keep = setting.SessionClear{KeepPrompts: true}
		op.sessionIDs = sessions
		result, err := tx.ExecContext(ctx, `DELETE FROM workspace_metadata WHERE key=? AND value=?`, incognitoPrefix+op.id, op.id)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return usertext.InputError("Incognito changed. Check the session before you continue.")
		}
	}
	if err := collaboration.ClearSession(ctx, tx, op.id, op.keep.KeepBoard); err != nil {
		return err
	}
	for _, id := range sessions {
		if !validClearID(id) {
			return errors.New("a saved child session ID is not valid")
		}
		if !op.keep.KeepMemory {
			if err := memory.ClearSession(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM workspace_notifications WHERE session_id=?`, id); err != nil {
			return err
		}
	}
	if _, err := RemoveSessionRegistration(ctx, tx, op.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM workspace_agent_names WHERE session_id=?`, op.id); err != nil {
		return err
	}
	encoded, err := json.Marshal(sessionClearRetention{Keep: op.keep, Sessions: sessions})
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace_metadata(key,value) VALUES(?,?)`, clearPendingPrefix+op.id, string(encoded)); err != nil {
		return err
	}
	return tx.Commit()
}

func (op *SessionClear) finish(ctx context.Context, clearPrompts func(context.Context, string) error) error {
	for _, id := range op.sessionIDs {
		if op.status != nil {
			if err := op.status.ClearSession(ctx, id); err != nil {
				return err
			}
		}
		if !op.keep.KeepPrompts {
			if clearPrompts == nil {
				return errors.New("the application prompt history is not available")
			}
			if err := clearPrompts(ctx, id); err != nil {
				return err
			}
		}
		if op.history != nil {
			if err := op.history.ClearSession(ctx, id); err != nil {
				return err
			}
		}
	}
	if _, err := os.Lstat(op.dir); err == nil {
		if err := fileio.CheckDirectoryNoSymlinks(op.dir); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := sessiondb.DeleteSession(op.dir, op.id); err != nil {
		return err
	}
	// The sessions of agent programs that this session held can be imported
	// again. A link that stays is harmless: import checks that its Crude
	// session exists, and old links are pruned.
	_ = session.ForgetAgentSessions(op.id)
	_ = session.ForgetImportedHistory(op.dir, op.id)
	for _, suffix := range []string{".db-wal", ".db-shm", ".db-journal"} {
		if err := os.Remove(filepath.Join(op.dir, op.id+suffix)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_, err := op.db.DB.ExecContext(ctx, `DELETE FROM workspace_metadata WHERE key=?`, clearPendingPrefix+op.id)
	return err
}

// ApplySessionClear removes the closed owner and session-owned notices from the
// live inventory. It returns every agent whose replica must be invalidated.
func (w *Workspace) ApplySessionClear(op *SessionClear) []string {
	if op == nil {
		return nil
	}
	if !op.closed || !w.ApplyAgentClose(op.close) {
		return nil
	}
	w.ForgetAgentInventory(op.close.agentID)
	return op.ownedAgentIDs
}

// FinishPendingSessionClears resumes committed cleanup before accepting shells.
func (w *Workspace) FinishPendingSessionClears(ctx context.Context, clearPrompts func(context.Context, string) error) error {
	if w.WorkspaceDB == nil {
		return nil
	}
	rows, err := w.WorkspaceDB.DB.QueryContext(ctx, `SELECT key,value FROM workspace_metadata WHERE substr(key,1,?)=? OR substr(key,1,?)=?`, len(clearPendingPrefix), clearPendingPrefix, len(incognitoPrefix), incognitoPrefix)
	if err != nil {
		return err
	}
	var pending []SessionClear
	for rows.Next() {
		var name, raw string
		if err := rows.Scan(&name, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		if id, ok := strings.CutPrefix(name, incognitoPrefix); ok {
			if !validClearID(id) || raw != id || w.SessionsByID[id] != nil {
				_ = rows.Close()
				return errors.New("invalid or active Incognito session marker")
			}
			pending = append(pending, *w.incognitoClear(id))
			continue
		}
		id := strings.TrimPrefix(name, clearPendingPrefix)
		var saved sessionClearRetention
		if !validClearID(id) || json.Unmarshal([]byte(raw), &saved) != nil || len(saved.Sessions) == 0 || saved.Sessions[0] != id {
			_ = rows.Close()
			return errors.New("a saved session cleanup record is not valid")
		}
		for _, session := range saved.Sessions {
			if !validClearID(session) {
				_ = rows.Close()
				return errors.New("a saved session cleanup record is not valid")
			}
		}
		pending = append(pending, SessionClear{db: w.WorkspaceDB, history: w.LocalHistory, status: w.Status, dir: filepath.Join(w.WorkspaceDir, "sessions"), id: id, keep: saved.Keep, sessionIDs: saved.Sessions})
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	for i := range pending {
		if damagedsession.Check(filepath.Join(pending[i].dir, pending[i].id+".db")) != nil {
			continue
		}
		if pending[i].incognito {
			err = errors.Join(err, pending[i].eraseIncognito(ctx))
		} else {
			err = errors.Join(err, pending[i].finish(ctx, clearPrompts))
		}
	}
	return err
}
