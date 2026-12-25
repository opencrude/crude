package core

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
	"crude/internal/fileuri"
	"crude/types/control"
	"crude/types/inspect"
	"crude/types/usertext"
	"crude/workspace"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// diagnostics.sqlite reads any SQLite file that the agent's own shell could
// read. A refusal here protects nothing and only stops the work, so there are
// four: a write, more than one statement, an Incognito session of another
// agent, and a path outside the checkout from a client that is not an agent.
// What does not fit an answer is cut and named in the notes, never refused.

const (
	sqliteTime  = 30 * time.Second
	sqliteRows  = 4096
	sqliteBytes = 3 << 20 // of one observation (inspect.Store)
	// sqliteValue bounds one value inside the engine. The core shares its
	// memory with every session.
	sqliteValue = 64 << 20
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
	agentCaller := in.Caller.Kind == control.AgentCaller
	if q.Path != "" || q.SQL != "" {
		// A query next to the page of an earlier one is a query to run.
		q.Page.SnapshotID = ""
	} else if q.Page.SnapshotID == "" && !agentCaller {
		return controlFailure(in, control.Denied, "Specify a project database. Only an agent can inspect its own session.")
	}
	q.Page.View = ""
	journal, dir := a.ws.Collaboration, a.ws.WorkspaceDir
	private := make(map[string]bool)
	for id, s := range a.ws.SessionsByID {
		if s.Incognito {
			private[id] = true
		}
	}
	key := semanticInspectionOwner(owner, in) + "/checkout:" + in.Target.ExecutionID
	return func(ctx context.Context) control.Result {
		root, err := a.controlDomainRoot(ctx, in)
		if err != nil {
			return failedControl(in, control.Denied, err.Error())
		}
		// The limit is on the query. A read that waits its turn behind other
		// reads has not started, so the wait does not count.
		late := false
		page, err := a.runtime.inspections.Read(ctx, key, q.Page, func(ctx context.Context) (obs inspect.Observation, err error) {
			ctx, cancel := context.WithTimeout(ctx, sqliteTime)
			defer func() {
				late = errors.Is(ctx.Err(), context.DeadlineExceeded)
				cancel()
			}()
			if q.Path != "" {
				path, err := inspectionPath(root, q.Path, agentCaller)
				if err != nil {
					return inspect.Observation{}, err
				}
				if id, hidden := workspace.IncognitoSession(ctx, path); hidden || private[id] {
					return inspect.Observation{}, usertext.InputError("This session is Incognito. Only its own agent can read it.")
				}
				return q.read(ctx, path, map[string]any{"path": path})
			}
			if journal == nil || dir == "" {
				return inspect.Observation{}, usertext.InputError("The session database is unavailable.")
			}
			agent, err := journal.Agent(ctx, in.Caller.AgentID)
			if err != nil {
				return inspect.Observation{}, err
			}
			path, err := session.AgentTranscriptPath(ctx, journal, filepath.Join(dir, "sessions"), agent)
			if err != nil {
				return inspect.Observation{}, err
			}
			return q.read(ctx, path, map[string]any{"path": path, "agent_id": agent.ID, "session_id": agent.SessionID})
		})
		if err != nil {
			if late {
				return failedControl(in, control.Unavailable, fmt.Sprintf("The query did not finish in %d seconds. Use an index, a narrower WHERE or a LIMIT. explain shows the plan.", int(sqliteTime.Seconds())))
			}
			if ctx.Err() != nil {
				return failedControl(in, control.Unavailable, "The read stopped before it finished.")
			}
			return failedControl(in, control.Invalid, err.Error())
		}
		return control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed, Output: controlJSON(page)}
	}, nil, true
}

// inspectionPath finds the database file. An agent names it as in its shell: an
// absolute path, one from the checkout, one with ~, a file: address or a link.
// Any other control client stays inside the checkout.
func inspectionPath(root, name string, agentCaller bool) (string, error) {
	if strings.ContainsRune(name, 0) {
		return "", usertext.InputError("The path has a character that no file name can have.")
	}
	path := name
	if !agentCaller {
		checked, err := controlCheckedPath(root, name, false)
		if err != nil {
			return "", err
		}
		for part := range strings.SplitSeq(filepath.ToSlash(checked), "/") {
			if strings.EqualFold(part, buildinfo.DataDir()) {
				return "", usertext.InputError("Choose a database outside Crude's data folder.")
			}
		}
		path = checked
	} else {
		if strings.HasPrefix(name, "file:") {
			address, _, _ := strings.Cut(name, "?")
			local, err := fileuri.ToPath(address)
			if err != nil {
				return "", err
			}
			path = local
		} else if rest, ok := strings.CutPrefix(filepath.ToSlash(name), "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			path = filepath.Join(home, rest)
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", usertext.InputError("There is no file at " + path + ".")
		}
		if err != nil {
			return "", err
		}
		path = resolved
	}
	if info, err := os.Stat(path); err != nil {
		return "", err
	} else if !info.Mode().IsRegular() {
		return "", usertext.InputError(path + " is not a file.")
	}
	return path, nil
}

