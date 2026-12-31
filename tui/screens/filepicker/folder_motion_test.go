package filepicker

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/third_party/fastwalk"
	"crude/tui/filetree"
	"crude/tui/surface"
	"crude/tui/ui"
)

func assertNoPickerRow(t *testing.T, screen *Screen, host *ui.Host) {
	t.Helper()
	for i := range 2 {
		screen.sync()
		host.Resize(80+i, 14)
		host.Layout()
		buf := surface.NewCellBuffer(81, 14)
		host.Paint(buf)
		if entry, ok := screen.Selected(); ok || screen.tree.tree.ActiveID() != "" {
			t.Fatalf("paint/layout restored row: selected=%#v ok=%v tree=%q", entry, ok, screen.tree.tree.ActiveID())
		}
		if screen.FocusedPath() != screen.Current() {
			t.Fatalf("unselected confirmation target=%q root=%q", screen.FocusedPath(), screen.Current())
		}
		if got := buf.Get(screen.tree.Bounds().X+3, screen.tree.Bounds().Y).BG; got == screen.tokens.TreeCursorBg() {
			t.Fatal("deselected first row still paints cursor background")
		}
	}
}

func TestFolderPickerRootHasNoImplicitChildSelection(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	assertNoPickerRow(t, screen, host)
	host.Handle(tea.MouseMotionMsg{X: screen.tree.Bounds().X + 3, Y: screen.tree.Bounds().Y})
	assertNoPickerRow(t, screen, host)
	selected := commandMessage[SelectMsg](t, screen.ConfirmSelection())
	if selected.Path != pickerPath("") || !selected.Folder || !selected.ValidFor(screen) {
		t.Fatalf("root confirmation=%#v", selected)
	}
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if screen.FocusedPath() != pickerPath("src") {
		t.Fatal("first Down did not explicitly select first row")
	}
	nav := commandMessage[NavigateMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if nav.Path != pickerPath("src") || !nav.ValidFor(screen) || screen.model.NodeByPath(nav.Path).IsExpanded {
		t.Fatalf("Enter must browse without expanding: %#v", nav)
	}
	if !screen.BeginAsyncDirectoryLoadFor(nav.Path, nav.Intent()) || !screen.CompleteAsyncDirectoryLoadFor(nav.Intent(), nav.Path, []Entry{
		{Name: "nested", Path: pickerPath("src/nested"), IsDir: true},
	}) {
		t.Fatal("root navigation failed")
	}
	assertNoPickerRow(t, screen, host)
	selected = commandMessage[SelectMsg](t, screen.ConfirmSelection())
	if selected.Path != pickerPath("src") {
		t.Fatalf("new root confirmation=%#v", selected)
	}
}

func TestFolderPickerArrowDisclosureAndClickKeepRoot(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	load := commandMessage[LoadMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyRight}))
	if load.Path != pickerPath("src") || screen.Current() != pickerPath("") {
		t.Fatalf("Right navigation=%#v root=%q", load, screen.Current())
	}
	if !screen.BeginAsyncDirectoryExpandFor(load.Path, load.Intent()) || !screen.CompleteAsyncDirectoryLoadFor(load.Intent(), load.Path, []Entry{
		{Name: "nested", Path: pickerPath("src/nested"), IsDir: true},
	}) {
		t.Fatal("Right expansion failed")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	if screen.FocusedPath() != pickerPath("src/nested") {
		t.Fatal("Right on expanded row did not enter tree children")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if screen.FocusedPath() != pickerPath("src") {
		t.Fatal("Left did not move to tree parent")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if screen.VisibleCount() != 1 || screen.model.NodeByPath(pickerPath("src")).IsExpanded {
		t.Fatal("Left did not collapse")
	}
	clickPickerRow(host, tea.MouseClickMsg{X: screen.tree.Bounds().X + 3, Y: screen.tree.Bounds().Y, Button: tea.MouseLeft})
	if screen.VisibleCount() != 2 || screen.Current() != pickerPath("") {
		t.Fatal("single click stopped expanding inline")
	}
}

func TestFolderPickerBackspaceOwnership(t *testing.T) {
	for _, focus := range []ui.ComponentID{FilterID, ListID, ActionsID} {
		t.Run(string(focus), func(t *testing.T) {
			screen, host := pickerHost(t, ModeFolder)
			host.Focus(focus)
			result := host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
			if focus == FilterID {
				if !result.Handled || result.Cmd != nil || screen.Current() != pickerPath("") {
					t.Fatalf("empty search navigated: %#v", result)
				}
				host.Handle(tea.KeyPressMsg{Code: 's', Text: "s"})
				clear := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace}))
				if clear.Query != "" || screen.Current() != pickerPath("") {
					t.Fatalf("nonempty search Backspace navigated: %#v", clear)
				}
				if result = host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace}); result.Cmd != nil {
					t.Fatal("second empty search Backspace navigated")
				}
				return
			}
			nav := commandMessage[NavigateMsg](t, result)
			if nav.Path != filepath.Dir(pickerPath("")) || !nav.ValidFor(screen) {
				t.Fatalf("parent navigation=%#v", nav)
			}
			screen.SetDirectory(filepath.VolumeName(pickerPath(""))+string(filepath.Separator), []Entry{})
			if result = host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace}); result.Cmd != nil {
				t.Fatal("filesystem root Backspace navigated")
			}
		})
	}
}

