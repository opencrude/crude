package viewmodel

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"
)

// publishPreparedGitChanges installs prepared files as one loaded batch and
// publishes them, as the changes loader does when a batch arrives.
func publishPreparedGitChanges(t *testing.T, app *App, files []gitdiff.File) {
	t.Helper()
	l := &app.git.changes
	snapshot := app.git.panel.Snapshot()
	if l.root != snapshot.RepositoryRoot {
		l.reset(snapshot.RepositoryRoot)
	}
	l.sync(snapshot)
	l.apply(&gitChangesBatch{}, files, 0)
	l.dirty, l.reviewsDirty, l.reviewsUrgent = false, false, false
	app.git.panel.SetPreparedIndex(l.files, l.index)
	app.showPreparedGitChanges(slices.Clone(l.files), snapshot.Branch)
}

// recordingComparisons answers every comparison and records each batch.
type recordingComparisons struct {
	mu      sync.Mutex
	batches [][]string
	hold    chan struct{} // when set, the next batch waits for ctx or a close
	held    chan struct{}
}

func (r *recordingComparisons) compare(ctx context.Context, changes []gitrepo.Change) ([]gitrepo.ChangeComparison, error) {
	r.mu.Lock()
	paths := make([]string, len(changes))
	for i, change := range changes {
		paths[i] = change.Path
	}
	r.batches = append(r.batches, paths)
	hold := r.hold
	r.hold = nil
	r.mu.Unlock()
	if hold != nil {
		close(r.held)
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	items := make([]gitrepo.ChangeComparison, len(changes))
	for i, change := range changes {
		items[i] = gitrepo.ChangeComparison{Change: change, Comparison: gitrepo.Comparison{
			Path: change.Path, Before: []byte("before\n"), After: []byte(change.Path + " " + change.Revision + "\n"),
			BeforePresent: true, AfterPresent: true, Fingerprint: change.Path + change.Revision,
		}}
	}
	return items, nil
}

func (r *recordingComparisons) all() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.batches)
}

func loaderApp(t *testing.T, count int) (*App, *recordingComparisons) {
	t.Helper()
	app := newFullTestApp(t)
	app.width, app.height = 160, 44
	recorder := &recordingComparisons{}
	app.ws = &preparationPort{Workspace: app.ws, service: &preparationService{GitService: app.ws.Git(), compare: recorder.compare}}
	changes := make([]gitrepo.Change, count)
	for i := range changes {
		changes[i] = gitrepo.Change{Path: fmt.Sprintf("dir/file%03d.go", i), Area: gitrepo.AreaWorking, Code: "M", Revision: "r1"}
	}
	snapshot := gitDockSnapshot(app.ws.RootPath(), changes...)
	snapshot.SourceID, snapshot.Sequence = "test", 1
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.readsInFlight = 0 // the toggle's refresh is not run here
	app.git.panel.SetSnapshot(snapshot)
	app.paintShellFrame()
	return app, recorder
}

func pumpGitChanges(t *testing.T, app *App) {
	t.Helper()
	for range 200 {
		cmd := app.drainGitChanges()
		if cmd == nil {
			return
		}
		msg := cmd()
		if loaded, ok := msg.(gitChangesLoadedMsg); ok {
			app.applyGitChangesLoaded(loaded)
		}
		app.paintShellFrame()
	}
	t.Fatal("the changes loader did not settle")
}

// The selected file loads first, alone with the rows on screen; the rest of
// the list follows in display order; nothing loads twice; every file ends
// prepared.
func TestGitChangesLoadSelectedFileFirstThenTheRest(t *testing.T) {
	app, recorder := loaderApp(t, 120)
	selected := app.git.panel.Snapshot().Changes[90]
	if !app.git.panel.SelectChange(gitdiff.ChangeKey(selected)) {
		t.Fatal("could not select the change")
	}
	app.paintShellFrame()
	pumpGitChanges(t, app)
	batches := recorder.all()
	if len(batches) < 4 || len(batches[0]) != 1 || batches[0][0] != selected.Path {
		t.Fatalf("the selected file did not load first and alone: %v", batches)
	}
	// Then the rows on screen, before any background file.
	rows := app.git.panel.AppendVisibleChangeKeys(nil)
	if len(rows) == 0 || len(batches[1]) > gitChangesVisibleMax {
		t.Fatalf("rows in view %d, second batch %v", len(rows), batches[1])
	}
	for _, key := range rows[:min(len(rows), gitChangesVisibleMax)] {
		position := app.git.changes.index[key]
		path := app.git.panel.Snapshot().Changes[position].Path
		if path != selected.Path && !slices.Contains(batches[1], path) {
			t.Fatalf("row %s in view was not in the second batch %v", path, batches[1])
		}
	}
	seen := map[string]int{}
	for _, batch := range batches {
		for _, path := range batch {
			seen[path]++
		}
	}
	for path, count := range seen {
		if count != 1 {
			t.Fatalf("%s loaded %d times", path, count)
		}
	}
	if len(seen) != 120 {
		t.Fatalf("%d of 120 files loaded", len(seen))
	}
	for _, file := range app.git.panel.PreparedList() {
		if file.Pending() {
			t.Fatalf("%s is still loading", file.Path())
		}
	}
	// Background batches grow while they stay fast.
	if len(batches[2]) >= len(batches[len(batches)-2]) {
		t.Fatalf("background batches did not grow: %v", batches)
	}
}

