package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace"
)

func TestFilePickerSearchFindsUnloadedDescendant(t *testing.T) {
	app := newTestApp(t)
	root := t.TempDir()
	nested := filepath.Join(root, "src", "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(nested, "main.go")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	app.FilePicker = filepickerscreen.New(app.Theme)
	app.FilePicker.Open(root, filepickerscreen.ModeFile, []filepickerscreen.Entry{})
	component := ui.NewComponentWidget(theme.DefaultDark(), app.FilePicker, 96, 28)
	app.FilePicker.SetFocusHandler(component.Focus)
	app.FilePicker.FocusFilter()
	host := component.Host()
	host.Resize(96, 28)
	host.Layout()

	result := host.Handle(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if result.Cmd == nil {
		t.Fatal("typing a path query did not schedule search")
	}
	search, ok := result.Cmd().(filepickerscreen.SearchMsg)
	if !ok {
		t.Fatalf("search command returned %T", result.Cmd())
	}
	cmds := app.handleAppMessages(search)
	if len(cmds) != 1 || cmds[0] == nil {
		t.Fatalf("search start commands=%d", len(cmds))
	}
	app.handleAppMessages(cmds[0]())

	paths := app.FilePicker.VisiblePaths()
	seen := slices.Contains(paths, target)
	if !seen {
		t.Fatalf("recursive search paths=%v, missing %q", paths, target)
	}
}

func TestOpenFileSearchNavigatesMatchesFromNearestToDeepest(t *testing.T) {
	app := newTestApp(t)
	root := t.TempDir()
	shallow := filepath.Join(root, "down.md")
	middle := filepath.Join(root, "z", "Down.md")
	deepDir := root
	for range 100 {
		deepDir = filepath.Join(deepDir, "a")
	}
	deep := filepath.Join(deepDir, "Down.md")
	for _, path := range []string{deep, middle, shallow} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app.FilePicker = filepickerscreen.New(app.Theme)
	app.FilePicker.Open(root, filepickerscreen.ModeOpenFile, nil)
	component := ui.NewComponentWidget(app.Theme, app.FilePicker, 80, 24)
	app.FilePicker.SetFocusHandler(component.Focus)
	host := component.Host()
	host.Layout()
	app.FilePicker.FocusFilter()

	query := host.Handle(tea.KeyPressMsg{Code: 'D', Text: "Down"}).Cmd().(filepickerscreen.SearchMsg)
	app.applyPickerPathSearchResult(app.beginPickerPathSearch(query)().(pickerPathSearchResultMsg))
	if got := app.FilePicker.VisiblePaths(); len(got) != 104 || got[0] != shallow || got[1] != filepath.Dir(middle) || got[2] != middle || got[103] != deep {
		t.Fatalf("expected shallow hits before each deeper branch: %d rows, starts with %q", len(got), got[:min(3, len(got))])
	}
	open := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if open.Cmd == nil {
		t.Fatal("Enter in the search field did not open the first result")
	}
	if msg, ok := open.Cmd().(filepickerscreen.SelectMsg); !ok || msg.Path != shallow || msg.Folder {
		t.Fatalf("Enter opened %#v, want the root-level file", msg)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if host.Focused() != filepickerscreen.ListID || app.FilePicker.FocusedPath() != shallow {
		t.Fatal("Down skipped the first result")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if app.FilePicker.FocusedPath() != filepath.Dir(middle) {
		t.Fatal("missing parent context")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if entry, ok := app.FilePicker.Selected(); !ok || entry.Path != middle {
		t.Fatalf("Down moved to %+v, want the next shallowest file", entry)
	}
	app.FilePicker.FocusFilter()
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	edit := host.Handle(tea.KeyPressMsg{Code: 'm', Text: "missing"})
	if edit.Cmd == nil {
		t.Fatal("changing the query did not start a search")
	}
	if got := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); got.Cmd != nil {
		t.Fatal("Enter could still activate the old query before the new request reached Update")
	}
	next := app.beginPickerPathSearch(edit.Cmd().(filepickerscreen.SearchMsg))
	if next == nil {
		t.Fatal("the stale activation invalidated the new search")
	}
	app.applyPickerPathSearchResult(next().(pickerPathSearchResultMsg))
	if got := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); got.Cmd != nil {
		t.Fatal("Enter activated a browse path when the search had no results")
	}
	app.FilePicker.FocusTree()
	for _, key := range []rune{tea.KeyEnter, tea.KeyRight} {
		if got := host.Handle(tea.KeyPressMsg{Code: key}); got.Cmd != nil {
			t.Fatal("an empty results list must not navigate to the hidden root")
		}
	}
}

func TestOpenFileSearchConnectedUsesTheBrowsedFolder(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	project := t.TempDir()
	shell := newRemoteJourneyShell(t, runtime, project)
	app := shell.app
	inside := filepath.Join(project, "down-folder")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ root, catalogRoot string }{{t.TempDir(), ""}, {inside, project}} {
		target := filepath.Join(tt.root, "down.txt")
		if err := os.WriteFile(target, []byte("file in the browsed folder"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tt.root, "unrelated.txt"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		app.FilePicker = filepickerscreen.New(app.Theme)
		app.FilePicker.Open(tt.root, filepickerscreen.ModeOpenFile, nil)
		component := ui.NewComponentWidget(app.Theme, app.FilePicker, 80, 24)
		app.FilePicker.SetFocusHandler(component.Focus)
		host := component.Host()
		host.Layout()
		app.FilePicker.FocusFilter()
		query := host.Handle(tea.KeyPressMsg{Code: 'd', Text: "down"}).Cmd().(filepickerscreen.SearchMsg)
		result := app.beginPickerPathSearch(query)().(pickerPathSearchResultMsg)
		if result.err != nil {
			t.Fatal(result.err)
		}
		wantRoot := tt.catalogRoot
		if wantRoot == "" {
			wantRoot = tt.root
		}
		if result.catalog.Root != wantRoot {
			t.Fatalf("browsing %s used catalog %s, want %s", tt.root, result.catalog.Root, wantRoot)
		}
		app.applyPickerPathSearchResult(result)
		if paths := app.FilePicker.VisiblePaths(); !slices.Equal(paths, []string{target}) {
			t.Fatalf("connected picker returned %v, want only %s", paths, target)
		}
	}
}

func TestFilePickerToggleMessageKeepsPickerOpen(t *testing.T) {
	app := newTestApp(t)
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	app.FilePicker = filepickerscreen.New(app.Theme)
	app.FilePicker.Open(root, filepickerscreen.ModeFile, []filepickerscreen.Entry{{Name: "main.go", Path: path}})
	result := app.FilePicker.HandleAction(ui.EventContext{}, ui.Action{
		ID:      "filepicker.entry.activate",
		Payload: ui.ListItem{Payload: filepickerscreen.Entry{Name: "main.go", Path: path}},
	})
	if result.Cmd == nil {
		t.Fatal("file activation did not emit toggle message")
	}
	toggle, ok := result.Cmd().(filepickerscreen.ToggleMsg)
	if !ok {
		t.Fatalf("file activation command returned %T", result.Cmd())
	}
	app.handleAppMessages(toggle)
	if !app.FilePicker.IsOpen() || len(app.FilePicker.SelectedPaths()) != 1 || app.FilePicker.SelectedPaths()[0] != path {
		t.Fatalf("toggle closed or failed selection: open=%v paths=%v", app.FilePicker.IsOpen(), app.FilePicker.SelectedPaths())
	}
}

func TestFilePickerQueryChangesReuseActivePathWalk(t *testing.T) {
	app := newTestApp(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main.go", "module.go"} {
		if err := os.WriteFile(filepath.Join(root, "src", name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app.FilePicker = filepickerscreen.New(app.Theme)
	app.FilePicker.Open(root, filepickerscreen.ModeFile, []filepickerscreen.Entry{})
	component := ui.NewComponentWidget(theme.DefaultDark(), app.FilePicker, 96, 28)
	app.FilePicker.SetFocusHandler(component.Focus)
	app.FilePicker.FocusFilter()
	host := component.Host()
	host.Resize(96, 28)
	host.Layout()

	firstResult := host.Handle(tea.KeyPressMsg{Code: 'm', Text: "m"})
	firstSearch := firstResult.Cmd().(filepickerscreen.SearchMsg)
	firstCmds := app.handleAppMessages(firstSearch)
	if len(firstCmds) != 1 {
		t.Fatalf("first search commands=%d", len(firstCmds))
	}
	state := asyncIOStateFor(app)
	state.mu.Lock()
	firstGeneration := state.latestPathSearch[app.FilePicker]
	state.mu.Unlock()

	secondResult := host.Handle(tea.KeyPressMsg{Code: 'o', Text: "o"})
	secondSearch := secondResult.Cmd().(filepickerscreen.SearchMsg)
	if cmds := app.handleAppMessages(secondSearch); len(cmds) != 0 {
		t.Fatalf("query change restarted active walk: commands=%d", len(cmds))
	}
	state.mu.Lock()
	secondGeneration := state.latestPathSearch[app.FilePicker]
	running := state.pathSearchRunning[app.FilePicker]
	state.mu.Unlock()
	if firstGeneration != secondGeneration || !running {
		t.Fatalf("active search state changed: first=%d second=%d running=%v", firstGeneration, secondGeneration, running)
	}
}

func TestFilePickerBreadcrumbNavigatesToSelectedParent(t *testing.T) {
	app := newTestApp(t)
	parent := t.TempDir()
	child := filepath.Join(parent, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "parent.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	app.FilePicker = filepickerscreen.New(app.Theme)
	app.FilePicker.Open(child, filepickerscreen.ModeFile, []filepickerscreen.Entry{})
	result := app.FilePicker.HandleAction(ui.EventContext{}, ui.Action{
		ID:      "filepicker.breadcrumb.navigate",
		Payload: parent,
	})
	if result.Cmd == nil {
		t.Fatal("parent breadcrumb did not emit navigation")
	}
	navigate, ok := result.Cmd().(filepickerscreen.NavigateMsg)
	if !ok {
		t.Fatalf("breadcrumb command returned %T", result.Cmd())
	}
	cmds := app.handleAppMessages(navigate)
	if len(cmds) != 1 || cmds[0] == nil {
		t.Fatalf("breadcrumb navigation commands=%d", len(cmds))
	}
	app.handleAppMessages(cmds[0]())
	if got := app.FilePicker.Current(); got != parent {
		t.Fatalf("breadcrumb current=%q want %q", got, parent)
	}
	if paths := app.FilePicker.VisiblePaths(); len(paths) != 2 || paths[1] != filepath.Join(parent, "parent.txt") {
		t.Fatalf("breadcrumb rows=%v", paths)
	}
}

func TestFilePickerDoubleClickFolderAdvancesBreadcrumb(t *testing.T) {
	app := newTestApp(t)
	parent := t.TempDir()
	child := filepath.Join(parent, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	app.FilePicker = filepickerscreen.New(app.Theme)
	app.FilePicker.Open(parent, filepickerscreen.ModeFolder, []filepickerscreen.Entry{{Name: "child", Path: child, IsDir: true}})
	component := ui.NewComponentWidget(theme.DefaultDark(), app.FilePicker, 96, 28)
	app.FilePicker.SetFocusHandler(component.Focus)
	host := component.Host()
	host.Resize(96, 28)
	host.Layout()
	if !host.Focus(filepickerscreen.ListID) {
		t.Fatal("could not focus picker tree")
	}
	row, ok := host.ScreenRect(filepickerscreen.ListID)
	if !ok || row.Empty() {
		t.Fatal("folder tree not mounted")
	}
	click := tea.MouseClickMsg{X: row.X + 2, Y: row.Y, Button: tea.MouseLeft}
	host.Handle(click)
	first := host.Handle(tea.MouseReleaseMsg(click))
	if first.Cmd == nil {
		t.Fatal("first folder click did not start child loading")
	}
	if _, ok := first.Cmd().(filepickerscreen.LoadMsg); !ok {
		t.Fatalf("first folder click command=%T", first.Cmd())
	}
	host.Handle(click)
	second := host.Handle(tea.MouseReleaseMsg(click))
	if second.Cmd == nil {
		t.Fatal("double-click did not emit navigation")
	}
	navigate, ok := second.Cmd().(filepickerscreen.NavigateMsg)
	if !ok {
		t.Fatalf("double-click command=%T", second.Cmd())
	}
	cmds := app.handleAppMessages(navigate)
	if len(cmds) != 1 || cmds[0] == nil {
		t.Fatalf("double-click navigation commands=%d", len(cmds))
	}
	app.handleAppMessages(cmds[0]())
	if got := app.FilePicker.Current(); got != child {
		t.Fatalf("double-click current=%q want %q", got, child)
	}
}

func TestFilePickerLateSearchAfterDeselectionDoesNotRestartOrRestoreHighlight(t *testing.T) {
	app := newTestApp(t)
	app.FilePicker = filepickerscreen.New(app.Theme)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "target"), 0700); err != nil {
		t.Fatal(err)
	}
	app.FilePicker.Open(root, filepickerscreen.ModeFolder, nil)
	component := ui.NewComponentWidget(app.Theme, app.FilePicker, 96, 28)
	app.FilePicker.SetFocusHandler(component.Focus)
	component.Host().Layout()
	app.FilePicker.FocusFilter()
	input := component.Host().Handle(tea.KeyPressMsg{Code: 't', Text: "t"})
	search := input.Cmd().(filepickerscreen.SearchMsg)
	command := app.beginPickerPathSearch(search)
	if command == nil {
		t.Fatal("folder query did not start its request")
	}
	result := command().(pickerPathSearchResultMsg)
	app.FilePicker.ClearSelection()
	if followup := app.applyPickerPathSearchResult(result); followup != nil {
		t.Fatal("obsolete selection intent restarted ranking instead of settling")
	}
	if _, selected := app.FilePicker.Selected(); selected || app.FilePicker.Current() != root {
		t.Fatal("late search changed selection or root")
	}
}

func TestFilePickerConnectedFolderSearchUsesTheBrowsedRoot(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, "project-only"), 0700); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, runtime, project)
	app := shell.app
	app.FilePicker = filepickerscreen.New(app.Theme)
	outside := t.TempDir()
	target := filepath.Join(outside, "outside-target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	app.FilePicker.Open(outside, filepickerscreen.ModeFolder, nil)
	component := ui.NewComponentWidget(app.Theme, app.FilePicker, 96, 28)
	app.FilePicker.SetFocusHandler(component.Focus)
	component.Host().Layout()
	app.FilePicker.FocusFilter()
	input := component.Host().Handle(tea.KeyPressMsg{Code: 'o', Text: "outside-target"})
	search := input.Cmd().(filepickerscreen.SearchMsg)
	command := app.beginPickerPathSearch(search)
	if command == nil {
		t.Fatal("connected folder query did not start")
	}
	result := command().(pickerPathSearchResultMsg)
	if result.err != nil {
		t.Fatal(result.err)
	}
	if followup := app.applyPickerPathSearchResult(result); followup != nil {
		t.Fatal("current folder query unexpectedly restarted")
	}
	paths := app.FilePicker.VisiblePaths()
	if len(paths) != 1 || paths[0] != target {
		t.Fatalf("folder query searched the attached project instead of the browsed root: %v", paths)
	}
}

func TestFolderDepthVisual(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_FOLDER_DEPTH") != "1" {
		t.Skip("dedicated terminal capture")
	}
	root := filepath.Join(t.TempDir(), "Home")
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	for _, name := range []string{"Desktop", "Documents", "Downloads", "Music", "Pictures", "Videos"} {
		if err := os.Mkdir(filepath.Join(home, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"Downloads/Music", "Downloads/Documents", ".abdm/config/download_db/categories", "AppData/Local/DownloadManager", ".rustup/downloads", "Artcraft/downloads"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(w *workspace.Workspace) {
		settings := w.AppDefaults()
		settings.UI.ShowIcons, settings.UI.UseNerdFont = new(true), new(true)
		w.SetAppDefaults(settings)
	})
	sh := newRemoteJourneyShell(t, runtime, root)
	app := sh.app
	if os.Getenv("CRUDE_VISUAL_OPEN_FILES") == "1" {
		for _, name := range []string{"notes.md", "drawing.svg", "photo.png", "example.go", "settings.json"} {
			if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		program := tea.NewProgram(&quitOnF9{App: app}, tea.WithWidthMethod(ansi.GraphemeWidth))
		app.SetProgram(program)
		if _, err := program.Run(); err != nil {
			t.Fatal(err)
		}
		if !app.rootHost.Tokens().NerdFont() || !app.FilePicker.IsOpen() || app.FilePicker.Mode() != filepickerscreen.ModeOpenFile || app.FilePicker.VisibleCount() != 2 {
			t.Fatal("expected Open File with Nerd Font icons and two filtered results")
		}
		return
	}
	app.openFolderPicker()
	remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool { return !app.FilePicker.AsyncDirectoryLoading() })
	program := tea.NewProgram(&quitOnF9{App: app}, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if first := app.FilePicker.VisiblePaths(); len(first) < 4 || first[0] != filepath.Join(root, "Downloads") {
		t.Fatal("nearest match not first")
	}
}
