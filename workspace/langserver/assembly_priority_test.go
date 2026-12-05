package langserver

import (
	"fmt"
	"path/filepath"
	"testing"

	"crude/insight/catalog"
	"crude/internal/fileuri"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
)

func TestAssemblyStartsTheLargerRootBeforeTheFirstName(t *testing.T) {
	lspclienttest.UseFixturePack(t)
	m, runtime, root := lifecycleManager(t)
	config := m.Settings()
	config.MaxServers = 1
	m.SetSettings(config)
	toolRoots := []struct {
		dir   string
		files int
	}{{"aaa-small", 1}, {"zzz-large", 12}}
	for _, project := range toolRoots {
		writeTree(t, filepath.Join(root, project.dir, "fixture.project"), "project\n")
		for i := 0; i < project.files; i++ {
			writeTree(t, filepath.Join(root, project.dir, fmt.Sprintf("file-%02d.fxl", i)), "source\n")
		}
	}
	publishFixtureAssembly(t, m, root)
	startedProject(t, m, runtime)
	runtime.Mu.Lock()
	first := runtime.Roots[0]
	runtime.Mu.Unlock()
	if want := fileuri.FromPath(filepath.Join(root, "zzz-large")); first != want {
		t.Fatalf("background server started at %q, want %q", first, want)
	}

	// A file the user actually opens is more important than a project-only
	// server, even if its root deserved the first startup slot at rest.
	small := filepath.Join(root, "aaa-small", "file-00.fxl")
	editorSource(t, m, small, "source\n")
	awaitLSP(t, func() bool {
		runtime.Mu.Lock()
		defer runtime.Mu.Unlock()
		return len(runtime.Roots) >= 2 && runtime.Roots[1] == fileuri.FromPath(filepath.Dir(small))
	})
	runtime.Mu.Lock()
	peak := runtime.Peak
	runtime.Mu.Unlock()
	if peak > config.MaxServers {
		t.Fatalf("foreground promotion exceeded the process limit: %d", peak)
	}
}

func TestProjectProducerQueueDoesNotMaterializeEveryRoot(t *testing.T) {
	m, runtime, root := lifecycleManager(t)
	config := m.Settings()
	config.MaxServers = 1
	m.SetSettings(config)
	roots := make([]insight.LSPProjectProducer, 2000)
	for i := range roots {
		roots[i] = insight.LSPProjectProducer{Root: filepath.Join(root, fmt.Sprintf("root-%04d", i)),
			Spec: setting.LSPServerSpec{Command: "fixture-project"}}
	}
	m.SetProjectProducers(roots)
	startedProject(t, m, runtime)
	m.mu.Lock()
	states := len(m.states)
	m.mu.Unlock()
	if states != 1 || len(m.ProjectProducers()) != len(roots) {
		t.Fatalf("%d roots allocated %d server states for one process slot", len(roots), states)
	}
}

func TestNestedRootOwnsClosedWarningsAndHints(t *testing.T) {
	lspclienttest.UseFixturePack(t)
	m, runtime, root := probeManager(t)
	inner := filepath.Join(root, "packages", "inner")
	for _, workspace := range []string{root, inner} {
		writeTree(t, filepath.Join(workspace, "fixture.project"), "project\n")
		writeTree(t, filepath.Join(workspace, "closed.fxl"), "source\n")
	}
	publishFixtureAssembly(t, m, root)
	var outerProducer, innerProducer *lspclienttest.Client
	awaitLSP(t, func() bool {
		runtime.Mu.Lock()
		defer runtime.Mu.Unlock()
		for i, uri := range runtime.Roots {
			client := runtime.Clients[i]
			client.Mu.Lock()
			ready := client.Started && client.Unopened != nil
			client.Mu.Unlock()
			if ready && uri == fileuri.FromPath(root) {
				outerProducer = client
			}
			if ready && uri == fileuri.FromPath(inner) {
				innerProducer = client
			}
		}
		return outerProducer != nil && innerProducer != nil
	})
	path := filepath.Join(inner, "closed.fxl")
	// The outer scanner saw the same path first and reported it as clean.
	outerProducer.EmitUnopened(path)
	innerProducer.EmitUnopened(path,
		insight.LSPDiagnostic{Severity: insight.DiagWarning, Message: "nested warning"},
		insight.LSPDiagnostic{Severity: insight.DiagHint, Message: "nested hint"})
	facts, ok := m.FileDiagnostics(path)
	if !ok || !facts.FromProjectCheck() || facts.Boundary.Context.Root != inner || len(facts.Diagnostics) != 2 {
		t.Fatalf("the closed file did not get its own project's report: %+v", facts)
	}
	if summary := m.ProjectInsights(); summary.Warnings != 1 || summary.Hints != 1 {
		t.Fatalf("the closed file's warning and hint were not counted: %+v", summary)
	}
	// Neither an outside report nor an out-of-order clear wins later.
	outerProducer.EmitUnopened(path, insight.LSPDiagnostic{Severity: insight.DiagError, Message: "wrong root"})
	if got, _ := m.FileDiagnostics(path); got.ID != facts.ID {
		t.Fatalf("outer producer replaced the nested report: %+v", got)
	}
	for _, client := range []*lspclienttest.Client{outerProducer, innerProducer} {
		if calls := client.Snapshot(); len(calls) != 0 {
			t.Fatalf("native project diagnostics opened a document: %v", calls)
		}
	}
}

