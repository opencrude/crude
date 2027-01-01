package filetree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"slices"
)

func TestVisibleNodesOmitWorkspaceRoot(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "pkg")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	m := NewFileTreeModel(dir)
	if m.Root == nil {
		t.Fatal("root node must still exist for aggregation")
	}
	for _, n := range m.VisibleNodes() {
		if n == m.Root {
			t.Fatal("workspace root must not be a painted row")
		}
	}
	if got := m.WorkspaceLabel(); got != filepath.Base(dir) {
		t.Fatalf("WorkspaceLabel=%q want %q", got, filepath.Base(dir))
	}

	m.SetDiagnostics(filepath.Join(dir, "main.go"), 2, 1, 0)
	if m.Root.DiagnosticCount != 3 || m.Root.DiagErrors != 2 {
		t.Fatalf("root aggregates diagnostics even when hidden: total=%d errors=%d",
			m.Root.DiagnosticCount, m.Root.DiagErrors)
	}

	m.CollapseAll()
	if !m.Root.IsExpanded {
		t.Fatal("collapse-all must leave the workspace root expanded")
	}
	foundMain := false
	for _, n := range m.VisibleNodes() {
		if n.Name == "main.go" {
			foundMain = true
		}
		if n == m.Root {
			t.Fatal("collapsed tree still painted the workspace root")
		}
	}
	if !foundMain {
		t.Fatal("top-level files must remain visible after collapse-all")
	}
}

func TestTopLevelRowsKeepChildConnectors(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := NewFileTreeModel(dir)
	nodes := model.VisibleNodes()
	if len(nodes) < 2 {
		t.Fatal("need a directory and a file under the hidden root")
	}
	tokens := ui.NewTokenSet(theme.DefaultDark())
	painter := NewTreeRowPainter(model, nil, PaintConfig{RootRow: true, ShowIcons: false})

	paint := func(n *TreeNode) string {
		t.Helper()
		buf := surface.NewCellBuffer(30, 1)
		painter(buf, 0, 0, 0, 30, ui.TreeItem{ID: n.Path, Label: n.Name, Depth: n.Depth, Payload: n}, ui.TreeRowState{}, tokens)
		return rowOf(buf, 0)
	}
	if got := paint(nodes[0]); !strings.HasPrefix(got, "├╴▸pkg") {
		t.Fatalf("first top-level row %q should connect to the folder without shifting its name", got)
	}
	if got := paint(nodes[len(nodes)-1]); !strings.HasPrefix(got, "└╴main.go") {
		t.Fatalf("last top-level row %q should connect to the file", got)
	}
}

func TestAncestorGuideFollowsParentUntilTheNextBranch(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a/first", "a/last", "z/first", "z/last"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	model := NewFileTreeModel(root)
	for _, dir := range []string{"a", "z"} {
		model.Expand(filepath.Join(root, dir))
	}
	tokens := ui.NewTokenSet(theme.DefaultDark())
	painter := NewTreeRowPainter(model, nil, PaintConfig{RootRow: true})
	for _, tc := range []struct {
		path string
		want rune
	}{{"a/last", '│'}, {"z/first", ' '}} {
		node := model.NodeByPath(filepath.Join(root, tc.path))
		buf := surface.NewCellBuffer(36, 1)
		painter(buf, 0, 0, 0, 36, ui.TreeItem{Payload: node}, ui.TreeRowState{}, tokens)
		if got := buf.Get(0, 0).Char; got != tc.want {
			t.Errorf("%s: parent guide is %q, want %q; row %q", tc.path, got, tc.want, rowOf(buf, 0))
		}
	}
}

