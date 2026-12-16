package startup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/workspace/pathbrowse"
	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/internal/elevation"
	"crude/third_party/fastwalk"
	"crude/tui/cell"
	"crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/statuscenter"
)

type fakeStartup struct {
	browse  func(context.Context, coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error)
	catalog func(context.Context, string, bool) (pathbrowse.Catalog, error)
	inspect func(context.Context, string) (coreprotocol.StartupSnapshot, error)
	save    func(context.Context, []setting.Edit) (setting.Onboarding, error)
	create  func(context.Context, string, string) (string, error)
}

func (f *fakeStartup) CreateWorkspaceFolder(ctx context.Context, parent, name string) (string, error) {
	if f.create != nil {
		return f.create(ctx, parent, name)
	}
	return filepath.Join(parent, name), nil
}
func (f *fakeStartup) Browse(ctx context.Context, r coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error) {
	if f.browse != nil {
		return f.browse(ctx, r)
	}
	return coreprotocol.StartupBrowseResult{Path: r.Path, NextOffset: -1, Entries: []coreprotocol.ClientDirectoryEntry{{Name: "project", Path: filepath.Join(r.Path, "project"), IsDir: true}}}, nil
}
func (f *fakeStartup) Catalog(ctx context.Context, root string, hidden bool) (pathbrowse.Catalog, error) {
	if f.catalog != nil {
		return f.catalog(ctx, root, hidden)
	}
	return pathbrowse.Catalog{}, nil
}
func (f *fakeStartup) Inspect(ctx context.Context, root string) (coreprotocol.StartupSnapshot, error) {
	if f.inspect != nil {
		return f.inspect(ctx, root)
	}
	return coreprotocol.StartupSnapshot{Root: root}, nil
}
func (f *fakeStartup) Save(ctx context.Context, edits []setting.Edit) (setting.Onboarding, error) {
	if f.save != nil {
		return f.save(ctx, edits)
	}
	return setting.Onboarding{IntroductionCompleted: true}, nil
}

func fixturePath(path string) string {
	p, err := filepath.Abs(filepath.FromSlash(path))
	if err != nil {
		panic(err)
	}
	return p
}

