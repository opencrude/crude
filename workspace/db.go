package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/internal/damagedsession"
	"crude/workspace/projectstore"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/agent/sessiondb"
)

// DB manages the workspace-level SQLite database. Unlike session
// databases (which store per-conversation data), the workspace database
// stores project-scoped metadata that persists across sessions:
//
// - Workspace settings (theme overrides, editor preferences, etc.)
// - List of all AI sessions that have run in this workspace
// - Workspace-level analytics and usage statistics
//
// The workspace DB is separate from session DBs to keep the data model
// clean: a workspace contains many sessions, each with their own DB.
type DB struct {
	DB *sql.DB
	// reader runs collaboration reads independently of the single writer.
	reader     *sql.DB
	Path       string
	Dir        string
	ProjectDir string

	// Memory is the durable workspace memory store (schema owned by the
	// crude/memory package; lives inside this same workspace.db).
	Memory *memory.Store

	// settingsWriteMu orders every workspace_settings transaction through its
	// committed publication. Readers use immutable bytes without waiting for SQL
	// or a writer holding this mutex. The projection belongs to this exact DB.
	settingsWriteMu sync.Mutex
	settingsRow     atomic.Pointer[string]

	openWork openWork
}

// OpenWorkspaceDB opens (or creates) the workspace-level database for the
// given project directory. The database file lives at:
//
//	~/.crude/workspaces/<hash>/workspace.db
//
// If the database doesn't exist, it's created and the schema is migrated.
func OpenWorkspaceDB(projectDir string) (*DB, error) {
	dbPath, err := projectstore.DBPath(projectDir)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace db path: %w", err)
	}

	wdb, err := openWorkspaceDBAt(dbPath)
	if err != nil {
		return nil, err
	}
	projectDir = projectstore.CanonicalPath(projectDir)
	wdb.ProjectDir = projectDir
	// Persist project_dir so the workspace selector can display a name.
	_ = wdb.SetSetting("project_dir", projectDir)
	return wdb, nil
}

// RecordAccess is the durable workspace-recency owner. Session creation,
// background agents, metadata scans and ordinary DB opens are not access.
// Concurrent attachments cannot rewind a more recent timestamp.
func (wdb *DB) RecordAccess(ctx context.Context, at time.Time) error {
	if wdb == nil || wdb.DB == nil {
		return nil
	}
	ns := at.UnixNano()
	_, err := wdb.DB.ExecContext(ctx, `INSERT INTO workspace_metadata(key, value, updated_at)
		VALUES ('last_accessed_at', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
		WHERE CAST(workspace_metadata.value AS INTEGER) < CAST(excluded.value AS INTEGER)`, fmt.Sprint(ns), ns)
	return err
}

// openWorkspaceDBAt opens a workspace DB at an explicit path.
func openWorkspaceDBAt(dbPath string) (*DB, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create workspace dir: %w", err)
	}

	db, err := sessiondb.OpenAndMigrate(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open workspace db: %w", err)
	}

	if err := migrateWorkspaceSchema(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate workspace schema: %w", err)
	}

	memStore, err := memory.Attach(db)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate memory schema: %w", err)
	}
	reader, err := sessiondb.OpenReader(dbPath, workspaceReaders)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open workspace db reader: %w", err)
	}

	wdb := &DB{
		DB:     db,
		reader: reader,
		Path:   dbPath,
		Dir:    dir,
		Memory: memStore,
	}
	var settings string
	if err := db.QueryRow(`SELECT value FROM workspace_metadata WHERE key = ?`, workspaceSettingsKey).Scan(&settings); err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = reader.Close()
		_ = db.Close()
		return nil, fmt.Errorf("load workspace settings: %w", err)
	}
	wdb.publishSettingsRow(settings)
	return wdb, nil
}

