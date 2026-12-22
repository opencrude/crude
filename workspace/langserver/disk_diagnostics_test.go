package langserver

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/insight/catalog"
	"crude/lsp/lspclient"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
)

type diskPullFixtureRuntime struct {
	*lspclienttest.Runtime
	gate *pullGate
}
type diskPullFixtureClient struct {
	*lspclienttest.Client
	gate *pullGate
}

func (r diskPullFixtureRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &diskPullFixtureClient{r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client), r.gate}
}

func (c *diskPullFixtureClient) PullDiskDiagnostics(ctx context.Context, _, _ string) (insight.DiagnosticPublication, error) {
	if err := c.gate.wait(ctx); err != nil {
		return insight.DiagnosticPublication{}, err
	}
	return insight.DiagnosticPublication{Diagnostics: []insight.LSPDiagnostic{
		{Message: "Closed file analyzer warning", Severity: insight.DiagWarning},
	}}, nil
}

// pullGate holds disk pulls while a test reads a state that a fast pull
// would replace. A nil gate, or an open one, lets every pull answer.
type pullGate struct {
	mu   sync.Mutex
	held chan struct{}
}

func (g *pullGate) wait(ctx context.Context) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	held := g.held
	g.mu.Unlock()
	if held == nil {
		return nil
	}
	select {
	case <-held:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *pullGate) hold() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.held == nil {
		g.held = make(chan struct{})
	}
}

func (g *pullGate) open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.held != nil {
		close(g.held)
		g.held = nil
	}
}

// useDiskPullCatalog declares the fixture server a project reporter with
// disk pulls for files of the local target.
func useDiskPullCatalog(t *testing.T) {
	t.Helper()
	t.Setenv("CRUDE_TEST_ANALYSIS_TARGET", "local")
	useDiagnosticFixtureCatalog(t, `"diagnostic_disk_pull": ["fixturelang"], "disk_pull_platform": {
			"filename": "-(local|other)\\.fxl$", "environment": "CRUDE_TEST_ANALYSIS_TARGET"
		}`)
}

