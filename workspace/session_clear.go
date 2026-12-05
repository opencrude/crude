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

	"crude/workspace/agentstate"
	"crude/workspace/workstatus"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/agent/sessiondb"
	"crude/agent/worktree"
	"crude/internal/fileuri"
	"crude/internal/retry"
	"crude/types/setting"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

const clearPendingPrefix = "session_clear:"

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
func (w *Workspace) PrepareSessionClear(id string) (*SessionClear, error) {
	if !validClearID(id) || w.WorkspaceDB == nil || w.WorkspaceDir == "" {
		return nil, errors.New("choose a saved session to clear")
	}
	op := &SessionClear{db: w.WorkspaceDB, history: w.LocalHistory, status: w.Status, root: w.RootPath, dir: filepath.Join(w.WorkspaceDir, "sessions"), id: id, keep: w.AppDefaults().UI.SessionClear}
	if w.Executions != nil {
		op.execution = w.Executions.Service
	}
	if owner := w.SessionsByID[id]; owner != nil {
		if SessionIsErrand(owner) {
			return nil, errors.New("you cannot clear Workspace Errand")
		}
		if owner.backend == nil {
			return nil, errors.New("the session is still opening. Try again when it is open")
		}
		activity := owner.backend.Activity()
		goals, loops := owner.backend.AutonomousWork()
		if owner.backend.IsTurnActive() || activity.Children+activity.AsyncCommands+activity.Compaction > 0 || goals+loops > 0 || len(owner.backend.QueuedInputs()) > 0 {
			return nil, errors.New("stop the session’s work and remove queued input before clearing it")
		}
		root := w.AgentMgr.Node(owner.AgentID)
		if root == nil {
			return nil, errors.New("the session is still opening. Try again when it is open")
		}
		var scan func(*agentstate.Node) error
		scan = func(node *agentstate.Node) error {
			op.ownedAgentIDs = append(op.ownedAgentIDs, node.ID)
			if node.State != nil {
				if _, pending := node.State.ActionableRecovery(); pending {
					return errors.New("settle the stopped run before clearing this session")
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

// Preview returns the saved label, the application choices and an immutable
// token which becomes stale when the session or those choices change.
func (op *SessionClear) Preview(ctx context.Context) (label, token string, keep setting.SessionClear, err error) {
	keep = op.keep
	var errand, closed, turns, messages, created int64
	var name string
	err = op.db.DB.QueryRowContext(ctx, `SELECT COALESCE(n.name,''),s.created_at,s.closed_at,s.turn_count,s.message_count,
 EXISTS(SELECT 1 FROM workspace_metadata WHERE key=? AND value=s.session_id) FROM workspace_sessions s
 LEFT JOIN workspace_agent_names n ON n.session_id=s.session_id WHERE s.session_id=?`, workspaceErrandSessionKey, op.id).Scan(&name, &created, &closed, &turns, &messages, &errand)
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("this saved session is not available")
	}
	if err != nil {
		return
	}
	if errand != 0 {
		err = errors.New("you cannot clear Workspace Errand")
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
			err = errors.Join(readErr, db.Close())
			if err != nil {
				return
			}
			if len(checkpoints) > 0 {
				err = errors.New("open this session and settle the stopped run before clearing it")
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
	token = fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q:%q:%d:%d:%d:%d:%q:%q:%q:%+v",
		op.root, op.id, created, closed, turns, messages, op.stamp, agentIDs, sessionIDs, op.keep)))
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
			return errors.New("review and close this session’s managed worktrees before clearing it")
		}
		for _, pin := range execution.Pins {
			if ids[pin.AgentID] {
				return errors.New("a managed worktree still uses this session. Release it first")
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
		return errors.New("the session or settings changed. Review Clear session again")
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
				return errors.New("this session started work after the preview. Stop it and review again")
			}
			if err := backend.CloseIdle(deadline); err == nil {
				break
			}
			if err := retry.Wait(deadline, retry.Exponential(attempt, 10*time.Millisecond, 200*time.Millisecond)); err != nil {
				return errors.New("the session is still finishing its work. Try Clear session again")
			}
		}
		op.close.Run()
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
	if !slices.Equal(sessions, op.sessionIDs) {
		return errors.New("the session’s agents changed. Review Clear session again")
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
	for _, q := range []string{`DELETE FROM workspace_sessions WHERE session_id=?`, `DELETE FROM workspace_agent_names WHERE session_id=?`} {
		if _, err := tx.ExecContext(ctx, q, op.id); err != nil {
			return err
		}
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
	rows, err := w.WorkspaceDB.DB.QueryContext(ctx, `SELECT key,value FROM workspace_metadata WHERE substr(key,1,?)=?`, len(clearPendingPrefix), clearPendingPrefix)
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
		err = errors.Join(err, pending[i].finish(ctx, clearPrompts))
	}
	return err
}
