package viewmodel

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"crude/core/shellport"
	"crude/insight/facts"
	"crude/tui/editor"
	"crude/tui/screens/problems"
	"crude/types/insight"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/document"
)

type diagnosticFixtureService struct {
	shellport.LSPService
	facts                map[string]insight.Diagnostics
	generation           string
	version              uint64
	delivered            int
	hideEditor, hideTree bool
	insights             insight.ProjectInsights
	log                  *facts.PathLog
	logGeneration        string
	logged               uint64
}

// fixtureFreshness states what the manager decides for a fixture result.
func fixtureFreshness(f insight.Diagnostics) insight.Diagnostics {
	switch {
	case f.State == insight.Stale && f.Freshness != insight.FreshRechecking:
		f.Freshness = insight.FreshOutOfDate
	case f.Freshness != "":
	case f.HasExactSource() || f.FromProjectCheck():
		f.Freshness = insight.FreshCurrent
	default:
		f.Freshness = insight.FreshUnverified
	}
	return f
}

// DiagnosticChanges publishes the fixture's results through the same path
// log the core uses, so a reader copies only changed files.
func (s *diagnosticFixtureService) DiagnosticChanges(cursor insight.DiagnosticCursor) insight.DiagnosticChanges {
	if s.log == nil || s.logGeneration != s.generation {
		s.log, s.logGeneration, s.logged = facts.NewPathLog(), s.generation, 0
	}
	if s.logged != s.version {
		s.logged = s.version
		for path, f := range s.facts {
			f = fixtureFreshness(f)
			s.log.Put(path, fmt.Sprintf("%s/%s/%s/%d", f.ID, f.State, f.Freshness, len(f.Diagnostics)), f)
		}
		for _, path := range s.log.Paths() {
			if _, ok := s.facts[path]; !ok {
				s.log.Remove(path)
			}
		}
	}
	changes := s.log.Since(cursor)
	s.delivered += len(changes.Changed)
	return changes
}
func (s *diagnosticFixtureService) AllDiagnostics() map[string]insight.Diagnostics {
	out := make(map[string]insight.Diagnostics, len(s.facts))
	for path, f := range s.facts {
		out[path] = fixtureFreshness(insight.CloneDiagnostics(f))
	}
	return out
}
func (s *diagnosticFixtureService) FileDiagnostics(path string) (insight.Diagnostics, bool) {
	f, ok := s.facts[path]
	return fixtureFreshness(insight.CloneDiagnostics(f)), ok
}
func (s *diagnosticFixtureService) ShowDiagnosticsInEditor() bool                         { return !s.hideEditor }
func (s *diagnosticFixtureService) ShowDiagnosticsInTree() bool                           { return !s.hideTree }
func (s *diagnosticFixtureService) ProjectInsights() insight.ProjectInsights              { return s.insights }
func (s *diagnosticFixtureService) ServerHealthSnapshots() []statuscenter.LSPServerHealth { return nil }
func (s *diagnosticFixtureService) Stop() {
	for path, f := range s.facts {
		f.State, f.Detail = insight.Stale, "Server stopped; observation retained"
		s.facts[path] = f
	}
	s.version++
	s.insights.DiagnosticsStale = len(s.facts)
}
func (s *diagnosticFixtureService) StartForWorkspace(string) {
	s.version++
}

type diagnosticFixtureWorkspace struct {
	shellport.Workspace
	service shellport.LSPService
	root    string
}

func (w *diagnosticFixtureWorkspace) LSPMgr() shellport.LSPService { return w.service }
func (w *diagnosticFixtureWorkspace) RootPath() string             { return w.root }

func qualifiedDiagnosticApp(t *testing.T) (*App, *editor.Editor, *diagnosticFixtureService, insight.Diagnostics) {
	t.Helper()
	app := newTestApp(t)
	service := &diagnosticFixtureService{
		LSPService: app.ws.LSPMgr(), facts: make(map[string]insight.Diagnostics),
		generation: "fixture-generation", version: 1,
	}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: service, root: t.TempDir()}
	ed := editor.New(app.Theme)
	t.Cleanup(ed.Close)
	path := filepath.Join(app.ws.RootPath(), "qualified.txt")
	if err := ed.InstallDocument(document.Snapshot{
		ID: "fixture-document", Path: path, Revision: 41, AnalysisGeneration: "fixture-generation", AnalysisLifetime: "fixture-open",
		Text: []byte("\t😀bad\n"), Saved: []byte("\t😀bad\n"), DiskExists: true,
	}); err != nil {
		t.Fatal(err)
	}
	app.EditorState.Tabs[path] = NewEditorTab(path, ed)
	app.EditorState.Editor, app.EditorState.ActiveView = ed, path
	facts := editorDiagnosticFacts(ed, []insight.LSPDiagnostic{{Line: 0, Col: 3, EndCol: 6, Severity: editor.DiagError, Message: "qualified error"}})
	service.facts[path] = facts
	return app, ed, service, facts
}

