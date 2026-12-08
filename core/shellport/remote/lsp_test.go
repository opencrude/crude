package remote

import (
	"context"
	"testing"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
)

func TestLSPReplicaReadIsolationAndClear(t *testing.T) {
	l := newLSPReplica(nil) // Any RPC during a read would panic.
	version := 9
	s := coreprotocol.LSPSnapshot{Available: true, Generation: "owner-1", Version: 7, ContextGeneration: 3,
		Diagnostics: insight.DiagnosticCursor{Log: "log-1", Revision: 4},
		Symbols:     map[string][]insight.LSPSymbol{"a.go": {{Name: "parent", Children: []insight.LSPSymbol{{Name: "child"}}}}},
		Settings:    setting.LSP{Languages: map[string]setting.LSPLanguage{"go": {Command: "gopls", Args: []string{"serve"}}}},
		Health:      []statuscenter.LSPServerHealth{{ID: "one"}}, Connected: true, Ready: true, Status: insight.LSPConnected}
	l.install(s)
	if owner, context := l.ContextCursor(""); owner != "owner-1" || context != 3 {
		t.Fatal("replica lost the independent semantic-context cursor", owner, context)
	}
	if !l.behind() {
		t.Fatal("a newer core cursor did not ask for the changed files")
	}
	changes := insight.DiagnosticChanges{Cursor: s.Diagnostics, Reset: true, Changed: map[string]insight.Diagnostics{
		"a.go": {ID: "shared-fact", ReportedVersion: &version, Freshness: insight.FreshCurrent, Boundary: insight.Boundary{Context: insight.Context{UnknownInputs: []string{"unknown build"}}}, Diagnostics: []insight.LSPDiagnostic{{Message: "original"}}}}}
	client, old, replacement := new(coreclient.Client), new(coreclient.Client), new(coreclient.Client)
	l.fetching = client
	follow := l.applyDiagnostics(lspDiagnosticsBatch{client: client, changes: changes}, client)
	if msg, ok := follow[0].(shellport.LSPDiagnosticsChangedMsg); len(follow) != 1 || !ok || len(msg.Paths) != 1 || msg.Paths[0] != "a.go" || l.behind() {
		t.Fatalf("mirrored read did not report its changed file: %+v", follow)
	}
	changes.Changed["a.go"].Diagnostics[0].Message = "changed"
	*changes.Changed["a.go"].ReportedVersion = 99
	changes.Changed["a.go"].Boundary.Context.UnknownInputs[0] = "changed"
	s.Symbols["a.go"][0].Children[0].Name = "changed"
	ds, ok := l.FileDiagnostics("a.go")
	if !ok || ds.ID != "shared-fact" || *ds.ReportedVersion != 9 || ds.Boundary.Context.UnknownInputs[0] != "unknown build" || ds.Freshness != insight.FreshCurrent {
		t.Fatalf("fact provenance changed: %+v", ds)
	}
	ds.Diagnostics[0].Message = "caller"
	*ds.ReportedVersion = 100
	ds.Boundary.Context.UnknownInputs[0] = "caller"
	ss := l.DocumentSymbols("a.go")
	ss[0].Children[0].Name = "caller"
	if l.AllDiagnostics()["a.go"].Diagnostics[0].Message != "original" || l.DocumentSymbols("a.go")[0].Children[0].Name != "child" {
		t.Fatal("replica aliased snapshot or reads")
	}
	st := l.Settings()
	st.Languages["go"].Args[0] = "caller"
	if l.Settings().Languages["go"].Args[0] != "serve" || !l.ServerReady() {
		t.Fatal("settings/health replica")
	}
	// Two shells read the same mirror with their own cursors.
	first := l.DiagnosticChanges(insight.DiagnosticCursor{})
	second := l.DiagnosticChanges(insight.DiagnosticCursor{})
	if !first.Reset || first.Changed["a.go"].ID != "shared-fact" || !second.Reset || len(second.Changed) != 1 {
		t.Fatal("a new reader did not receive every file", first, second)
	}
	if again := l.DiagnosticChanges(first.Cursor); again.Reset || len(again.Changed)+len(again.Removed) != 0 {
		t.Fatal("an unchanged mirror replayed files", again)
	}
	// A late read from a replaced connection is dropped.
	l.fetching = old
	if follow := l.applyDiagnostics(lspDiagnosticsBatch{client: old, changes: insight.DiagnosticChanges{Cursor: insight.DiagnosticCursor{Log: "log-1", Revision: 9}, Removed: []string{"a.go"}}}, replacement); len(follow) != 0 {
		t.Fatal("a read of a replaced connection was applied")
	}
	if _, ok := l.FileDiagnostics("a.go"); !ok {
		t.Fatal("a stale read removed a file")
	}
	l.fetching = replacement
	l.applyDiagnostics(lspDiagnosticsBatch{client: replacement, changes: insight.DiagnosticChanges{Cursor: insight.DiagnosticCursor{Log: "log-1", Revision: 9}, Removed: []string{"a.go"}}}, replacement)
	if cleared := l.DiagnosticChanges(first.Cursor); len(cleared.Removed) != 1 || cleared.Removed[0] != "a.go" {
		t.Fatal("removed diagnostics not cleared", cleared)
	}
}