func TestTreeGuidesFollowVisibleSiblings(t *testing.T) {
	root := t.TempDir()
	library := filepath.Join(root, "library")
	if err := os.Mkdir(library, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(library, "draft.txt"), filepath.Join(root, ".private")} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	model := NewFileTreeModel(root)
	model.Expand(library)
	painter := NewTreeRowPainter(model, nil, PaintConfig{RootRow: true})
	tokens := ui.NewTokenSet(theme.DefaultDark())
	check := func(stage string, wantRows int, branch, parent rune) {
		t.Helper()
		items := TreeItems(model)
		if len(items) != wantRows || items[0].Label != "library" || items[1].Label != "draft.txt" {
			t.Fatalf("%s: wrong visible rows: %v", stage, items)
		}
		buf := surface.NewCellBuffer(36, 2)
		for i, item := range items[:2] {
			painter(buf, 0, 0, i, 36, item, ui.TreeRowState{}, tokens)
		}
		if buf.Get(0, 0).Char != branch || buf.Get(0, 1).Char != parent {
			t.Errorf("%s: guides disagree with the visible rows:\n%s\n%s", stage, rowOf(buf, 0), rowOf(buf, 1))
		}
	}
	check("all", 3, '├', '│')
	model.SetShowHidden(false)
	check("hidden file excluded", 2, '└', ' ')
	model.SetShowHidden(true)
	model.SetFilter("draft")
	check("filter excludes next file", 2, '└', ' ')
	model.SetFilter("")
	check("filter cleared", 3, '├', '│')
}