func useDiagnosticFixtureCatalog(t *testing.T, fields string) {
	t.Helper()
	pack := t.TempDir()
	data := strings.Replace(lspclienttest.FixturePack, `"diagnostic_scope": "project"`,
		`"diagnostic_scope": "project", `+fields, 1)
	if err := os.WriteFile(filepath.Join(pack, "disk-pull.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if problems := catalog.UsePacks(pack); len(problems) != 0 {
		t.Fatal(problems)
	}
	t.Cleanup(func() { catalog.UsePacks(filepath.Join(pack, "none")) })
}

func TestProjectReporterWithoutWatchSupportChecksOnlyWrittenFiles(t *testing.T) {
	useDiagnosticFixtureCatalog(t, `"diagnostic_view_on_write": true`)
	m, runtime, root := probeManager(t)
	written := filepath.Join(root, "written.fxl")
	other := filepath.Join(root, "other.fxl")
	writeTree(t, filepath.Join(root, "fixture.project"), "project")
	writeTree(t, written, "before")
	writeTree(t, other, "do not check")
	startProjectCheck(t, m, root, map[string][]string{"fixturelang": {written, other}})
	awaitProjectCheckEnd(t, m)

	writeTree(t, written, "broken")
	m.NotifyWatchedFilesChanged(t.Context(), written, lspFileChanged)
	awaitProjectFact(t, m, written)
	awaitProjectCheckEnd(t, m)
	if got, _ := m.FileDiagnostics(written); len(got.Diagnostics) != 1 || got.Freshness != insight.FreshCurrent {
		t.Fatalf("the written file does not have a current problem: %+v", got)
	}
	for _, client := range runtime.Snapshot() {
		for _, call := range client.Snapshot() {
			if strings.HasPrefix(call, "open:other.fxl:") {
				t.Fatal("the project reporter's untouched file was checked again")
			}
		}
	}
}

func TestCatalogDiskPullDoesNotOpenFilesOrLoseItsReportToAPush(t *testing.T) {
	useDiskPullCatalog(t)
	m, base, root := probeManager(t)
	gate := &pullGate{}
	m.SetRuntime(diskPullFixtureRuntime{base, gate})
	s := m.Settings()
	s.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(s)
	path := filepath.Join(root, "unopened-local.fxl")
	foreign := filepath.Join(root, "first-other.fxl")
	writeTree(t, filepath.Join(root, "fixture.project"), "project")
	writeTree(t, path, "source")
	writeTree(t, foreign, "foreign source")
	startProjectCheck(t, m, root, map[string][]string{"fixturelang": {foreign, path}})
	awaitProjectFact(t, m, path)
	awaitProjectCheckEnd(t, m)
	client := base.Snapshot()[0]
	if calls := client.Snapshot(); len(calls) != 0 {
		t.Fatalf("disk pull changed the server's open files: %v", calls)
	}
	if batch, ok := m.FileDiagnostics(foreign); ok {
		t.Fatalf("a background pull published a report for an incompatible target: %+v", batch)
	}
	// Target rules affect only requests the scheduler initiates.
	client.EmitUnopened(foreign, insight.LSPDiagnostic{Message: "Server-owned cross-target report", Severity: insight.DiagError})
	if batch, ok := m.FileDiagnostics(foreign); !ok || len(batch.Diagnostics) != 1 ||
		batch.Diagnostics[0].Message != "Server-owned cross-target report" {
		t.Fatalf("an unsolicited server report was lost: %+v", batch)
	}
	// This server's native diagnostic pass has only a subset of the rules.
	client.EmitUnopened(path)
	batch, ok := m.FileDiagnostics(path)
	if !ok || !batch.FromProjectCheck() || len(batch.Diagnostics) != 1 ||
		batch.Diagnostics[0].Message != "Closed file analyzer warning" {
		t.Fatalf("native push replaced the fuller disk report: %+v", batch)
	}
	// Another file of the project changes, as when an agent renames a
	// function that this file calls. The server's next report describes the
	// newer project, so it replaces the older pull, and the file is pulled
	// again for its analyzer findings. The gate holds that new pull until the
	// push is checked: a fast pull would otherwise replace the push before
	// the check reads it, and the check would fail on correct behavior.
	gate.hold()
	dependency := filepath.Join(root, "lib", "renamed-local.fxl")
	writeTree(t, dependency, "renamed")
	m.NotifyWatchedFilesChanged(t.Context(), dependency, lspFileChanged)
	client.EmitUnopened(path, insight.LSPDiagnostic{Message: "undefined: VisibleWidth", Severity: insight.DiagError})
	if batch, ok := m.FileDiagnostics(path); !ok || len(batch.Diagnostics) != 1 || batch.Diagnostics[0].Message != "undefined: VisibleWidth" {
		t.Fatalf("a pull from before the project changed hid the server's newer report: %+v", batch)
	}
	gate.open()
	awaitLSP(t, func() bool {
		batch, ok := m.FileDiagnostics(path)
		return ok && len(batch.Diagnostics) == 1 && batch.Diagnostics[0].Message == "Closed file analyzer warning"
	})
}

type heldPullRuntime struct {
	*lspclienttest.Runtime
	release chan struct{}
}
type heldPullClient struct {
	*lspclienttest.Client
	release chan struct{}
}

func (r heldPullRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &heldPullClient{r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client), r.release}
}

func (c *heldPullClient) PullDiskDiagnostics(ctx context.Context, _, _ string) (insight.DiagnosticPublication, error) {
	select {
	case <-c.release:
	case <-ctx.Done():
		return insight.DiagnosticPublication{}, ctx.Err()
	}
	return insight.DiagnosticPublication{Diagnostics: []insight.LSPDiagnostic{
		{Message: "Closed file analyzer warning", Severity: insight.DiagWarning},
	}}, nil
}