func fixture(t *testing.T, f *fakeStartup, intro bool) *Model {
	t.Helper()
	m := NewModel(context.Background(), f, coreprotocol.StartupSnapshot{Root: fixturePath("/home/demo"), FolderKind: "home", ShowIntroduction: intro})
	t.Cleanup(m.Close)
	return m
}
func key(code rune) tea.KeyPressMsg  { return tea.KeyPressMsg{Code: code} }
func ctrl(code rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code, Mod: tea.ModCtrl} }
func drive(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	msg := cmd()
	switch v := msg.(type) {
	case tea.BatchMsg:
		for _, child := range v {
			drive(t, m, child)
		}
	case tea.QuitMsg:
		return
	default:
		_, next := m.Update(msg)
		drive(t, m, next)
	}
}
func send(t *testing.T, m *Model, msg tea.Msg) { t.Helper(); _, cmd := m.Update(msg); drive(t, m, cmd) }
func paintText(m *Model) string {
	_ = m.View()
	var b strings.Builder
	for y := 0; y < m.surf.Buffer().Height(); y++ {
		for _, c := range m.surf.Buffer().Row(y) {
			if c.Width > 0 {
				if c.Char == 0 {
					b.WriteRune(' ')
				} else {
					b.WriteRune(c.Char)
				}
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
func click(t *testing.T, m *Model, id ui.ComponentID) {
	t.Helper()
	m.layout()
	r, ok := m.host.ScreenRect(id)
	if !ok {
		t.Fatalf("unmounted %s", id)
	}
	send(t, m, tea.MouseClickMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
	send(t, m, tea.MouseReleaseMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
}

// The welcome screen is the first window a new user sees in the desktop
// window. A terminal otherwise names it after the program, so the screen must
// name itself and carry the same name to the taskbar.
func TestWelcomeWindowNamesItself(t *testing.T) {
	m := fixture(t, &fakeStartup{}, true)
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 36})
	view := m.View()
	if want := elevation.Title("Crude"); view.WindowTitle != want {
		t.Fatalf("window title = %q, want %q", view.WindowTitle, want)
	}
	if view.IconName != view.WindowTitle {
		t.Fatalf("icon name = %q, want %q", view.IconName, view.WindowTitle)
	}
}

func TestNativePaintThemesAndSizes(t *testing.T) {
	for _, preset := range []string{"dark", "light"} {
		for _, size := range [][2]int{{160, 40}, {80, 24}} {
			t.Run(fmt.Sprint(preset, size), func(t *testing.T) {
				m := fixture(t, &fakeStartup{}, true)
				m.initial.Theme.Preset = preset
				m.host.SetTheme(ui.ThemeFromPreset(preset))
				send(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				text := paintText(m)
				for _, label := range []string{"Welcome to Crude", "Edit project files.", "Compare changes with Git.", "Run commands in built-in terminals.", "Use AI agents, skills, and MCP tools.", "Let's go!"} {
					if !strings.Contains(text, label) {
						t.Fatalf("missing %q\n%s", label, text)
					}
				}
				if strings.Contains(text, "Previous workspaces") || strings.Contains(text, "New Session") {
					t.Fatal("IDE or selection content leaked into introduction")
				}
				found := false
				for _, c := range m.surf.Buffer().Cells() {
					if c.Char == '█' && c.FG == m.host.Tokens().Color(ui.ColorAccent) {
						found = true
					}
				}
				if !found {
					t.Fatal("heading lacks native theme accent")
				}
				send(t, m, key(tea.KeyEnter))
				text = paintText(m)
				for _, label := range []string{"New workspace", "Search folders", "Open Workspace", "New Folder"} {
					if !strings.Contains(text, label) {
						t.Fatalf("missing picker %q\n%s", label, text)
					}
				}
				send(t, m, key(tea.KeyEsc))
				text = paintText(m)
				for _, label := range []string{"Previous workspaces", "New workspace", "Quit", fixturePath("/home/demo"), "home folder"} {
					if !strings.Contains(text, label) {
						t.Fatalf("missing selection %q\n%s", label, text)
					}
				}
				if strings.Contains(text, "OPEN WORKSPACE") || strings.Contains(text, "Welcome to Crude") {
					t.Fatal("closed content retained")
				}
			})
		}
	}
}

func TestSelectionEmptyStateAndUnfocusedQuitRemainReadable(t *testing.T) {
	for _, preset := range []string{"dark", "light"} {
		for _, size := range [][2]int{{160, 40}, {80, 24}} {
			t.Run(fmt.Sprint(preset, size), func(t *testing.T) {
				m := fixture(t, &fakeStartup{}, false)
				m.host.SetTheme(ui.ThemeFromPreset(preset))
				send(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				if text := paintText(m); !strings.Contains(text, "No previous workspaces. Open a project folder to begin.") {
					t.Fatalf("empty previous-project list erased its guidance:\n%s", text)
				}
				r, ok := m.host.ScreenRect(quitID)
				if !ok || m.host.Focused() == quitID {
					t.Fatal("Quit is not mounted as an unfocused action")
				}
				letter := m.surf.Buffer().Get(r.X+2, r.Y)
				if letter.Char != 'Q' || cell.ContrastRatio(letter.FG, letter.BG) < 4.5 {
					t.Fatal("Quit exists in text output but cannot be read on its surface")
				}
				click(t, m, quitID)
				if !m.closed {
					t.Fatal("visible Quit did not close startup")
				}
			})
		}
	}
}
func TestIntroductionMouseAndAsyncSaveFailure(t *testing.T) {
	var saved []setting.Edit
	f := &fakeStartup{save: func(_ context.Context, e []setting.Edit) (setting.Onboarding, error) {
		saved = e
		return setting.Onboarding{}, errors.New("read-only settings")
	}}
	m := fixture(t, f, true)
	click(t, m, goID)
	if m.root.mode != picking || !m.picker.IsOpen() {
		t.Fatal("Let's go did not open native folder picker directly")
	}
	if len(saved) != 1 || strings.Join(saved[0].Path, "/") != "onboarding/introduction_completed" || string(saved[0].After) != "true" {
		t.Fatalf("wrong preference edit: %+v", saved)
	}
	if !strings.Contains(paintText(m), "read-only settings") {
		t.Fatal("save failure is not visible")
	}
	send(t, m, ctrl('o'))
	if m.Result() != fixturePath("/home/demo") {
		t.Fatalf("save failure blocked folder selection: %q", m.Result())
	}
}
func TestIntroductionSaveDoesNotBlockUpdate(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	f := &fakeStartup{save: func(ctx context.Context, _ []setting.Edit) (setting.Onboarding, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return setting.Onboarding{}, ctx.Err()
	}}
	m := fixture(t, f, true)
	_, cmd := m.Update(key(tea.KeyEnter))
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatal("save and browse must be independent commands")
	}
	done := make(chan struct{})
	go func() { _ = batch[1](); close(done) }()
	<-started
	if m.root.mode != picking {
		t.Fatal("picker waits on save")
	}
	drive(t, m, batch[0])
	if m.picker.AsyncDirectoryLoading() {
		t.Fatal("browse waits on save")
	}
	close(release)
	<-done
}
func TestSearchEscClearCancelsAndRejectsLateResult(t *testing.T) {
	var catalogRoot string
	f := &fakeStartup{catalog: func(_ context.Context, root string, _ bool) (pathbrowse.Catalog, error) {
		catalogRoot = root
		return pathbrowse.Catalog{Entries: []fastwalk.Entry{{Name: "nested", Relative: "nested", Path: filepath.Join(root, "nested"), IsDir: true}}}, nil
	}}
	m := fixture(t, f, false)
	send(t, m, key(tea.KeyEnter))
	send(t, m, ctrl('l'))
	send(t, m, ctrl('a'))
	send(t, m, tea.PasteMsg{Content: fixturePath("/elsewhere")})
	send(t, m, key(tea.KeyEnter))
	m.picker.FocusFilter()
	_, intentCmd := m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	_, searchCmd := m.Update(intentCmd())
	late := searchCmd()
	if catalogRoot != fixturePath("/elsewhere") {
		t.Fatalf("catalog used %q, not displayed root", catalogRoot)
	}
	send(t, m, key(tea.KeyEsc))
	if m.root.mode != picking {
		t.Fatal("first Esc should clear search")
	}
	send(t, m, late)
	if strings.Contains(strings.Join(m.picker.VisiblePaths(), " "), "nested") {
		t.Fatal("late search resurrected cleared query")
	}
	send(t, m, key(tea.KeyEsc))
	if m.root.mode != selection {
		t.Fatal("second Esc should cancel picker")
	}
}
func TestBrowseFailuresStaleAndReopen(t *testing.T) {
	f := &fakeStartup{browse: func(_ context.Context, r coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error) {
		if r.Path == fixturePath("/bad") {
			return coreprotocol.StartupBrowseResult{}, errors.New("permission denied")
		}
		return coreprotocol.StartupBrowseResult{Path: r.Path, NextOffset: -1, Entries: []coreprotocol.ClientDirectoryEntry{{Name: "project", Path: filepath.Join(r.Path, "project"), IsDir: true}}}, nil
	}}
	m := fixture(t, f, false)
	send(t, m, key(tea.KeyEnter))
	old := strings.Join(m.picker.VisiblePaths(), " ")
	intent := filepicker.IntentToken{Epoch: m.picker.OpenEpoch(), Sequence: m.picker.IntentSequence()}
	drive(t, m, m.browse(fixturePath("/bad"), 0, false, intent))
	if got := strings.Join(m.picker.VisiblePaths(), " "); got != old {
		t.Fatalf("failed read discarded usable rows: %q != %q", got, old)
	}
	if !strings.Contains(paintText(m), "permission denied") {
		t.Fatal("directory failure absent")
	}
	cmd := m.browse(fixturePath("/stale"), 0, false, intent)
	late := cmd()
	send(t, m, key(tea.KeyEsc))
	send(t, m, key(tea.KeyEnter))
	send(t, m, late)
	if m.picker.Current() != fixturePath("/home/demo") {
		t.Fatal("closed/reopened picker accepted stale read")
	}
}
func TestExplicitSelectionOpensTopLevelButNotMissingFolder(t *testing.T) {
	for _, kind := range []string{"root", "home", "personal", "error"} {
		t.Run(kind, func(t *testing.T) {
			f := &fakeStartup{inspect: func(_ context.Context, root string) (coreprotocol.StartupSnapshot, error) {
				v := coreprotocol.StartupSnapshot{Root: root, FolderKind: kind}
				if kind == "error" {
					v.PathError = "folder vanished"
				}
				return v, nil
			}}
			m := fixture(t, f, false)
			send(t, m, key(tea.KeyEnter))
			send(t, m, ctrl('o'))
			if kind == "error" {
				if m.Result() != "" || m.closed || !strings.Contains(paintText(m), "folder vanished") {
					t.Fatal("missing folder lost its error or attached")
				}
			} else if m.Result() != fixturePath("/home/demo") || !m.closed {
				t.Fatalf("explicit %s selection did not open: %q", kind, m.Result())
			}
		})
	}
}
func TestProjectSelectionInspectsExactPath(t *testing.T) {
	var inspected string
	f := &fakeStartup{inspect: func(_ context.Context, root string) (coreprotocol.StartupSnapshot, error) {
		inspected = root
		return coreprotocol.StartupSnapshot{Root: fixturePath("/canonical/project")}, nil
	}}
	m := fixture(t, f, false)
	send(t, m, key(tea.KeyEnter))
	send(t, m, ctrl('o'))
	if inspected != fixturePath("/home/demo") || m.Result() != fixturePath("/canonical/project") || !m.closed {
		t.Fatalf("handoff not inspected: %q %q", inspected, m.Result())
	}
}
func TestPreviousWorkspaceNativeListKeyboard(t *testing.T) {
	f := &fakeStartup{}
	m := NewModel(context.Background(), f, coreprotocol.StartupSnapshot{Root: fixturePath("/home/demo"), FolderKind: "home", Workspaces: []projectstore.Info{{ProjectName: "Previous project", ProjectDir: fixturePath("/previous/project")}}})
	t.Cleanup(m.Close)
	if !strings.Contains(paintText(m), "Previous project") {
		t.Fatal("native recent row absent")
	}
	send(t, m, key(tea.KeyTab))
	send(t, m, key(tea.KeyEnter))
	if m.Result() != fixturePath("/previous/project") {
		t.Fatalf("list failed: %q", m.Result())
	}
}
func TestPagedFolderMoreRetainsRowsAndBounds(t *testing.T) {
	f := &fakeStartup{browse: func(_ context.Context, r coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error) {
		page := coreprotocol.StartupBrowseResult{Path: r.Path, NextOffset: r.Offset + 512, Truncated: true}
		for i := range 512 {
			name := fmt.Sprintf("folder-%04d", r.Offset+i)
			page.Entries = append(page.Entries, coreprotocol.ClientDirectoryEntry{Name: name, Path: filepath.Join(r.Path, name), IsDir: true})
		}
		return page, nil
	}}
	m := fixture(t, f, false)
	send(t, m, key(tea.KeyEnter))
	click(t, m, moreID)
	paths := strings.Join(m.picker.VisiblePaths(), " ")
	if !strings.Contains(paths, "folder-0000") || !strings.Contains(paths, "folder-1023") {
		t.Fatal("More replaced instead of extending folder page")
	}
	for range 7 {
		click(t, m, moreID)
	}
	if len(m.pageEntries) > retainedEntryLimit || m.nextOffset != -1 || !strings.Contains(paintText(m), "display limit") {
		t.Fatalf("paging retention unbounded or silent: %d %d", len(m.pageEntries), m.nextOffset)
	}
}
func TestCloseCancelsAndJoinsStartedReads(t *testing.T) {
	started := make(chan struct{})
	finished := make(chan struct{})
	var once sync.Once
	f := &fakeStartup{browse: func(ctx context.Context, _ coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		defer close(finished)
		return coreprotocol.StartupBrowseResult{}, ctx.Err()
	}}
	m := fixture(t, f, false)
	_, cmd := m.Update(key(tea.KeyEnter))
	done := make(chan struct{})
	go func() { _ = cmd(); close(done) }()
	<-started
	m.Close()
	select {
	case <-finished:
	default:
		t.Fatal("Close returned before read joined")
	}
	<-done
	if cmd() != nil {
		t.Fatal("queued command ran after shutdown")
	}
}
func TestPlainEscapeAloneQuitsIntroduction(t *testing.T) {
	m := fixture(t, &fakeStartup{}, true)
	send(t, m, ctrl('c'))
	if m.closed {
		t.Fatal("Ctrl+C used as quit")
	}
	send(t, m, tea.KeyPressMsg{Code: tea.KeyEsc, Mod: tea.ModCtrl | tea.ModShift})
	if m.closed {
		t.Fatal("Ctrl+Shift+Esc used as quit")
	}
	send(t, m, key(tea.KeyEsc))
	if !m.closed || m.Result() != "" {
		t.Fatal("Esc must quit introduction")
	}
}

// Keep a fixed latency guard on Update itself, not the asynchronous service.
func TestUpdateDoesNotRunServiceIO(t *testing.T) {
	f := &fakeStartup{browse: func(context.Context, coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error) {
		t.Fatal("service I/O ran in Update")
		return coreprotocol.StartupBrowseResult{}, nil
	}}
	m := fixture(t, f, false)
	start := time.Now()
	_, cmd := m.Update(key(tea.KeyEnter))
	if cmd == nil || time.Since(start) > time.Second {
		t.Fatal("opening picker blocked update")
	}
}

func TestNativeFolderTreeActivationAndPathFieldMouse(t *testing.T) {
	var inspected string
	f := &fakeStartup{inspect: func(_ context.Context, path string) (coreprotocol.StartupSnapshot, error) {
		inspected = path
		return coreprotocol.StartupSnapshot{Root: path}, nil
	}}
	m := fixture(t, f, false)
	click(t, m, openID)
	// The actual mounted path TextField owns mouse focus, paste and submit.
	click(t, m, pathID)
	send(t, m, ctrl('a'))
	send(t, m, tea.PasteMsg{Content: fixturePath("/projects")})
	send(t, m, key(tea.KeyEnter))
	if m.picker.Current() != fixturePath("/projects") {
		t.Fatalf("path entry did not navigate: %q", m.picker.Current())
	}
	m.picker.FocusFilter()
	send(t, m, key(tea.KeyDown))
	send(t, m, key(' '))
	if inspected != fixturePath("/projects/project") || m.Result() != inspected {
		t.Fatalf("native tree selection did not inspect exact folder: %q %q", inspected, m.Result())
	}
}

func TestSearchResultsKeyboardRoundTrip(t *testing.T) {
	m := fixture(t, &fakeStartup{catalog: func(_ context.Context, root string, _ bool) (pathbrowse.Catalog, error) {
		return pathbrowse.Catalog{Root: root, Entries: []fastwalk.Entry{
			{Name: "yekaan", Path: filepath.Join(root, "Desktop", "yekaan"), Relative: "Desktop/yekaan", IsDir: true},
			{Name: "yekaan", Path: filepath.Join(root, "Documents", "nested", "yekaan"), Relative: "Documents/nested/yekaan", IsDir: true},
		}}, nil
	}}, false)
	send(t, m, key(tea.KeyEnter))
	send(t, m, tea.KeyPressMsg{Code: 'y', Text: "yekaan"})
	send(t, m, key(tea.KeyTab))
	if m.host.Focused() != filepicker.ListID || m.picker.FocusedPath() != filepath.Join(m.picker.Current(), "Desktop", "yekaan") {
		t.Fatalf("Tab did not enter the first match: %s %s", m.host.Focused(), m.picker.FocusedPath())
	}
	send(t, m, key(tea.KeyUp))
	if m.host.Focused() != filepicker.FilterID || !strings.Contains(paintText(m), "yekaan") {
		t.Fatal("Up did not restore the query")
	}
	send(t, m, key(tea.KeyDown))
	send(t, m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.host.Focused() != filepicker.FilterID {
		t.Fatal("Shift+Tab did not return to the search field")
	}
}

func TestSearchFailureAndSupersededBrowse(t *testing.T) {
	f := &fakeStartup{catalog: func(context.Context, string, bool) (pathbrowse.Catalog, error) {
		return pathbrowse.Catalog{}, errors.New("catalog unavailable")
	}}
	m := fixture(t, f, false)
	send(t, m, key(tea.KeyEnter))
	send(t, m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	text := paintText(m)
	if !strings.Contains(text, "Could not search the folders") || strings.Contains(text, "catalog unavailable") {
		t.Fatalf("the search error did not say what failed:\n%s", text)
	}
	send(t, m, key(tea.KeyEsc))
	intent := filepicker.IntentToken{Epoch: m.picker.OpenEpoch(), Sequence: m.picker.IntentSequence()}
	old := m.browse(fixturePath("/old"), 0, false, intent)()
	drive(t, m, m.browse(fixturePath("/new"), 0, false, intent))
	send(t, m, old)
	if m.picker.Current() != fixturePath("/new") {
		t.Fatal("old browse overtook replacement")
	}
}

func TestSearchClearCancelsRunningCatalog(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	f := &fakeStartup{catalog: func(ctx context.Context, _ string, _ bool) (pathbrowse.Catalog, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return pathbrowse.Catalog{}, ctx.Err()
	}}
	m := fixture(t, f, false)
	send(t, m, key(tea.KeyEnter))
	_, intentCmd := m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	_, cmd := m.Update(intentCmd())
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	<-started
	send(t, m, key(tea.KeyEsc))
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("clear did not cancel pending catalog")
	}
	send(t, m, <-done)
	if strings.Contains(paintText(m), "context canceled") {
		t.Fatal("cancelled query painted error")
	}
}

func TestFastQuitStillJoinsIntroductionSaveAttempt(t *testing.T) {
	var calls int
	f := &fakeStartup{save: func(ctx context.Context, _ []setting.Edit) (setting.Onboarding, error) {
		calls++
		if ctx.Err() != nil {
			t.Fatalf("normal quit cancelled accepted save: %v", ctx.Err())
		}
		return setting.Onboarding{IntroductionCompleted: true}, nil
	}}
	m := fixture(t, f, true)
	// Leave both accepted Tea commands queued, then quit immediately.
	_, cmd := m.Update(key(tea.KeyEnter))
	batch := cmd().(tea.BatchMsg)
	send(t, m, ctrl('q'))
	m.Close()
	_ = batch[1]()
	if calls != 1 {
		t.Fatalf("save attempt count %d", calls)
	}
}

func TestCloseBoundsUncooperativeIntroductionSave(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	f := &fakeStartup{save: func(context.Context, []setting.Edit) (setting.Onboarding, error) {
		close(started)
		<-release
		return setting.Onboarding{}, errors.New("late failure")
	}}
	// A short parent deadline stands in for the 20-second request deadline;
	// the save context inherits it, which is the bound Close must honor.
	parent, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	m := NewModel(parent, f, coreprotocol.StartupSnapshot{Root: fixturePath("/home/demo"), FolderKind: "home", ShowIntroduction: true})
	t.Cleanup(m.Close)
	_, cmd := m.Update(key(tea.KeyEnter))
	batch := cmd().(tea.BatchMsg)
	result := make(chan tea.Msg, 1)
	go func() { result <- batch[1]() }()
	<-started
	done := make(chan struct{})
	go func() { m.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("Close blocked past the save deadline on a save that ignores cancellation")
	}
	if len(m.Issues()) != 1 || m.Issues()[0].Detail != errSaveUnanswered.Error() {
		close(release)
		t.Fatalf("missing uncertain-save issue: %+v", m.Issues())
	}
	close(release)
	send(t, m, <-result)
	if len(m.Issues()) != 1 || strings.Contains(m.Issues()[0].Detail, "late failure") {
		t.Fatalf("late result changed closed startup: %+v", m.Issues())
	}
}

func TestSelectedProjectRetainsLateIntroductionSaveFailure(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	f := &fakeStartup{save: func(context.Context, []setting.Edit) (setting.Onboarding, error) {
		close(started)
		<-release
		return setting.Onboarding{}, errors.New("read-only settings after selection")
	}}
	m := fixture(t, f, true)
	_, cmd := m.Update(key(tea.KeyEnter))
	batch := cmd().(tea.BatchMsg)
	saved := make(chan tea.Msg, 1)
	go func() { saved <- batch[1]() }()
	<-started
	drive(t, m, batch[0])
	send(t, m, ctrl('o'))
	if m.Result() != fixturePath("/home/demo") || !m.closed {
		t.Fatal("pending save blocked project confirmation")
	}
	done := make(chan Selection, 1)
	go func() { done <- m.finish() }()
	select {
	case <-done:
		t.Fatal("handoff returned before the accepted save finished")
	default:
	}
	releaseOnce.Do(func() { close(release) })
	selection := <-done
	if selection.Root != fixturePath("/home/demo") || len(selection.Issues) != 1 {
		t.Fatalf("late issue lost: %+v", selection)
	}
	issue := selection.Issues[0]
	if issue.Title != "Introduction choice was not saved" || issue.Path != "onboarding.introduction_completed" || !strings.Contains(issue.Detail, "after selection") || !strings.Contains(issue.Summary, "appear again") {
		t.Fatalf("incomplete save failure: %+v", issue)
	}
	send(t, m, <-saved)
	m.Close()
	if len(m.Issues()) != 1 {
		t.Fatal("late delivery or repeated Close duplicated failure")
	}
}

func TestEarlyIntroductionSaveIssueIsNotDuplicatedAtClose(t *testing.T) {
	m := fixture(t, &fakeStartup{save: func(context.Context, []setting.Edit) (setting.Onboarding, error) {
		return setting.Onboarding{}, errors.New("read-only settings")
	}}, true)
	send(t, m, key(tea.KeyEnter))
	if !strings.Contains(paintText(m), "read-only settings") {
		t.Fatal("early issue not painted")
	}
	send(t, m, ctrl('o'))
	if selection := m.finish(); len(selection.Issues) != 1 {
		t.Fatalf("early and joined save duplicated: %+v", selection)
	}
}

func TestSavedIntroductionDoesNotTimeOutAtLaterSelection(t *testing.T) {
	m := fixture(t, &fakeStartup{save: func(context.Context, []setting.Edit) (setting.Onboarding, error) {
		return setting.Onboarding{IntroductionCompleted: true}, nil
	}}, true)
	saveParent, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	m.saveParent = saveParent
	_, cmd := m.Update(key(tea.KeyEnter))
	batch := cmd().(tea.BatchMsg)
	drive(t, m, batch[0])
	// The worker got a reply, but the chooser exits before Tea delivers it.
	_ = batch[1]()
	<-saveParent.Done()
	send(t, m, ctrl('o'))
	if got := m.finish(); got.Root != fixturePath("/home/demo") || len(got.Issues) != 0 {
		t.Fatalf("successful save became a timeout at handoff: %+v", got)
	}
}

func TestSnapshotIssuesRemainVisibleAndSurviveSelection(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			issue := statuscenter.OperationIssue{Title: "Configuration needs repair", Path: "/profile/config.json", Detail: "invalid character at line 7", Summary: "Crude could not read the saved application configuration.", Target: statuscenter.RepairConfigFile}
			later := statuscenter.OperationIssue{Title: "Profile state is not available", Detail: "saved workspace state is unreadable"}
			f := &fakeStartup{inspect: func(_ context.Context, root string) (coreprotocol.StartupSnapshot, error) {
				return coreprotocol.StartupSnapshot{Root: root, Issues: []statuscenter.OperationIssue{issue, later}}, nil
			}}
			m := NewModel(context.Background(), f, coreprotocol.StartupSnapshot{Root: fixturePath("/home/demo"), FolderKind: "home", Issues: []statuscenter.OperationIssue{issue}, Workspaces: []projectstore.Info{{ProjectName: "Previous project", ProjectDir: fixturePath("/previous/project")}}})
			t.Cleanup(m.Close)
			send(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			for _, picker := range []bool{false, true} {
				if picker {
					send(t, m, key(tea.KeyEnter))
				}
				text := paintText(m)
				for _, label := range []string{issue.Title, issue.Path, issue.Summary} {
					if !strings.Contains(text, label) {
						t.Fatalf("repair evidence absent, picker=%v: %q\n%s", picker, label, text)
					}
				}
				if !picker && (!strings.Contains(text, "Previous project") || !strings.Contains(text, "New workspace") || !strings.Contains(text, "Quit")) {
					t.Fatalf("issues replaced navigation\n%s", text)
				}
				if !strings.Contains(text, issue.Detail) {
					m.host.Focus(issuesID)
					send(t, m, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
					if !strings.Contains(paintText(m), issue.Detail) {
						t.Fatal("scrolling did not show the technical detail")
					}
					send(t, m, tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl})
					if !picker {
						m.host.Focus(openID)
					}
				}
			}
			send(t, m, ctrl('o'))
			selection := m.finish()
			if len(selection.Issues) != 2 || selection.Issues[0] != issue || selection.Issues[1] != later {
				t.Fatalf("snapshot issues lost or duplicated: %+v", selection)
			}
		})
	}
}

func TestLongStartupIssueScrollKeepsActionsAndPreviousRows(t *testing.T) {
	m := NewModel(context.Background(), &fakeStartup{}, coreprotocol.StartupSnapshot{Root: fixturePath("/home/demo"), FolderKind: "home", Issues: []statuscenter.OperationIssue{{Title: "Configuration needs repair", Path: "/profile/config.json", Detail: strings.Repeat("Long error evidence. ", 100) + "END OF ERROR"}}, Workspaces: []projectstore.Info{{ProjectName: "Previous project", ProjectDir: fixturePath("/previous/project")}}})
	t.Cleanup(m.Close)
	text := paintText(m)
	if strings.Contains(text, "END OF ERROR") || !strings.Contains(text, "Previous project") || !strings.Contains(text, "New workspace") || !strings.Contains(text, "Quit") {
		t.Fatalf("long error escaped its viewport\n%s", text)
	}
	// Focus the mounted native reader through the same keyboard cycle as users.
	for range 3 {
		send(t, m, key(tea.KeyTab))
	}
	if m.host.Focused() != issuesID {
		t.Fatal("repair reader not keyboard reachable")
	}
	send(t, m, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	text = paintText(m)
	if !strings.Contains(text, "END OF ERROR") || !strings.Contains(text, "Previous project") || !strings.Contains(text, "Quit") {
		t.Fatalf("complete error cannot be read without losing navigation\n%s", text)
	}
	// The same reader remains bounded inside the native folder picker.
	send(t, m, key(tea.KeyTab))
	send(t, m, key(tea.KeyEnter))
	// Filter -> New Folder -> tree -> Open Workspace -> Cancel -> issue reader. The
	// action bar must retain both keyboard-accessible decisions.
	for range 5 {
		send(t, m, key(tea.KeyTab))
	}
	if m.host.Focused() != issuesID {
		t.Fatal("picker repair reader not keyboard reachable")
	}
	send(t, m, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	text = paintText(m)
	for _, label := range []string{"END OF ERROR", "project", "Open Workspace", "New Folder"} {
		if !strings.Contains(text, label) {
			t.Fatalf("long issue obscured picker navigation %q\n%s", label, text)
		}
	}
}

func TestPreviousTopLevelOpensInspectedLocation(t *testing.T) {
	var browsed []string
	f := &fakeStartup{inspect: func(_ context.Context, root string) (coreprotocol.StartupSnapshot, error) {
		if root != fixturePath("/saved/Downloads") {
			t.Fatalf("wrong previous path: %q", root)
		}
		return coreprotocol.StartupSnapshot{Root: fixturePath("/relocated/Downloads"), FolderKind: "personal"}, nil
	}, browse: func(_ context.Context, r coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error) {
		browsed = append(browsed, r.Path)
		return coreprotocol.StartupBrowseResult{Path: r.Path, NextOffset: -1}, nil
	}}
	m := NewModel(context.Background(), f, coreprotocol.StartupSnapshot{Root: fixturePath("/launch/home"), FolderKind: "home", Workspaces: []projectstore.Info{{ProjectName: "Downloads", ProjectDir: fixturePath("/saved/Downloads")}}})
	t.Cleanup(m.Close)
	send(t, m, key(tea.KeyTab))
	send(t, m, key(tea.KeyEnter))
	if m.Result() != fixturePath("/relocated/Downloads") || !m.closed || len(browsed) != 0 {
		t.Fatalf("previous folder was not opened: %q, browsed %v", m.Result(), browsed)
	}
}

func TestPreviousPathFailureKeepsOtherRowsUsable(t *testing.T) {
	f := &fakeStartup{inspect: func(_ context.Context, root string) (coreprotocol.StartupSnapshot, error) {
		if root == fixturePath("/missing") {
			return coreprotocol.StartupSnapshot{Root: root, PathError: "folder vanished"}, nil
		}
		return coreprotocol.StartupSnapshot{Root: root}, nil
	}}
	m := NewModel(context.Background(), f, coreprotocol.StartupSnapshot{Root: fixturePath("/launch/home"), FolderKind: "home", Workspaces: []projectstore.Info{{ProjectName: "Missing", ProjectDir: fixturePath("/missing")}, {ProjectName: "Good project", ProjectDir: fixturePath("/good/project")}}})
	t.Cleanup(m.Close)
	send(t, m, key(tea.KeyTab))
	send(t, m, key(tea.KeyEnter))
	if m.root.mode != selection || m.Result() != "" || !strings.Contains(paintText(m), "folder vanished") || !strings.Contains(paintText(m), "Good project") {
		t.Fatal("previous path failure discarded usable rows or selected a folder")
	}
	send(t, m, key(tea.KeyDown))
	send(t, m, key(tea.KeyEnter))
	if m.Result() != fixturePath("/good/project") {
		t.Fatalf("other previous row no longer usable: %q", m.Result())
	}
}

func TestStartupFolderMenu(t *testing.T) {
	var inspected string
	m := fixture(t, &fakeStartup{inspect: func(_ context.Context, path string) (coreprotocol.StartupSnapshot, error) {
		inspected = path
		return coreprotocol.StartupSnapshot{Root: path}, nil
	}}, false)
	click(t, m, openID)
	m.View()
	r, _ := m.host.ScreenRect(filepicker.ListID)
	right := tea.MouseClickMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseRight}
	send(t, m, right)
	if m.menu == nil || inspected != "" {
		t.Fatal("right click did not open folder menu")
	}
	m.View()
	send(t, m, key(tea.KeyEsc))
	if m.menu != nil || m.root.mode != picking {
		t.Fatal("Esc dismissed picker")
	}
	send(t, m, right)
	send(t, m, key(tea.KeyEnter))
	if inspected != filepath.Join(fixturePath("/home/demo"), "project") {
		t.Fatalf("opened %q", inspected)
	}
}

// A phone-shaped screen starts the chooser at the top and gives the rest of
// its height to the previous workspaces, not blank rows above and below.
func TestPhoneChooserFillsTheHeight(t *testing.T) {
	var workspaces []projectstore.Info
	for i := range 30 {
		workspaces = append(workspaces, projectstore.Info{ProjectName: fmt.Sprintf("Project %02d", i), ProjectDir: fixturePath(fmt.Sprintf("/projects/%02d", i))})
	}
	m := NewModel(context.Background(), &fakeStartup{}, coreprotocol.StartupSnapshot{Root: fixturePath("/home/demo"), FolderKind: "home", Workspaces: workspaces})
	t.Cleanup(m.Close)
	send(t, m, tea.WindowSizeMsg{Width: 46, Height: 50})
	text := paintText(m)
	if first, _, _ := strings.Cut(text, "\n"); !strings.Contains(first, "█") {
		t.Fatalf("the phone chooser does not start at the top:\n%s", text)
	}
	list, _ := m.host.ScreenRect(previousID)
	quit, _ := m.host.ScreenRect(quitID)
	if list.H < 30 || quit.Y != 48 {
		t.Fatalf("the phone list has %d rows and Quit is on row %d:\n%s", list.H, quit.Y, text)
	}
	// A desktop keeps the centered welcome.
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 50})
	if list, _ := m.host.ScreenRect(previousID); list.Y < 13 {
		t.Fatalf("the desktop chooser is not centered: list at row %d", list.Y)
	}
}
