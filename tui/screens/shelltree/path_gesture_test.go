package shelltree

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/third_party/fastwalk"
	"crude/tui/cell"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestTreeReleaseBelongsToOnePath(t *testing.T) {
	for _, stop := range []string{"other row", "blur", "resize", "model", "search", "refresh", "same"} {
		t.Run(stop, func(t *testing.T) {
			model, paths := treeFixture(t)
			h := setupTreeHost(t, model)
			s := h.Root().(*Screen)
			b := paintHost(t, h, 40, 10)
			y := findRowContaining(t, b, "pkg")
			h.Handle(tea.MouseClickMsg{X: 8, Y: y, Button: tea.MouseLeft})
			to := y
			switch stop {
			case "other row":
				to++
			case "blur":
				h.Focus(FilterID)
				h.Focus(TreeID)
			case "resize":
				h.Resize(41, 10)
				h.Layout()
			case "model":
				model = filetree.NewFileTreeModel(paths.root)
				s.SetModel(model)
				h.MarkLayout()
				h.Layout()
			case "search":
				s.BeginPathSearch("pkg")
			case "refresh":
				model.SetFilter("pkg")
				model.SetFilter("")
				h.MarkLayout()
				h.Layout()
			}
			h.Handle(tea.MouseReleaseMsg{X: 8, Y: to, Button: tea.MouseLeft})
			if got := model.NodeByPath(paths.pkg).IsExpanded; got != (stop == "same") {
				t.Errorf("after %s expanded=%v", stop, got)
			}
		})
	}
}

func TestTreeSearchStalePointerCannotAct(t *testing.T) {
	model, paths := treeFixture(t)
	h := setupTreeHost(t, model)
	s := h.Root().(*Screen)
	s.ApplyPathSearch("i", []filetree.PathMatch{{Entry: fastwalk.Entry{Path: paths.main}}, {Entry: fastwalk.Entry{Path: paths.util}}})
	h.MarkLayout()
	b := paintHost(t, h, 40, 10)
	y := findRowContaining(t, b, "util.go")
	first := s.searchModel.SelectedNode().Path
	s.BeginPathSearch("il")
	if !s.SearchPending() {
		t.Fatal("test must have an outstanding search")
	}
	h.Handle(tea.MouseClickMsg{X: 8, Y: y, Button: tea.MouseLeft})
	res := h.Handle(tea.MouseMotionMsg{X: 10, Y: y - 1, Button: tea.MouseLeft})
	if s.Dragging() || res.Action != nil {
		t.Error("started a drag on stale results")
	}
	end := h.Handle(tea.MouseReleaseMsg{X: 10, Y: y - 1, Button: tea.MouseLeft})
	if end.Cmd != nil || end.Action != nil || s.searchModel.SelectedNode().Path != first || s.NodeAtLocalY(y) != nil {
		t.Error("stale path accepted a click, drop or menu target")
	}
}

func TestTreeSearchCountExcludesRepeatedParents(t *testing.T) {
	model, paths := treeFixture(t)
	h := setupTreeHost(t, model)
	s := h.Root().(*Screen)
	var matches []filetree.PathMatch
	for _, name := range []string{"a/hit", "b/hit", "a/sub/hit"} {
		matches = append(matches, filetree.PathMatch{Entry: fastwalk.Entry{Path: filepath.Join(paths.root, name), Relative: name, Name: "hit"}})
	}
	s.ApplyPathSearch("hit", matches)
	h.MarkLayout()
	b := paintHost(t, h, 40, 10)
	if s.searchModel.VisibleNodeCount() != 7 {
		t.Fatalf("missing ancestor occurrences: %d", s.searchModel.VisibleNodeCount())
	}
	if !strings.HasSuffix(strings.TrimRight(PlainRow(b, 0, 39), " "), "3") {
		t.Errorf("expected three hits: %q", PlainRow(b, 0, 39))
	}
	h.Handle(tea.MouseClickMsg{X: 8, Y: s.BodyTop(), Button: tea.MouseLeft, Mod: tea.ModCtrl})
	h.Handle(tea.MouseReleaseMsg{X: 8, Y: s.BodyTop(), Button: tea.MouseLeft})
	if paths := s.ActionPaths(filepath.Join(paths.root, "a")); len(paths) != 1 || s.marks.Count() != 1 {
		t.Errorf("duplicate ancestor lost or repeated: %v, %d checks", paths, s.marks.Count())
	}
	s.ClearMarks()
	h.Handle(tea.MouseClickMsg{X: 8, Y: s.BodyTop(), Button: tea.MouseLeft})
	h.Handle(tea.MouseReleaseMsg{X: 8, Y: s.BodyTop(), Button: tea.MouseLeft})
	b = paintHost(t, h, 40, 10)
	hits := 0
	for y := s.BodyTop(); y < 10; y++ {
		if strings.Contains(PlainRow(b, y, 39), "hit") {
			hits++
		}
	}
	if hits != 1 {
		t.Errorf("one click on a must fold both occurrences, kept %d hits", hits)
	}
}

