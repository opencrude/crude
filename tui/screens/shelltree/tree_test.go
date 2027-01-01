package shelltree_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/screens/shelltree"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/uitest"
)

func TestPaintGoldenCellBufferContract(t *testing.T) {
	// Fixed workspace name so the search hint is deterministic for the golden.
	dir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	th := theme.DefaultDark()
	useNerdFont := false
	th.Tree.Config.UseNerdFont = &useNerdFont
	model := filetree.NewFileTreeModel(dir)
	screen := shelltree.New(th, model)
	screen.ResizeLayout(40, 8)

	host := ui.NewHost(th, screen)
	host.Resize(40, 8)
	host.Layout()
	buf := surface.NewCellBuffer(40, 8)
	host.Paint(buf)

	if nonEmpty := countNonEmptyCells(buf); nonEmpty == 0 {
		t.Fatal("shell tree paint produced no non-empty cells")
	}
	plain := bufferPlain(buf)
	if !strings.Contains(plain, "main.go") {
		t.Fatalf("missing tree entry main.go:\n%s", plain)
	}
	if !strings.Contains(shelltree.PlainRow(buf, 0, 40), "Search files") || !strings.Contains(shelltree.PlainRow(buf, 1, 40), "workspace") {
		t.Fatalf("search must precede the workspace path:\n%s", plain)
	}
	// The workspace folder is the path, not another tree item.
	for y := 2; y < buf.Height(); y++ {
		row := shelltree.PlainRow(buf, y, buf.Width())
		if strings.Contains(row, "workspace") && !strings.Contains(row, "main.go") {
			t.Fatalf("workspace root should not paint as a tree row: %q", row)
		}
	}
	if strings.Contains(plain, "●") || !strings.Contains(plain, "└╴main.go") {
		t.Errorf("file label has redundant decoration:\n%s", plain)
	}
	// Byte-identical regression: catches a shifted indent/divider or wrong
	// git-status glyph that property checks cannot see.
	t.Logf("Explorer preview:\n%s", plain)
	uitest.CheckGolden(t, "shelltree_dark_40x8", buf)
}

// TestScreenDividerConsumesBorderVGlyph verifies the sidebar divider chrome
// paints the theme BorderV glyph: overriding the token changes the divider.
func TestScreenDividerConsumesBorderVGlyph(t *testing.T) {
	dir := t.TempDir()
	model := filetree.NewFileTreeModel(dir)
	th := theme.DefaultDark()
	th.Glyphs.BorderV = "!"
	screen := shelltree.New(th, model)
	buf := screen.PaintTestBuffer(30, 6)
	for y := range 6 {
		if c := buf.Get(29, y).Char; c != '!' {
			t.Fatalf("divider row %d char=%q want '!' (BorderV token)", y, string(c))
		}
	}
}

func TestPhoneFileTreeHasNoSplitHandle(t *testing.T) {
	th := theme.DefaultDark()
	th.Glyphs.BorderV = "!"
	screen := shelltree.New(th, filetree.NewFileTreeModel(t.TempDir()))
	host := ui.NewHost(th, screen)
	host.Resize(44, 20)
	buf := surface.NewCellBuffer(44, 20)
	for _, touch := range []bool{false, true, false} {
		host.SetCoarsePointer(touch)
		host.Paint(buf)
		if (buf.Get(43, 5).Char == '!') == touch {
			t.Fatalf("touch=%v: wrong edge %q", touch, shelltree.PlainRow(buf, 5, 44))
		}
	}
}

// TestScreenDirIconConsumesTreeGlyphs verifies the file-tree directory icons
// flow from the theme's TreeCollapsed/TreeExpanded glyph tokens through the
// IconResolver into the painted rows.
func TestScreenDirIconConsumesTreeGlyphs(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	model := filetree.NewFileTreeModel(dir)
	th := theme.DefaultDark()
	useNerdFont := false
	th.Tree.Config.UseNerdFont = &useNerdFont
	th.Glyphs.TreeCollapsed = "c"
	th.Glyphs.TreeExpanded = "v"
	screen := shelltree.New(th, model)
	buf := screen.PaintTestBuffer(30, 6)
	subdirRow := shelltree.PlainRow(buf, 2, 30)
	if !strings.Contains(subdirRow, "c") {
		t.Fatalf("collapsed top-level dir row %q missing TreeCollapsed glyph 'c'", subdirRow)
	}
	model.Expand(filepath.Join(dir, "sub"))
	buf = screen.PaintTestBuffer(30, 6)
	expandedRow := shelltree.PlainRow(buf, 2, 30)
	if !strings.Contains(expandedRow, "v") {
		t.Fatalf("expanded top-level dir row %q missing TreeExpanded glyph 'v'", expandedRow)
	}
}

func countNonEmptyCells(buf *surface.CellBuffer) int {
	n := 0
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Char != 0 && c.Width != 0 {
				n++
			}
		}
	}
	return n
}

func bufferPlain(buf *surface.CellBuffer) string {
	var rows []string
	for y := 0; y < buf.Height(); y++ {
		rows = append(rows, shelltree.PlainRow(buf, y, buf.Width()))
	}
	return strings.Join(rows, "\n")
}

