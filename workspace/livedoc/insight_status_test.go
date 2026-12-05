package livedoc

import (
	"fmt"
	"testing"

	"crude/types/insight"
	"crude/workspace/langserver"
)

func BenchmarkProjectInsightsCached10kDiagnostics(b *testing.B) {
	manager := diagnosticSummaryFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = manager.ProjectInsights()
	}
}

func diagnosticSummaryFixture(b testing.TB) *langserver.Manager {
	b.Helper()
	manager := langserver.New(nil)
	docs := New(b.TempDir(), nil, manager)
	b.Cleanup(manager.Close)
	b.Cleanup(docs.Close)
	diagnostics := make([]insight.LSPDiagnostic, 100)
	for index := range diagnostics {
		diagnostics[index] = insight.LSPDiagnostic{Line: index, EndLine: index, Severity: 1 + index%4, Message: fmt.Sprintf("issue-%d", index)}
	}
	for file := range 100 {
		path := fmt.Sprintf("file-%d.go", file)
		boundary := insight.Boundary{
			Source:   insight.Source{WorkspaceGeneration: docs.Insight.generation, DocumentID: path, Path: path, Lifetime: "fixture", Revision: 1, Kind: "canonical"},
			Context:  insight.Context{ID: "fixture", Root: "project", Generation: 1, UnknownInputs: []string{"Incomplete build graph"}},
			Producer: insight.Producer{InstanceID: "fixture", Provider: "fixture", ToolIdentity: "fixture"},
		}
		if err := docs.Insight.diagnostics.Observe(boundary); err != nil {
			b.Fatal(err)
		}
		v := 7
		if _, err := docs.Insight.diagnostics.Publish(insight.DiagnosticPublication{Boundary: boundary, Sequence: 1, WireVersion: 7, ReportedVersion: &v, Diagnostics: diagnostics}); err != nil {
			b.Fatal(err)
		}
	}
	view := manager.ProjectInsights()
	if view.Errors != 2500 || view.Warnings != 2500 || view.DiagnosticsObserved != 100 || view.DiagnosticsUnverified != 100 {
		b.Fatalf("qualified dense fixture not observed: %+v", view)
	}
	return manager
}

func TestProjectInsightsUnchangedReadDoesNotExportDenseFacts(t *testing.T) {
	manager := diagnosticSummaryFixture(t)
	if allocations := testing.AllocsPerRun(20, func() { _ = manager.ProjectInsights() }); allocations != 0 {
		t.Fatalf("unchanged status read allocated %.0f times", allocations)
	}
}
