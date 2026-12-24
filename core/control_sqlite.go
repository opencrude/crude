package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
	"crude/internal/fileuri"
	"crude/types/control"
	"crude/types/inspect"
	"crude/types/usertext"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type sqliteInspection struct {
	Path    string            `json:"path"`
	SQL     string            `json:"sql"`
	Params  []json.RawMessage `json:"params"`
	Explain bool              `json:"explain"`
	Page    inspect.Request   `json:"page"`
}

func (a *actor) prepareSQLiteInspection(in control.Request, owner coreprotocol.Owner) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var q sqliteInspection
	if err := controlDecode(in.Input, &q); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if in.Target.ResourceID != "" || in.Preconditions.Revision != nil || in.Preconditions.OpenEpoch != nil || q.Page.View != "" || q.Page.Filter != "" {
		return controlFailure(in, control.Invalid, "Use path and sql to select data. Use page only for delivery.")
	}
	if q.Page.SnapshotID != "" && (q.Path != "" || q.SQL != "" || q.Params != nil || q.Explain) {
		return controlFailure(in, control.Invalid, "Send only the returned next page to continue this query.")
	}
	if q.Page.SnapshotID == "" && q.Path == "" && in.Caller.Kind != control.AgentCaller {
		return controlFailure(in, control.Denied, "Specify a project database. Only an agent can inspect its own session.")
	}
	if len(q.Path) > 4096 || len(q.SQL) > 16384 || len(q.Params) > 64 {
		return controlFailure(in, control.Invalid, "Use a shorter path or query and at most 64 parameters.")
	}
	journal, dir := a.ws.Collaboration, a.ws.WorkspaceDir
	// A session path selects an open owner, never a raw SQL connection to
	// private storage. Capture its identity on the actor before worker I/O.
	var usageDB *sql.DB
	var sessionID, agentID string
	agentCaller := in.Caller.Kind == control.AgentCaller
	if agentCaller && dir != "" && filepath.IsAbs(q.Path) && filepath.Dir(q.Path) == filepath.Join(dir, "sessions") && filepath.Ext(q.Path) == ".db" {
		sessionID = strings.TrimSuffix(filepath.Base(q.Path), ".db")
		s := a.ws.SessionsByID[sessionID]
		if s == nil || s.Incognito || s.DB == nil {
			return controlFailure(in, control.Denied, "Select an open, non-Incognito session in this workspace.")
		}
		usageDB, agentID = s.DB, s.AgentID
		if agentID == "" {
			agentID = sessionID
		}
	}
	key := semanticInspectionOwner(owner, in) + "/checkout:" + in.Target.ExecutionID
	return func(ctx context.Context) control.Result {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		root, err := a.controlDomainRoot(ctx, in)
		if err != nil {
			return failedControl(in, control.Denied, err.Error())
		}
		page, err := a.runtime.inspections.Read(ctx, key, q.Page, func(ctx context.Context) (inspect.Observation, error) {
			var obs inspect.Observation
			dsn := ":memory:"
			var verify func() error
			if q.Path != "" && usageDB == nil {
				var err error
				dsn, verify, err = inspectionDatabase(root, q.Path, agentCaller)
				if err != nil {
					return obs, err
				}
			}
			store, err := sql.Open("sqlite", dsn)
			if err != nil {
				return obs, err
			}
			defer store.Close()
			conn, err := store.Conn(ctx)
			if err != nil {
				return obs, err
			}
			defer conn.Close()
			source := map[string]any{}
			if usageDB != nil {
				obs.Notes, err = sessiondb.CopyDiagnosticTables(ctx, usageDB, conn, agentID, sessionID, true)
				if err != nil {
					return obs, err
				}
				source["path"], source["agent_id"], source["session_id"] = q.Path, agentID, sessionID
				obs.Notes = append(obs.Notes, "Named session: usage_requests and context_compactions only.")
			} else if q.Path != "" {
				source["path"] = q.Path
			} else {
				if journal == nil || dir == "" {
					return obs, usertext.InputError("The session database is unavailable.")
				}
				agent, err := journal.Agent(ctx, in.Caller.AgentID)
				if err != nil {
					return obs, err
				}
				db, closeDB, err := session.OpenAgentTranscript(ctx, journal, filepath.Join(dir, "sessions"), agent)
				if err != nil {
					return obs, err
				}
				obs.Notes, err = sessiondb.CopyDiagnosticTables(ctx, db, conn, agent.ID, transcriptOwner(agent), false)
				closeDB()
				if err != nil {
					return obs, err
				}
				source["agent_id"], source["session_id"] = agent.ID, agent.SessionID
				obs.Notes = append(obs.Notes, "Session metadata only. Recovery summary, detail and action show up to 1024, 2048 and 512 characters.")
			}
			err = q.collect(ctx, conn, source, &obs)
			if err == nil && verify != nil {
				err = verify()
			}
			return obs, err
		})
		if err != nil {
			if ctx.Err() != nil {
				return failedControl(in, control.Unavailable, "The SQLite read stopped. Use a smaller query.")
			}
			return failedControl(in, control.Invalid, err.Error())
		}
		return control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed, Output: controlJSON(page)}
	}, nil, true
}