// migrateWorkspaceSchema adds workspace-level tables that don't belong in
// the session database. This runs alongside the sessiondb migration.
func migrateWorkspaceSchema(db *sql.DB) error {
	// Workspace metadata: key-value store for workspace-level settings
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS workspace_metadata (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL DEFAULT (unixepoch() * 1000000000)
		)
	`)
	if err != nil {
		return err
	}

	// Session registry: tracks all AI sessions that have run in this workspace.
	// This is the workspace's view of sessions; each session also has its own DB.
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS workspace_sessions (
			session_id    TEXT PRIMARY KEY,
			project_dir   TEXT NOT NULL,
			project_name  TEXT NOT NULL DEFAULT '',
			model         TEXT NOT NULL DEFAULT '',
			provider      TEXT NOT NULL DEFAULT '',
			created_at    INTEGER NOT NULL,
			closed_at     INTEGER NOT NULL DEFAULT 0,
			message_count INTEGER NOT NULL DEFAULT 0,
			turn_count    INTEGER NOT NULL DEFAULT 0,
			first_prompt  TEXT,
			last_prompt   TEXT,
			total_cost    REAL NOT NULL DEFAULT 0.0,
			db_missing    INTEGER NOT NULL DEFAULT 0,
			pinned        INTEGER NOT NULL DEFAULT 0,
			program_title TEXT NOT NULL DEFAULT ''
		)
	`)
	if err != nil {
		return err
	}

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS workspace_notifications (
			id TEXT PRIMARY KEY,
			dedup_key TEXT NOT NULL DEFAULT '',
			owner_kind TEXT NOT NULL DEFAULT '',
			owner_id TEXT NOT NULL DEFAULT '',
			session_id TEXT NOT NULL DEFAULT '',
			parent_id TEXT NOT NULL DEFAULT '',
			severity INTEGER NOT NULL DEFAULT 0,
			source TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			resolved_at INTEGER NOT NULL DEFAULT 0,
			occurrences INTEGER NOT NULL DEFAULT 1,
			is_read INTEGER NOT NULL DEFAULT 0,
			dismissed INTEGER NOT NULL DEFAULT 0,
			transient INTEGER NOT NULL DEFAULT 0,
			actions_json TEXT NOT NULL DEFAULT '[]'
		);
		CREATE INDEX IF NOT EXISTS idx_workspace_notifications_recent
			ON workspace_notifications(updated_at DESC);
		CREATE INDEX IF NOT EXISTS idx_workspace_notifications_dedup
			ON workspace_notifications(dedup_key, resolved_at, dismissed);
	`)
	if err != nil {
		return err
	}

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS workspace_agent_names (session_id TEXT PRIMARY KEY, name TEXT NOT NULL, chosen INTEGER NOT NULL DEFAULT 0)`); err != nil {
		return err
	}
	return nil
}

// Setting retrieves a workspace-level setting by key.
// Returns empty string if not found.
func (wdb *DB) Setting(key string) string {
	return wdb.SettingContext(context.Background(), key)
}

// SettingContext is GetSetting with a context-bound query.
func (wdb *DB) SettingContext(ctx context.Context, key string) string {
	if key == workspaceSettingsKey {
		return wdb.committedSettingsRow()
	}
	var val string
	row := wdb.DB.QueryRowContext(ctx, `SELECT value FROM workspace_metadata WHERE key = ?`, key)
	_ = row.Scan(&val)
	return val
}