func TestQualifiedDiagnosticAllConsumersSharePublication(t *testing.T) {
	app, ed, service, facts := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	if ed.DiagnosticFacts().ID != facts.ID || ed.DocumentBuffer().Diagnostics().ID != facts.ID {
		t.Fatal("editor and buffer did not retain same fact identity")
	}
	if got := ed.Diagnostics(); len(got) != 1 || got[0].Col != 6 || service.facts[ed.FilePath()].Diagnostics[0].Col != 3 {
		t.Fatal("UTF-16 projected more than once or cache mutated")
	}
	problem, found := problemByRef(app.problemsModel(), facts.ID, 0)
	if !found {
		t.Fatal("qualified diagnostic absent from Problems")
	}
	if problem.Note != "" || problem.Severity != problems.Error || strings.Contains(problem.Message, "Fact") {
		t.Fatalf("exact observation lost qualified action: %+v", problem)
	}
}

func TestOldPublicationAfterLocalEditStaysStaleInProblems(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	ed.InsertRune('x')
	app.handleLSPDiagnosticsUpdate(workspace.LSPDiagnosticsMsg{Generation: app.workspaces.switchGen.Load(), FilePath: ed.FilePath(), Facts: facts})
	if len(ed.DiagnosticsAt(0, 6)) != 0 || ed.FirstError() != nil {
		t.Fatal("late old publication authorized draft diagnostic interaction")
	}
	rows := app.problemsModel().Problems
	if len(rows) != 1 || rows[0].Freshness != insight.FreshRechecking || rows[0].Ref != nil || rows[0].Message != "" ||
		app.lsp.facts[ed.FilePath()].Boundary.Source.Revision != 41 {
		t.Fatal("a superseded result was restamped, exposed, or lost its file status")
	}
}

func TestDiagnosticDrainChecksGenerationAndVersionBeforeCopy(t *testing.T) {
	app, _, service, _ := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	for range 20 {
		app.drainLSPDiagnostics()
	}
	if service.delivered != 1 {
		t.Fatalf("unchanged frames copied diagnostics %d times", service.delivered)
	}
	service.generation = "replacement-core-same-version"
	app.drainLSPDiagnostics()
	if service.delivered != 2 {
		t.Fatal("same-version replacement generation was ignored")
	}
}

func TestLateDiagnosticEventCannotReplaceNewerAuthorityBatch(t *testing.T) {
	app, ed, service, old := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	current := insight.CloneDiagnostics(old)
	current.ID, current.Sequence = "newer-authoritative-publication", old.Sequence+1
	current.Diagnostics[0].Message = "newer observed error"
	service.facts[ed.FilePath()] = current
	app.handleLSPDiagnosticsUpdate(workspace.LSPDiagnosticsMsg{Generation: app.workspaces.switchGen.Load(), FilePath: ed.FilePath(), Facts: old})
	if ed.DiagnosticFacts().ID != current.ID || app.lsp.facts[ed.FilePath()].ID != current.ID {
		t.Fatal("late event replaced the canonical fact authority's newer batch")
	}
}

func TestOldWorkspaceEventCannotReprojectReplacementAuthority(t *testing.T) {
	app, ed, service, old := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	oldGeneration := app.workspaces.switchGen.Load()
	app.workspaces.switchGen.Add(1)
	current := insight.CloneDiagnostics(old)
	current.ID, current.Sequence = "replacement-workspace-publication", old.Sequence+1
	service.facts[ed.FilePath()] = current
	app.handleLSPDiagnosticsUpdate(workspace.LSPDiagnosticsMsg{
		Generation: oldGeneration, FilePath: ed.FilePath(), Facts: old,
	})
	if ed.DiagnosticFacts().ID != old.ID || app.lsp.facts[ed.FilePath()].ID != old.ID {
		t.Fatal("old-workspace event was admitted against replacement authority")
	}
	app.handleLSPDiagnosticsUpdate(workspace.LSPDiagnosticsMsg{
		Generation: app.workspaces.switchGen.Load(), FilePath: ed.FilePath(), Facts: old,
	})
	if ed.DiagnosticFacts().ID != current.ID || app.lsp.facts[ed.FilePath()].ID != current.ID {
		t.Fatal("current-workspace event did not use literal replacement authority")
	}
}