func TestScreenPaintsFileTreeNative(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := filetree.NewFileTreeModel(dir)
	screen := shelltree.New(theme.DefaultDark(), model)
	screen.ResizeLayout(32, 6)
	buf := screen.PaintTestBuffer(32, 6)
	row := shelltree.PlainRow(buf, 1, 28)
	if row == "" {
		t.Fatal("expected painted tree row")
	}
}

func TestScreenAlignsGitAndDiagnosticsAsTrailingBlock(t *testing.T) {
	dir := t.TempDir()
	paths := map[string]string{
		"both.go": filepath.Join(dir, "both.go"),
		"diag.go": filepath.Join(dir, "diag.go"),
		"git.go":  filepath.Join(dir, "git.go"),
	}
	for _, path := range paths {
		if err := os.WriteFile(path, []byte("package test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	model := filetree.NewFileTreeModel(dir)
	model.NodeByPath(paths["git.go"]).GitStatus = filetree.GitModified
	model.NodeByPath(paths["both.go"]).GitStatus = filetree.GitModified
	model.SetDiagnostics(paths["diag.go"], 2, 0, 0)
	model.SetDiagnostics(paths["both.go"], 3, 2, 0)

	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	screen := shelltree.New(th, model)
	const width = 42
	buf := screen.PaintTestBuffer(width, 8)
	rows := map[string]string{}
	for y := range 8 {
		row := shelltree.PlainRow(buf, y, width-1)
		for name := range paths {
			if strings.Contains(row, name) {
				if strings.HasSuffix(row, "…") {
					t.Errorf("idle menu crowds status: %q", row)
				}
				rows[name] = strings.TrimSpace(row)
			}
		}
	}

	if !strings.HasSuffix(rows["git.go"], "M") {
		t.Fatalf("git-only row has misplaced indicator: %q", rows["git.go"])
	}
	if !strings.HasSuffix(rows["diag.go"], "2E") {
		t.Fatalf("diagnostic-only row has misplaced indicator: %q", rows["diag.go"])
	}
	if !strings.HasSuffix(rows["both.go"], "M 3E 2W") {
		t.Fatalf("combined row has wrong indicator order: %q", rows["both.go"])
	}
	wantRightEdge := rendering.VisibleWidth(rows["git.go"])
	for _, name := range []string{"diag.go", "both.go"} {
		if got := rendering.VisibleWidth(rows[name]); got != wantRightEdge {
			t.Fatalf("%s trailing edge=%d want %d: %q", name, got, wantRightEdge, rows[name])
		}
	}
}

func TestSearchLeavesDiagnosticsOnTheFileRow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := filetree.NewFileTreeModel(dir)
	if r := model.IconResolver(); r != nil {
		r.UseNerdFont = false
	}
	model.Root.AggregateStatus = filetree.GitModified
	model.SetDiagnostics(path, 2, 1, 0)

	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	buf := shelltree.New(th, model).PaintTestBuffer(40, 8)
	header := shelltree.PlainRow(buf, 0, 39)
	if !strings.Contains(header, "Search") || strings.Contains(header, "2E") || strings.Contains(header, "1W") {
		t.Fatalf("search must not contain diagnostic counts: %q", header)
	}
	row := shelltree.PlainRow(buf, 2, 39)
	if model.Root.DiagErrors != 2 || model.Root.DiagWarnings != 1 || !strings.Contains(row, "main.go") || !strings.Contains(row, "2E") || !strings.Contains(row, "1W") {
		t.Fatalf("file diagnostics missing: %q", row)
	}
}

// TestSetTheme_PreservesPaintedTreeAcrossPresets guards the blank-sidebar
// regression: SetTheme used to rebuildTree() without Host.MarkLayout, leaving
// zero-bound children after color-only theme switches.
func TestSetTheme_PreservesPaintedTreeAcrossPresets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := filetree.NewFileTreeModel(dir)
	th := theme.DefaultDark()
	screen := shelltree.New(th, model)
	host := ui.NewHost(th, screen)
	host.Resize(40, 10)
	host.Layout()

	paint := func() *surface.CellBuffer {
		buf := surface.NewCellBuffer(40, 10)
		host.Paint(buf)
		return buf
	}

	darkBuf := paint()
	darkPlain := bufferPlain(darkBuf)
	if !strings.Contains(darkPlain, "main.go") {
		t.Fatalf("dark tree missing main.go:\n%s", darkPlain)
	}
	darkChars := countNonEmptyCells(darkBuf)
	if darkChars < 10 {
		t.Fatalf("dark tree too sparse: %d cells", darkChars)
	}

	for _, preset := range []string{"light", "high-contrast", "warm", "midnight", "dark"} {
		next := theme.FromPreset(preset)
		host.SetTheme(next)
		screen.SetTheme(next)
		// Color-only switches must NOT require a size change to keep painting.
		buf := paint()
		plain := bufferPlain(buf)
		if !strings.Contains(plain, "main.go") {
			t.Fatalf("preset %q blanked tree (no main.go):\n%s", preset, plain)
		}
		if n := countNonEmptyCells(buf); n < 10 {
			t.Fatalf("preset %q tree too sparse: %d cells", preset, n)
		}
	}
}