// read answers the query from the file. A file that changes in the middle is
// read again: the reader asked about its content, not about its timing.
func (q sqliteInspection) read(ctx context.Context, path string, source map[string]any) (obs inspect.Observation, err error) {
	for attempt := range 4 {
		var steady func() bool
		var done func()
		var dsn string
		if dsn, steady, done, err = openInspection(ctx, path, attempt > 0 && hotJournal(err)); err != nil {
			return obs, err
		}
		obs = inspect.Observation{}
		err = q.query(ctx, dsn, source, &obs)
		done()
		if ctx.Err() != nil {
			return obs, ctx.Err()
		}
		if steady() && !hotJournal(err) {
			break
		}
		if err == nil && attempt == 3 {
			obs.Notes = append(obs.Notes, "The file changed during the read. Rows can come from before and after the change.")
		}
	}
	return obs, err
}

func hotJournal(err error) bool {
	failure, ok := errors.AsType[*sqlite.Error](err)
	return ok && (failure.Code() == sqlite3.SQLITE_READONLY_ROLLBACK || failure.Code() == sqlite3.SQLITE_READONLY_RECOVERY)
}

// openInspection chooses how SQLite opens the file, so that a read changes
// nothing beside it. steady reports whether the way of reading was right until
// its end.
//
//   - A file alone is opened as immutable: a normal reader would create the
//     shared memory of a WAL next to it.
//   - A file with a complete WAL is in use, and SQLite's own locks apply.
//   - A WAL without its shared memory is part of a copy or a backup. SQLite must
//     build that memory, so it works in a private folder. The same is true for a
//     journal that a crash left (recover).
func openInspection(ctx context.Context, path string, recover bool) (dsn string, steady func() bool, done func(), err error) {
	const flags = "_pragma=query_only(1)&_pragma=trusted_schema(0)&_pragma=busy_timeout(5000)"
	before, err := os.Stat(path)
	if err != nil {
		return "", nil, nil, err
	}
	present := func(suffix string) bool {
		info, err := os.Stat(path + suffix)
		return err == nil && info.Mode().IsRegular() && (suffix == "-shm" || info.Size() > 0)
	}
	done = func() {}
	wal, shm, journal := present("-wal"), present("-shm"), present("-journal")
	switch {
	case recover || wal && !shm:
		folder, err := os.MkdirTemp("", "crude-sqlite-")
		if err != nil {
			return "", nil, nil, err
		}
		done = func() { _ = os.RemoveAll(folder) }
		private := filepath.Join(folder, "copy.db")
		// A WAL is read without a change to the database, so a second name for
		// the same file is enough. A journal is written back into it.
		if recover || os.Link(path, private) != nil {
			err = copyFile(ctx, path, private)
		}
		for _, suffix := range []string{"-wal", "-journal"} {
			if err == nil && present(suffix) {
				err = copyFile(ctx, path+suffix, private+suffix)
			}
		}
		if err != nil {
			done()
			return "", nil, nil, err
		}
		mode := "mode=ro&"
		if recover {
			mode = "mode=rw&"
		}
		return fileuri.SQLiteDSN(private, mode+flags), func() bool { return true }, done, nil
	case wal || journal:
		return fileuri.SQLiteDSN(path, "mode=ro&"+flags), func() bool { return true }, done, nil
	}
	return fileuri.SQLiteDSN(path, "mode=ro&immutable=1&"+flags), func() bool {
		after, err := os.Stat(path)
		return err == nil && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime()) && !present("-wal") && !present("-journal")
	}, done, nil
}

