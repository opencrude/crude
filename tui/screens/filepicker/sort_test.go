package filepicker

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/third_party/fastwalk"
	"crude/tui/filetree"
	"crude/tui/surface"
	"crude/tui/ui"
)

func sortedEntries() []Entry {
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	return []Entry{
		{Name: "b.txt", Path: pickerPath("b.txt"), ModTime: day.Add(3 * time.Hour), Size: 10},
		{Name: "src", Path: pickerPath("src"), IsDir: true, ModTime: day},
		{Name: "a.md", Path: pickerPath("a.md"), ModTime: day.Add(time.Hour), Size: 300},
		{Name: "c.go", Path: pickerPath("c.go"), ModTime: day.Add(2 * time.Hour), Size: 20},
	}
}

func visibleNames(screen *Screen) []string {
	var names []string
	for _, path := range screen.VisiblePaths() {
		names = append(names, path[strings.LastIndexAny(path, `\/`)+1:])
	}
	return names
}

// chooseSort activates the menu row with label, as a click on it does.
func chooseSort(t *testing.T, menu *ui.ContextMenuState, label string) {
	t.Helper()
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == label {
				item.Action()
				return
			}
		}
	}
	t.Fatalf("sort menu has no %q row", label)
}

func TestSortMenuOrdersBrowsedFilesAndReportsTheChoice(t *testing.T) {
	screen, host := pickerHost(t, ModeOpenFile)
	screen.SetDirectory(pickerPath(""), sortedEntries())
	if got := visibleNames(screen); !slices.Equal(got, []string{"src", "a.md", "b.txt", "c.go"}) {
		t.Fatalf("default order = %v, want folders first, then names", got)
	}
	result := host.Handle(tea.MouseClickMsg{Button: tea.MouseLeft, X: sortButtonCenter(t, host).X, Y: sortButtonCenter(t, host).Y})
	if msg := commandMessage[SortMenuMsg](t, result); msg.Screen != screen {
		t.Fatalf("sort control asked for %p, want this picker", msg.Screen)
	}
	var reported []filetree.SortOrder
	dispatch := func(cmd tea.Cmd) { reported = append(reported, cmd().(SortChangedMsg).Order) }
	for _, step := range []struct {
		row  string
		want []string
	}{
		{"Date modified", []string{"src", "b.txt", "c.go", "a.md"}},
		{"Oldest first", []string{"src", "a.md", "c.go", "b.txt"}},
		{"Size", []string{"src", "a.md", "c.go", "b.txt"}},
		{"Smallest first", []string{"src", "b.txt", "c.go", "a.md"}},
		{"Type", []string{"src", "c.go", "a.md", "b.txt"}},
		{"Folders first", []string{"src", "c.go", "a.md", "b.txt"}},
		{"Name", []string{"a.md", "b.txt", "c.go", "src"}},
	} {
		chooseSort(t, screen.SortMenu(dispatch), step.row)
		if got := visibleNames(screen); !slices.Equal(got, step.want) {
			t.Fatalf("after %q order = %v, want %v", step.row, got, step.want)
		}
	}
	if len(reported) != 7 || reported[6] != (filetree.SortOrder{Key: filetree.SortName}) {
		t.Fatalf("reported orders = %#v", reported)
	}
	// A later folder and a later opening keep the chosen order.
	screen.SetDirectory(pickerPath(""), sortedEntries())
	if got := visibleNames(screen); !slices.Equal(got, []string{"a.md", "b.txt", "c.go", "src"}) {
		t.Fatalf("next folder order = %v", got)
	}
	screen.Open(pickerPath(""), ModeOpenFile, sortedEntries())
	if got := visibleNames(screen); !slices.Equal(got, []string{"a.md", "b.txt", "c.go", "src"}) {
		t.Fatalf("reopened order = %v", got)
	}
}

func TestSizeSortWithoutFoldersFirst(t *testing.T) {
	screen, _ := pickerHost(t, ModeOpenFile)
	screen.SetDirectory(pickerPath(""), []Entry{
		{Name: "a", Path: pickerPath("a"), Size: 1},
		{Name: "b", Path: pickerPath("b"), IsDir: true},
		{Name: "c", Path: pickerPath("c"), Size: 2},
	})
	chooseSort(t, screen.SortMenu(nil), "Size")
	chooseSort(t, screen.SortMenu(nil), "Folders first")
	if got := visibleNames(screen); !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatalf("largest first = %v; folders must not split files in size order", got)
	}
	chooseSort(t, screen.SortMenu(nil), "Smallest first")
	if got := visibleNames(screen); !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Fatalf("smallest first = %v", got)
	}
}