// SetSetting stores a workspace-level setting as a key-value pair.
// Updates the timestamp on every write.
func (wdb *DB) SetSetting(key, value string) error {
	if key == workspaceSettingsKey {
		wdb.settingsWriteMu.Lock()
		defer wdb.settingsWriteMu.Unlock()
	}
	_, err := wdb.DB.Exec(`
		INSERT INTO workspace_metadata (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, value, time.Now().UnixNano())
	if err == nil && key == workspaceSettingsKey {
		wdb.publishSettingsRow(value)
	}
	return err
}

func (wdb *DB) committedSettingsRow() string {
	if row := wdb.settingsRow.Load(); row != nil {
		return *row
	}
	return ""
}

// publishSettingsRow is called at startup or with settingsWriteMu held, only
// after SQL has committed. Never acquire the writer mutex from a read path.
func (wdb *DB) publishSettingsRow(value string) {
	wdb.settingsRow.Store(&value)
}

// RegisterSession records a new AI session in the workspace's session registry.
// Called when a session is created or opened again. The row stays open
// (closed_at 0) until CloseSession; see recoverUnclosedSessions.
// Returns a non-nil error when the INSERT fails. Callers must log/surface the
// error but must not treat it as fatal for session creation; the session DB
// remains the source of truth.
func (wdb *DB) RegisterSession(sessionID, projectPath, projectName, model, provider string) error {
	if wdb == nil || wdb.DB == nil {
		return fmt.Errorf("workspace db not open")
	}
	projectPath = projectstore.CanonicalPath(projectPath)
	if projectName == "" && projectPath != "" {
		projectName = filepath.Base(projectPath)
	}
	_, err := wdb.DB.Exec(`
		INSERT INTO workspace_sessions (session_id, project_dir, project_name, model, provider, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			project_dir = excluded.project_dir,
			project_name = CASE WHEN excluded.project_name != '' THEN excluded.project_name ELSE workspace_sessions.project_name END,
			model = CASE WHEN excluded.model != '' THEN excluded.model ELSE workspace_sessions.model END,
			provider = CASE WHEN excluded.provider != '' THEN excluded.provider ELSE workspace_sessions.provider END,
			closed_at = 0,
			db_missing = 0
	`, sessionID, projectPath, projectName, model, provider, time.Now().UnixNano())
	if err != nil {
		return fmt.Errorf("register session %s: %w", sessionID, err)
	}
	return nil
}

// ForgetSession removes the registry row and name of a session whose storage
// no longer exists because it was pruned as empty.
func (wdb *DB) ForgetSession(sessionID string) error {
	if wdb == nil || wdb.DB == nil {
		return fmt.Errorf("workspace db not open")
	}
	tx, err := wdb.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := RemoveSessionRegistration(context.Background(), tx, sessionID); err != nil {
		return fmt.Errorf("forget session %s: %w", sessionID, err)
	}
	if _, err := tx.Exec(`DELETE FROM workspace_agent_names WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("forget session name %s: %w", sessionID, err)
	}
	return tx.Commit()
}

const sessionOpenedPrefix = "session_opened_at:"

// importedFromPrefix keys the name of the agent whose session a Crude session
// holds. The session's own database is the record; this is the session
// list's copy.
const importedFromPrefix = "session_imported_from:"

// RemoveSessionRegistration deletes a registry row and its open record within
// the caller's existing removal transaction.
func RemoveSessionRegistration(ctx context.Context, tx *sql.Tx, id string) (sql.Result, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM workspace_metadata WHERE key IN (?, ?)`, sessionOpenedPrefix+id, importedFromPrefix+id); err != nil {
		return nil, err
	}
	return tx.ExecContext(ctx, `DELETE FROM workspace_sessions WHERE session_id = ?`, id)
}

// recordSessionOpen records an explicit successful reopen. Closing a session,
// updating its summary, or loading the registry must never change this clock.
func (wdb *DB) recordSessionOpen(ctx context.Context, id string, at time.Time) error {
	_, err := wdb.DB.ExecContext(ctx, `INSERT INTO workspace_metadata(key, value, updated_at)
		SELECT ?, ?, ? FROM workspace_sessions WHERE session_id = ?
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
		WHERE workspace_metadata.updated_at < excluded.updated_at`,
		sessionOpenedPrefix+id, fmt.Sprint(at.UnixNano()), at.UnixNano(), id)
	return err
}

// CloseSession marks a session as closed in the workspace registry.
func (wdb *DB) CloseSession(sessionID string) error {
	_, err := wdb.DB.Exec(`
		UPDATE workspace_sessions SET closed_at = ? WHERE session_id = ?
	`, time.Now().UnixNano(), sessionID)
	return err
}

// UpdateSessionMeta updates the live session metadata for a given session.
// This is called periodically to keep the workspace registry in sync with
// the per-session database.
func (wdb *DB) UpdateSessionMeta(sessionID string, turnCount, messageCount int, firstPrompt, lastPrompt string, totalCost float64) error {
	_, err := wdb.DB.Exec(`
		UPDATE workspace_sessions SET
			turn_count = ?, message_count = ?,
			first_prompt = ?, last_prompt = ?,
			total_cost = ?
		WHERE session_id = ?
	`, turnCount, messageCount, firstPrompt, lastPrompt, totalCost, sessionID)
	return err
}

// UpdateSessionCost performs a lightweight live update of the cumulative
// session cost only. This is the push path: the workspace already tracks
// SessionCost in memory (updated by RecordAgentUsage) and pushes it here
// without re-opening the per-session database.
func (wdb *DB) UpdateSessionCost(sessionID string, totalCost float64) error {
	_, err := wdb.DB.Exec(`
		UPDATE workspace_sessions SET total_cost = ? WHERE session_id = ?
	`, totalCost, sessionID)
	return err
}

// ListSessions returns available sessions registered in this workspace, most
// recent first. Rows marked db_missing are excluded (see MarkSessionDBMissing).
func (wdb *DB) ListSessions() ([]sessiondb.SessionMeta, error) {
	return wdb.listSessions(context.Background())
}

func (wdb *DB) listSessions(ctx context.Context) ([]sessiondb.SessionMeta, error) {
	metas, err := ReadSessionRegistry(ctx, wdb.reader)
	for i := range metas {
		metas[i].Damaged = damagedsession.Check(filepath.Join(wdb.Dir, "sessions", metas[i].ID+".db")) != nil
	}
	return metas, err
}

// ReadSessionRegistry is the canonical saved-session order for the core and
// offline CLI. It reads workspace metadata only, never individual transcripts.
func ReadSessionRegistry(ctx context.Context, db *sql.DB) ([]sessiondb.SessionMeta, error) {
	// A workspace can have a registry before its collaboration service has
	// ever opened. Such a workspace has no journaled human runs or steering.
	var hasJournal bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = 'collaboration_runs' AND type = 'table')`).Scan(&hasJournal); err != nil {
		return nil, err
	}
	journalActivity := "0"
	if hasJournal {
		// Look up roots by session: indexing by empty parent would walk every
		// root for every row. Activity before the last open cannot affect order.
		journalActivity = `COALESCE((
			SELECT MAX(MAX(
				COALESCE((SELECT r.started_at FROM collaboration_runs r
					WHERE r.agent_id = a.id AND r.origin = 'human'
					  AND r.started_at > MAX(s.created_at, COALESCE(o.updated_at, 0))
					ORDER BY r.started_at DESC LIMIT 1), 0),
				COALESCE((SELECT d.created_at FROM collaboration_deliveries d
					JOIN collaboration_events e ON e.id = d.event_id
					WHERE d.recipient_id = a.id AND d.state = 'admitted' AND e.kind = 'human_steering'
					  AND d.created_at > MAX(s.created_at, COALESCE(o.updated_at, 0))
					ORDER BY d.created_at DESC LIMIT 1), 0)))
			FROM collaboration_agents a INDEXED BY idx_collaboration_agents_session
			WHERE a.session_id = s.session_id AND a.parent_id = ''
		), 0)`
	}
	rows, err := db.QueryContext(ctx, `
		SELECT s.session_id, s.project_dir, s.project_name, s.model, s.provider,
		       s.created_at, s.closed_at, s.message_count, s.turn_count,
		       s.first_prompt, s.last_prompt, n.name, COALESCE(n.chosen, 0), s.pinned,
		       COALESCE(NULLIF(h.title, ''), s.program_title), COALESCE(h.summary, ''), COALESCE(h.outcome, ''),
		       MAX(s.created_at, COALESCE(o.updated_at, 0), `+journalActivity+`) AS last_used_at,
		       COALESCE(im.value, '')
		FROM workspace_sessions s
		LEFT JOIN workspace_agent_names n ON n.session_id = s.session_id
		LEFT JOIN memory_session_summaries h ON h.session_id = s.session_id
		LEFT JOIN workspace_metadata o ON o.key = ? || s.session_id
		LEFT JOIN workspace_metadata im ON im.key = ? || s.session_id
		WHERE s.db_missing = 0
		  AND NOT EXISTS (SELECT 1 FROM workspace_metadata WHERE key = ? || s.session_id)
		  AND s.session_id != COALESCE((SELECT value FROM workspace_metadata WHERE key = ?), '')
		ORDER BY last_used_at DESC, s.created_at DESC, s.session_id
	`, sessionOpenedPrefix, importedFromPrefix, incognitoPrefix, workspaceErrandSessionKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var metas []sessiondb.SessionMeta
	for rows.Next() {
		var m sessiondb.SessionMeta
		if err := rows.Scan(
			&m.ID, &m.ProjectPath, &m.ProjectName, &m.Model, &m.Provider,
			&m.CreatedAt, &m.ClosedAt, &m.MessageCount, &m.TurnCount,
			&m.FirstPrompt, &m.LastPrompt, &m.AgentName, &m.NameChosen, &m.Pinned,
			&m.HistoryTitle, &m.HistorySummary, &m.HistoryOutcome, &m.LastUsedAt,
			&m.ImportedFrom,
		); err != nil {
			return nil, err
		}
		metas = append(metas, m)
	}
	return metas, rows.Err()
}

// MarkSessionDBMissing sets or clears the db_missing flag on a registry row.
// missing=true excludes the row from ListSessions without deleting it;
// missing=false restores the row when the session DB reappears.
func (wdb *DB) MarkSessionDBMissing(sessionID string, missing bool) error {
	if wdb == nil || wdb.DB == nil {
		return fmt.Errorf("workspace db not open")
	}
	flag := 0
	if missing {
		flag = 1
	}
	_, err := wdb.DB.Exec(`
		UPDATE workspace_sessions SET db_missing = ? WHERE session_id = ?
	`, flag, sessionID)
	return err
}

// SyncSessionMeta reads metadata from the per-session DB and writes it back
// to the workspace_sessions registry row, keeping the registry self-consistent
// without requiring enrichment on every ListSessions call.
//
// This is the pull path: it reads the session DB (the source of truth for
// turn_count, message_count, first/last prompt, and cumulative cost) and
// mirrors the values into the workspace registry. Used at session close and
// during enrichment. For live cost updates during a running session, prefer
// UpdateSessionCost (the push path) to avoid re-opening the session DB.
func (wdb *DB) SyncSessionMeta(projectDir, sessionID string) error {
	if wdb == nil || wdb.DB == nil {
		return nil
	}
	dbPath, err := projectstore.SessionDBPath(projectDir, sessionID)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dbPath); err != nil {
		return err
	}
	sdb, err := sessiondb.OpenAndMigrate(dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = sdb.Close() }()
	return wdb.syncSessionMetaFromDB(sdb, sessionID)
}

