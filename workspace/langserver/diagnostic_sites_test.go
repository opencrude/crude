package langserver

import (
	"slices"
	"strings"
	"testing"

	"crude/insight/catalog"
	"crude/types/insight"
)

func TestBlockedCgoAnalysisDoesNotCountItsFollowOnErrors(t *testing.T) {
	server, _ := catalog.Current().Server("gopls")
	state := &lspClientState{diagnosticCascade: server.DiagnosticCascade}
	anchor := insight.LSPDiagnostic{Severity: insight.DiagError, Source: "go list", Message: `go list failed to return CompiledGoFiles for "stats".`}
	output := insight.LSPDiagnostic{Severity: insight.DiagError, Source: "go list", Message: "# example/stats\nstat.c: error: no member named varianse"}
	cascade := insight.LSPDiagnostic{Severity: insight.DiagError, Source: "compiler", Code: "UndeclaredImportedName", Message: "undefined: C.stat_summary", Line: 25}
	independent := insight.LSPDiagnostic{Severity: insight.DiagError, Source: "compiler", Code: "UndeclaredName", Message: "undefined: helper", Line: 43}
	all := []insight.LSPDiagnostic{output, anchor, cascade, independent}
	got := state.normalizeDiagnosticSites(all)
	if len(got) != 2 || got[0].Severity != insight.DiagInfo || got[1] != independent {
		t.Fatalf("blocked build and unrelated source error: %+v", got)
	}
	for _, d := range []insight.LSPDiagnostic{anchor, output, cascade} {
		if !strings.Contains(got[0].Message, d.Message) {
			t.Fatalf("the build details lost %q: %+v", d.Message, got)
		}
	}
	withoutAnchor := []insight.LSPDiagnostic{cascade, independent}
	if got := state.normalizeDiagnosticSites(withoutAnchor); !slices.Equal(got, withoutAnchor) {
		t.Fatalf("a true source error was rewritten without prerequisite evidence: %+v", got)
	}
}
