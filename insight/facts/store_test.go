package facts_test

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"crude/insight/facts"
	"crude/types/insight"
)

func boundary() insight.Boundary {
	return insight.Boundary{
		Source: insight.Source{WorkspaceGeneration: "workspace-1", DocumentID: "doc-1",
			Path: "/project/main.go", Lifetime: "open-1", Revision: 1, Kind: "canonical"},
		Context:  insight.Context{ID: "module-linux", Root: "/project", Generation: 1},
		Producer: insight.Producer{InstanceID: "server-1", Provider: "gopls", ToolIdentity: "gopls@v1"},
	}
}

func publication(b insight.Boundary, sequence uint64) insight.DiagnosticPublication {
	v := 7 // LSP versions need not equal canonical revisions.
	return insight.DiagnosticPublication{
		Boundary: b, Sequence: sequence, WireVersion: 7, ReportedVersion: &v,
		Diagnostics: []insight.LSPDiagnostic{{Line: 2, Col: 3, EndLine: 2, EndCol: 5,
			Message: "undefined: missing", Severity: insight.DiagWarning, Source: "compiler", Code: "undefined"}},
	}
}

func store(t *testing.T, documents, diagnostics int) *facts.Store {
	t.Helper()
	s, err := facts.New(documents, diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func observe(t *testing.T, s *facts.Store, b insight.Boundary) {
	t.Helper()
	if err := s.Observe(b); err != nil {
		t.Fatal(err)
	}
}

func publish(t *testing.T, s *facts.Store, p insight.DiagnosticPublication) insight.Diagnostics {
	t.Helper()
	a, err := s.Publish(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func snapshot(t *testing.T, s *facts.Store, id string) insight.Diagnostics {
	t.Helper()
	a, ok := s.Snapshot(id)
	if !ok {
		t.Fatal("missing retained snapshot")
	}
	return a
}

func TestExactBoundaryFencesWithoutRelabeling(t *testing.T) {
	changes := map[string]func(*insight.Boundary){
		"equal-text ABA revision": func(b *insight.Boundary) { b.Source.Revision = 3 },
		"close reopen":            func(b *insight.Boundary) { b.Source.Lifetime = "open-2" },
		"rename":                  func(b *insight.Boundary) { b.Source.Path = "/project/renamed.go" },
		"workspace replacement":   func(b *insight.Boundary) { b.Source.WorkspaceGeneration = "workspace-2" },
		"disk lease": func(b *insight.Boundary) {
			b.Source.Kind, b.Source.Lifetime = "disk", "lease-2"
		},
		"context generation": func(b *insight.Boundary) { b.Context.Generation = 2 },
		"context identity":   func(b *insight.Boundary) { b.Context.ID = "module-windows" },
		"context root":       func(b *insight.Boundary) { b.Context.Root = "/other-project" },
		"unknown input":      func(b *insight.Boundary) { b.Context.UnknownInputs = []string{"generated header"} },
		"server replacement same provider": func(b *insight.Boundary) {
			b.Producer.InstanceID = "server-2"
		},
		"tool replacement": func(b *insight.Boundary) { b.Producer.ToolIdentity = "gopls@v2" },
		"provider":         func(b *insight.Boundary) { b.Producer.Provider = "other" },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			s, old := store(t, 2, 4), boundary()
			observe(t, s, old)
			first := publish(t, s, publication(old, 9))
			next := boundary()
			change(&next)
			observe(t, s, next)
			stale := snapshot(t, s, "doc-1")
			if stale.State != insight.Stale || stale.ID != first.ID ||
				!reflect.DeepEqual(stale.Boundary, old) ||
				!reflect.DeepEqual(stale.Diagnostics, first.Diagnostics) {
				t.Fatalf("old provenance or warning was lost: %#v", stale)
			}
			if _, err := s.Publish(publication(old, 10)); !errors.Is(err, facts.ErrBoundary) {
				t.Fatalf("retired boundary accepted: %v", err)
			}
			p := publication(next, 1)
			fresh := publish(t, s, p)
			if fresh.ID == first.ID || !reflect.DeepEqual(fresh.Boundary, next) {
				t.Fatalf("new publication identity/provenance missing: %#v", fresh)
			}
			if len(next.Context.UnknownInputs) > 0 && fresh.State == insight.Current {
				t.Fatal("unknown context became current")
			}
		})
	}
}

func TestLateVersionAndSequenceNeverOverwrite(t *testing.T) {
	s, b := store(t, 1, 4), boundary()
	observe(t, s, b)
	first := publish(t, s, publication(b, 10))
	for _, sequence := range []uint64{0, 9, 10} {
		if _, err := s.Publish(publication(b, sequence)); !errors.Is(err, facts.ErrSequence) {
			t.Fatalf("sequence %d accepted: %v", sequence, err)
		}
	}
	observe(t, s, b) // A duplicate observation must not reset the high-water mark.
	if _, err := s.Publish(publication(b, 1)); !errors.Is(err, facts.ErrSequence) {
		t.Fatal("Observe reset sequence")
	}
	for _, version := range []int{-1, 0, 6, 8} {
		p := publication(b, 11)
		p.ReportedVersion = &version
		if _, err := s.Publish(p); !errors.Is(err, facts.ErrVersion) {
			t.Fatalf("mismatched version %d accepted: %v", version, err)
		}
	}
	p := publication(b, 11)
	p.WireVersion = 0
	if _, err := s.Publish(p); !errors.Is(err, facts.ErrVersion) {
		t.Fatal("nonpositive synchronization version accepted")
	}
	if got := snapshot(t, s, "doc-1"); !reflect.DeepEqual(got, first) {
		t.Fatalf("rejected publication altered retained batch: %#v", got)
	}
}

func TestRepublishedSameFactsKeepBatchIdentity(t *testing.T) {
	s, b := store(t, 1, 4), boundary()
	observe(t, s, b)
	first := publish(t, s, publication(b, 1))
	version := s.Version()
	again := publish(t, s, publication(b, 2))
	if again.ID != first.ID || !reflect.DeepEqual(snapshot(t, s, "doc-1"), first) || s.Version() != version {
		t.Fatalf("an identical republication replaced the batch: first=%#v again=%#v", first, again)
	}
	if _, err := s.Publish(publication(b, 2)); !errors.Is(err, facts.ErrSequence) {
		t.Fatalf("the identical republication did not consume its sequence: %v", err)
	}
	changed := publication(b, 3)
	changed.Diagnostics[0].Message = "undefined: other"
	if fresh := publish(t, s, changed); fresh.ID == first.ID || s.Version() == version || fresh.Diagnostics[0].Message != "undefined: other" {
		t.Fatalf("changed diagnostics kept the old batch: %#v", fresh)
	}
}

func TestPendingProvisionalEmptyAndInvalidatedAreDistinct(t *testing.T) {
	s, b := store(t, 1, 4), boundary()
	if _, ok := s.Snapshot("doc-1"); ok {
		t.Fatal("unobserved document exists")
	}
	if _, err := s.Publish(publication(b, 1)); !errors.Is(err, facts.ErrBoundary) {
		t.Fatal("publication without authority accepted")
	}
	observe(t, s, b)
	if pending := snapshot(t, s, "doc-1"); pending.ID != "" || pending.State != insight.Pending {
		t.Fatalf("pending presented as observed answer: %#v", pending)
	}
	p := publication(b, 1)
	p.ReportedVersion, p.Diagnostics = nil, nil
	unverified := publish(t, s, p)
	if unverified.ID == "" || unverified.State != insight.Provisional ||
		unverified.Binding != "unversioned" || unverified.ReportedVersion != nil {
		t.Fatalf("unversioned empty became clean/current: %#v", unverified)
	}
	p = publication(b, 2)
	p.Diagnostics = nil
	empty := publish(t, s, p)
	if empty.ID == "" || empty.ID == unverified.ID || empty.State != insight.Current ||
		empty.Binding != "exact-version" || empty.Diagnostics == nil || len(empty.Diagnostics) != 0 {
		t.Fatalf("explicit observed zero was lost: %#v", empty)
	}
	for _, reason := range []string{"failed: server exited", "blocked: trust unavailable"} {
		if err := s.Invalidate("doc-1", reason); err != nil {
			t.Fatal(err)
		}
		got := snapshot(t, s, "doc-1")
		if got.ID != empty.ID || got.State != insight.Stale || got.Detail != reason {
			t.Fatalf("failure erased or relabeled old answer: %#v", got)
		}
		if _, err := s.Publish(publication(b, 3)); !errors.Is(err, facts.ErrBoundary) {
			t.Fatal("invalidated boundary accepted")
		}
		observe(t, s, b)
		if snapshot(t, s, "doc-1").State != insight.Stale {
			t.Fatal("Observe made retained facts current without a publication")
		}
	}
	if err := s.Invalidate("missing", "closed"); !errors.Is(err, facts.ErrBoundary) {
		t.Fatal("unknown invalidation silently succeeded")
	}
}

func TestRepeatedInactiveInvalidationPreservesFirstStaleEvidence(t *testing.T) {
	s, b := store(t, 1, 4), boundary()
	observe(t, s, b)
	publish(t, s, publication(b, 1))
	if !s.InvalidateAll("Language service stopped.") {
		t.Fatal("Stop did not immediately retire the diagnostic answer")
	}
	stopped, version := snapshot(t, s, "doc-1"), s.Version()
	if stopped.State != insight.Stale || stopped.HasExactSource() || len(stopped.Diagnostics) != 1 {
		t.Fatal("Stop hid evidence or left it current", stopped)
	}
	// Joined process teardown may finish between two shells' snapshot reads.
	// That is not another publication or another active boundary to invalidate.
	if s.InvalidateAll("Language server teardown completed.") {
		t.Fatal("asynchronous cleanup restamped an already inactive diagnostic fact")
	}
	changed := b.Source
	changed.Revision++
	if s.InvalidateSource(changed) {
		t.Fatal("a later source edit restamped the already inactive answer")
	}
	if err := s.Invalidate("doc-1", "Workspace is closing."); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(t, s, "doc-1"); !reflect.DeepEqual(after, stopped) || s.Version() != version {
		t.Fatal("inactive retirement changed retained provenance, warning or first stale reason", after)
	}
	if _, err := s.Publish(publication(b, 2)); !errors.Is(err, facts.ErrBoundary) {
		t.Fatal("idempotent retirement reopened publication admission", err)
	}
	// Explicitly observing a new active boundary permits a new invalidation.
	// It still cannot revive the retained payload without a new publication.
	observe(t, s, b)
	if err := s.Invalidate("doc-1", "The resumed producer failed."); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(t, s, "doc-1"); after.ID != stopped.ID || after.Detail != "The resumed producer failed." || after.State != insight.Stale {
		t.Fatal("a new active boundary lost its failure or revived old evidence", after)
	}
}

func TestBoundsRetainWarningsAndExposeLimits(t *testing.T) {
	if _, err := facts.New(0, 1); !errors.Is(err, facts.ErrInvalid) {
		t.Fatal("invalid document capacity accepted")
	}
	if _, err := facts.New(1, -1); !errors.Is(err, facts.ErrInvalid) {
		t.Fatal("invalid diagnostic capacity accepted")
	}
	s, b := store(t, 2, 2), boundary()
	observe(t, s, b)
	first := publish(t, s, publication(b, 1))
	other := boundary()
	other.Source.DocumentID = "doc-2"
	observe(t, s, other)
	publish(t, s, publication(other, 1))
	third := boundary()
	third.Source.DocumentID = "doc-3"
	if err := s.Observe(third); !errors.Is(err, facts.ErrLimit) {
		t.Fatal("document capacity silently evicted an entry")
	}
	p := publication(b, 2)
	p.Diagnostics = append(p.Diagnostics, p.Diagnostics[0])
	limited, err := s.Publish(p)
	if !errors.Is(err, facts.ErrLimit) || limited.State != insight.Limited ||
		!limited.Limited || limited.ID != first.ID ||
		!reflect.DeepEqual(limited.Diagnostics, first.Diagnostics) {
		t.Fatalf("budget rejection lost warnings/limit: %#v, %v", limited, err)
	}
	if _, err := s.Publish(publication(b, 2)); !errors.Is(err, facts.ErrSequence) {
		t.Fatal("capacity rejection did not fence older notifications")
	}
	p = publication(b, 3)
	p.Diagnostics = nil
	publish(t, s, p) // A real empty observation releases only its own allocation.
	p = publication(other, 2)
	p.Diagnostics = append(p.Diagnostics, p.Diagnostics[0])
	if got := publish(t, s, p); len(got.Diagnostics) != 2 {
		t.Fatal("global budget was not released on replacement")
	}
	all := s.All()
	if len(all) != 2 || all[0].Boundary.Source.DocumentID != "doc-1" ||
		all[1].Boundary.Source.DocumentID != "doc-2" {
		t.Fatalf("bounded deterministic inventory lost: %#v", all)
	}
	zero := store(t, 1, 0)
	observe(t, zero, b)
	if got, err := zero.Publish(publication(b, 1)); !errors.Is(err, facts.ErrLimit) ||
		got.ID != "" || got.State != insight.Limited {
		t.Fatal("capacity before first batch looked clean")
	}
	p = publication(b, 2)
	p.Diagnostics, p.Limited = nil, true
	if got := publish(t, zero, p); got.State != insight.Limited || !got.Limited {
		t.Fatal("producer's limited empty batch became current")
	}
}

func TestValidationSeverityAndWireCoordinates(t *testing.T) {
	invalid := map[string]func(*insight.LSPDiagnostic){
		"negative severity": func(d *insight.LSPDiagnostic) { d.Severity = -1 },
		"unknown severity":  func(d *insight.LSPDiagnostic) { d.Severity = 5 },
		"negative line":     func(d *insight.LSPDiagnostic) { d.Line = -1 },
		"negative column":   func(d *insight.LSPDiagnostic) { d.Col = -1 },
		"negative end":      func(d *insight.LSPDiagnostic) { d.EndCol = -1 },
		"reversed lines":    func(d *insight.LSPDiagnostic) { d.EndLine = 1 },
		"reversed columns":  func(d *insight.LSPDiagnostic) { d.EndCol = 2 },
		"invalid utf8":      func(d *insight.LSPDiagnostic) { d.Message = "\xff" },
	}
	for name, change := range invalid {
		t.Run(name, func(t *testing.T) {
			s, b := store(t, 1, 4), boundary()
			observe(t, s, b)
			first := publish(t, s, publication(b, 1))
			p := publication(b, 2)
			change(&p.Diagnostics[0])
			if _, err := s.Publish(p); !errors.Is(err, facts.ErrInvalid) {
				t.Fatalf("malformed finding accepted: %v", err)
			}
			if got := snapshot(t, s, "doc-1"); !reflect.DeepEqual(first, got) {
				t.Fatal("malformed finding removed previous warning")
			}
		})
	}
	s, b := store(t, 1, 4), boundary()
	observe(t, s, b)
	p := publication(b, 1)
	p.Diagnostics[0].Severity = 0
	p.Diagnostics[0].Message = "😀 undefined"
	got := publish(t, s, p)
	if got.Diagnostics[0].Severity != insight.DiagError || p.Diagnostics[0].Severity != 0 ||
		got.Diagnostics[0].Col != 3 || got.Diagnostics[0].EndCol != 5 {
		t.Fatal("omitted severity not normalized once or wire columns converted")
	}
	p = publication(b, 2)
	p.Diagnostics[0].Message = strings.Repeat("x", facts.MaxTextBytes+1)
	if got, err := s.Publish(p); !errors.Is(err, facts.ErrLimit) ||
		got.State != insight.Limited || got.Diagnostics[0].Message != "😀 undefined" {
		t.Fatal("oversized finding silently truncated or erased old result")
	}
}

func TestBoundaryValidation(t *testing.T) {
	invalid := []func(*insight.Boundary){
		func(b *insight.Boundary) { b.Source.Kind = "syntax" },
		func(b *insight.Boundary) { b.Source.Revision = 0 },
		func(b *insight.Boundary) { b.Source.Lifetime = "" },
		func(b *insight.Boundary) { b.Producer.InstanceID = "" },
		func(b *insight.Boundary) { b.Context.Generation = 0 },
		func(b *insight.Boundary) { b.Context.Root = "\xff" },
		func(b *insight.Boundary) { b.Source.Path = strings.Repeat("p", facts.MaxIdentityBytes+1) },
		func(b *insight.Boundary) { b.Context.UnknownInputs = make([]string, facts.MaxUnknownInputs+1) },
	}
	for i, change := range invalid {
		s, b := store(t, 1, 4), boundary()
		change(&b)
		if err := s.Observe(b); err == nil || len(s.All()) != 0 {
			t.Fatalf("invalid boundary %d admitted: %v", i, err)
		}
	}
}

func TestDetachedInputsOutputsAndConcurrentAccess(t *testing.T) {
	s, b := store(t, 1, 4), boundary()
	b.Context.UnknownInputs = []string{"generated input unknown"}
	observe(t, s, b)
	p := publication(b, 1)
	first := publish(t, s, p)
	if first.State != insight.Provisional || first.Binding != "exact-version" {
		t.Fatal("unknown context became complete/current")
	}
	// Mutate every caller-owned nested value only after calls return.
	b.Context.UnknownInputs[0] = "caller changed observation"
	p.Diagnostics[0].Message = "caller changed diagnostic"
	*p.ReportedVersion = 99
	first.Boundary.Context.UnknownInputs[0] = "caller changed output"
	first.Diagnostics[0].Message = "caller changed output"
	*first.ReportedVersion = 101
	all := s.All()
	all[0].Boundary.Context.UnknownInputs[0] = "caller changed All"
	all[0].Diagnostics[0].Message = "caller changed All"
	*all[0].ReportedVersion = 102
	want := snapshot(t, s, "doc-1")
	if want.Boundary.Context.UnknownInputs[0] != "generated input unknown" ||
		want.Diagnostics[0].Message != "undefined: missing" || *want.ReportedVersion != 7 {
		t.Fatalf("mutable store memory escaped: %#v", want)
	}
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 200 {
			a, _ := s.Snapshot("doc-1")
			a.Diagnostics[0].Message = "private mutation"
			a.Boundary.Context.UnknownInputs[0] = "private mutation"
			*a.ReportedVersion = -1
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 200 {
			a := s.All()[0]
			if a.Diagnostics[0].Message != "undefined: missing" || *a.ReportedVersion != 7 {
				t.Error("concurrent reader saw caller mutation")
				return
			}
			// Original inputs remain independently mutable during reads.
			p.Diagnostics[0].Message = "caller owns this"
			b.Context.UnknownInputs[0] = "caller owns this"
			*p.ReportedVersion = i
		}
	}()
	go func() {
		defer wg.Done()
		for i := uint64(2); i < 202; i++ {
			next := publication(want.Boundary, i)
			if _, err := s.Publish(next); err != nil {
				t.Error(err)
				return
			}
			next.Diagnostics[0].Message = "private input after publication"
		}
	}()
	wg.Wait()
}

func TestMatchingInvalidationAndRemovalAreScopedAndReleaseCapacity(t *testing.T) {
	s := store(t, 2, 1)
	editor := boundary()
	project := boundary()
	project.Source.DocumentID, project.Source.Path, project.Source.Kind = "disk:/project/util.go", "/project/util.go", "disk"
	project.Context.ID = "project-check"
	observe(t, s, editor)
	observe(t, s, project)
	publish(t, s, publication(project, 1))

	if !s.InvalidateMatching(func(b insight.Boundary) bool { return b.Source.Kind != "disk" }, "editor context changed") {
		t.Fatal("matching invalidation changed nothing")
	}
	got, _ := s.Snapshot(project.Source.DocumentID)
	if got.State == insight.Stale {
		t.Fatal("invalidation reached a fact owned by another producer")
	}
	if editorFact, _ := s.Snapshot(editor.Source.DocumentID); editorFact.State != insight.Stale {
		t.Fatalf("matching fact was not invalidated: %+v", editorFact)
	}

	// The store holds one diagnostic in total. Removal must release the slot
	// and the diagnostic budget, so a new producer fact fits again.
	version := s.Version()
	if n := s.RemoveMatching(func(b insight.Boundary) bool { return b.Context.ID == "project-check" }); n != 1 {
		t.Fatalf("removed %d entries, want 1", n)
	}
	if s.Version() == version {
		t.Fatal("removal did not advance the store version")
	}
	if _, ok := s.Snapshot(project.Source.DocumentID); ok {
		t.Fatal("removed fact is still visible")
	}
	if n := s.RemoveMatching(func(insight.Boundary) bool { return false }); n != 0 {
		t.Fatal("removal without a match changed the store")
	}
	other := project
	other.Source.DocumentID, other.Source.Path = "disk:/project/other.go", "/project/other.go"
	observe(t, s, other)
	if _, err := s.Publish(publication(other, 1)); err != nil {
		t.Fatalf("capacity was not released: %v", err)
	}
}

func TestContextSummaryAndCapacityReserve(t *testing.T) {
	s, b := store(t, 3, 4), boundary()
	observe(t, s, b)
	p := publication(b, 1)
	p.Diagnostics = []insight.LSPDiagnostic{{Message: "error", Severity: insight.DiagError}, {Message: "warning", Severity: insight.DiagWarning}}
	if !s.CanPublishWithReserve(p, 1, 1, 1024) {
		t.Fatal("small result did not fit reserve")
	}
	publish(t, s, p)
	b.Source.DocumentID, b.Source.Path = "clean", "/project/clean.go"
	observe(t, s, b)
	p = publication(b, 1)
	p.Diagnostics = nil
	publish(t, s, p)
	summary := s.ContextSummaries(nil)[b.Context.ID]
	if summary.FilesTracked != 2 || summary.FilesAffected != 1 || summary.Errors != 1 || summary.Warnings != 1 || summary.LastDiagnostics.IsZero() {
		t.Fatalf("summary: %+v", summary)
	}
	usage := s.Usage()
	if usage.Documents != 2 || usage.Diagnostics != 2 || usage.Bytes <= 0 || usage.MaxDocuments != 3 {
		t.Fatal(usage)
	}
	p = publication(b, 2)
	p.Diagnostics = []insight.LSPDiagnostic{{Message: "a"}, {Message: "b"}}
	if s.CanPublishWithReserve(p, 1, 1, 1024) {
		t.Fatal("publication consumed diagnostic reserve")
	}
	if err := s.Invalidate("doc-1", "changed"); err != nil {
		t.Fatal(err)
	}
	summary = s.ContextSummaries(nil)[b.Context.ID]
	if summary.FilesTracked != 1 || summary.Errors != 0 || summary.FilesAffected != 0 {
		t.Fatalf("stale counted: %+v", summary)
	}
	if got := s.Usage(); got != usage {
		t.Fatalf("invalidation released capacity: %+v", got)
	}
}

// Only files that were never clean and did not change suggest that a server
// cannot see the project; see workspace/lsp_issues.go.
func TestContextSummariesCountOnlySetupSuspects(t *testing.T) {
	s, err := facts.New(16, 100)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(path string, sequence uint64, severity int) {
		t.Helper()
		b := boundary()
		b.Source.DocumentID, b.Source.Path, b.Context.ID = "doc:"+path, path, "ctx"
		if sequence == 1 {
			if err := s.Observe(b); err != nil {
				t.Fatal(err)
			}
		}
		var diagnostics []insight.LSPDiagnostic
		if severity != 0 {
			diagnostics = []insight.LSPDiagnostic{{Severity: severity, Message: "x"}}
		}
		v := int(sequence)
		if _, err := s.Publish(insight.DiagnosticPublication{Boundary: b, Sequence: sequence, WireVersion: v, ReportedVersion: &v, Diagnostics: diagnostics}); err != nil {
			t.Fatal(err)
		}
	}
	publish("/p/born-broken.c", 1, insight.DiagError)
	publish("/p/was-clean.c", 1, 0)
	publish("/p/was-clean.c", 2, insight.DiagError)
	publish("/p/edited.c", 1, insight.DiagError)
	s.NoteChanged("/p/edited.c")
	got := s.ContextSummaries(nil)["ctx"]
	if got.FilesAffected != 3 || got.SetupSuspects != 1 {
		t.Fatalf("summary = %+v, want 3 affected and 1 setup suspect", got)
	}
}

// A report that only arrived after a send is not confirmation. It must not
// stop a confirmed check of the file or count the file as checked.
func TestArrivalAnswerDoesNotSettleItsFile(t *testing.T) {
	s := store(t, 4, 16)
	b := boundary()
	b.Source.Kind, b.Source.DocumentID = insight.SourceDisk, "checked:/project/main.go"
	observe(t, s, b)
	p := publication(b, 1)
	p.ReportedVersion, p.Arrival = nil, true
	publish(t, s, p)
	owners := map[string]string{b.Source.Path: b.Context.ID}
	all := func(insight.Boundary) bool { return true }
	if s.CurrentDocument(b.Source.DocumentID, b.Context.ID) {
		t.Fatal("an arrival answer settled its file")
	}
	if _, counts := s.CountCurrent(owners, all); counts[b.Context.ID] != 0 {
		t.Fatalf("an arrival answer counted its file as checked: %v", counts)
	}
	p.Sequence, p.Arrival = 2, false
	publish(t, s, p)
	if !s.CurrentDocument(b.Source.DocumentID, b.Context.ID) {
		t.Fatal("a confirmed project answer did not settle its file")
	}
	if _, counts := s.CountCurrent(owners, all); counts[b.Context.ID] != 1 {
		t.Fatalf("a confirmed project answer was not counted: %v", counts)
	}
}
