package shelltree

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/third_party/fastwalk"
	"crude/tui/cell"
	"crude/tui/filetree"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func paintHost(t *testing.T, host *ui.Host, w, h int) *surface.CellBuffer {
	t.Helper()
	host.Layout()
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	return buf
}

func TestCheckedTreeRowsKeepThemeFillAwayFromCursor(t *testing.T) {
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		model, _ := treeFixture(t)
		screen := New(th, model)
		host := ui.NewHost(th, screen)
		host.Resize(40, 10)
		host.Layout()
		host.Focus(TreeID)
		host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		host.Focus(FilterID)
		host.Handle(tea.MouseMotionMsg{X: 9, Y: 2})
		buf := paintHost(t, host, 40, 10)
		if !strings.HasPrefix(PlainRow(buf, 0, 40), " [+] 2 selected") {
			t.Fatal(PlainRow(buf, 0, 40))
		}
		for _, name := range []string{"pkg", "main.go"} {
			y := findRowContaining(t, buf, name)
			if !strings.HasPrefix(PlainRow(buf, y, 40), " [x]") {
				t.Fatal(PlainRow(buf, y, 40))
			}
			for x := 1; x < 39; x++ {
				if got := buf.Get(x, y).BG; !got.Equal(screen.tokens.Color(ui.ColorSelection)) {
					t.Fatalf("%s: selection fill missing at column %d: %v", name, x, got)
				}
			}
		}
		host.Focus(TreeID)
		host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
		buf = paintHost(t, host, 40, 10)
		if strings.Contains(PlainRow(buf, 0, 40), "selected") || strings.Contains(PlainRow(buf, 1, 40), "[x]") {
			t.Fatal("Esc left the tree in selection mode")
		}
	}
}

func TestAsyncSearchFilterArrowKeysNavigateProjection(t *testing.T) {
	model, paths := treeFixture(t)
	screen := New(theme.DefaultDark(), model)
	screen.SetPathSearchHandler(func(string) tea.Cmd { return nil })
	matches := []filetree.PathMatch{
		{Entry: fastwalk.Entry{Path: paths.main, Relative: filepath.ToSlash("main.go"), Name: "main.go"}},
		{Entry: fastwalk.Entry{Path: paths.util, Relative: filepath.ToSlash("pkg/util.go"), Name: "util.go"}},
	}
	if !screen.ApplyPathSearch("go", matches) || screen.searchModel == nil {
		t.Fatal("async search projection was not installed")
	}
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(40, 10)
	host.Layout()
	host.Focus(FilterID)
	buf := paintHost(t, host, 40, 10)
	if findRowContaining(t, buf, "main.go") != 1 || findRowContaining(t, buf, "pkg") != 2 || findRowContaining(t, buf, "util.go") != 3 ||
		strings.Index(PlainRow(buf, 3, 40), "└") <= strings.Index(PlainRow(buf, 2, 40), "└") {
		t.Fatalf("expected a shallow hit, then an expanded folder and its indented child:\n%s\n%s\n%s",
			PlainRow(buf, 1, 40), PlainRow(buf, 2, 40), PlainRow(buf, 3, 40))
	}
	for _, step := range []struct {
		key   rune
		focus ui.ComponentID
		path  string
	}{
		{tea.KeyDown, TreeID, paths.main},
		{tea.KeyDown, TreeID, paths.pkg},
		{tea.KeyDown, TreeID, paths.util},
		{tea.KeyUp, TreeID, paths.pkg},
		{tea.KeyUp, TreeID, paths.main},
		{tea.KeyUp, FilterID, paths.main},
		{tea.KeyUp, TreeID, paths.main},
	} {
		result := host.Handle(tea.KeyPressMsg{Code: step.key})
		buf = paintHost(t, host, 40, 10)
		if got := screen.searchModel.SelectedNode().Path; !result.Handled || got != step.path || host.Focused() != step.focus {
			t.Fatalf("key %d: focus=%q selection=%q, want %q on %q", step.key, host.Focused(), got, step.focus, step.path)
		}
		y := findRowContaining(t, buf, filepath.Base(step.path))
		if selected := buf.Get(4, y).BG.Equal(screen.tokens.TreeCursorBg()); selected != (step.focus == TreeID) {
			t.Fatalf("cursor on %s painted=%v, focus=%q", step.path, selected, step.focus)
		}
	}
}