// recoverUnclosedSessions finishes the close that a stopped core never did.
// The registry gets a session's prompts and counts when it closes. After a
// power cut, a crash or a forced stop it still said that the session was
// empty, and the agent lists leave out an agent without a prompt although its
// conversation is on disk. Call it before this workspace opens a session.
func (wdb *DB) recoverUnclosedSessions(projectDir string, note func(string, error)) {
	if wdb == nil || wdb.DB == nil {
		return
	}
	// A private session leaves no prompt in the registry; its cleanup owns it.
	rows, err := wdb.DB.Query(`SELECT session_id FROM workspace_sessions s
		WHERE closed_at = 0 AND NOT EXISTS (SELECT 1 FROM workspace_metadata WHERE key = ? || s.session_id)`, incognitoPrefix)
	if err != nil {
		note("session_recovery_failed", err)
		return
	}
	// The database has one connection: read every ID before the next query.
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err := errors.Join(err, rows.Err(), rows.Close()); err != nil {
		note("session_recovery_failed", err)
		return
	}
	for _, id := range ids {
		// A session that cannot be read now stays open for the next attempt.
		if err := wdb.SyncSessionMeta(projectDir, id); err != nil {
			note("session_recovery_failed", fmt.Errorf("session %s: %w", id, err))
		} else if err := wdb.CloseSession(id); err != nil {
			note("session_recovery_failed", fmt.Errorf("session %s: %w", id, err))
		}
	}
}

