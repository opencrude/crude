package sessiondb

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"crude/internal/damagedsession"
)

type SessionMeta struct {
	ID              string
	ProjectPath     string
	ProjectName     string
	Model           string
	Provider        string
	AccountID       string
	CreatedAt       int64
	ClosedAt        sql.NullInt64
	MessageCount    int
	TurnCount       int
	RoundCount      int // derived assistant/model rounds; not stored in sessions
	FirstPrompt     sql.NullString
	LastPrompt      sql.NullString
	Summary         sql.NullString
	ParentSessionID sql.NullString
	AgentCategory   sql.NullString
	AgentName       sql.NullString
	Depth           int
	// Saved history fields are projected by the workspace registry, not the
	// per-session database. Summary above is the per-session summary field.
	LastUsedAt      int64
	NameChosen      bool // explicitly renamed, even if the new name is in the catalog
	Pinned          bool // scoped to this workspace registration
	HistoryTitle    string
	HistorySummary  string
	HistoryOutcome  string
	HistoryChildren []SavedSubagent
	Damaged         bool // startup isolated this session family
	// ImportedFrom names the agent whose session this session holds, or is
	// empty for a session that Crude started.
	ImportedFrom string
}

// SavedSubagent is the registry's lightweight child identity, not a separate
// resumable session. ParentID is empty for a direct child of the saved root.
type SavedSubagent struct {
	ID, ParentID, Name string
	CreatedAt          int64
	RunState           string
}

func CountAssistantRounds(db *sql.DB) (int, error) {
	var count int
	err := db.QueryRow(`SELECT COUNT(*) FROM messages WHERE role = 'assistant'`).Scan(&count)
	return count, err
}