// A new status read reloads only the file whose revision changed; the panel
// keeps every other prepared file.
func TestGitChangesReloadOnlyChangedRevision(t *testing.T) {
	app, recorder := loaderApp(t, 30)
	pumpGitChanges(t, app)
	before := len(recorder.all())
	snapshot := app.git.panel.Snapshot()
	snapshot.Changes = slices.Clone(snapshot.Changes)
	snapshot.Changes[17].Revision = "r2"
	snapshot.Sequence++
	app.git.panel.SetSnapshot(snapshot)
	pumpGitChanges(t, app)
	batches := recorder.all()[before:]
	if len(batches) != 1 || len(batches[0]) != 1 || batches[0][0] != snapshot.Changes[17].Path {
		t.Fatalf("a one-file edit reloaded %v", batches)
	}
	file, _ := app.git.panel.PreparedFile(gitdiff.ChangeKey(snapshot.Changes[17]))
	if file.Change.Revision != "r2" || string(file.Comparison.After) != snapshot.Changes[17].Path+" r2\n" {
		t.Fatalf("the edited file shows %q", file.Comparison.After)
	}
}

func TestGitChangesRetireOldBytesBeforeRefresh(t *testing.T) {
	app, _ := loaderApp(t, 2)
	pumpGitChanges(t, app)
	snapshot := app.git.panel.Snapshot()
	// The file tab, not the dock, owns the reviewed bytes. Open it on
	// the old revision and hold the refresh so the new bytes cannot arrive.
	app.openGitFileReview(snapshot.Changes[0])
	app.paintShellFrame()
	if !strings.Contains(bufferPlain(app.mainSurf.Buffer()), "file000.go r1") {
		t.Fatal("the tab did not show the old revision before refresh")
	}
	snapshot.Changes = slices.Clone(snapshot.Changes)
	snapshot.Changes[0].Revision = "new"
	snapshot.Sequence++
	app.git.panel.SetSnapshot(snapshot)
	if app.git.readsInFlight != 1 {
		t.Fatal("expected the review status read to be in flight")
	}
	app.drainGitChanges()
	app.paintShellFrame()
	files := app.git.panel.PreparedList()
	if !files[0].Pending() || files[0].Change != snapshot.Changes[0] || len(files[0].Comparison.After) != 0 ||
		files[1].Pending() || !strings.Contains(bufferPlain(app.mainSurf.Buffer()), "Loading changes") || strings.Contains(bufferPlain(app.mainSurf.Buffer()), "file000.go r1") {
		t.Fatal("the review still offers the old revision or lost an unchanged file")
	}
}

func TestGitChangesResumeCancelledPrefetch(t *testing.T) {
	app, _ := loaderApp(t, 80)
	for {
		cmd := app.drainGitChanges()
		if cmd == nil {
			t.Fatal("no background batch")
		}
		if !app.git.changes.batch.visible {
			app.toggleWorkspacePanel(termdock.PanelGit)
			app.drainGitChanges()
			app.applyGitChangesLoaded(cmd().(gitChangesLoadedMsg))
			break
		}
		app.applyGitChangesLoaded(cmd().(gitChangesLoadedMsg))
	}
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.readsInFlight = 0
	app.paintShellFrame()
	pumpGitChanges(t, app)
	for _, file := range app.git.panel.PreparedList() {
		if file.Pending() {
			t.Fatalf("reopening skipped %s in the cancelled batch", file.Path())
		}
	}
}