func TestStopRestartRetainsStaleDiagnosticEvidence(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	app.StopLSP()
	app.startLSPForWorkspace()
	if ed.DiagnosticFacts().ID != facts.ID || app.lsp.facts[ed.FilePath()].ID != facts.ID || ed.FirstError() != nil {
		t.Fatal("restart cleared evidence or certified stale source")
	}
	if rows := app.problemsModel().Problems; len(rows) != 1 || rows[0].Note == "" || rows[0].Ref != nil || rows[0].Message != "" {
		t.Fatalf("expected a file status without older findings after restart: %+v", rows)
	}
}

func TestDiagnosticSettingsFilterDoesNotRewriteFacts(t *testing.T) {
	app, ed, service, facts := qualifiedDiagnosticApp(t)
	service.hideEditor, service.hideTree = true, true
	app.drainLSPDiagnostics()
	if len(ed.Diagnostics()) != 0 || ed.DiagnosticFacts().ID != facts.ID || app.lsp.facts[ed.FilePath()].ID != facts.ID {
		t.Fatal("filter removed shared facts or painted hidden projection")
	}
	service.hideEditor, service.hideTree = false, false
	app.drainLSPDiagnostics()
	if d := ed.FirstError(); d == nil || d.Col != 6 {
		t.Fatal("filter destroyed publication or reinterpreted visual coordinates")
	}
}

func TestUnversionedEmptyProblemsAndFooterNeverImplyClean(t *testing.T) {
	app, ed, service, facts := qualifiedDiagnosticApp(t)
	facts.Binding, facts.ReportedVersion, facts.Diagnostics = "unversioned", nil, nil
	facts.Boundary.Context = insight.Context{}
	service.facts[ed.FilePath()] = facts
	service.insights = insight.ProjectInsights{ServerReady: true, DiagnosticsUnverified: 1}
	app.drainLSPDiagnostics()
	if model := app.problemsModel(); model.Checked || len(model.Problems) != 0 ||
		strings.Contains(strings.ToLower(model.Status.Text), "clean") || strings.Contains(model.Status.Text, "unverified") {
		t.Fatalf("unverified empty observation over-certified: %+v", model)
	}
	if summary := workspaceHealthSummary(insight.ProjectInsights{ServerReady: true}); !strings.Contains(summary, "No results yet") || strings.Contains(summary, "clean") {
		t.Fatal("zero observed units implied complete coverage")
	}
}

func TestDiagnosticStatusLinkRequiresFactIdentity(t *testing.T) {
	app, ed, service, facts := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	ed.SetCursorPosition(0, 0)
	app.openProblem(problems.OpenMsg{Problem: problems.Problem{Path: ed.FilePath(), Ref: problemRef{factsID: "replaced-publication", index: 0}}})
	if ed.CursorCol() != 0 {
		t.Fatal("stale status link navigated using replacement fact")
	}
	service.facts[ed.FilePath()] = insight.Diagnostics{}
	app.jumpToDiagnostic(ed.FilePath(), facts.Diagnostics[0])
	if ed.CursorCol() != 0 {
		t.Fatal("raw range without observed batch authorized navigation")
	}
}

// A project check reports a file that is not open. Problems lists it, and Go
// to problem is available because opening the file reads the same disk text.
func TestProblemsListsUnopenedFileFromProjectCheck(t *testing.T) {
	app, _, service, _ := qualifiedDiagnosticApp(t)
	path := filepath.Join(app.ws.RootPath(), "unopened.txt")
	service.facts = map[string]insight.Diagnostics{path: {
		ID: "project-fact", Binding: "unversioned", State: insight.Provisional, WireVersion: 1,
		Boundary: insight.Boundary{Source: insight.Source{DocumentID: "unopened:" + path, Path: path,
			Kind: insight.SourceDisk, Revision: 1, Lifetime: "producer", WorkspaceGeneration: "fixture-generation"}},
		Diagnostics: []insight.LSPDiagnostic{{Line: 2, Col: 4, EndLine: 2, EndCol: 9, Severity: insight.DiagError, Message: "undefined: helper"}},
	}}
	service.version++
	app.drainLSPDiagnostics()
	row, ok := problemByRef(app.problemsModel(), "project-fact", 0)
	if !ok {
		t.Fatal("Problems does not list the unopened file")
	}
	if row.Note != "" || row.Line != 3 || row.Col != 5 || row.Message != "undefined: helper" {
		t.Fatalf("diagnostic row = %+v", row)
	}
}