func Create(db *sql.DB, meta SessionMeta) error {
	_, err := db.Exec(`
		INSERT INTO sessions (id, project_path, project_name, model, provider, account_id, created_at, message_count, turn_count, first_prompt, last_prompt, parent_session_id, agent_category, agent_name, depth)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, meta.ID, meta.ProjectPath, meta.ProjectName, meta.Model, meta.Provider, meta.AccountID,
		meta.CreatedAt, meta.MessageCount, meta.TurnCount,
		meta.FirstPrompt, meta.LastPrompt,
		meta.ParentSessionID, meta.AgentCategory, meta.AgentName, meta.Depth)
	if err != nil {
		return fmt.Errorf("sessiondb: create session: %w", err)
	}
	return nil
}

// UpdateConnection persists the main role's provider/account pair atomically.
func UpdateConnection(db *sql.DB, sessionID, providerID, accountID string) error {
	_, err := db.Exec(`UPDATE sessions SET provider=?, account_id=? WHERE id=?`, providerID, accountID, sessionID)
	return err
}

// UpdateProject rebinds a session's project metadata when a workspace-owned
// backend is created or resumed under an explicit root.
func UpdateProject(db *sql.DB, id, projectPath, projectName string) error {
	_, err := db.Exec(`UPDATE sessions SET project_path = ?, project_name = ? WHERE id = ?`, projectPath, projectName, id)
	return err
}

func CloseSession(db *sql.DB, sessionID string) error {
	_, err := db.Exec(`
		UPDATE sessions SET closed_at = ? WHERE id = ?
	`, time.Now().UnixNano(), sessionID)
	if err != nil {
		return fmt.Errorf("sessiondb: close session: %w", err)
	}
	return nil
}

func UpdateLastPrompt(db *sql.DB, sessionID, prompt string) error {
	if len(prompt) > 200 {
		prompt = prompt[:200]
	}
	_, err := db.Exec(`
		UPDATE sessions SET last_prompt = ? WHERE id = ?
	`, prompt, sessionID)
	if err != nil {
		return fmt.Errorf("sessiondb: update last prompt: %w", err)
	}
	return nil
}

func UpdateFirstPrompt(db *sql.DB, sessionID, prompt string) error {
	if len(prompt) > 200 {
		prompt = prompt[:200]
	}
	_, err := db.Exec(`
		UPDATE sessions SET first_prompt = ? WHERE id = ? AND first_prompt IS NULL
	`, prompt, sessionID)
	if err != nil {
		return fmt.Errorf("sessiondb: update first prompt: %w", err)
	}
	return nil
}

// LoadMeta reads the session row and returns its metadata.
func LoadMeta(db *sql.DB) (SessionMeta, error) {
	var m SessionMeta
	err := db.QueryRow(`
		SELECT id, project_path, project_name, model, provider, account_id,
		       created_at, closed_at, message_count, turn_count,
		       first_prompt, last_prompt, summary,
		       parent_session_id, agent_category, agent_name, depth
		FROM sessions
	`).Scan(&m.ID, &m.ProjectPath, &m.ProjectName, &m.Model, &m.Provider, &m.AccountID,
		&m.CreatedAt, &m.ClosedAt, &m.MessageCount, &m.TurnCount,
		&m.FirstPrompt, &m.LastPrompt, &m.Summary,
		&m.ParentSessionID, &m.AgentCategory, &m.AgentName, &m.Depth)
	if err != nil {
		return m, fmt.Errorf("sessiondb: get meta: %w", err)
	}
	return m, nil
}

// LoadCumulativeCost derives the known cumulative USD amount from the
// authoritative request ledger. Requests with unavailable pricing are not
// silently treated as known free calls.
func LoadCumulativeCost(db *sql.DB) (float64, error) {
	var totalCost float64
	err := db.QueryRow(`
		SELECT COALESCE(SUM(cost_usd), 0) FROM usage_requests WHERE cost_known=1
	`).Scan(&totalCost)
	if err != nil {
		if err == sql.ErrNoRows {
			return 0.0, nil
		}
		return 0.0, fmt.Errorf("sessiondb: get cumulative cost: %w", err)
	}
	return totalCost, nil
}

type ListSessionsOpts struct {
	Limit  int
	Offset int
}

func ListSessionsPaginated(sessionsRoot string, opts ListSessionsOpts) ([]SessionMeta, int, error) {
	files, err := filepath.Glob(filepath.Join(sessionsRoot, "*.db"))
	if err != nil {
		return nil, 0, fmt.Errorf("sessiondb: list sessions glob: %w", err)
	}

	if len(files) == 0 {
		return nil, 0, nil
	}

	var allMetas []SessionMeta
	for _, path := range files {
		db, err := OpenReader(path, 1)
		if err != nil {
			continue
		}

		var m SessionMeta
		err = db.QueryRow(`
			SELECT id, project_path, project_name, model, provider, account_id,
			       created_at, closed_at, message_count, turn_count,
			       first_prompt, last_prompt, summary,
			       parent_session_id, agent_category, agent_name, depth
			FROM sessions
		`).Scan(&m.ID, &m.ProjectPath, &m.ProjectName, &m.Model, &m.Provider, &m.AccountID,
			&m.CreatedAt, &m.ClosedAt, &m.MessageCount, &m.TurnCount,
			&m.FirstPrompt, &m.LastPrompt, &m.Summary,
			&m.ParentSessionID, &m.AgentCategory, &m.AgentName, &m.Depth)
		db.Close()
		if err != nil {
			continue
		}
		if m.TurnCount == 0 {
			continue
		}
		allMetas = append(allMetas, m)
	}

	// This standalone file scan has no workspace activity journal. Use
	// creation, not maintenance writes to the files, and break ties before paging.
	sort.Slice(allMetas, func(i, j int) bool {
		if allMetas[i].CreatedAt == allMetas[j].CreatedAt {
			return allMetas[i].ID < allMetas[j].ID
		}
		return allMetas[i].CreatedAt > allMetas[j].CreatedAt
	})
	total := len(allMetas)

	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}

	start := min(max(0, opts.Offset), total)
	end := start + min(limit, total-start)

	return allMetas[start:end], total, nil
}

func ListSessions(sessionsRoot string) ([]SessionMeta, error) {
	metas, _, err := ListSessionsPaginated(sessionsRoot, ListSessionsOpts{Limit: 0, Offset: 0})
	if err != nil {
		return nil, err
	}
	return metas, nil
}

func DeleteSession(sessionsRoot, sessionID string) error {
	dbPath := filepath.Join(sessionsRoot, sessionID+".db")
	if err := damagedsession.Check(dbPath); err != nil {
		return err
	}
	if err := os.Remove(dbPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("sessiondb: delete db: %w", err)
	}
	dirPath := filepath.Join(sessionsRoot, sessionID)
	if err := os.RemoveAll(dirPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("sessiondb: delete dir: %w", err)
	}
	return nil
}

func CleanOldSessions(sessionsRoot string) {
	entries, err := os.ReadDir(sessionsRoot)
	if err != nil {
		return
	}

	cutoff := time.Now().Add(-30 * 24 * time.Hour)

	for _, entry := range entries {
		path := filepath.Join(sessionsRoot, entry.Name())
		if entry.IsDir() {
			path += ".db"
		}
		if damagedsession.Check(path) != nil {
			continue
		}
		if entry.IsDir() {
			fi, err := entry.Info()
			if err != nil {
				continue
			}
			if fi.ModTime().Before(cutoff) {
				os.RemoveAll(filepath.Join(sessionsRoot, entry.Name()))
			}
			continue
		}
		if filepath.Ext(entry.Name()) == ".db" {
			fi, err := entry.Info()
			if err != nil {
				continue
			}
			if fi.ModTime().Before(cutoff) {
				os.Remove(filepath.Join(sessionsRoot, entry.Name()))
			}
		}
	}
}