// A server reported errors in a closed file, then a file that it uses
// changed. The errors describe the older project: they stop counting at
// once and read as rechecking until a disk pull or the server's next report
// answers. A repaired rename kept 517 cleared gopls errors counted for 15 s.
func TestPushedProblemsOfAUserStopCountingWhenItsDependencyChanges(t *testing.T) {
	useDiskPullCatalog(t)
	m, base, root := probeManager(t)
	release := make(chan struct{})
	m.SetRuntime(heldPullRuntime{base, release})
	s := m.Settings()
	s.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(s)
	user := filepath.Join(root, "user-local.fxl")
	dependency := filepath.Join(root, "lib", "renamed-local.fxl")
	writeTree(t, filepath.Join(root, "fixture.project"), "project")
	writeTree(t, user, "import lib/renamed-local\n")
	writeTree(t, dependency, "v1")
	startProjectCheck(t, m, root, map[string][]string{"fixturelang": {user, dependency}})
	awaitLSP(t, func() bool { return len(base.Snapshot()) == 1 })
	client := base.Snapshot()[0]
	awaitLSP(t, func() bool {
		client.Mu.Lock()
		defer client.Mu.Unlock()
		return client.Started && client.Unopened != nil
	})
	client.EmitUnopened(user, insight.LSPDiagnostic{Message: "undefined: Renamed", Severity: insight.DiagError})
	awaitLSP(t, func() bool { return m.ProjectInsights().Errors == 1 })
	writeTree(t, dependency, "v2")
	m.NotifyWatchedFilesChanged(t.Context(), dependency, lspFileChanged)
	awaitLSP(t, func() bool {
		batch, _ := m.FileDiagnostics(user)
		return m.ProjectInsights().Errors == 0 && batch.Freshness == insight.FreshRechecking
	})
	close(release)
	awaitLSP(t, func() bool {
		batch, ok := m.FileDiagnostics(user)
		return ok && batch.Freshness == insight.FreshCurrent && len(batch.Diagnostics) == 1 &&
			batch.Diagnostics[0].Message == "Closed file analyzer warning"
	})
}

type scriptedPullRuntime struct {
	*lspclienttest.Runtime
	pull func(ctx context.Context, path string) (insight.DiagnosticPublication, error)
}
type scriptedPullClient struct {
	*lspclienttest.Client
	pull func(ctx context.Context, path string) (insight.DiagnosticPublication, error)
}

func (r scriptedPullRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &scriptedPullClient{r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client), r.pull}
}

func (c *scriptedPullClient) PullDiskDiagnostics(ctx context.Context, path, _ string) (insight.DiagnosticPublication, error) {
	return c.pull(ctx, path)
}