func copyFile(ctx context.Context, from, to string) (err error) {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	for err == nil && ctx.Err() == nil {
		_, err = io.CopyN(out, in, 16<<20)
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return cmp.Or(err, ctx.Err())
}

func (q sqliteInspection) query(ctx context.Context, dsn string, source map[string]any, obs *inspect.Observation) error {
	store, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer store.Close()
	conn, err := store.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_LENGTH, sqliteValue); err != nil {
		return err
	}
	statement, err := oneStatement(q.SQL)
	if err != nil {
		return err
	}
	args, err := q.arguments()
	if err != nil {
		return err
	}
	if statement == "" {
		tables, err := tableNames(ctx, conn)
		if err != nil {
			return err
		}
		source["tables"] = tables
		statement = `SELECT type,name,tbl_name,sql FROM sqlite_schema WHERE name NOT LIKE 'sqlite_autoindex_%' ORDER BY type<>'table',type<>'view',type,name`
	}
	rows, err := conn.QueryContext(ctx, q.wrap(statement), args...)
	if err != nil {
		return explainFailure(ctx, conn, statement, err)
	}
	defer rows.Close()
	return q.collect(rows, source, obs)
}

// wrap makes SQLite find all rows in its first step: the driver stops that step
// when the time is over, but not the ones after it.
func (q sqliteInspection) wrap(statement string) string {
	switch word := firstWord(statement); {
	case word == "PRAGMA" || word == "EXPLAIN":
		return statement
	case q.Explain:
		return "EXPLAIN QUERY PLAN " + statement
	}
	return fmt.Sprintf("WITH _crude_rows AS MATERIALIZED (SELECT * FROM (\n%s\n) LIMIT %d) SELECT * FROM _crude_rows", statement, sqliteRows+1)
}

func (q sqliteInspection) arguments() ([]any, error) {
	args := make([]any, len(q.Params))
	for i, raw := range q.Params {
		if err := json.Unmarshal(raw, &args[i]); err != nil {
			return nil, err
		}
		switch args[i].(type) {
		case float64:
			if n, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
				args[i] = n
			}
		case nil, string, bool:
		default:
			// json_each(?) reads a list, for example for IN.
			args[i] = string(raw)
		}
	}
	return args, nil
}

func (q sqliteInspection) collect(rows *sql.Rows, source map[string]any, obs *inspect.Observation) error {
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	source["columns"], source["truncated"] = cols, false
	values, targets := make([]any, len(cols)), make([]any, len(cols))
	for i := range values {
		targets[i] = &values[i]
	}
	// A row must fit a page, with room for the page's own facts.
	room := max(1024, cmp.Or(q.Page.MaxBytes, inspect.DefaultBytes)-3072-len(controlJSON(source)))
	filter := strings.ToLower(q.Page.Filter)
	total, wasCut := 0, false
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return err
		}
		raw, cut, err := rowJSON(values, room)
		if err != nil {
			return err
		}
		if filter != "" && !strings.Contains(strings.ToLower(string(raw)), filter) {
			continue
		}
		wasCut = wasCut || cut
		total += len(raw)
		if len(obs.Records) >= sqliteRows || total > sqliteBytes {
			source["truncated"] = true
			obs.Notes = append(obs.Notes, fmt.Sprintf("There are more rows. This answer holds the first %d. Use WHERE, or ORDER BY with LIMIT and OFFSET, for the others.", len(obs.Records)))
			break
		}
		obs.Records = append(obs.Records, inspect.Record{Kind: "sqlite_row", ID: strconv.Itoa(len(obs.Records) + 1), Value: raw})
	}
	if wasCut {
		obs.Notes = append(obs.Notes, "Long values are cut where they say so. Read more with substr(column, start, length), or with a larger page.max_bytes.")
	}
	obs.Source = controlJSON(source)
	return rows.Err()
}

// rowJSON encodes a row in at most room bytes. It cuts the longest values first.
func rowJSON(values []any, room int) (raw []byte, cut bool, err error) {
	for limit := room; ; limit /= 2 {
		out := make([]any, len(values))
		for i, value := range values {
			switch v := value.(type) {
			case []byte:
				cell := map[string]any{"base64": v}
				if len(v) > limit {
					cell, cut = map[string]any{"base64": v[:limit], "bytes": len(v)}, true
				}
				out[i] = cell
			case string:
				if len(v) > limit {
					end := limit
					for end > 0 && !utf8.RuneStart(v[end]) {
						end--
					}
					v, cut = fmt.Sprintf("%s… [cut, %d bytes in all]", v[:end], len(v)), true
				}
				out[i] = v
			default:
				out[i] = v
			}
		}
		if raw, err = json.Marshal(out); err != nil || len(raw) <= room || limit <= 8 {
			return raw, cut, err
		}
	}
}