func TestSearchKeysCannotActivatePreviousQuery(t *testing.T) {
	model, paths := treeFixture(t)
	host := setupTreeHost(t, model)
	screen := host.Root().(*Screen)
	screen.SetPathSearchHandler(func(query string) tea.Cmd {
		screen.BeginPathSearch(query)
		return nil
	})
	host.Focus(FilterID)
	pressKey(host, tea.KeyPressMsg{Code: 'i', Text: "i"})
	screen.ApplyPathSearch("i", []filetree.PathMatch{{Entry: fastwalk.Entry{Path: paths.main}}, {Entry: fastwalk.Entry{Path: paths.util}}})
	host.MarkLayout()
	pressKey(host, tea.KeyPressMsg{Code: 'l', Text: "l"})
	pressKey(host, tea.KeyPressMsg{Code: tea.KeyDown})
	if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); res.Cmd != nil {
		t.Fatal("Enter while searching opened a result from the previous query")
	}
	screen.ApplyPathSearch("il", []filetree.PathMatch{{Entry: fastwalk.Entry{Path: paths.util}}})
	host.MarkLayout()
	paintHost(t, host, 40, 10)
	if host.Focused() != TreeID || screen.searchModel.SelectedNode().Path != paths.util {
		t.Fatal("Down while searching should land on the first new result")
	}
	pressKey(host, tea.KeyPressMsg{Code: tea.KeyTab})
	pressKey(host, tea.KeyPressMsg{Code: 'z', Text: "z"})
	pressKey(host, tea.KeyPressMsg{Code: tea.KeyDown})
	screen.ApplyPathSearch("ilz", nil)
	host.MarkLayout()
	pressKey(host, tea.KeyPressMsg{Code: tea.KeyUp})
	if host.Focused() != FilterID || screen.filter.field.Value() != "ilz" {
		t.Fatal("could not return to search after an empty response")
	}
}

func TestSearchKeyboardRoundTripPreservesCaretAndFirstNestedHit(t *testing.T) {
	model, paths := treeFixture(t)
	host := setupTreeHost(t, model)
	screen := host.Root().(*Screen)
	host.Resize(24, 5)
	for _, ch := range "util" {
		pressKey(host, tea.KeyPressMsg{Code: ch, Text: string(ch)})
	}
	pressKey(host, tea.KeyPressMsg{Code: tea.KeyLeft})
	for _, step := range []struct {
		key   tea.KeyPressMsg
		focus ui.ComponentID
		path  string
	}{
		{tea.KeyPressMsg{Code: tea.KeyTab}, TreeID, paths.util},
		{tea.KeyPressMsg{Code: tea.KeyLeft}, TreeID, paths.pkg},
		{tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}, FilterID, paths.pkg},
		{tea.KeyPressMsg{Code: tea.KeyDown}, TreeID, paths.util},
		{tea.KeyPressMsg{Code: tea.KeyUp}, FilterID, paths.util},
		{tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}, TreeID, paths.util},
		{tea.KeyPressMsg{Code: tea.KeyTab}, FilterID, paths.util},
	} {
		pressKey(host, step.key)
		paintHost(t, host, 24, 5)
		if host.Focused() != step.focus || model.SelectedNode().Path != step.path {
			t.Fatalf("%s: focus=%q selection=%q, want %q on %q", step.key.String(), host.Focused(), model.SelectedNode().Path, step.focus, step.path)
		}
		if screen.filter.field.Value() != "util" || screen.filter.field.Edit().Cursor() != 3 {
			t.Fatalf("%s changed the query or moved the caret", step.key.String())
		}
	}
	pressKey(host, tea.KeyPressMsg{Code: 'x', Text: "x"})
	pressKey(host, tea.KeyPressMsg{Code: tea.KeyDown})
	if host.Focused() != FilterID || model.Filter() != "utixl" || model.VisibleNodeCount() != 0 {
		t.Fatal("an empty result set should leave the edited query ready for correction")
	}
}