func TestDeepTreeReclaimsGuideColumnsWithoutFlatteningAncestors(t *testing.T) {
	root := t.TempDir()
	current := root
	var ancestors []string
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		current = filepath.Join(current, name)
		if err := os.Mkdir(current, 0o755); err != nil {
			t.Fatal(err)
		}
		ancestors = append(ancestors, current)
	}
	leaf := filepath.Join(current, "long_module_name.go")
	if err := os.WriteFile(leaf, []byte("package p"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := NewFileTreeModel(root)
	for _, path := range ancestors {
		model.Expand(path)
	}
	nodes := model.VisibleNodes()
	if len(nodes) != len(ancestors)+1 || nodes[len(nodes)-1].Path != leaf {
		t.Fatalf("folder chain was flattened or leaf is missing: %d rows", len(nodes))
	}
	item := nodes[len(nodes)-1]
	painter := NewTreeRowPainter(model, nil, PaintConfig{RootRow: true, ShowIcons: false})
	tokens := ui.NewTokenSet(theme.DefaultDark())
	for _, tc := range []struct{ width, connectorX int }{{36, item.Depth * 2}, {80, item.Depth * 2}} {
		buf := surface.NewCellBuffer(tc.width, 1)
		painter(buf, 0, 0, 0, tc.width, ui.TreeItem{ID: item.Path, Label: item.Name, Depth: item.Depth, Payload: item}, ui.TreeRowState{}, tokens)
		if got := rowOf(buf, 0); !strings.Contains(got, item.Name) {
			t.Fatalf("width %d spent name columns on guides: %q", tc.width, got)
		}
		if got := buf.Get(tc.connectorX, 0).Char; got != '└' || buf.Get(tc.connectorX+1, 0).Char != '╴' {
			t.Fatalf("width %d lost the leaf's depth-%d branch at %d: %q", tc.width, item.Depth, tc.connectorX, rowOf(buf, 0))
		}
	}
	model.Update(TreeHeightMsg{Height: 2})
	model.SetScrollOffset(len(ancestors) - 1) // g and its file; f is the common offscreen parent.
	context := ViewportContext(model, 2)
	if len(context.Folders) != 6 || context.Folders[5].Path != ancestors[5] || context.BaseDepth != 6 {
		t.Fatalf("closest ancestor and guide base: %+v", context)
	}
	model.Collapse(ancestors[0])
	if len(model.VisibleNodes()) != 1 {
		t.Fatal("compressing guides must not change expand/collapse or visible membership")
	}
}

func TestTreeBreadcrumbDoesNotClaimAncestorOutsideVisibleBranch(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a/b/c/long_module_name.go", "a/b/d/other.go", "z.go"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package p"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := NewFileTreeModel(root)
	for _, dir := range []string{"a", "a/b", "a/b/c", "a/b/d"} {
		m.Expand(filepath.Join(root, dir))
	}
	m.Update(TreeHeightMsg{Height: 3})
	m.SetScrollOffset(2) // c, long_module_name.go, d: all within a/b.
	context := ViewportContext(m, 3)
	if context.BaseDepth != 2 || len(context.Folders) != 2 || context.Folders[0].Path != filepath.Join(root, "a") || context.Folders[1].Path != filepath.Join(root, "a/b") {
		t.Fatalf("breadcrumb and guide base disagree: %+v", context)
	}
	leaf := m.NodeByPath(filepath.Join(root, "a/b/c/long_module_name.go"))
	buf := surface.NewCellBuffer(36, 1)
	NewTreeRowPainter(m, nil, PaintConfig{RootRow: true, IndentBaseDepth: context.BaseDepth, ShowIcons: false})(
		buf, 0, 0, 0, 36, ui.TreeItem{ID: leaf.Path, Label: leaf.Name, Depth: leaf.Depth, Payload: leaf}, ui.TreeRowState{}, ui.NewTokenSet(theme.DefaultDark()))
	if got := rowOf(buf, 0); !strings.Contains(got, leaf.Name) || buf.Get(2, 0).Char != '└' {
		t.Fatalf("breadcrumb context did not reclaim ancestor rails without losing local branch: %q", got)
	}
	m.SetScrollOffset(3) // leaf, d, other: same a/b ancestry despite scroll.
	if next := ViewportContext(m, 3); next.BaseDepth != context.BaseDepth || !slices.Equal(next.Folders, context.Folders) {
		t.Fatalf("row alignment jumped while breadcrumb context stayed the same: before=%+v after=%+v", context, next)
	}
	m.Update(TreeHeightMsg{Height: 4})
	m.SetScrollOffset(3) // file in c, d, file in d, root-level z.go.
	if next := ViewportContext(m, 4); next.BaseDepth != 0 || len(next.Folders) != 3 || next.Folders[0].Path != filepath.Join(root, "a") || next.Folders[2].Path != filepath.Join(root, "a/b/c") {
		t.Fatalf("mixed branch needs the first path and absolute guides: %+v", next)
	}
}

func TestBreadcrumbOmitsWorkspaceRoot(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	deep := filepath.Join(sub, "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	leaf := filepath.Join(deep, "verydeep.go")
	if err := os.WriteFile(leaf, []byte("package verydeep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := NewFileTreeModel(dir)
	subNode := m.NodeByPath(sub)
	if subNode == nil {
		t.Fatal("expected top-level dir to load")
	}
	if err := m.loadDirectory(subNode); err != nil {
		t.Fatal(err)
	}
	deepNode := m.NodeByPath(deep)
	if deepNode == nil {
		t.Fatal("expected nested dir to load")
	}
	if err := m.loadDirectory(deepNode); err != nil {
		t.Fatal(err)
	}
	subNode.IsExpanded = true
	deepNode.IsExpanded = true
	m.rebuildVisibleNodes()

	idx := -1
	for i, n := range m.VisibleNodes() {
		if n.Path == leaf {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("leaf not visible")
	}
	m.Update(TreeHeightMsg{Height: 1})
	m.SetScrollOffset(idx)
	if got := m.ScrollOffset(); got != idx {
		t.Fatalf("scroll offset = %d, want the visible leaf at %d", got, idx)
	}

	got := ViewportContext(m, 1).Folders
	if len(got) != 2 || got[0].Path != sub || got[1].Path != deep || slices.Contains(got, m.Root) {
		t.Fatalf("viewport must supply only folders below the root: %+v", got)
	}
}

func TestRowProjectionFollowsIdentityAndRevision(t *testing.T) {
	root := t.TempDir()
	model := NewPickerFileTreeModel(root, false)
	replace := func(m *Model, name string) {
		t.Helper()
		if !m.SetDirectoryEntries(root, []DirectoryEntry{{Path: filepath.Join(root, name), Name: name}}) {
			t.Fatal("replace directory")
		}
	}
	replace(model, "a.go")
	old := TreeItems(model)
	rows := PreparedRows(model, old)
	model.SetCursorIndex(0)
	if got, changed := rows.Rows(model); changed || &got[0] != &old[0] {
		t.Fatal("cursor invalidated worker rows")
	}
	replace(model, "b.go")
	if got, changed := rows.Rows(model); !changed || got[0].Label != "b.go" || old[0].Label != "a.go" {
		t.Fatal("same-size replacement lost identity")
	}
	other := NewPickerFileTreeModel(root, false)
	replace(other, "c.go")
	replace(other, "d.go")
	if got, changed := rows.Rows(other); !changed || got[0].Label != "d.go" {
		t.Fatal("model replacement reused stale rows")
	}
}