// The 1,001-file repair of a rename: Crude's own disk check had found the
// error in a closed file that calls the renamed function. The repair writes
// the function's file first and a thousand unrelated files after it. The
// error stops counting with the first batch, before the next pull answers,
// and the rest of the batches do not hold it up. The scan that found the
// users once ran for seconds while the cleared errors stayed counted.
func TestCheckedProblemsOfAUserStopCountingInTheFirstBatchOfAMassChange(t *testing.T) {
	useDiskPullCatalog(t)
	m, base, root := probeManager(t)
	var mu sync.Mutex
	broken, hold := true, make(chan struct{})
	started := make(chan struct{})
	var first sync.Once
	var resumedBeforeSweep bool
	var fillerStarted bool
	held := false
	m.SetRuntime(scriptedPullRuntime{base, func(ctx context.Context, path string) (insight.DiagnosticPublication, error) {
		isUser := strings.HasSuffix(path, "user-local.fxl")
		mu.Lock()
		isBroken, wait := broken, held
		if !isBroken && !wait {
			if isUser {
				resumedBeforeSweep = !fillerStarted
			} else if strings.HasPrefix(filepath.Base(path), "file") {
				fillerStarted = true
			}
		}
		mu.Unlock()
		if wait && isUser {
			first.Do(func() { close(started) })
			select {
			case <-hold:
			case <-ctx.Done():
				return insight.DiagnosticPublication{}, ctx.Err()
			}
		}
		if isBroken && strings.HasSuffix(path, "user-local.fxl") {
			return insight.DiagnosticPublication{Diagnostics: []insight.LSPDiagnostic{{Message: "undefined: VisibleWidth", Severity: insight.DiagError}}}, nil
		}
		return insight.DiagnosticPublication{}, nil
	}})
	s := m.Settings()
	s.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(s)
	writeTree(t, filepath.Join(root, "fixture.project"), "project")
	user := filepath.Join(root, "app", "user-local.fxl")
	dependency := filepath.Join(root, "rendering", "ansi-local.fxl")
	writeTree(t, user, "import rendering\nrendering.VisibleWidth()\n")
	writeTree(t, dependency, "func VisibleWidthOf()\n")
	files := []string{user, dependency}
	var filler []lspclient.WatchedFile
	for i := range 60 {
		path := filepath.Join(root, "pkg"+strconv.Itoa(i%20), "file"+strconv.Itoa(i)+"-local.fxl")
		writeTree(t, path, "unrelated\n")
		files = append(files, path)
		filler = append(filler, lspclient.WatchedFile{Path: path, Type: lspFileChanged})
	}
	startProjectCheck(t, m, root, map[string][]string{"fixturelang": files})
	awaitProjectCheckEnd(t, m)
	if batch, ok := m.FileDiagnostics(user); !ok || !batch.FromProjectCheck() || m.ProjectInsights().Errors != 1 {
		t.Fatalf("the disk check did not find the error: %+v errors=%d", batch, m.ProjectInsights().Errors)
	}

	mu.Lock()
	broken, held = false, true
	mu.Unlock()
	writeTree(t, dependency, "func VisibleWidth()\n")
	m.NotifyWatchedFiles(t.Context(), []lspclient.WatchedFile{{Path: dependency, Type: lspFileChanged}})
	awaitLSP(t, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	})
	// Deliver the remainder while the first pull is on the wire. The
	// answer to that pull cannot confirm the new project context.
	m.NotifyWatchedFiles(t.Context(), filler)
	awaitLSP(t, func() bool {
		batch, _ := m.FileDiagnostics(user)
		return m.ProjectInsights().Errors == 0 && batch.Freshness == insight.FreshRechecking
	})
	mu.Lock()
	held = false
	mu.Unlock()
	close(hold)
	// A clean disk check leaves a receipt and no listed result.
	awaitLSP(t, func() bool {
		batch, listed := m.FileDiagnostics(user)
		m.mu.Lock()
		receipt, checked := m.checkResults[user]
		m.mu.Unlock()
		return !listed && batch.ID == "" && checked && receipt.outcome == ""
	})
	mu.Lock()
	beforeSweep := resumedBeforeSweep
	mu.Unlock()
	if !beforeSweep {
		t.Fatal("the grey row lost its place after the disk pull was superseded")
	}
}

func TestLatePackageWriteRechecksRetiredSiblingBeforeOtherWrites(t *testing.T) {
	useDiskPullCatalog(t)
	m, base, root := probeManager(t)
	dir := filepath.Join(root, "compiler")
	reported := filepath.Join(dir, "doc-local.fxl")
	written := filepath.Join(dir, "driver-local.fxl")
	writeTree(t, filepath.Join(root, "fixture.project"), "project")
	writeTree(t, reported, "package documentation")
	writeTree(t, written, "before")
	files := []string{reported, written}
	batch := []lspclient.WatchedFile{{Path: written, Type: lspFileChanged}}
	for i := range 24 {
		path := filepath.Join(root, "other", strconv.Itoa(i)+"-local.fxl")
		writeTree(t, path, "before")
		files = append(files, path)
		batch = append(batch, lspclient.WatchedFile{Path: path, Type: lspFileChanged})
	}
	var mu sync.Mutex
	var changed bool
	var first string
	m.SetRuntime(scriptedPullRuntime{base, func(_ context.Context, path string) (insight.DiagnosticPublication, error) {
		mu.Lock()
		defer mu.Unlock()
		if changed && first == "" {
			first = path
		}
		if path == reported && !changed {
			return insight.DiagnosticPublication{Diagnostics: []insight.LSPDiagnostic{
				{Message: "the package does not compile", Severity: insight.DiagError},
			}}, nil
		}
		return insight.DiagnosticPublication{}, nil
	}})
	settings := m.Settings()
	settings.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(settings)
	startProjectCheck(t, m, root, map[string][]string{"fixturelang": files})
	awaitProjectFact(t, m, reported)
	awaitProjectCheckEnd(t, m)

	// Hold admission while the watched batch retires the earlier disk answer.
	// The package sibling does not name the changed file in its own text.
	m.mu.Lock()
	m.lastEdit = time.Now()
	m.mu.Unlock()
	for _, file := range batch {
		writeTree(t, file.Path, "after")
	}
	m.NotifyWatchedFiles(t.Context(), batch)
	if row, _ := m.FileDiagnostics(reported); row.Freshness != insight.FreshRechecking || m.ProjectInsights().Errors != 0 {
		t.Fatalf("the package's last result is not retired: %+v", row)
	}
	mu.Lock()
	changed = true
	mu.Unlock()
	m.mu.Lock()
	m.lastEdit = time.Time{}
	m.signalLocked()
	m.mu.Unlock()
	awaitLSP(t, func() bool {
		_, listed := m.FileDiagnostics(reported)
		return !listed
	})
	mu.Lock()
	defer mu.Unlock()
	if first != reported {
		t.Fatalf("the grey row fell behind the written files; first was %s", first)
	}
}

