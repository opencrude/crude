package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	runtime := failureRuntime(t)
	client := controlWireClient(t, runtime, "sql-observer")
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
	if page.Total != 512 || page.Next == nil || !strings.Contains(string(page.Source), `"truncated":true`) {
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
	t.Setenv("PATH", t.TempDir()) // no external sqlite3 executable
	schema := page(map[string]any{})
	if !strings.Contains(string(controlJSON(schema)), "agent_recoveries") || strings.Contains(string(controlJSON(schema)), "reasoning_content") {
		t.Fatal("incorrect diagnostic schema")
	}
	p := page(map[string]any{"sql": `WITH failed AS (SELECT * FROM messages WHERE tool_error=1)
		SELECT tool_name, generation FROM failed JOIN agent_turns ON generation=turn_number WHERE failed.origin IS NOT NULL AND generation=?`, "params": []any{7}})
	if p.Total != 1 || string(p.Records[0].Value) != `["read_file",7]` {
		t.Fatalf("wrong owner or result: %+v", p)
	}
	for _, args := range []map[string]any{
		{"sql": "SELECT reasoning FROM messages"}, {"sql": "SELECT owner_data FROM agent_recoveries"},
		{"sql": "SELECT * FROM session_agent_settings"}, {"agent_id": "other-agent"}, {"path": "../outside.db"},
		{"sql": "DELETE FROM messages"}, {"sql": "ATTACH 'another.db' AS other"}, {"sql": "PRAGMA query_only=OFF"},
		{"sql": "SELECT 1; SELECT 2"}, {"sql": "SELECT load_extension('untrusted')"},
		{"sql": "WITH x AS (SELECT 1) UPDATE agent_turns SET state='done' RETURNING state"},
		{"sql": "SELECT zeroblob(1000000000)"}, {"sql": "SELECT 1", "params": []any{map[string]int{"x": 3}}},
	} {
		if r := call(ctx, args); r.Fault == nil {
			t.Fatalf("accepted %v: %.300s", args, r.Output)
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM messages").Scan(&count); err != nil || count != 2 {
		t.Fatal("source changed")
	}

	name := "project #1.db"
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
	t.Run("absolute outside checkout", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(outside, data, 0600); err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"path": outside, "sql": "SELECT label FROM sample WHERE id=?", "params": []int{2}}
		r := call(ctx, args)
		var got inspect.Page
		if r.Fault != nil || json.Unmarshal(r.Output, &got) != nil || len(got.Records) != 1 || string(got.Records[0].Value) != `["two"]` {
			t.Fatalf("external read: %+v %s", r.Fault, r.Output)
		}
		if call(ctx, map[string]any{"path": outside, "sql": "DELETE FROM sample"}).Fault == nil {
			t.Fatal("external database was writable")
		}
		link := outside + ".link"
		if err := os.Symlink(outside, link); err == nil && call(ctx, map[string]any{"path": link}).Fault == nil {
			t.Fatal("followed a symlink")
		}
		in := control.Request{ID: "external", CommandID: "diagnostics.sqlite", Input: controlJSON(args)}
		fn, _, _ := a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "external", Epoch: 1})
		if fn(ctx).Fault == nil {
			t.Fatal("a project control client read outside its checkout")
		}
	})
	t.Run("named session", func(t *testing.T) {
		peer := a.ws.Sessions[0]
		named := filepath.Join(dir, peer.SessionID+".db")
		if err := sessiondb.SaveCompactionRecord(peer.DB, sessiondb.CompactionRecord{
			OperationID: "checkpoint", SessionID: peer.SessionID, AgentID: peer.SessionID,
			Trigger: "automatic", State: sessiondb.CompactionCompleted, Writer: "model",
			Audit:        `{"peak_growth":5110,"peak_correction":177628}`,
			BeforeTokens: 762078, AfterTokens: 176050, ContextWindow: 1000000,
		}); err != nil {
			t.Fatal(err)
		}
		if err := sessiondb.UpsertUsageRecord(peer.DB, sessiondb.UsageRecord{
			RequestID: "after", SessionID: peer.SessionID, AgentID: peer.SessionID,
			ContextProjected: 175196, ContextUsed: 352824,
		}); err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"path": named, "sql": `SELECT writer,before_tokens,after_tokens,
			json_extract(audit,'$.peak_growth'),context_used-context_projected
			FROM context_compactions JOIN usage_requests USING(agent_id) WHERE context_projected>0`}
		r := call(ctx, args)
		var got inspect.Page
		if r.Fault != nil || json.Unmarshal(r.Output, &got) != nil || len(got.Records) != 1 || string(got.Records[0].Value) != `["model",762078,176050,5110,177628]` {
			t.Fatalf("missing session diagnostics: %+v %s", r.Fault, r.Output)
		}
		for _, table := range []string{"messages", "agent_recoveries", "session_agent_settings"} {
			if call(ctx, map[string]any{"path": named, "sql": "SELECT * FROM " + table}).Fault == nil {
				t.Fatalf("exposed %s", table)
			}
		}
		peer.Incognito = true
		defer func() { peer.Incognito = false }()
		if call(ctx, args).Fault == nil {
			t.Fatal("read an Incognito session")
		}
	})
	first := page(map[string]any{"path": name, "sql": "SELECT id, label FROM sample ORDER BY id", "page": inspect.Request{Limit: 1}})
	if first.Total != 3 || first.Next == nil || string(first.Records[0].Value) != `[1,"one"]` {
		t.Fatal(first)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	next := page(map[string]any{"page": first.Next})
	if next.Next == nil || string(next.Records[0].Value) != `[2,"two"]` {
		t.Fatal("page re-opened database", next)
	}
	if r := call(ctx, map[string]any{"page": first.Next, "sql": "SELECT 1"}); r.Fault == nil {
		t.Fatal("cursor retargeted")
	}
	if r := call(ctx, map[string]any{"path": name}); r.Fault == nil {
		t.Fatal("recreated missing database")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("missing DB created")
	}
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<2100)
		INSERT INTO messages(role,origin,visibility,sequence_num,turn_number,agent_id,created_at)
		SELECT 'assistant','assistant','conversation',i+2,8,?,i FROM n`, agent.ID); err != nil {
		t.Fatal(err)
	}
	dense := page(map[string]any{"sql": "SELECT count(*),max(sequence_num) FROM messages"})
	if dense.Total != 1 || string(dense.Records[0].Value) != "[2048,2102]" || !strings.Contains(strings.Join(dense.Notes, " "), "latest 2048 rows") {
		t.Fatalf("dense snapshot lost the newest records or its coverage: %+v", dense)
	}
	timeout, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if r := call(timeout, map[string]any{"sql": "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n) SELECT sum(i) FROM n"}); r.Fault == nil || timeout.Err() == nil {
		t.Fatal("expensive SQL did not cancel")
	}
}