func TestFolderPickerConfirmationUsesVisibleSelectionAcrossFocus(t *testing.T) {
	for _, via := range []string{"public", "button", "actions-enter", "filter-shortcut", "tree-shortcut", "actions-shortcut"} {
		t.Run(via, func(t *testing.T) {
			screen, host := pickerHost(t, ModeFolder)
			host.Focus(ListID)
			host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
			host.Focus(ActionsID)
			buf := surface.NewCellBuffer(80, 14)
			host.Paint(buf)
			if buf.Get(screen.tree.Bounds().X+3, screen.tree.Bounds().Y).BG != screen.tokens.TreeCursorBg() {
				t.Fatal("selected row disappeared when action controls took focus")
			}
			var result ui.EventResult
			switch via {
			case "public":
				result = screen.ConfirmSelection()
			case "button":
				b, _ := screen.actions.ButtonBounds("filepicker.select")
				result = host.Handle(tea.MouseClickMsg{X: screen.actions.Bounds().X + b.X + 1, Y: screen.actions.Bounds().Y + b.Y, Button: tea.MouseLeft})
			case "actions-enter":
				result = host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			default:
				focus := map[string]ui.ComponentID{"filter-shortcut": FilterID, "tree-shortcut": ListID, "actions-shortcut": ActionsID}[via]
				host.Focus(focus)
				result = host.Handle(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
			}
			selected := commandMessage[SelectMsg](t, result)
			if selected.Path != pickerPath("src") || !selected.Folder || !selected.ValidFor(screen) {
				t.Fatalf("selected confirmation=%#v", selected)
			}
		})
	}
}

func TestFolderPickerClickClearRestoresBrowseImmediately(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	host.Resize(32, 9)
	host.Layout()
	search := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 's', Text: "s"}))
	screen.BeginPathSearch(search.Query)
	applyFolderMatches(screen, search.Query, []filetree.PathMatch{{Entry: fastwalk.Entry{Name: "src", Path: pickerPath("src"), IsDir: true}}})
	host.Focus(ListID)
	host.Layout()
	r, _ := host.ScreenRect(FilterID)
	clear := commandMessage[SearchMsg](t, host.Handle(tea.MouseClickMsg{X: r.X + r.W - 2, Y: r.Y, Button: tea.MouseLeft}))
	if clear.Query != "" || search.ValidFor(screen) || !clear.ValidFor(screen) || host.Focused() != FilterID ||
		screen.searchActive || screen.model != screen.browseModel || screen.FocusedPath() != screen.Current() {
		t.Fatalf("clear: focus=%q searching=%v path=%q", host.Focused(), screen.searchActive, screen.FocusedPath())
	}
}

func TestFolderPickerEscapeLadderAndQueuedSearchClear(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	search := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 's', Text: "s"}))
	screen.BeginPathSearch(search.Query)
	applyFolderMatches(screen, search.Query, []filetree.PathMatch{{Entry: fastwalk.Entry{Name: "src", Path: pickerPath("src"), IsDir: true}}})
	clear := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}))
	if clear.Query != "" || search.ValidFor(screen) || !clear.ValidFor(screen) {
		t.Fatalf("search Escape fences wrong: search=%#v clear=%#v", search, clear)
	}
	// The retained browse projection started deselected. Search clear skips an
	// empty row stage; an explicitly selected browse row needs its own Escape.
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	host.Focus(FilterID)
	host.Handle(tea.KeyPressMsg{Code: 's', Text: "s"})
	clear = commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}))
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}); result.Cmd != nil || !clear.ValidFor(screen) {
		t.Fatalf("row Escape lost queued clear or closed: %#v valid=%v", result, clear.ValidFor(screen))
	}
	screen.ClearPathSearch() // settle the older empty-query message
	assertNoPickerRow(t, screen, host)
	cancel := commandMessage[CancelMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}))
	if !cancel.ValidFor(screen) || clear.ValidFor(screen) {
		t.Fatal("final Escape did not close with exact current intent")
	}

	_, host = pickerHost(t, ModeFolder)
	commandMessage[CancelMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}))
}