// Closing the panel cancels the running batch and starts nothing new; opening
// it again continues from what is prepared.
func TestGitChangesStopWhenNobodyShowsThem(t *testing.T) {
	app, recorder := loaderApp(t, 40)
	recorder.hold, recorder.held = make(chan struct{}), make(chan struct{})
	cmd := app.drainGitChanges()
	if cmd == nil {
		t.Fatal("no batch started")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	<-recorder.held
	app.toggleWorkspacePanel(termdock.PanelGit)
	if app.gitPanelOpen() {
		t.Fatal("the panel did not close")
	}
	if next := app.drainGitChanges(); next != nil || app.git.changes.batch != nil {
		t.Fatal("a hidden change list kept loading")
	}
	msg := (<-result).(gitChangesLoadedMsg)
	if msg.err == nil {
		t.Fatal("the hidden batch was not cancelled")
	}
	app.applyGitChangesLoaded(msg)
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.readsInFlight = 0
	app.paintShellFrame()
	pumpGitChanges(t, app)
	for _, file := range app.git.panel.PreparedList() {
		if file.Pending() {
			t.Fatalf("%s did not load after the panel opened again", file.Path())
		}
	}
}

// Above the memory budget, files out of view leave and background prefetch
// stops: it never reloads what it just evicted. An evicted file loads again
// when it comes into view.
func TestGitChangesBudgetEvictsWithoutReloading(t *testing.T) {
	changes := make([]gitrepo.Change, 10)
	for i := range changes {
		changes[i] = gitrepo.Change{Path: fmt.Sprintf("file%02d.bin", i), Area: gitrepo.AreaWorking, Code: "M", Revision: "r1"}
	}
	var l gitChangesLoader
	l.reset("/repo")
	l.sync(gitrepo.Snapshot{SourceID: "budget", Sequence: 1, RepositoryRoot: "/repo", Changes: changes})
	large := make([]byte, 7<<20) // ten files are larger than the budget
	loads := map[string]int{}
	for round := 0; ; round++ {
		if round == 50 {
			t.Fatalf("background prefetch did not stop: %v", loads)
		}
		picked, visible := l.pick(nil, false)
		if len(picked) == 0 {
			break
		}
		files := make([]gitdiff.File, 0, len(picked))
		for _, change := range picked {
			loads[change.Path]++
			files = append(files, gitdiff.File{Key: gitdiff.ChangeKey(change), Change: change, Comparison: gitrepo.Comparison{Path: change.Path, Before: large, BeforePresent: true}})
		}
		l.apply(&gitChangesBatch{changes: picked, visible: visible}, files, 0)
	}
	for path, count := range loads {
		if count != 1 {
			t.Fatalf("%s loaded %d times in the background", path, count)
		}
	}
	if l.retained > gitChangesBudget {
		t.Fatalf("retained %d bytes above the %d budget", l.retained, gitChangesBudget)
	}
	evicted := gitdiff.ChangeKey(changes[0])
	if l.current(evicted) || !l.files[0].Pending() {
		t.Fatal("the oldest file out of view was not evicted")
	}
	picked, visible := l.pick([]string{evicted}, false)
	if !visible || len(picked) != 1 || picked[0] != changes[0] {
		t.Fatalf("an evicted file in view loads %v (visible %v)", picked, visible)
	}
}

// BenchmarkGitChangesPublish20000 is the update-goroutine cost of one batch of
// 64 prepared files arriving for a list of 20,000 changes: apply and panel
// publication. It must not grow with the list.
func BenchmarkGitChangesPublish20000(b *testing.B) {
	changes := make([]gitrepo.Change, 20000)
	for i := range changes {
		changes[i] = gitrepo.Change{Path: fmt.Sprintf("dir%02d/file%05d.go", i%50, i), Area: gitrepo.AreaWorking, Code: "M", Revision: "r1"}
	}
	snapshot := gitrepo.Snapshot{SourceID: "bench", Sequence: 1, RepositoryRoot: "/repo", Changes: changes}
	panel := gitpanel.New(nil)
	panel.SetSnapshot(snapshot)
	var l gitChangesLoader
	l.reset("/repo")
	l.sync(snapshot)
	var batches [][]gitdiff.File
	for start := 0; start < len(changes); start += 64 {
		items := make([]gitrepo.ChangeComparison, 0, 64)
		for _, change := range changes[start:min(start+64, len(changes))] {
			items = append(items, gitrepo.ChangeComparison{Change: change, Comparison: gitrepo.Comparison{Path: change.Path, Before: []byte("a\n"), After: []byte("b\n"), BeforePresent: true, AfterPresent: true, Fingerprint: change.Path}})
		}
		batches = append(batches, gitdiff.PrepareChanges(items))
	}
	batch := &gitChangesBatch{}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		l.apply(batch, batches[i%len(batches)], gitChangesBatchTarget)
		panel.SetPreparedIndex(l.files, l.index)
	}
}