func TestDiskCheckKeepsWaitingThroughSuccessiveWatchBatches(t *testing.T) {
	useDiskPullCatalog(t)
	m, base, root := probeManager(t)
	reported := filepath.Join(root, "docs", "doc-local.fxl")
	written := filepath.Join(root, "other", "driver-local.fxl")
	writeTree(t, filepath.Join(root, "fixture.project"), "project")
	writeTree(t, reported, "package documentation")
	writeTree(t, written, "before")
	files := []string{reported, written}
	batch := []lspclient.WatchedFile{{Path: reported, Type: lspFileChanged}}
	for i := range 24 {
		path := filepath.Join(root, "other", strconv.Itoa(i)+"-local.fxl")
		writeTree(t, path, "before")
		files = append(files, path)
		batch = append(batch, lspclient.WatchedFile{Path: path, Type: lspFileChanged})
	}
	const superseded = projectCheckStaleRetries + 2
	var repairing atomic.Bool
	var attempts, otherChecks, otherChecksBeforeClean atomic.Int32
	old := insight.DiagnosticPublication{Diagnostics: []insight.LSPDiagnostic{
		{Message: "the old project does not compile", Severity: insight.DiagError},
	}}
	m.SetRuntime(scriptedPullRuntime{base, func(ctx context.Context, path string) (insight.DiagnosticPublication, error) {
		if path != reported {
			if repairing.Load() {
				otherChecks.Add(1)
			}
			return insight.DiagnosticPublication{}, nil
		}
		if !repairing.Load() {
			return old, nil
		}
		if n := attempts.Add(1); n <= superseded {
			// A later batch changes the project while this reply is on the
			// wire, without directly invalidating the checked file again.
			if err := os.WriteFile(written, []byte(strconv.Itoa(int(n))), 0o600); err != nil {
				return insight.DiagnosticPublication{}, err
			}
			m.NotifyWatchedFilesChanged(ctx, written, lspFileChanged)
			return old, nil
		}
		otherChecksBeforeClean.Store(otherChecks.Load())
		return insight.DiagnosticPublication{}, nil
	}})
	settings := m.Settings()
	settings.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(settings)
	startProjectCheck(t, m, root, map[string][]string{"fixturelang": files})
	awaitProjectFact(t, m, reported)
	awaitProjectCheckEnd(t, m)

	repairing.Store(true)
	writeTree(t, reported, "new package documentation")
	m.mu.Lock()
	m.lastEdit = time.Now()
	m.mu.Unlock()
	m.NotifyWatchedFiles(t.Context(), batch)
	m.mu.Lock()
	m.lastEdit = time.Time{}
	m.signalLocked()
	m.mu.Unlock()
	awaitProjectCheckEnd(t, m)
	if row, listed := m.FileDiagnostics(reported); listed || attempts.Load() <= superseded {
		t.Fatalf("the row never received the final clean reply after %d attempts: %+v", attempts.Load(), row)
	}
	if got := otherChecksBeforeClean.Load(); got >= int32(len(batch)-1) {
		t.Fatalf("the grey row waited for the entire written batch: %d other checks", got)
	}
}