func TestOpenFileInspectionQualifiesAnEmptyDiagnosticBatch(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	observed := inspectOpenFile(1, ed, app.lsp.facts[ed.FilePath()])
	if !observed.SourceMatchesView || observed.Source == nil || observed.Source.Revision != 41 || observed.Errors != 1 || observed.DiagnosticEvidence != string(facts.State) {
		t.Fatalf("the open revision lost its reported error: %+v", observed)
	}
	facts.Diagnostics = nil
	clean := inspectOpenFile(1, ed, facts)
	if clean.DiagnosticEvidence != string(facts.State) || clean.Errors != 0 || clean.DiagnosticID == "" {
		t.Fatalf("an observed empty batch is not a missing check: %+v", clean)
	}
	unknown := inspectOpenFile(1, ed, insight.Diagnostics{})
	if unknown.DiagnosticEvidence != "not_observed" {
		t.Fatal(unknown)
	}
	ed.InsertRune('x')
	older := inspectOpenFile(1, ed, facts)
	if older.SourceMatchesView || older.DiagnosticEvidence != "out_of_date" {
		t.Fatalf("old empty result certified later text: %+v", older)
	}
}

type recheckCountingService struct {
	*diagnosticFixtureService
	rechecks, restarts int
}

func (s *recheckCountingService) Recheck()          { s.rechecks++ }
func (s *recheckCountingService) RestartAll(string) { s.restarts++ }

// Typing in a file marks its listed problems as being rechecked on the same
// frame, before the core reports anything.
func TestEditedFileProblemsReadRecheckingOnTheEditFrame(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	app.syncProblemsEdit()
	if problem, found := problemByRef(app.problemsModel(), facts.ID, 0); !found || problem.Note != "" || problem.Freshness != insight.FreshCurrent {
		t.Fatalf("a current result was not shown as current: %+v", problem)
	}
	ed.InsertRune('x')
	app.syncProblemsEdit()
	rows := app.problemsModel().Problems
	if len(rows) != 1 || rows[0].Path != ed.FilePath() || rows[0].Freshness != insight.FreshRechecking || rows[0].Message != "" || rows[0].Ref != nil {
		t.Fatalf("the edit did not replace obsolete details with a file status: %+v", rows)
	}
	if app.problems.errors != 0 {
		t.Fatalf("the footer counted a superseded result on the edit frame: %d", app.problems.errors)
	}
}

// Refresh asks for fresh results; only the explicit command restarts servers.
func TestProblemsRefreshChecksAgainWithoutRestarting(t *testing.T) {
	app, _, fixture, _ := qualifiedDiagnosticApp(t)
	service := &recheckCountingService{diagnosticFixtureService: fixture}
	app.ws.(*diagnosticFixtureWorkspace).service = service
	app.refreshProblems()
	if service.rechecks != 1 || service.restarts != 0 {
		t.Fatalf("Refresh rechecks=%d restarts=%d, want one recheck and no restart", service.rechecks, service.restarts)
	}
	section := app.problemsStatusMenu(problems.Model{Refresh: true})
	var labels []string
	for _, item := range section.Items {
		labels = append(labels, item.Label+"|"+item.Detail)
	}
	if len(labels) < 2 || labels[0] != "Refresh|Check again" || labels[1] != "Restart language servers|" {
		t.Fatalf("Problems menu = %v", labels)
	}
}

// An out-of-date result stays listed but is not counted by the footer and tree.
func TestOutOfDateResultsAreNotCounted(t *testing.T) {
	app, ed, service, facts := qualifiedDiagnosticApp(t)
	app.drainLSPDiagnostics()
	if app.problems.errors != 1 {
		t.Fatalf("errors = %d", app.problems.errors)
	}
	stale := facts
	stale.State, stale.Freshness = insight.Stale, insight.FreshOutOfDate
	service.facts[ed.FilePath()] = stale
	service.version++
	app.drainLSPDiagnostics()
	if app.problems.errors != 0 {
		t.Fatalf("an out-of-date error was still counted: %d", app.problems.errors)
	}
	if rows := app.problemsModel().Problems; len(rows) != 1 || rows[0].Note != "Out of date" || rows[0].Message != "" || rows[0].Line != 0 {
		t.Fatalf("expected the file's status without its old details: %+v", rows)
	}
}

// Agents read the checks Crude ran, not servers that have not started.
func TestProjectCheckCountsListOnlyActualChecks(t *testing.T) {
	ins := insight.ProjectInsights{ProjectCheckWait: "while the computer is busy", Analysis: []insight.ServerAnalysis{
		{Server: "gopls", Root: "/p", Status: insight.AnalysisWaiting, Total: 6},
		{Server: "pyright-langserver", Root: "/p/ml", Status: insight.AnalysisWaiting, Total: 11},
		{Server: "taplo", Root: "/p", Checked: 1, Total: 3},
	}}
	if parts := projectCheckCounts(ins, "/p"); len(parts) != 1 || parts[0] != "taplo 1/3" {
		t.Fatalf("parts=%q", parts)
	}
}