func TestFolderPickerRootFailureAndCancelRestoreSelectedProjection(t *testing.T) {
	for _, fail := range []bool{false, true} {
		screen, host := pickerHost(t, ModeFolder)
		search := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 's', Text: "s"}))
		screen.BeginPathSearch(search.Query)
		applyFolderMatches(screen, search.Query, []filetree.PathMatch{{Entry: fastwalk.Entry{Name: "src", Path: pickerPath("src"), IsDir: true}}})
		nav := commandMessage[NavigateMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
		if !screen.BeginAsyncDirectoryLoadFor(nav.Path, nav.Intent()) {
			t.Fatal("navigation not admitted")
		}
		if fail {
			screen.FailAsyncDirectoryLoadFor(nav.Intent(), errors.New("denied"))
		} else {
			screen.CancelAsyncDirectoryLoadFor(nav.Intent())
		}
		if screen.Current() != pickerPath("") || screen.FocusedPath() != pickerPath("src") || screen.filter.field.Value() != "s" || screen.VisibleCount() != 1 || !screen.searchActive {
			t.Fatalf("failed=%v did not restore selected root/query/rows", fail)
		}
	}
}

func TestFolderPickerClearRejectsQueuedAndRunningDirectoryIntents(t *testing.T) {
	for _, expand := range []bool{false, true} {
		for _, started := range []bool{false, true} {
			screen, host := pickerHost(t, ModeFolder)
			host.Focus(ListID)
			host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
			key := tea.KeyEnter
			if expand {
				key = tea.KeyRight
			}
			result := host.Handle(tea.KeyPressMsg{Code: key})
			var intent IntentToken
			if expand {
				intent = commandMessage[LoadMsg](t, result).Intent()
			} else {
				intent = commandMessage[NavigateMsg](t, result).Intent()
			}
			if started {
				if expand {
					screen.BeginAsyncDirectoryExpandFor(pickerPath("src"), intent)
				} else {
					screen.BeginAsyncDirectoryLoadFor(pickerPath("src"), intent)
				}
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
			if screen.IsCurrentIntent(intent.Epoch, intent.Sequence) || screen.CompleteAsyncDirectoryLoadFor(intent, pickerPath("src"), []Entry{{Name: "late", Path: pickerPath("src/late"), IsDir: true}}) {
				t.Fatalf("late directory intent survived Escape: expand=%v started=%v", expand, started)
			}
			if screen.Current() != pickerPath("") {
				t.Fatal("Escape kept pending root")
			}
			assertNoPickerRow(t, screen, host)
			if screen.model.NodeByPath(pickerPath("src")).Loading {
				t.Fatal("canceled expansion left directory loading")
			}
		}
	}
}

func TestFolderPickerHiddenPolicyAndSearchMatchingSurviveNavigation(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	host.Handle(tea.KeyPressMsg{Code: '.', Mod: tea.ModCtrl})
	screen.SetDirectory(pickerPath("src"), []Entry{{Name: ".nested", Path: pickerPath("src/.nested"), IsDir: true}})
	if screen.VisibleCount() != 0 {
		t.Fatal("root replacement lost hidden policy")
	}
	assertNoPickerRow(t, screen, host)
	host.Handle(tea.KeyPressMsg{Code: '.', Mod: tea.ModCtrl})
	if screen.VisibleCount() != 1 {
		t.Fatal("hidden folder did not return when hidden files were enabled")
	}
	search := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 'n', Text: "n"}))
	screen.BeginPathSearch(search.Query)
	applyFolderMatches(screen, search.Query, []filetree.PathMatch{{Entry: fastwalk.Entry{Name: ".nested", Path: pickerPath("src/.nested"), IsDir: true}}})
	if screen.FocusedPath() != pickerPath("src/.nested") {
		t.Fatal("search did not select matching hidden folder")
	}
	nav := commandMessage[NavigateMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if nav.Path != pickerPath("src/.nested") {
		t.Fatalf("search Enter=%#v", nav)
	}
}

