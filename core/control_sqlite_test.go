package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/sessiondb"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/internal/fileuri"
	"crude/types/control"
	"crude/types/inspect"
)

func TestSQLiteInspectionLiveWALAndPaging(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	path := filepath.Join(root, "history.db")
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, "mode=rwc"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL;
		CREATE TABLE sample(id INTEGER PRIMARY KEY, payload BLOB);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<17000)
		INSERT INTO sample SELECT i,zeroblob(4096) FROM n;
		PRAGMA wal_checkpoint(TRUNCATE);
		INSERT INTO sample VALUES (17001,x'01ff');
		BEGIN; INSERT INTO sample VALUES (17002,x'02');`); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() <= coreprotocol.MaxFileRead {
		t.Fatal("not a large database", err)
	}
	client := controlWireClient(t, failureRuntime(t), "sql-observer")
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.ControlClientRegister, &coreprotocol.ControlClientGrant{Effects: []control.Effect{control.Read}}, nil); err != nil {
		t.Fatal(err)
	}
	read := func(id string, input map[string]any) inspect.Page {
		t.Helper()
		var out control.Result
		req := &control.Request{ID: id, CommandID: "diagnostics.sqlite", Input: controlJSON(input)}
		if _, err := client.CallWith(ctx, attached.WorkspaceID, coreprotocol.ControlExecute, req, &out, coreclient.CallOptions{ID: id}); err != nil {
			t.Fatal(err)
		}
		var p inspect.Page
		if out.Fault != nil || json.Unmarshal(out.Output, &p) != nil {
			t.Fatalf("SQL gateway: %+v", out.Fault)
		}
		return p
	}
	p := read("live-wal", map[string]any{"path": "history.db", "sql": "SELECT id,payload FROM sample ORDER BY id DESC LIMIT 1"})
	if len(p.Records) != 1 || string(p.Records[0].Value) != `[17001,{"base64":"Af8="}]` {
		t.Fatal("wrong committed snapshot", p)
	}
	absolute := read("absolute-wal", map[string]any{"path": path, "sql": "SELECT max(id) FROM sample"})
	if string(absolute.Records[0].Value) != "[17001]" {
		t.Fatal("absolute path lost committed WAL data", absolute)
	}
	page := read("large-query", map[string]any{"path": "history.db", "sql": "SELECT id FROM sample ORDER BY id", "page": inspect.Request{Limit: 2}})
	if page.Total != sqliteRows || page.Next == nil || !strings.Contains(string(page.Source), `"truncated":true`) {
		t.Fatal(page.Total, string(page.Source))
	}
	plan := read("query-plan", map[string]any{"path": "history.db", "sql": "SELECT id FROM sample WHERE id=?", "params": []any{17001}, "explain": true})
	if !strings.Contains(string(controlJSON(plan)), "SEARCH sample") {
		t.Fatal("query plan lost", plan)
	}
	if _, err := db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	p = read("closed-wal", map[string]any{"path": "history.db", "sql": "SELECT max(id) FROM sample"})
	if string(p.Records[0].Value) != "[17001]" {
		t.Fatal("closed WAL changed")
	}
	for _, s := range []string{"-shm", "-wal", "-journal"} {
		if _, err := os.Stat(path + s); !os.IsNotExist(err) {
			t.Fatal("read created a sidecar", s)
		}
	}
}

func TestSQLiteDiagnosticReadGateway(t *testing.T) {
	a := controlExecutionFixture(t)
	a.runtime = &Runtime{}
	ctx := t.Context()
	agent, err := a.ws.Collaboration.RegisterAgent(ctx, collaboration.AgentRegistration{ID: "reader", Name: "Reader", SessionID: "reader-session", OwnerInstance: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := a.ws.Collaboration.StartRun(ctx, collaboration.StartRunRequest{AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(a.ws.WorkspaceDir, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sessiondb.OpenAndMigrate(filepath.Join(dir, agent.SessionID+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sessiondb.CreateSessionRow(db, agent.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.BeginAgentTurn(db, agent.SessionID, agent.ID, 7, "human"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages (role,origin,visibility,tool_name,tool_error,sequence_num,turn_number,agent_id,created_at,reasoning)
		VALUES ('tool','tool','conversation','read_file',1,1,7,?,1,'private-trace'), ('tool','tool','conversation','other-tool',1,2,7,'other-agent',1,'private')`, agent.SessionID); err != nil {
		t.Fatal(err)
	}
	owner := coreprotocol.Owner{ClientID: "agent:reader", Epoch: agent.RuntimeEpoch}
	call := func(ctx context.Context, args any) control.Result {
		t.Helper()
		in := control.Request{ID: "inspect", CommandID: "diagnostics.sqlite", Caller: control.Caller{Kind: control.AgentCaller, AgentID: agent.ID, RunID: run.ID}, Target: control.Target{SessionID: agent.SessionID}, Input: controlJSON(args)}
		fn, _, ok := a.prepareControlDomain(in, owner)
		if !ok {
			t.Fatal("diagnostics.sqlite has no domain route")
		}
		return fn(ctx)
	}
	page := func(args any) inspect.Page {
		t.Helper()
		r := call(ctx, args)
		var p inspect.Page
		if r.State != control.Committed || json.Unmarshal(r.Output, &p) != nil {
			t.Fatalf("read failed: %+v", r.Fault)
		}
		return p
	}
	refused := func(args map[string]any, words string) {
		t.Helper()
		if r := call(ctx, args); r.Fault == nil || !strings.Contains(r.Fault.Message, words) {
			t.Fatalf("%v: want a refusal that says %q, got %+v %.300s", args, words, r.Fault, r.Output)
		}
	}
	one := func(args map[string]any) string {
		t.Helper()
		p := page(args)
		if len(p.Records) != 1 {
			t.Fatalf("%v: %d rows, notes %v", args, len(p.Records), p.Notes)
		}
		return string(p.Records[0].Value)
	}
	t.Setenv("PATH", t.TempDir()) // no external sqlite3 executable

	// Without a path an agent reads its own session, with every table and the
	// types that the columns have. A copy without types once made generation=7
	// find nothing.
	schema := page(map[string]any{})
	if text := string(controlJSON(schema)); !strings.Contains(text, "agent_recoveries") || !strings.Contains(string(schema.Source), `"usage_requests"`) {
		t.Fatal("the first answer does not name the tables", text)
	}
	if got := one(map[string]any{"sql": `WITH failed AS (SELECT * FROM messages WHERE tool_error=1)
		SELECT tool_name, generation FROM failed JOIN agent_turns ON generation=turn_number WHERE failed.agent_id=? AND generation=7;`, "params": []any{agent.SessionID}}); got != `["read_file",7]` {
		t.Fatal("wrong rows", got)
	}
	if got := one(map[string]any{"sql": "SELECT typeof(turn_number) FROM messages LIMIT 1"}); got != `["integer"]` {
		t.Fatal("the column lost its type", got)
	}

	// Only what would change something is refused, and the answer says why.
	for sql, words := range map[string]string{
		"DELETE FROM messages": "only reads", "ATTACH 'another.db' AS other": "only reads", "VACUUM INTO 'copy.db'": "only reads",
		"PRAGMA query_only=OFF": "sets a value", "PRAGMA hard_heap_limit(1)": "sets a value", "SELECT 1; SELECT 2": "one statement",
		"SELECT load_extension('untrusted')": "", "SELECT zeroblob(1000000000)": "",
		"WITH x AS (SELECT 1) UPDATE agent_turns SET state='done' RETURNING state": "",
		"SELECT origni FROM messages": "messages has ", "SELECT * FROM mesages": "The tables are ",
	} {
		refused(map[string]any{"sql": sql}, words)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM messages").Scan(&count); err != nil || count != 2 {
		t.Fatal("source changed")
	}

	// Forms of a statement that are fine.
	for sql, want := range map[string]string{
		"SELECT 'a;b' || \"tool_name\" FROM messages WHERE sequence_num=1 -- a note; with more\n;": `["a;bread_file"]`,
		"/* first; */ VALUES (1);;":                                  `[1]`,
		"select count(*) from pragma_table_info('messages') where 1": "",
		"PRAGMA user_version":                                        "",
		"EXPLAIN QUERY PLAN SELECT 1":                                "",
		"SELECT group_concat(value,'; ') FROM json_each('[1,2]')":    `["1; 2"]`,
	} {
		if got := one(map[string]any{"sql": sql}); want != "" && got != want {
			t.Fatalf("%s: %s", sql, got)
		}
	}
	if p := page(map[string]any{"sql": "PRAGMA table_info(messages)"}); p.Total < 10 {
		t.Fatal("no columns", p.Total)
	}
	if got := one(map[string]any{"sql": "SELECT count(*) FROM messages WHERE sequence_num IN (SELECT value FROM json_each(?))", "params": []any{[]int{1, 2}}}); got != "[2]" {
		t.Fatal("a list is not a parameter", got)
	}
	// Wide and long rows are cut, not refused.
	wide := "SELECT " + strings.Repeat("1,", 300) + "printf('%.*c',200000,'x')"
	if p := page(map[string]any{"sql": wide}); len(p.Records) != 1 || !strings.Contains(string(p.Records[0].Value), "200000 bytes in all") || !strings.Contains(strings.Join(p.Notes, " "), "substr") {
		t.Fatalf("a long value: %d rows, %v", len(p.Records), p.Notes)
	}

	name := "project #1: a.db"
	if runtime.GOOS == "windows" {
		name = "project #1.db"
	}
	path := filepath.Join(a.ws.RootPath, name)
	project, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, "mode=rwc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := project.Exec(`CREATE TABLE sample(id INTEGER PRIMARY KEY, label TEXT); INSERT INTO sample VALUES (1,'one'),(2,'two'),(3,NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := project.Close(); err != nil {
		t.Fatal(err)
	}
	label := func(path string) map[string]any {
		return map[string]any{"path": path, "sql": "SELECT label FROM sample WHERE id=?", "params": []int{2}}
	}
	t.Run("every place that a shell can read", func(t *testing.T) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		places := []string{name, path, fileuri.FromPath(path) + "?mode=rwc"}
		for _, at := range []string{filepath.Join(home, name), filepath.Join(home, ".git", "x.db"), filepath.Join(a.ws.WorkspaceDir, "other.db"), filepath.Join(home, ".crude", "workspaces", "w", "workspace.db")} {
			if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(at, data, 0o600); err != nil {
				t.Fatal(err)
			}
			places = append(places, at)
		}
		places = append(places, "~/"+name)
		if link := filepath.Join(home, "link.db"); os.Symlink(path, link) == nil {
			places = append(places, link)
		}
		for _, at := range places {
			if got := one(label(at)); got != `["two"]` {
				t.Fatalf("%s: %s", at, got)
			}
		}
		refused(map[string]any{"path": path, "sql": "DELETE FROM sample"}, "only reads")
		refused(map[string]any{"path": filepath.Join(home, "none.db")}, "There is no file at")
		refused(map[string]any{"path": home}, "is not a file")
		for _, at := range []string{filepath.Join(home, name), filepath.Join(a.ws.WorkspaceDir, "other.db")} {
			in := control.Request{ID: "external", CommandID: "diagnostics.sqlite", Input: controlJSON(label(at))}
			fn, _, _ := a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "external", Epoch: 1})
			if fn(ctx).Fault == nil {
				t.Fatal("a project control client read outside its checkout")
			}
		}
	})
	t.Run("copies of a database in use", func(t *testing.T) {
		live := filepath.Join(t.TempDir(), "live.db")
		db, err := sql.Open("sqlite", fileuri.SQLiteDSN(live, "mode=rwc"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE sample(id INTEGER PRIMARY KEY, label TEXT);
			PRAGMA wal_checkpoint(TRUNCATE); INSERT INTO sample VALUES (2,'two')`); err != nil {
			t.Fatal(err)
		}
		folder := t.TempDir()
		snapshot := filepath.Join(folder, "25.db")
		for _, suffix := range []string{"", "-wal"} { // no -shm, as cp makes it
			data, err := os.ReadFile(live + suffix)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(snapshot+suffix, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := one(label(snapshot)); got != `["two"]` {
			t.Fatal("the WAL of a copy was lost", got)
		}
		if files, err := os.ReadDir(folder); err != nil || len(files) != 2 {
			t.Fatalf("the read left files: %v, %v", files, err)
		}
	})
	t.Run("sessions", func(t *testing.T) {
		peer := a.ws.Sessions[0]
		named := filepath.Join(dir, peer.SessionID+".db")
		if err := sessiondb.UpsertUsageRecord(peer.DB, sessiondb.UsageRecord{
			RequestID: "after", SessionID: peer.SessionID, AgentID: peer.SessionID, TurnGeneration: 9,
			ContextProjected: 175196, ContextUsed: 352824,
		}); err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"path": named, "sql": "SELECT context_used-context_projected FROM usage_requests WHERE turn_generation=9"}
		if got := one(args); got != "[177628]" {
			t.Fatal("wrong usage", got)
		}
		for _, table := range []string{"messages", "agent_recoveries", "session_agent_settings"} {
			page(map[string]any{"path": named, "sql": "SELECT * FROM " + table})
		}
		closed := filepath.Join(dir, "closed-session.db")
		other, err := sessiondb.OpenAndMigrate(closed)
		if err != nil {
			t.Fatal(err)
		}
		if err := other.Close(); err != nil {
			t.Fatal(err)
		}
		page(map[string]any{"path": closed, "sql": "SELECT count(*) FROM messages"})
		// Incognito is a promise to the person, not a limit of the tool.
		peer.Incognito = true
		refused(args, "Incognito")
		peer.Incognito = false
		one(args)
	})
	t.Run("many questions at once", func(t *testing.T) {
		var failed atomic.Pointer[control.Fault]
		var group sync.WaitGroup
		for i := range 24 {
			group.Go(func() {
				in := control.Request{ID: fmt.Sprint("batch-", i), CommandID: "diagnostics.sqlite", Caller: control.Caller{Kind: control.AgentCaller, AgentID: agent.ID, RunID: run.ID},
					Target: control.Target{SessionID: agent.SessionID}, Input: controlJSON(map[string]any{"path": path, "sql": "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<200000) SELECT sum(i) FROM n"})}
				fn, _, _ := a.prepareControlDomain(in, owner)
				if r := fn(ctx); r.Fault != nil {
					failed.Store(r.Fault)
				}
			})
		}
		group.Wait()
		if fault := failed.Load(); fault != nil {
			t.Fatalf("a question in a batch was refused: %+v", fault)
		}
	})

	first := page(map[string]any{"path": name, "sql": "SELECT id, label FROM sample ORDER BY id", "page": inspect.Request{Limit: 1}})
	if first.Total != 3 || first.Next == nil || string(first.Records[0].Value) != `[1,"one"]` {
		t.Fatal(first)
	}
	if got := page(map[string]any{"path": name, "page": inspect.Request{Filter: "SAMPLE", Limit: 6}}); got.Total != 1 {
		t.Fatal("the filter did not find the table", got.Total)
	}
	if got := one(map[string]any{"path": name, "sql": "SELECT count(*) FROM sample", "page": inspect.Request{SnapshotID: first.Next.SnapshotID}}); got != "[3]" {
		t.Fatal("a new query got the rows of an old one", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	next := page(map[string]any{"page": first.Next})
	if next.Next == nil || string(next.Records[0].Value) != `[2,"two"]` {
		t.Fatal("page re-opened database", next)
	}
	refused(map[string]any{"path": name}, "There is no file at")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("missing DB created")
	}
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<2100)
		INSERT INTO messages(role,origin,visibility,sequence_num,turn_number,agent_id,created_at)
		SELECT 'assistant','assistant','conversation',i+2,8,?,i FROM n`, agent.ID); err != nil {
		t.Fatal(err)
	}
	if got := one(map[string]any{"sql": "SELECT count(*),max(sequence_num) FROM messages"}); got != "[2102,2102]" {
		t.Fatal("the session is not complete", got)
	}
	timeout, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if r := call(timeout, map[string]any{"sql": "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n) SELECT sum(i) FROM n"}); r.Fault == nil || timeout.Err() == nil {
		t.Fatal("expensive SQL did not cancel")
	}
}