func TestSearchArrowsKeepDeepHitsVisibleWithStickyPath(t *testing.T) {
	for _, pending := range []bool{false, true} {
		model, paths := treeFixture(t)
		host := setupTreeHost(t, model)
		screen := host.Root().(*Screen)
		host.Resize(24, 5)
		host.Layout()
		host.Focus(FilterID)
		screen.BeginPathSearch("hit")
		if pending {
			pressKey(host, tea.KeyPressMsg{Code: tea.KeyDown})
		}
		var matches []filetree.PathMatch
		for _, name := range []string{"hit1", "hit2", "hit3"} {
			path := filepath.Join(paths.root, "a", "b", "c", "d", "e", name)
			matches = append(matches, filetree.PathMatch{Entry: fastwalk.Entry{Path: path, Name: name}})
		}
		screen.ApplyPathSearch("hit", matches)
		host.MarkLayout()
		if !pending {
			pressKey(host, tea.KeyPressMsg{Code: tea.KeyDown})
		}
		for _, step := range []struct {
			code rune
			name string
		}{
			{0, "hit1"}, {tea.KeyDown, "hit2"}, {tea.KeyUp, "hit1"}, {tea.KeyHome, "a"},
			{tea.KeyDown, "b"}, {tea.KeyDown, "c"}, {tea.KeyDown, "d"}, {tea.KeyDown, "e"},
			{tea.KeyDown, "hit1"}, {tea.KeyHome, "a"},
			{tea.KeyRight, "b"}, {tea.KeyRight, "c"}, {tea.KeyRight, "d"}, {tea.KeyRight, "e"},
			{tea.KeyRight, "hit1"}, {tea.KeyLeft, "e"},
		} {
			if step.code != 0 {
				pressKey(host, tea.KeyPressMsg{Code: step.code})
			}
			buf := paintHost(t, host, 24, 5)
			visible := false
			for y := 1; y < buf.Height(); y++ {
				if node := screen.NodeAtLocalY(y); node != nil && node.Name == step.name && buf.Get(4, y).BG.Equal(screen.tokens.TreeCursorBg()) {
					visible = true
				}
			}
			if !visible {
				t.Fatalf("pending=%v: %s has no visible cursor; offset=%d", pending, step.name, screen.searchModel.ScrollOffset())
			}
		}
	}
}

func findRowContaining(t *testing.T, buf *surface.CellBuffer, needle string) int {
	t.Helper()
	for y := 0; y < buf.Height(); y++ {
		if strings.Contains(PlainRow(buf, y, buf.Width()), needle) {
			return y
		}
	}
	t.Fatalf("no painted row contains %q", needle)
	return -1
}

// TestTypeToFilterOpensFilterRowAtHostLevel proves a bare printable key
// starts the filter: the filter row paints the typed pattern and the tree
// narrows to fuzzy matches.
func TestTypeToFilterOpensFilterRowAtHostLevel(t *testing.T) {
	model, paths := treeFixture(t)
	host := setupTreeHost(t, model)

	pressKey(host, tea.KeyPressMsg{Code: 'u', Text: "u"})
	if !model.FilterActive() {
		t.Fatal("typing must activate the tree filter")
	}
	if model.Filter() != "u" {
		t.Fatalf("filter=%q want u", model.Filter())
	}

	buf := paintHost(t, host, 40, 10)
	if searchRow := PlainRow(buf, 0, 40); !strings.Contains(searchRow, "u") || !strings.Contains(searchRow, "×") {
		t.Fatalf("header search should paint prompt and pattern, got %q", searchRow)
	}
	findRowContaining(t, buf, "util.go")
	for y := 0; y < buf.Height(); y++ {
		if strings.Contains(PlainRow(buf, y, 40), "main.go") {
			t.Fatal("main.go must be filtered out by pattern 'u'")
		}
	}
	_ = paths
}

func TestSearchKeepsMagnifierInsideFieldBeforeFileMarks(t *testing.T) {
	model, paths := treeFixture(t)
	for _, node := range []*filetree.TreeNode{model.Root, model.NodeByPath(paths.main)} {
		node.GitStatus = filetree.GitModified
		node.DiagnosticCount, node.DiagHints = 22, 22
	}
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	screen := New(th, model)
	for _, w := range []int{40, 26} {
		buf := screen.PaintTestBuffer(w, 10)
		field := screen.filter.Bounds()
		end := field.X + field.W
		if buf.Get(end-2, 0).Char != '\uf002' || buf.Get(end-1, 0).Char != ' ' ||
			buf.Get(end-1, 0).BG != buf.Get(field.X, 0).BG {
			t.Errorf("width %d: magnifier needs a blank cell inside %v: %q", w, field, PlainRow(buf, 0, w))
		}
		if row := PlainRow(buf, 0, w); !strings.Contains(row, "22\uf129") || strings.Contains(row, "M 22") {
			t.Errorf("width %d: the header has only the count: %q", w, row)
		}
		if row := PlainRow(buf, findRowContaining(t, buf, "main.go"), w); !strings.Contains(row, "M 22\uf129") {
			t.Errorf("width %d: missing Git and information count: %q", w, row)
		}
	}
}

