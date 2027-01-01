package filetree

import (
	"fmt"
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestTreeRowIndicatorCombinations(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	tokens := ui.NewTokenSet(th)
	markers := []struct {
		name   string
		text   string
		fg     cell.Color
		enable func(*TreeNode)
	}{
		{"selected", "*", tokens.Color(ui.ColorAccent2), func(n *TreeNode) { n.Selected = true }},
		{"loading", "…", tokens.Color(ui.ColorMuted), func(n *TreeNode) { n.Loading = true }},
		{"git", "M", tokens.TreeGitModified(), func(n *TreeNode) { n.GitStatus = GitModified }},
		{"errors", "12E", tokens.TreeDiagError(), func(n *TreeNode) { n.DiagErrors = 12 }},
		{"warnings", "3W", tokens.TreeDiagWarning(), func(n *TreeNode) { n.DiagWarnings = 3 }},
	}
	// Each new marker adds one table entry; all subsets are exercised, including
	// both the four-marker warning overflow and the five-marker error overflow.
	for mask := 0; mask < 1<<len(markers); mask++ {
		node := &TreeNode{Name: "module.py"}
		var names, texts []string
		var colors []cell.Color
		for i, marker := range markers {
			if mask&(1<<i) != 0 {
				marker.enable(node)
				names = append(names, marker.name)
				texts = append(texts, marker.text)
				colors = append(colors, marker.fg)
			}
		}
		node.DiagnosticCount = node.DiagErrors + node.DiagWarnings
		t.Run(fmt.Sprintf("%02d_%s", mask, strings.Join(names, "_")), func(t *testing.T) {
			tree := indicatorTree(node, tokens, PaintConfig{ShowGitStatus: true, ShowDiagnostics: true})
			buf := paintIndicatorTree(t, tree, 80)
			assertIndicatorRow(t, buf, 80, "module.py", strings.Join(texts, " "))
			x := 2 + 80 - rendering.VisibleWidth(strings.Join(texts, " ")) - 1
			for i, text := range texts {
				if got := buf.Get(x, 1).FG; got != colors[i] {
					t.Errorf("marker %q color = %v, want %v", text, got, colors[i])
				}
				x += rendering.VisibleWidth(text) + 1
			}
		})
	}
}

func indicatorTokens(nerd bool) *ui.TokenSet {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = &nerd
	return ui.NewTokenSet(th)
}

func TestTreeRowIndicatorFontSwitch(t *testing.T) {
	tree := indicatorTree(allIndicatorNode("x"), indicatorTokens(false), PaintConfig{ShowGitStatus: true, ShowDiagnostics: true})
	for _, tc := range []struct {
		nerd bool
		want string
	}{{false, "* … M 12E 3W"}, {true, "\ueab2 … M \uf00d 12 \uf071 3"}, {false, "* … M 12E 3W"}} {
		tree.SetTokens(indicatorTokens(tc.nerd))
		assertIndicatorRow(t, paintIndicatorTree(t, tree, 80), 80, "x", tc.want)
	}
}

func TestTreeRowIndicatorVisibility(t *testing.T) {
	for _, tc := range []struct {
		name        string
		git, diags  bool
		wantMarkers string
	}{
		{"both", true, true, "* … M 12E 3W"},
		{"git_only", true, false, "* … M"},
		{"diagnostics_only", false, true, "* … 12E 3W"},
		{"neither", false, false, "* …"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := allIndicatorNode("模块.py")
			tree := indicatorTree(node, indicatorTokens(false), PaintConfig{
				ShowGitStatus: tc.git, ShowDiagnostics: tc.diags,
			})
			assertIndicatorRow(t, paintIndicatorTree(t, tree, 80), 80, node.Name, tc.wantMarkers)
		})
	}
}

func TestTreeRowIndicatorsSurviveResize(t *testing.T) {
	tree := indicatorTree(allIndicatorNode("x"), indicatorTokens(false), PaintConfig{
		ShowGitStatus: true, ShowDiagnostics: true,
	})
	for _, tc := range []struct {
		width       int
		wantMarkers string
	}{
		{80, "* … M 12E 3W"},
		{18, "* … M 12E 3W"}, // Three guide cells, name, gap, 12 marker cells, trailing blank.
		{17, ""},             // Keep the whole name; do not paint a partial marker group.
		{18, "* … M 12E 3W"},
		{80, "* … M 12E 3W"},
	} {
		assertIndicatorRow(t, paintIndicatorTree(t, tree, tc.width), tc.width, "x", tc.wantMarkers)
	}
}

func allIndicatorNode(name string) *TreeNode {
	return &TreeNode{
		Name: name, Selected: true, Loading: true, GitStatus: GitModified,
		DiagnosticCount: 15, DiagErrors: 12, DiagWarnings: 3,
	}
}

func indicatorTree(node *TreeNode, tokens *ui.TokenSet, cfg PaintConfig) *ui.Tree {
	cfg.RootRow = true
	cfg.Inset = 1
	tree := ui.NewTree("file-tree", tokens)
	tree.SetItems([]ui.TreeItem{{ID: node.Name, Payload: node}})
	tree.SetRowPainter(NewTreeRowPainter(nil, nil, cfg))
	return tree
}

func paintIndicatorTree(t *testing.T, tree *ui.Tree, width int) *surface.CellBuffer {
	t.Helper()
	buf := surface.NewCellBuffer(width+4, 3)
	sentinel := cell.NewCell('#', cell.NoColor, cell.NoColor, 0)
	buf.Fill(sentinel)
	tree.Layout(ui.LayoutContext{}, ui.Rect{X: 2, Y: 1, W: width, H: 1})
	tree.Paint(buf, 0, 0, ui.PaintContext{})
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			if y == 1 && x >= 2 && x < 2+width {
				continue
			}
			if got := buf.Get(x, y); got != sentinel {
				t.Fatalf("paint escaped row at (%d,%d): %+v", x, y, got)
			}
		}
	}
	return buf
}

func assertIndicatorRow(t *testing.T, buf *surface.CellBuffer, width int, name, markers string) {
	t.Helper()
	left := " └╴" + name
	right := ""
	if markers != "" {
		right = markers + " "
	}
	want := left + strings.Repeat(" ", width-rendering.VisibleWidth(left+right)) + right
	var got strings.Builder
	for x := 2; x < 2+width; x++ {
		c := buf.Get(x, 1)
		if c.Width > 0 {
			got.WriteRune(c.Char)
		}
	}
	if got.String() != want {
		t.Errorf("width %d:\n got %q\nwant %q", width, got.String(), want)
	}
}

func BenchmarkTreeRowIndicators(b *testing.B) {
	for _, count := range []int{3, 5} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			node := allIndicatorNode("module.py")
			if count == 3 {
				node.Selected, node.Loading = false, false
			}
			tree := indicatorTree(node, indicatorTokens(false), PaintConfig{
				ShowGitStatus: true, ShowDiagnostics: true,
			})
			tree.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 1})
			buf := surface.NewCellBuffer(80, 1)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				tree.Paint(buf, 0, 0, ui.PaintContext{})
			}
		})
	}
}