func TestFolderPickerNewMovementInvalidatesQueuedNavigationAndExpansion(t *testing.T) {
	for _, expand := range []bool{false, true} {
		screen, host := pickerHost(t, ModeFolder)
		screen.SetDirectory(pickerPath(""), []Entry{
			{Name: "a", Path: pickerPath("a"), IsDir: true},
			{Name: "b", Path: pickerPath("b"), IsDir: true},
		})
		host.Focus(ListID)
		host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		key := tea.KeyEnter
		if expand {
			key = tea.KeyRight
		}
		result := host.Handle(tea.KeyPressMsg{Code: key})
		var intent IntentToken
		if expand {
			intent = commandMessage[LoadMsg](t, result).Intent()
		} else {
			intent = commandMessage[NavigateMsg](t, result).Intent()
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		if screen.IsCurrentIntent(intent.Epoch, intent.Sequence) || screen.FocusedPath() != pickerPath("b") {
			t.Fatal("new selection did not supersede queued directory intent")
		}
		if screen.BeginAsyncDirectoryLoadFor(pickerPath("a"), intent) || screen.BeginAsyncDirectoryExpandFor(pickerPath("a"), intent) {
			t.Fatal("stale directory intent started after new movement")
		}
		if screen.model.NodeByPath(pickerPath("a")).Loading {
			t.Fatal("superseded queued expansion retained Loading")
		}
	}
}

func TestFolderPickerEscapeLadderFromActions(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	host.Focus(FilterID)
	host.Handle(tea.KeyPressMsg{Code: 's', Text: "s"})
	host.Focus(ActionsID)
	clear := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}))
	if clear.Query != "" {
		t.Fatal("action Escape did not clear search")
	}
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}); result.Cmd != nil {
		t.Fatal("action Escape closed before deselection")
	}
	assertNoPickerRow(t, screen, host)
	commandMessage[CancelMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}))
}

func TestPickerWheelBrowsesWithoutChangingTheConfirmationTarget(t *testing.T) {
	s, h := pickerHost(t, ModeFolder)
	var entries []Entry
	for i := range 24 {
		n := string(rune('a' + i))
		entries = append(entries, Entry{Name: n, Path: pickerPath(n), IsDir: true})
	}
	s.SetDirectory(pickerPath(""), entries)
	h.MarkLayout()
	h.Layout()
	tree := s.tree.Bounds()
	h.Handle(tea.MouseWheelMsg{X: tree.X + 2, Y: tree.Y + 1, Button: tea.MouseWheelDown})
	h.Layout()
	if s.model.ScrollOffset() != 3 || s.FocusedPath() != s.Current() {
		t.Fatalf("wheel changed folder or position: target=%q offset=%d", s.FocusedPath(), s.model.ScrollOffset())
	}
	if selected := commandMessage[SelectMsg](t, s.ConfirmSelection()); selected.Path != pickerPath("") {
		t.Fatal("scrolling silently changed Open Workspace")
	}
}

func TestFolderPickerNearMatchIsFirstVisibleAndActionable(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	query := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 'd', Text: "download"}))
	screen.BeginPathSearch(query.Query)
	var entries []fastwalk.Entry
	for _, path := range []string{".abdm/config/download_db", "AppData/Local/DownloadManager", ".rustup/downloads", "Downloads"} {
		entries = append(entries, fastwalk.Entry{Path: pickerPath(path), Relative: path, Name: filepath.Base(path), IsDir: true})
	}
	applyFolderMatches(screen, query.Query, filetree.RankPathEntries(entries, query.Query))
	paths := screen.VisiblePaths()
	if len(paths) != 9 || paths[0] != pickerPath("Downloads") || paths[1] != pickerPath(".rustup") || paths[2] != pickerPath(".rustup/downloads") {
		t.Fatalf("unexpected result rows: %v", paths)
	}
	if screen.FocusedPath() != paths[0] {
		t.Fatalf("selected %q", screen.FocusedPath())
	}
	nav := commandMessage[NavigateMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if nav.Path != paths[0] {
		t.Fatalf("Enter opened %q", nav.Path)
	}
}