// syncSessionMetaFromDB is the testable core of SyncSessionMeta: it reads
// metadata + cumulative cost from an already-open session DB and writes the
// merged row back to the workspace_sessions registry. Split out so tests can
// exercise the read/write contract without going through the workspace
// folder layout.
func (wdb *DB) syncSessionMetaFromDB(sdb *sql.DB, sessionID string) error {
	meta, err := sessiondb.LoadMeta(sdb)
	if err != nil {
		return err
	}
	totalCost, err := sessiondb.LoadCumulativeCost(sdb)
	if err != nil {
		return err
	}
	if err := wdb.SetAgentName(sessionID, meta.AgentName.String); err != nil {
		return err
	}
	if source, ok, err := sessiondb.LoadImported(context.Background(), sdb); err != nil {
		return err
	} else if ok {
		if _, err := wdb.RecordProgramTitle(context.Background(), sessionID, source.Title); err != nil {
			return err
		}
		if err := wdb.SetSetting(importedFromPrefix+sessionID, source.SourceName); err != nil {
			return err
		}
	}
	return wdb.UpdateSessionMeta(sessionID, meta.TurnCount, meta.MessageCount,
		nullStr(&meta.FirstPrompt), nullStr(&meta.LastPrompt), totalCost)
}

// Close shuts down the workspace database, flushing any pending writes.
func (wdb *DB) Close() error {
	var readerErr error
	if wdb.reader != nil {
		readerErr = wdb.reader.Close()
	}
	if wdb.DB != nil {
		return errors.Join(wdb.DB.Close(), readerErr)
	}
	return readerErr
}