func TestSortControlNamesTheOrderAndKeepsSearchRanking(t *testing.T) {
	screen, host := pickerHost(t, ModeOpenFile)
	screen.SetSortOrder(filetree.SortOrder{Key: filetree.SortModified, Descending: true, FoldersFirst: true})
	host.MarkLayout()
	host.Layout()
	buf := surface.NewCellBuffer(80, 14)
	host.Paint(buf)
	if text := pickerBufferText(buf); !strings.Contains(text, "Newest first") || !strings.Contains(text, "Search files and folders") {
		t.Fatalf("sort control does not name the order beside an intact search field:\n%s", text)
	}
	// Ranked results keep the shallow match first whatever the order.
	query := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 'b', Text: "b"}))
	matches := []filetree.PathMatch{
		{Entry: fastwalk.Entry{Name: "b.txt", Path: pickerPath("b.txt"), Relative: "b.txt"}},
		{Entry: fastwalk.Entry{Name: "b.go", Path: pickerPath("src/deep/b.go"), Relative: "src/deep/b.go"}},
	}
	model := filetree.NewSearchModel(screen.Current(), filetree.ModelOptions{}, matches)
	if !screen.ApplyPathSearch(query.Query, model, filetree.TreeItems(model), false) {
		t.Fatal("search result not applied")
	}
	if got := screen.VisiblePaths(); len(got) == 0 || got[0] != pickerPath("b.txt") {
		t.Fatalf("ranked results = %v, want the shallow match first", got)
	}
	if model.SortOrder() != filetree.DefaultSortOrder() {
		t.Fatalf("search model was re-sorted: %#v", model.SortOrder())
	}
}

func TestSortControlFitsNarrowWindowsAndJoinsTabOrder(t *testing.T) {
	for _, mode := range []Mode{ModeOpenFile, ModeFolder} {
		screen, host := pickerHost(t, mode)
		for _, width := range []int{100, 44, 30} {
			host.Resize(width, 14)
			host.Layout()
			sort, _ := host.ScreenRect(SortID)
			path, _ := host.ScreenRect(BreadcrumbID)
			search, _ := host.ScreenRect(FilterID)
			switch {
			case width >= 44 && sort.Empty():
				t.Fatalf("mode %d width %d hides the sort control", mode, width)
			case !sort.Empty() && (sort.Y != search.Y || search.X+search.W >= sort.X || sort.Y <= path.Y):
				t.Fatalf("mode %d width %d: sort %v must follow search %v below path %v", mode, width, sort, search, path)
			}
		}
		host.Resize(100, 14)
		host.Layout()
		host.Focus(FilterID)
		host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		if got := host.Focused(); got != SortID {
			t.Fatalf("mode %d: Tab from search focused %q, want the sort control", mode, got)
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		want := ListID
		if mode == ModeFolder {
			want = NewFolderID
		}
		if got := host.Focused(); got != want {
			t.Fatalf("mode %d: Tab from sort focused %q, want %q", mode, got, want)
		}
		_ = screen
	}
}

func TestListMenuOffersSortInEveryFileWindow(t *testing.T) {
	for _, mode := range []Mode{ModeOpenFile, ModeFile, ModeSaveFile, ModeFolder} {
		screen, host := pickerHost(t, mode)
		list, _ := host.ScreenRect(ListID)
		menu := screen.FolderMenu(host, list.X+1, list.Y, func(tea.Cmd) {}, nil)
		if menu == nil {
			t.Fatalf("mode %d has no list menu", mode)
		}
		found := false
		for _, section := range menu.Sections {
			for _, item := range section.Items {
				found = found || item.Label == "Sort by" && item.Submenu != nil && item.Detail == "Name A–Z"
			}
		}
		if !found {
			t.Fatalf("mode %d list menu lacks Sort by: %#v", mode, menu.Sections)
		}
	}
}

// A folder window offers name and date only. An order chosen by size in a
// file window sorts its folders by name, and the file window keeps the size.
func TestFolderWindowSortsByNameWhenTheChosenKeyIsAbsent(t *testing.T) {
	screen, _ := pickerHost(t, ModeFolder)
	bySize := filetree.SortOrder{Key: filetree.SortSize, Descending: true, FoldersFirst: true}
	screen.SetSortOrder(bySize)
	folders := []Entry{{Name: "b", Path: pickerPath("b"), IsDir: true}, {Name: "a", Path: pickerPath("a"), IsDir: true}}
	screen.SetDirectory(pickerPath(""), folders)
	if got := visibleNames(screen); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("folder window order = %v, want names", got)
	}
	menu := screen.SortMenu(nil)
	checked := ""
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Checked && strings.HasPrefix(item.ID, "sort-key:") {
				checked = item.Label
			}
			if item.Label == "Size" || item.Label == "Type" {
				t.Fatalf("folder window offers %q", item.Label)
			}
		}
	}
	if checked != "Name" {
		t.Fatalf("folder window checks %q, want Name", checked)
	}
	screen.Open(pickerPath(""), ModeOpenFile, sortedEntries())
	if got := visibleNames(screen); !slices.Equal(got, []string{"src", "a.md", "c.go", "b.txt"}) {
		t.Fatalf("file window order = %v, want the chosen size order", got)
	}
}

func sortButtonCenter(t *testing.T, host *ui.Host) ui.Rect {
	t.Helper()
	r, ok := host.ScreenRect(SortID)
	if !ok || r.Empty() {
		t.Fatal("sort control is not mounted")
	}
	return ui.Rect{X: r.X + r.W/2, Y: r.Y}
}