func TestPickerSearchKeepsRankedBranchesAndKeyboardFocus(t *testing.T) {
	for _, mode := range []Mode{ModeFolder, ModeOpenFile, ModeFile, ModeSaveFile} {
		s, h := pickerHost(t, mode)
		h.Focus(FilterID)
		query := commandMessage[SearchMsg](t, h.Handle(tea.KeyPressMsg{Code: 'y', Text: "yekaan"}))
		s.BeginPathSearch(query.Query)
		var entries []fastwalk.Entry
		for _, rel := range []string{"Desktop/yekaan/yekaan-ocr-training", "Documents/Obsidian Vault/yekaan", "Desktop/yekaan", "Desktop/yekaan/unrelated"} {
			entries = append(entries, fastwalk.Entry{Path: pickerPath(rel), Relative: rel, Name: filepath.Base(rel), IsDir: true})
		}
		model := filetree.NewSearchModel(s.Current(), filetree.ModelOptions{DirectoriesOnly: mode == ModeFolder}, filetree.RankPathEntries(entries, query.Query))
		s.ApplyPathSearch(query.Query, model, filetree.TreeItems(model), false)
		h.MarkLayout()
		want := []string{"Desktop", "Desktop/yekaan", "Documents", "Documents/Obsidian Vault", "Documents/Obsidian Vault/yekaan", "Desktop", "Desktop/yekaan", "Desktop/yekaan/yekaan-ocr-training"}
		for i := range want {
			want[i] = pickerPath(want[i])
		}
		if !slices.Equal(s.VisiblePaths(), want) || s.FocusedPath() != want[1] || model.MatchCount() != 3 {
			t.Errorf("mode %v: wrong branches or first hit: %v, selected %s", mode, s.VisiblePaths(), s.FocusedPath())
			continue
		}
		buf := surface.NewCellBuffer(80, 24)
		h.Paint(buf)
		if text := pickerBufferText(buf); !strings.Contains(text, "╰╴") || strings.Contains(text, "Documents/Obsidian Vault") {
			t.Errorf("mode %v: missing tree guides or flat suffix:\n%s", mode, text)
		}
		r, _ := h.ScreenRect(ListID)
		clickPickerRow(h, tea.MouseClickMsg{X: r.X + 4, Y: r.Y + 1, Button: tea.MouseLeft})
		if !slices.Equal(s.VisiblePaths(), want) || s.FocusedPath() != want[1] {
			t.Fatalf("mode %v: selecting the first hit collapsed a later branch: %v", mode, s.VisiblePaths())
		}
		h.Focus(FilterID)
		for _, step := range []struct {
			key tea.KeyPressMsg
			id  ui.ComponentID
			row int
		}{
			{tea.KeyPressMsg{Code: tea.KeyDown}, ListID, 1},
			{tea.KeyPressMsg{Code: tea.KeyUp}, FilterID, 1},
			{tea.KeyPressMsg{Code: tea.KeyTab}, ListID, 1},
			{tea.KeyPressMsg{Code: tea.KeyEnd}, ListID, 7},
			{tea.KeyPressMsg{Code: tea.KeyLeft}, ListID, 6},
			{tea.KeyPressMsg{Code: tea.KeyLeft}, ListID, 6},
			{tea.KeyPressMsg{Code: tea.KeyRight}, ListID, 6},
			{tea.KeyPressMsg{Code: tea.KeyRight}, ListID, 7},
			{tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}, FilterID, 7},
			{tea.KeyPressMsg{Code: tea.KeyDown}, ListID, 1},
		} {
			r := h.Handle(step.key)
			h.Paint(buf)
			if r.Cmd != nil || h.Focused() != step.id || model.CursorIndex() != step.row || s.FocusedPath() != want[step.row] || s.filter.field.Value() != query.Query {
				t.Fatalf("mode %v, %s: focus=%q row=%d path=%s", mode, step.key.String(), h.Focused(), model.CursorIndex(), s.FocusedPath())
			}
			if len(s.tree.tree.Items()) != s.VisibleCount() {
				t.Fatalf("mode %v: stale rows after %s", mode, step.key.String())
			}
		}
	}
}

func applyFolderMatches(screen *Screen, query string, matches []filetree.PathMatch) {
	model := filetree.NewSearchModel(screen.Current(), filetree.ModelOptions{DirectoriesOnly: true}, matches)
	model.SetShowHidden(screen.ShowHidden())
	screen.ApplyPathSearch(query, model, filetree.TreeItems(model), false)
}