func TestTreePathDragAndHiddenAncestors(t *testing.T) {
	root := t.TempDir()
	dir := root
	var chain []string
	for _, name := range []string{"parent", "alpha", "bravo", "charlie", "δelta", "deep"} {
		dir = filepath.Join(dir, name)
		chain = append(chain, dir)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for n := range 16 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("leaf%d.txt", n)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	model := filetree.NewFileTreeModel(root)
	for _, path := range chain {
		model.Expand(path)
	}
	model.SetScrollOffset(len(chain))
	h := setupTreeHost(t, model)
	s := h.Root().(*Screen)
	b := paintHost(t, h, 40, 10)
	y := s.BodyTop() - 1
	line := PlainRow(b, y, 39)
	column := func(label string) int {
		before, _, ok := strings.Cut(line, label)
		if !ok {
			t.Fatalf("no %q in %q", label, line)
		}
		return rendering.VisibleWidth(before)
	}
	x := column("δelta")
	h.Handle(tea.MouseClickMsg{X: 9, Y: y + 1, Button: tea.MouseLeft})
	h.Handle(tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
	res := h.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != ActionDrop || res.Action.Payload.(TreeDrop).TargetDir != chain[4] {
		t.Errorf("drop did not target the painted parent: %+v", res.Action)
	}
	x = column("…")
	res = h.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != ActionHiddenFolders || model.ScrollOffset() != len(chain) {
		t.Fatalf("ellipsis must request a menu, not reveal a guessed folder: %+v", res.Action)
	}
	menu := res.Action.Payload.(*ui.ContextMenuState)
	if menu.Title != "" || menu.Searchable() || len(menu.Sections) != 1 {
		t.Fatalf("unexpected folder menu: %+v", menu)
	}
	items := menu.Sections[0].Items
	if len(items) < 2 || items[0].Label != "parent" || items[1].Label != "alpha" || items[1].SearchText != "parent/alpha" {
		t.Fatalf("unexpected ancestors: %+v", items)
	}
	items[1].Action()
	if model.SelectedNode().Path != chain[1] {
		t.Fatal("wrong hidden folder")
	}

}

func TestTreeDeepNamesKeepEightCellsAndWholeGraphemes(t *testing.T) {
	for _, name := range []string{"ábcdefghi.go", "👩‍💻abcdefgh.go", "گزارش۱۲۳۴۵۶.go"} {
		model, paths := treeFixture(t)
		h := setupTreeHost(t, model)
		s := h.Root().(*Screen)
		path := filepath.Join(paths.root, strings.Repeat("d/", 22), name)
		s.ApplyPathSearch("q", []filetree.PathMatch{{NamePositions: []int{0}, Entry: fastwalk.Entry{Path: path, Name: name}}})
		h.Resize(22, 10)
		h.Layout()
		h.Focus(TreeID)
		h.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
		b := paintHost(t, h, 22, 10)
		r, _ := h.ScreenRect(TreeID)
		found := false
		for y := r.Y; y < r.Y+r.H; y++ {
			if s.NodeAtLocalY(y) == nil || s.NodeAtLocalY(y).Name != name {
				continue
			}
			found = true
			var line strings.Builder
			for x := r.X; x < r.X+r.W; x++ {
				line.WriteString(b.Get(x, y).Content)
			}
			// Compare to the shared label renderer, including bidi and joins.
			whole := false
			for width := 8; width <= r.W; width++ {
				expected := surface.NewCellBuffer(r.W, 1)
				label := rendering.TruncateVisual(name, width, "…")
				n := expected.WriteString(0, 0, label, cell.NoColor, cell.NoColor, 0)
				var painted strings.Builder
				for col := range n {
					painted.WriteString(expected.Get(col, 0).Content)
				}
				if strings.Contains(line.String(), painted.String()) {
					whole = true
					break
				}
			}
			if !whole {
				t.Errorf("deep name %q lost columns: %q", name, line.String())
			}
			if b.Get(0, y).Char != ' ' {
				t.Error("row escaped its margin")
			}
			x := r.X + 4
			h.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			if got := s.searchModel.SelectedNode().Path; got != path {
				t.Errorf("hit %q, want %q", got, path)
			}
		}
		if !found {
			t.Errorf("deep leaf missing: %q", name)
		}
	}
}

func TestTreeEmptyAndZeroMatches(t *testing.T) {
	model := filetree.NewFileTreeModel(t.TempDir())
	h := setupTreeHost(t, model)
	s := h.Root().(*Screen)
	text := func() string {
		b := paintHost(t, h, 40, 10)
		var lines []string
		for i := s.BodyTop(); i < 10; i++ {
			lines = append(lines, PlainRow(b, i, 39))
		}
		return strings.Join(lines, " ")
	}
	if body := text(); !strings.Contains(body, "This folder is empty") || !strings.Contains(body, "Choose + to make a file.") {
		t.Error(body)
	}
	s.ApplyPathSearch("absent", nil)
	h.MarkLayout()
	if body := text(); !strings.Contains(body, "No matches") || s.resultCount() != "" {
		t.Errorf("count=%q body=%s", s.resultCount(), body)
	}
}

func TestTreeMarkedIconPreservesNameColumn(t *testing.T) {
	model, _ := treeFixture(t)
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	s := New(th, model)
	h := ui.NewHost(th, s)
	h.Resize(40, 10)
	h.Layout()
	h.Focus(TreeID)
	before := paintHost(t, h, 40, 10)
	y := findRowContaining(t, before, "main.go")
	column := func(line string) int {
		left, _, ok := strings.Cut(line, "main.go")
		if !ok {
			t.Fatalf("missing file %q", line)
		}
		return rendering.VisibleWidth(left)
	}
	col := column(PlainRow(before, y, 39))
	h.Handle(tea.MouseClickMsg{X: col, Y: y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
	h.Handle(tea.MouseReleaseMsg{X: col, Y: y, Button: tea.MouseLeft})
	after := paintHost(t, h, 40, 10)
	line := PlainRow(after, y, 39)
	if column(line) != col || !strings.Contains(line, ui.ChoiceMark(s.tokens, true, true)) {
		t.Errorf("name moved or check missing: %q -> %q", PlainRow(before, y, 39), line)
	}
}

func TestTreeDropOnlyHighlightsFolderAndResizeCancels(t *testing.T) {
	model, paths := treeFixture(t)
	model.Expand(paths.pkg)
	h := setupTreeHost(t, model)
	s := h.Root().(*Screen)
	b := paintHost(t, h, 40, 10)
	file := findRowContaining(t, b, "main.go")
	dest := findRowContaining(t, b, "pkg")
	child := findRowContaining(t, b, "util.go")
	h.Handle(tea.MouseClickMsg{X: 10, Y: file, Button: tea.MouseLeft})
	b = paintHost(t, h, 40, 10)
	h.Handle(tea.MouseMotionMsg{X: 10, Y: dest, Button: tea.MouseLeft})
	drag := paintHost(t, h, 40, 10)
	r, _ := h.ScreenRect(TreeID)
	if !s.Dragging() || drag.Get(10, dest).BG != s.tokens.Color(ui.ColorHover) || drag.Get(10, child) != b.Get(10, child) || drag.Get(r.X, dest).Char == '▎' {
		t.Fatal("wrong folder hover")
	}
	if drag.Get(r.X, file) != b.Get(r.X, file) || drag.Get(r.X+r.W-1, file) != b.Get(r.X+r.W-1, file) || drag.Get(6, file).FG != s.tokens.Color(ui.ColorMuted) {
		t.Fatal("drag source lost its fill or muted name")
	}
	h.Resize(39, 10)
	h.Layout()
	if s.Dragging() {
		t.Fatal("resize retained drag")
	}
	if end := h.Handle(tea.MouseReleaseMsg{X: 10, Y: dest, Button: tea.MouseLeft}); end.Action != nil || end.Cmd != nil {
		t.Fatal("resize allowed a drop")
	}
}

// A click and a hover should cost the same on the first screen of a large
// result set as on a small one. Include the real mounted input path and paint.
func BenchmarkTreeInteraction(b *testing.B) {
	for _, count := range []int{32, 50000} {
		root := b.TempDir()
		matches := make([]filetree.PathMatch, count)
		for i := range matches {
			name := fmt.Sprintf("file%06d.go", i)
			matches[i].Entry = fastwalk.Entry{Name: name, Path: filepath.Join(root, name)}
		}
		model := filetree.NewSearchModel(root, filetree.ModelOptions{}, matches)
		th := theme.DefaultDark()
		s := New(th, model)
		host := ui.NewHost(th, s)
		host.Resize(40, 34)
		host.Layout()
		buf := surface.NewCellBuffer(40, 34)
		host.Paint(buf)
		if model.VisibleNodeCount() != count {
			b.Fatalf("got %d rows, want %d", model.VisibleNodeCount(), count)
		}
		row := s.tree.Bounds().Y + 3
		b.Run(fmt.Sprintf("hover-%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				host.Handle(tea.MouseMotionMsg{X: 12, Y: row + i%2})
				host.Paint(buf)
			}
		})
		b.Run(fmt.Sprintf("click-%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				host.Handle(tea.MouseClickMsg{X: 12, Y: row + i%2, Button: tea.MouseLeft})
				host.Paint(buf)
				host.Handle(tea.MouseReleaseMsg{X: 12, Y: row + i%2, Button: tea.MouseLeft})
				host.Layout()
				host.Paint(buf)
			}
		})
		b.Run(fmt.Sprintf("menu-%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				paths := s.ActionPaths(matches[0].Entry.Path)
				items := s.SelectionItems(matches[0].Entry.Path)
				if len(paths) != 1 || len(items) == 0 {
					b.Fatal("missing paths or items")
				}
			}
		})
	}
}
