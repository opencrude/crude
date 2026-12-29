package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/core/coreprotocol"
	"crude/internal/fileuri"
	"crude/types/control"
	"crude/types/insight"
	"crude/types/inspect"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/fileio"
)

// A run outlives its window. Read what still exists, but do not pass off the
// workspace report as a filtered panel, or the core's process as the shell.
func TestDiagnosticReadsAfterWindowCloses(t *testing.T) {
	root := t.TempDir()
	servers := &watchMultiRuntime{}
	r, err := New(func(path string) (*workspace.Workspace, error) {
		w := workspace.NewWorkspace(path, "test", "tester", setting.Settings{}, coreTestLogger{})
		w.LSPMgr.SetRuntime(servers)
		return w, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	client := controlWireClient(t, r, "observer")
	ctx := t.Context()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	a := r.actors()[0]
	w := a.ws
	g := &actorControlRuntime{actor: a}
	ag, err := w.Collaboration.RegisterAgent(ctx, collaboration.AgentRegistration{ID: "reader", Name: "Reader", SessionID: "session", OwnerInstance: "test"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := w.Collaboration.StartRun(ctx, collaboration.StartRunRequest{AgentID: ag.ID, RuntimeEpoch: ag.RuntimeEpoch, Origin: collaboration.OriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	caller := control.Caller{Kind: control.AgentCaller, AgentID: ag.ID, RunID: run.ID}
	gone := &control.ShellOwner{ClientID: "gone", Epoch: 1}
	var seq int
	read := func(shell *control.ShellOwner, cmd string, args any) (inspect.Page, error) {
		seq++
		q := control.Request{ID: fmt.Sprintf("read-%d", seq), CommandID: cmd, Caller: caller, Target: control.Target{WorkspaceID: attached.WorkspaceID, SessionID: ag.SessionID, Shell: shell}, Input: controlJSON(args)}
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, e := g.Resolve(bounded, q); e != nil {
			return inspect.Page{}, e
		}
		result, e := g.Execute(bounded, q)
		if e != nil {
			return inspect.Page{}, e
		}
		var p inspect.Page
		if result.State != control.Committed || json.Unmarshal(result.Output, &p) != nil || p.SnapshotID == "" {
			return p, fmt.Errorf("no committed page for %s: %s", cmd, result.State)
		}
		return p, nil
	}
	// Install the in-memory producer after initial scan and watcher recovery.
	<-a.fileWatch.Ready()
	settings := w.LSPMgr.Settings()
	settings.Enabled, settings.StartOnOpen = true, true
	w.LSPMgr.SetSettings(settings)
	identity, err := fileio.DirectoryIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	w.LSPMgr.SetAnalysisPolicy(setting.WorkspaceAnalysis{Trust: setting.AnalysisTrusted}, identity)
	w.LSPMgr.RefreshAssembly()
	watchAwait(t, "initial scan", func() bool { return w.LSPMgr.Assembly().State == insight.AssemblyReady })
	installWatchProducer(w.LSPMgr, root)
	watchAwait(t, "fixture producer", func() bool {
		return len(servers.snapshot()) == 1 && len(w.LSPMgr.ServerHealthSnapshots()) == 1 && w.LSPMgr.ServerHealthSnapshots()[0].Connected
	})
	server := servers.snapshot()[0]
	server.muWatch.Lock()
	publish := server.publish
	server.muWatch.Unlock()
	for i := range 3 {
		publish(filepath.Join(root, fmt.Sprintf("pending-%d.fixture", i)), insight.DiagnosticPublication{Diagnostics: []insight.LSPDiagnostic{{Message: "fixture", Severity: insight.DiagError}}})
	}
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(r.performanceArchive, "mode=rwc"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE performance_stalls (id INTEGER PRIMARY KEY,role TEXT,build TEXT,cohort TEXT,incarnation TEXT,at INTEGER,evidence TEXT);
 INSERT INTO performance_stalls VALUES (1,'shell','shell-build','c','i',?1,'{}'),(2,'core','core-build','c','j',?1,'{}')`, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	var first inspect.Page
	for _, shell := range []*control.ShellOwner{nil, gone} {
		for _, view := range []string{"", "summary", "analysis"} {
			args := map[string]any{}
			if view != "" {
				args["page"] = inspect.Request{View: view}
			}
			p, err := read(shell, "diagnostics.problems", args)
			if err != nil || !strings.Contains(string(p.Source), `"origin":"workspace"`) {
				t.Errorf("Problems %q without window: %v, source %s", view, err, p.Source)
				continue
			}
			for _, record := range p.Records {
				if view == "analysis" && record.Kind != "project_check" {
					t.Errorf("analysis returned %s", record.Kind)
				}
			}
		}
		p, err := read(shell, "diagnostics.problems", map[string]any{"page": inspect.Request{Filter: "pending-", Limit: 1}})
		if err != nil || p.Total != 3 || len(p.Records) != 1 || p.Records[0].Kind != "problem_file" || p.Next == nil {
			t.Errorf("filtered workspace rows: %v total=%d", err, p.Total)
		} else {
			first = p
		}
		p, err = read(shell, "performance.archive.shell", map[string]any{"page": inspect.Request{View: "stalls"}, "hours": 48})
		if err != nil || p.Total != 1 || len(p.Records) != 1 || !strings.Contains(string(p.Source), `"archive_host":"core"`) || !strings.Contains(string(p.Source), `"role":"shell"`) || !strings.Contains(string(p.Records[0].Value), "shell-build") {
			t.Errorf("missing saved shell measurements: %v, %+v", err, p)
		}
		if _, err := read(shell, "performance.shell", map[string]any{}); err == nil || !strings.Contains(err.Error(), "performance.archive.shell") || len(err.Error()) > 100 {
			t.Errorf("missing live-data next step: %v", err)
		}
	}
	// An open window after page one must not steal an observation in progress.
	if first.Next != nil {
		if err := client.RegisterControlShell(ctx, attached.WorkspaceID); err != nil {
			t.Fatal(err)
		}
		p, err := read(gone, "diagnostics.problems", map[string]any{"page": first.Next})
		if err != nil || p.SnapshotID != first.SnapshotID || p.Offset != 1 || string(p.Source) != string(first.Source) {
			t.Fatalf("lost continuation after attach: %v %+v", err, p)
		}
	}
}