func TestClickPersistentSearchOwnsTyping(t *testing.T) {
	model, _ := treeFixture(t)
	host := setupTreeHost(t, model)

	result := host.Handle(tea.MouseClickMsg{X: 5, Y: 0, Button: tea.MouseLeft})
	if !result.Handled || host.Focused() != FilterID {
		t.Fatalf("search click result=%#v focus=%q", result, host.Focused())
	}
	pressKey(host, tea.KeyPressMsg{Code: 'u', Text: "u"})
	if model.Filter() != "u" || !model.FilterActive() {
		t.Fatalf("filter=%q active=%v", model.Filter(), model.FilterActive())
	}
	r, _ := host.ScreenRect(FilterID)
	host.Focus(TreeID)
	host.Handle(tea.MouseClickMsg{X: r.X + r.W - 2, Y: r.Y, Button: tea.MouseLeft})
	if model.Filter() != "" || host.Focused() != FilterID {
		t.Fatalf("click clear: query=%q focus=%s", model.Filter(), host.Focused())
	}
}

func TestFilterLeftRightPreservesCaretMovement(t *testing.T) {
	model, _ := treeFixture(t)
	host := setupTreeHost(t, model)
	pressKey(host, tea.KeyPressMsg{Code: 'm', Text: "m"})
	pressKey(host, tea.KeyPressMsg{Code: 'a', Text: "a"})
	pressKey(host, tea.KeyPressMsg{Code: 'i', Text: "i"})
	pressKey(host, tea.KeyPressMsg{Code: 'n', Text: "n"})
	screen := host.Root().(*Screen)
	if got := screen.filter.field.Edit().Cursor(); got != 4 {
		t.Fatalf("initial cursor=%d want 4", got)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if got := screen.filter.field.Edit().Cursor(); got != 3 {
		t.Fatalf("Left cursor=%d want 3", got)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	if got := screen.filter.field.Edit().Cursor(); got != 4 {
		t.Fatalf("Right cursor=%d want 4", got)
	}
}

// TestTreeFilterHighlightsMatchedRunes verifies the fuzzy-matched runes of a
// row are painted with the theme accent foreground (and bold), while
// unmatched runes keep the regular file foreground.
func TestTreeFilterHighlightsMatchedRunes(t *testing.T) {
	model, _ := treeFixture(t)
	th := theme.DefaultDark()
	screen := New(th, model)
	host := ui.NewHost(th, screen)
	host.Resize(40, 10)
	host.Layout()
	host.Focus(TreeID)

	pressKey(host, tea.KeyPressMsg{Code: 'm', Text: "m"})
	pressKey(host, tea.KeyPressMsg{Code: 'n', Text: "n"})
	if model.Filter() != "mn" {
		t.Fatalf("filter=%q want mn", model.Filter())
	}

	buf := paintHost(t, host, 40, 10)
	y := findRowContaining(t, buf, "main.go")
	accent := ui.NewTokenSet(th).Color(ui.ColorAccent)

	nameX := -1
	for x := 0; x < buf.Width(); x++ {
		if buf.Get(x, y).Char == 'm' && buf.Get(x+1, y).Char == 'a' && buf.Get(x+2, y).Char == 'i' {
			nameX = x
			break
		}
	}
	if nameX < 0 {
		t.Fatalf("main.go not found in row %d: %q", y, PlainRow(buf, y, 40))
	}

	mCell := buf.Get(nameX, y)
	if !mCell.FG.Equal(accent) || !mCell.Attr.Has(cell.AttrBold) {
		t.Fatalf("matched 'm' should use accent+bold, got fg=%v attr=%v", mCell.FG, mCell.Attr)
	}
	nCell := buf.Get(nameX+3, y)
	if !nCell.FG.Equal(accent) {
		t.Fatalf("matched 'n' should use accent, got fg=%v", nCell.FG)
	}
	aCell := buf.Get(nameX+1, y)
	if aCell.FG.Equal(accent) {
		t.Fatal("unmatched 'a' must not use the accent foreground")
	}
}

// TestTreeFilterNoMatchesPaintsEmptyState verifies the sidebar shows a
// "No matches" hint instead of a blank pane when the filter excludes
// everything.
func TestTreeFilterNoMatchesPaintsEmptyState(t *testing.T) {
	model, _ := treeFixture(t)
	host := setupTreeHost(t, model)

	for _, r := range []rune{'z', 'q', 'x'} {
		pressKey(host, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if n := len(model.VisibleNodes()); n != 0 {
		t.Fatalf("filter should match nothing, visible=%d", n)
	}

	buf := paintHost(t, host, 40, 10)
	findRowContaining(t, buf, "No matches")

	pressKey(host, tea.KeyPressMsg{Code: tea.KeyEsc})
	buf = paintHost(t, host, 40, 10)
	for y := 0; y < buf.Height(); y++ {
		if strings.Contains(PlainRow(buf, y, 40), "No matches") {
			t.Fatal("empty state must disappear when the filter clears")
		}
	}
	findRowContaining(t, buf, "main.go")
}
