package viewmodel

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/termdock"
	"crude/types/insight"
)

// A library file opened by Go to Definition can carry problems from its
// language server. They are not problems of this project: Problems, its
// counts and the error badge leave them out.
func TestProblemsLeaveOutFilesOutsideTheWorkspace(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 160, 40)
	main := filepath.Join(app.ws.RootPath(), "cmd", "main.go")
	library := filepath.Join(t.TempDir(), "site-packages", "dep", "api.py")
	app.applyLSPDiagnostics(main, insight.Diagnostics{
		ID: "project-fact", State: insight.Current, Freshness: insight.FreshCurrent,
		Diagnostics: []insight.LSPDiagnostic{{Line: 2, Col: 4, Severity: insight.DiagError, Message: "undefined: helper"}},
	})
	app.applyLSPDiagnostics(library, insight.Diagnostics{
		ID: "library-fact", State: insight.Current, Freshness: insight.FreshCurrent, Outside: true,
		Diagnostics: []insight.LSPDiagnostic{{Line: 9, Col: 0, Severity: insight.DiagError, Message: "library internal error"}},
	})
	app.toggleWorkspacePanel(termdock.PanelProblems)
	paint := ansi.Strip(app.View().RenderContent())
	if !strings.Contains(paint, "undefined: helper") || !strings.Contains(paint, "✕ 1 error") {
		t.Fatalf("Problems lost the project error:\n%s", paint)
	}
	if strings.Contains(paint, "library internal error") || strings.Contains(paint, "api.py") {
		t.Fatalf("Problems lists a file outside the workspace:\n%s", paint)
	}
	for _, row := range app.problemsModel().Problems {
		if row.Path == library {
			t.Fatalf("Problems model keeps the library row: %+v", row)
		}
	}
	if app.problems.errors != 1 {
		t.Fatalf("the Problems button counts %d errors, want the project's 1", app.problems.errors)
	}
}