// oneStatement returns the statement without its last semicolon. It knows text,
// names and comments, where a semicolon ends nothing.
func oneStatement(text string) (string, error) {
	end := -1
	for i := 0; i < len(text); i++ {
		skip := func(closing string) {
			if at := strings.Index(text[i+1:], closing); at >= 0 {
				i += at + len(closing)
			} else {
				i = len(text)
			}
		}
		switch c := text[i]; {
		case c == '-' && strings.HasPrefix(text[i:], "--"):
			skip("\n")
			continue
		case c == '/' && strings.HasPrefix(text[i:], "/*"):
			i++
			skip("*/")
			continue
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			continue
		case c == ';':
			if end < 0 {
				end = i
			}
			continue
		case end >= 0 && strings.TrimSpace(text[:end]) != "":
			return "", usertext.InputError("Send one statement at a time. Run the next one in another call.")
		case c == '\'' || c == '"' || c == '`':
			skip(string(c))
		case c == '[':
			skip("]")
		}
		end = -1
	}
	if end >= 0 {
		text = text[:end]
	}
	statement := strings.TrimSpace(text)
	switch word := firstWord(statement); word {
	case "", "SELECT", "WITH", "VALUES", "EXPLAIN":
	case "PRAGMA":
		if !readsPragma(statement) {
			return "", usertext.InputError("This PRAGMA sets a value. The read cannot change the database.")
		}
	default:
		return "", usertext.InputError(word + " changes a database. This tool only reads: use SELECT, WITH, VALUES, EXPLAIN or PRAGMA.")
	}
	return statement, nil
}

// firstWord is the keyword that a statement starts with, after its comments.
func firstWord(statement string) string {
	for {
		statement = strings.TrimSpace(statement)
		if rest, ok := strings.CutPrefix(statement, "--"); ok {
			_, statement, _ = strings.Cut(rest, "\n")
		} else if rest, ok := strings.CutPrefix(statement, "/*"); ok {
			_, statement, _ = strings.Cut(rest, "*/")
		} else {
			break
		}
	}
	end := strings.IndexFunc(statement, func(r rune) bool { return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') })
	if end < 0 {
		end = len(statement)
	}
	if end == 0 && statement != "" {
		return statement[:1]
	}
	return strings.ToUpper(statement[:end])
}

// readsPragma accepts each PRAGMA without a value, and those whose value names
// what to read. Some of the others change the engine for the whole core.
func readsPragma(statement string) bool {
	name, value, given := strings.Cut(statement[strings.IndexFunc(statement, func(r rune) bool { return r == 'P' || r == 'p' })+len("PRAGMA"):], "(")
	if strings.Contains(name, "=") {
		return false
	}
	_, last, schema := strings.Cut(name, ".")
	if schema {
		name = last
	}
	return !given || value == "" || slices.Contains([]string{"table_info", "table_xinfo", "table_list", "index_list", "index_info", "index_xinfo",
		"foreign_key_list", "foreign_key_check", "integrity_check", "quick_check"}, strings.ToLower(strings.TrimSpace(name)))
}

func tableNames(ctx context.Context, conn *sql.Conn) (names []string, err error) {
	rows, err := conn.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// explainFailure adds the names that exist to an error about one that does not,
// so that the next query can be right.
func explainFailure(ctx context.Context, conn *sql.Conn, statement string, failure error) error {
	text := failure.Error()
	if !strings.Contains(text, "no such column") && !strings.Contains(text, "no such table") {
		return failure
	}
	tables, err := tableNames(ctx, conn)
	if err != nil {
		return failure
	}
	var known []string
	for _, table := range tables {
		if !strings.Contains(strings.ToLower(statement), strings.ToLower(table)) {
			continue
		}
		var columns sql.NullString
		if conn.QueryRowContext(ctx, `SELECT group_concat(name, ', ') FROM pragma_table_xinfo(?)`, table).Scan(&columns) == nil && columns.String != "" {
			known = append(known, table+" has "+columns.String)
		}
	}
	if len(known) == 0 || strings.Contains(text, "no such table") {
		known = append(known, "The tables are "+strings.Join(tables, ", "))
	}
	hint := strings.Join(known, ". ")
	if len(hint) > 6000 {
		hint = hint[:6000] + "…"
	}
	return fmt.Errorf("%w. %s", failure, hint)
}