// Use a checked path and the native read-only pager, not an arbitrary DSN or
// a copy of the main file. A committed transaction may exist only in the WAL.
func inspectionDatabase(root, name string, agentCaller bool) (string, func() error, error) {
	volume := filepath.VolumeName(name)
	if strings.ContainsAny(name[len(volume):], ":\x00") || strings.HasPrefix(volume, `\\`) || volume != "" && !filepath.IsAbs(name) {
		return "", nil, usertext.InputError("Use a local file path, not a database URL or device name.")
	}
	// Only an explicit absolute agent path requests a same-user external
	// read. Relative paths and project-scoped control clients stay rooted.
	check := func() (string, error) {
		if agentCaller && filepath.IsAbs(name) {
			return externalReadPath(name)
		}
		return controlCheckedPath(root, name, false)
	}
	path, err := check()
	if err != nil {
		return "", nil, err
	}
	for part := range strings.SplitSeq(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, buildinfo.DataDir()) || strings.EqualFold(part, ".git") {
			return "", nil, usertext.InputError("Choose a database outside Crude and Git data folders.")
		}
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() < 100 {
		return "", nil, usertext.InputError("Select an existing SQLite database file.")
	}
	// A read-only SQLite connection may otherwise create WAL sidecars in a
	// writable folder. Use the no-lock immutable reader only for a standalone
	// file, then reject the observation if the file or journal state changed.
	standalone, err := standaloneDatabase(path)
	if err != nil {
		return "", nil, err
	}
	flags := "mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)&_pragma=busy_timeout(500)"
	if standalone {
		flags += "&immutable=1"
	}
	verify := func() error {
		if _, err := check(); err != nil {
			return err
		}
		after, err := os.Lstat(path)
		stillStandalone, sideErr := standaloneDatabase(path)
		if err != nil || sideErr != nil || !os.SameFile(before, after) || standalone && (!stillStandalone || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime())) {
			return usertext.InputError("The database changed during the read. Run the query again.")
		}
		return nil
	}
	return fileuri.SQLiteDSN(path, flags), verify, nil
}

func standaloneDatabase(path string) (bool, error) {
	var wal, shm, journal bool
	for suffix, present := range map[string]*bool{"-wal": &wal, "-shm": &shm, "-journal": &journal} {
		info, err := os.Lstat(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return false, usertext.InputError("A SQLite sidecar is not a regular file. Select a complete backup.")
		}
		*present = true
	}
	if wal != shm {
		return false, usertext.InputError("The SQLite WAL and shared memory files do not match. Select a complete backup.")
	}
	return !wal && !journal, nil
}

func (q sqliteInspection) collect(ctx context.Context, conn *sql.Conn, source map[string]any, obs *inspect.Observation) error {
	for id, limit := range map[int]int{
		sqlite3.SQLITE_LIMIT_ATTACHED: 0, sqlite3.SQLITE_LIMIT_LENGTH: 1 << 20, sqlite3.SQLITE_LIMIT_SQL_LENGTH: 32 << 10,
		sqlite3.SQLITE_LIMIT_COLUMN: 128, sqlite3.SQLITE_LIMIT_VARIABLE_NUMBER: 64, sqlite3.SQLITE_LIMIT_EXPR_DEPTH: 64,
		sqlite3.SQLITE_LIMIT_COMPOUND_SELECT: 16, sqlite3.SQLITE_LIMIT_VDBE_OP: 25000, sqlite3.SQLITE_LIMIT_LIKE_PATTERN_LENGTH: 1024,
	} {
		if _, err := sqlite.Limit(conn, id, limit); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA trusted_schema=OFF; PRAGMA query_only=ON;`); err != nil {
		return err
	}
	statement := strings.TrimSuffix(strings.TrimSpace(q.SQL), ";")
	if statement == "" {
		statement = `SELECT type,name,tbl_name,sql FROM sqlite_schema ORDER BY type,name`
	}
	// Never hand the driver's multi-statement interface a script. SQLite's
	// own parser requires a SELECT in this position, including after WITH.
	if strings.ContainsAny(statement, ";\x00") {
		return usertext.InputError("Use one SELECT. Pass values with semicolons in params.")
	}
	args := make([]any, len(q.Params))
	for i, raw := range q.Params {
		if err := json.Unmarshal(raw, &args[i]); err != nil {
			return err
		}
		switch args[i].(type) {
		case float64:
			if n, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
				args[i] = n
			}
		case nil, string, bool:
		default:
			return usertext.InputError("Use only strings, numbers, booleans or null for parameters.")
		}
	}
	// modernc interrupts the initial step on context cancellation, not
	// subsequent Rows.Next calls. Materialize the bounded result in that step.
	query := "WITH _crude_rows AS MATERIALIZED (SELECT * FROM (\n" + statement + "\n) LIMIT 513) SELECT * FROM _crude_rows"
	if q.Explain {
		query = "EXPLAIN QUERY PLAN SELECT * FROM (\n" + statement + "\n)"
	}
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	source["columns"], source["truncated"] = cols, false
	values, targets := make([]any, len(cols)), make([]any, len(cols))
	for i := range values {
		targets[i] = &values[i]
	}
	total := 0
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return err
		}
		for i, v := range values {
			if b, ok := v.([]byte); ok {
				values[i] = map[string]any{"base64": b}
			}
		}
		raw, err := json.Marshal(values)
		if err != nil {
			return err
		}
		if len(raw) > 32<<10 {
			return usertext.InputError("A result row exceeds 32 KiB. Select fewer columns or use substr().")
		}
		total += len(raw)
		if len(obs.Records) >= 512 || total > 1<<20 {
			source["truncated"] = true
			obs.Notes = append(obs.Notes, "The query returned more rows than this snapshot holds. Narrow the query or use ORDER BY with LIMIT and OFFSET.")
			break
		}
		obs.Records = append(obs.Records, inspect.Record{Kind: "sqlite_row", ID: strconv.Itoa(len(obs.Records) + 1), Value: raw})
	}
	obs.Source = controlJSON(source)
	return rows.Err()
}