// AttachCollaboration opens the collaboration store on this database. Its
// read transactions use the reader pool.
func (wdb *DB) AttachCollaboration(workspaceID, lockDir string) (*collaboration.Store, error) {
	store, err := collaboration.Attach(wdb.DB, workspaceID, lockDir)
	if err == nil {
		store.UseReader(wdb.reader)
	}
	return store, err
}

// workspaceReaders bounds the read connections of one workspace database.
// Reads are short; a few connections let concurrent agents read in parallel.
const workspaceReaders = 8

// SetAgentName stores the display name of an agent in a session.
func (wdb *DB) SetAgentName(sessionID, name string) error {
	if name == "" {
		return nil
	}
	_, err := wdb.DB.Exec(`INSERT INTO workspace_agent_names(session_id,name) VALUES(?,?) ON CONFLICT(session_id) DO UPDATE SET name=excluded.name`, sessionID, name)
	return err
}

// RecordProgramTitle fills only an empty registry title. A later memory
// summary takes precedence, but this operation never creates a memory.
func (wdb *DB) RecordProgramTitle(ctx context.Context, id, title string) (bool, error) {
	title = memory.TruncateBytes(memory.Redact(strings.Join(strings.Fields(title), " ")), memory.MaxTitleBytes)
	if title == "" {
		return false, nil
	}
	result, err := wdb.DB.ExecContext(ctx, `UPDATE workspace_sessions SET program_title=?
 WHERE session_id=? AND program_title='' AND db_missing=0
 AND NOT EXISTS (SELECT 1 FROM memory_session_summaries WHERE session_id=? AND title!='')
 AND NOT EXISTS (SELECT 1 FROM workspace_metadata WHERE key=?)
 AND NOT EXISTS (SELECT 1 FROM workspace_metadata WHERE key=? AND value=?)`, title, id, id, incognitoPrefix+id, workspaceErrandSessionKey, id)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}