func TestLSPMutationsQueueWithoutRPC(t *testing.T) {
	w := &Workspace{}
	w.services.init()
	l := newLSPReplica(w)
	l.NotifyWatchedFilesChanged(context.Background(), "a.go", 2)
	l.SetActiveFile("a.go")
	l.Stop()
	l.Recheck()
	l.RestartAll("root")
	for i := range 5 {
		if fn, ok := w.services.pop(); !ok || fn == nil {
			t.Fatal("mutation not queued", i)
		}
	}
	if _, ok := w.services.pop(); ok {
		t.Fatal("extra commands (implicit startup/stop)")
	}
}

func TestLSPAssistanceReplicaIsPerFileDetachedAndCleared(t *testing.T) {
	replica := newLSPReplica(nil)
	first := insight.LSPAssistanceCapabilities{Producer: insight.Producer{InstanceID: "first"}, Completion: true, CompletionTriggers: []string{":"}}
	second := insight.LSPAssistanceCapabilities{Producer: insight.Producer{InstanceID: "second"}, SignatureHelp: true, SignatureTriggers: []string{"?"}, SignatureRetriggers: []string{";"}}
	snapshot := coreprotocol.LSPSnapshot{Generation: "one", Assistance: map[string]insight.LSPAssistanceCapabilities{"a.fixture": first, "b.fixture": second}}
	source := insight.Source{WorkspaceGeneration: "one", DocumentID: "doc-a", Path: "a.fixture", Lifetime: "open-a", Revision: 2, Kind: "canonical"}
	first.SynchronizedSource, first.SynchronizedContext = source, 7
	snapshot.Assistance["a.fixture"] = first
	replica.install(snapshot)
	if !replica.FileSynchronized(source, 7) || replica.FileSynchronized(source, 8) {
		t.Fatal("source/context synchronization was not retained exactly")
	}
	changed := source
	changed.Lifetime = "another-open"
	if replica.FileSynchronized(changed, 7) || replica.FileSynchronized(insight.Source{}, 0) {
		t.Fatal("a different or empty source acquired synchronization")
	}
	var synchronized bool
	if alloc := testing.AllocsPerRun(100, func() { synchronized = replica.FileSynchronized(source, 7) }); alloc != 0 || !synchronized {
		t.Fatal("synchronization read copied per-frame data", alloc)
	}
	if replica.FileProducer("a.fixture") != first.Producer || replica.FileProducer("b.fixture") != second.Producer || replica.FileProducer("missing.fixture").InstanceID != "" {
		t.Fatal("file producer is not source-specific")
	}
	var observed insight.Producer
	allocations := testing.AllocsPerRun(100, func() { observed = replica.FileProducer("a.fixture") })
	if observed != first.Producer || allocations != 0 {
		t.Fatal("file producer copied or lost per-update evidence", observed, allocations)
	}
	first.CompletionTriggers[0] = "corrupt"
	got := replica.AssistanceCapabilities("a.fixture")
	if got.Producer.InstanceID != "first" || got.CompletionTriggers[0] != ":" || got.SignatureHelp {
		t.Fatal("path borrowed another server's capabilities", got)
	}
	got.CompletionTriggers[0] = "caller"
	if replica.AssistanceCapabilities("a.fixture").CompletionTriggers[0] != ":" {
		t.Fatal("caller changed replica")
	}
	b := replica.AssistanceCapabilities("b.fixture")
	b.SignatureRetriggers[0] = "caller"
	if replica.AssistanceCapabilities("b.fixture").SignatureRetriggers[0] != ";" {
		t.Fatal("signature trigger read was not detached")
	}
	replica.install(coreprotocol.LSPSnapshot{Generation: "two"})
	if replica.FileSynchronized(source, 7) {
		t.Fatal("workspace replacement retained synchronized source")
	}
	if replica.FileProducer("a.fixture").InstanceID != "" {
		t.Fatal("workspace replacement retained old file producer")
	}
	if replica.AssistanceCapabilities("a.fixture").Completion || replica.AssistanceCapabilities("b.fixture").SignatureHelp {
		t.Fatal("workspace replacement retained old capabilities")
	}
}

// A passive editor observation cannot clone the language catalog on every
// pointer event or frame. It follows the current replica's actual preferences.
func TestLSPReferenceGateReadsWithoutCopyingSettings(t *testing.T) {
	replica := newLSPReplica(nil)
	snapshot := coreprotocol.LSPSnapshot{Generation: "owner", Settings: setting.DefaultLSP()}
	snapshot.Settings.Enabled, snapshot.Settings.References = true, true
	replica.install(snapshot)
	var enabled bool
	allocations := testing.AllocsPerRun(100, func() { enabled = replica.ReferencesEnabled() })
	if !enabled || allocations != 0 {
		t.Fatal("reference gate copied settings or lost its state", enabled, allocations)
	}
	snapshot.Settings.References = false
	replica.install(snapshot)
	if replica.ReferencesEnabled() {
		t.Fatal("disabled references stayed enabled")
	}
	snapshot.Settings.Enabled, snapshot.Settings.References = false, true
	replica.install(snapshot)
	if replica.ReferencesEnabled() {
		t.Fatal("disabled language intelligence allowed references")
	}
}