func TestClosedFileCheckGetsATurnBesideNativeProjectAnalysis(t *testing.T) {
	lspclienttest.UseFixturePack(t)
	m, runtime, root := probeManager(t)
	config := m.Settings()
	config.MaxServers = 1
	config.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(config)
	writeTree(t, filepath.Join(root, "fixture.project"), "project\n")
	writeTree(t, filepath.Join(root, "native.fxl"), "source\n")
	path := filepath.Join(root, "fallback.fxm")
	writeTree(t, path, "source\n")
	publishFixtureAssembly(t, m, root)
	awaitProjectFact(t, m, path)
	awaitProjectCheckEnd(t, m)
	if summary := m.ProjectInsights(); summary.Errors != 1 {
		t.Fatalf("the closed-file result is missing: %+v", summary)
	}
	runtime.Mu.Lock()
	peak, started := runtime.Peak, len(runtime.Roots)
	runtime.Mu.Unlock()
	if peak != 1 || started != 2 {
		t.Fatalf("one native start and one fallback should share a process slot: peak=%d starts=%d", peak, started)
	}
}

func publishFixtureAssembly(t *testing.T, m *Manager, root string) {
	t.Helper()
	config := m.Settings()
	discovery := discoverProjectLanguages(t.Context(), root, config)
	plan := resolveAssembly(root, config, discovery, func(spec setting.LSPServerSpec, _ *catalog.Download) (string, string, error) {
		return spec.Command, insight.ToolSourcePath, nil
	})
	if plan.State != insight.AssemblyReady || len(plan.Languages) == 0 {
		t.Fatalf("fixture source discovery failed: files=%d err=%v plan=%+v", discovery.seen, discovery.err, plan)
	}
	for _, language := range plan.Languages {
		if language.Status != insight.ToolReady {
			t.Fatalf("fixture server could not be resolved: %+v", language)
		}
	}
	m.mu.Lock()
	plan.Generation = m.assemblyRequested
	m.mu.Unlock()
	m.publishAssembly(t.Context(), discovery, plan)
}

// A large collection of custom languages shares one launch program. Assembly
// must not validate the full declarations again for every language it finds.
func BenchmarkResolveAssemblyManyCustomLanguages(b *testing.B) {
	const count = 2048
	root := b.TempDir()
	config := setting.DefaultLSP()
	config.Languages = make(map[string]setting.LSPLanguage, count)
	discovery := &assemblyDiscovery{root: root, languages: make(map[string]*discoveredLanguage, count), seen: count}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("language%04d", i)
		ext := "." + id
		config.Languages[id] = setting.LSPLanguage{Enabled: true, LanguageID: id, Extensions: []string{ext}, Command: "fixture-project"}
		sample := filepath.Join(root, "file"+ext)
		discovery.languages[id] = &discoveredLanguage{id: id, name: id, files: 1, sample: sample, paths: []string{sample}}
	}
	b.ReportAllocs()
	for b.Loop() {
		plan := resolveAssembly(root, config, discovery, func(spec setting.LSPServerSpec, _ *catalog.Download) (string, string, error) {
			return spec.Command, insight.ToolSourcePath, nil
		})
		if len(plan.Languages) != count {
			b.Fatalf("assembled %d of %d configured languages", len(plan.Languages), count)
		}
		for _, language := range plan.Languages {
			if language.Status != insight.ToolReady {
				b.Fatalf("did not resolve %s: %s", language.ID, language.Status)
			}
		}
	}
}
