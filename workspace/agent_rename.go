package workspace

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"crude/agent/collaboration"
	"crude/agent/session"
	"crude/internal/damagedsession"
	"crude/internal/fileuri"
	"crude/types/setting"
)

// AgentRename binds a name edit to the selected conversation, not the
// foreground tab. The lifecycle worker owns Run until it returns.
type AgentRename struct {
	dbPath, directory, id, child, previous, name string
	names                                        map[string]string
}

// PrepareAgentRename captures the exact workspace and validates the input.
func (w *Workspace) PrepareAgentRename(id, child, previous, value string) (*AgentRename, error) {
	name, err := session.RenameValue(value)
	if err != nil {
		return nil, err
	}
	if !validClearID(id) || w.WorkspaceDB == nil || w.WorkspaceDir == "" || SessionIsErrand(w.SessionsByID[id]) {
		return nil, errors.New("choose an agent other than Workspace Errand")
	}
	return &AgentRename{dbPath: w.WorkspaceDB.Path, directory: w.WorkspaceDir, id: id,
		child: child, previous: previous, name: name, names: make(map[string]string)}, nil
}

// Run commits the registry, Board and root session metadata in one SQLite
// transaction. Use a private connection so ATTACH cannot leak into another
// operation. A missing conversation must never create a new database.
func (op *AgentRename) Run(ctx context.Context) error {
	path := filepath.Join(op.directory, "sessions", op.id+".db")
	if err := damagedsession.Check(path); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(op.dbPath, "mode=rw&_txlock=immediate&_pragma=busy_timeout(5000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if op.child == "" {
		if _, err := tx.ExecContext(ctx, `ATTACH DATABASE ? AS conversation`, fileuri.SQLiteDSN(path, "mode=rw")); err != nil {
			return err
		}
	}
	stale := errors.New("the agent changed. Open Rename agent again")
	var root string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(n.name,'') FROM workspace_sessions s
		LEFT JOIN workspace_agent_names n ON s.session_id=n.session_id
		WHERE s.session_id=? AND s.db_missing=0 AND NOT EXISTS
		(SELECT 1 FROM workspace_metadata WHERE key=? AND value=s.session_id)`, op.id, workspaceErrandSessionKey).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) || err == nil && op.child == "" && root != op.previous {
		return stale
	}
	if err != nil {
		return err
	}
	if op.child == "" {
		result, err := tx.ExecContext(ctx, `UPDATE conversation.sessions SET agent_name=?
			WHERE id=? AND COALESCE(agent_name,'')=?`, op.name, op.id, root)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return stale
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO workspace_agent_names(session_id,name,chosen) VALUES(?,?,1)
			ON CONFLICT(session_id) DO UPDATE SET name=excluded.name, chosen=1`, op.id, op.name); err != nil {
			return err
		}
	}
	agents, _, err := collaboration.SessionFamily(ctx, tx, op.id)
	if err != nil {
		return err
	}
	for _, id := range agents {
		if op.child != "" && op.child != id {
			continue
		}
		var current, parent, category string
		if err := tx.QueryRowContext(ctx, `SELECT name,parent_id,category FROM collaboration_agents WHERE id=?`, id).Scan(&current, &parent, &category); err != nil {
			return err
		}
		if category == setting.ErrandRoleID {
			continue
		}
		name := op.name
		switch {
		case op.child != "":
			if current != op.previous || parent == "" {
				return stale
			}
			if _, lineage, ok := strings.Cut(current, " sub "); ok {
				name += " sub " + lineage
			}
		case parent != "":
			base, ok := strings.CutSuffix(current, " sub "+root)
			if !ok {
				continue
			}
			name = base + " sub " + name
		}
		if len(name) > 256 {
			return errors.New("the full name is too long. Enter a shorter name")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE collaboration_agents SET name=? WHERE id=?`, name, id); err != nil {
			return err
		}
		op.names[id] = name
	}
	if op.child != "" && op.names[op.child] == "" {
		return stale
	}
	return tx.Commit()
}

// ApplyAgentRename publishes only a successful worker result on the owner.
func (w *Workspace) ApplyAgentRename(op *AgentRename) []string {
	owner := w.SessionsByID[op.id]
	if owner == nil {
		return nil
	}
	root := ""
	if op.child == "" {
		root = op.name
		op.names[owner.AgentID] = root
	}
	if owner.backend != nil {
		owner.backend.ApplyAgentNames(root, op.names)
	}
	var ids []string
	for id, name := range op.names {
		if node := w.AgentMgr.Node(id); node != nil {
			node.Label = name
			if pane := w.agentPane(id); pane != nil {
				pane.Title = name
			}
			ids = append(ids, id)
		}
	}
	w.agentRevision++
	w.SyncAgentStatusInventory()
	return ids
}
