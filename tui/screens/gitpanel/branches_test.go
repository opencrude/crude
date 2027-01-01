package gitpanel

import (
	"strings"
	"testing"
	"time"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// A branch says how far it is from the server and what its last commit is, in
// columns. A fact about an older commit never shows, and a narrow row keeps the
// name.
func TestBranchRowsShowDistanceAndLastCommit(t *testing.T) {
	panel := New(theme.DefaultDark())
	branches := []gitrepo.BranchSummary{
		{Name: "main", Tip: "a", Current: true, Upstream: "origin/main"},
		{Name: "feature/login", Tip: "b", Upstream: "origin/feature/login"},
		{Name: "own", Tip: "c"},
		{Name: "apart", Tip: "e"},
		{Name: "origin/apart", Tip: "e", Remote: true},
		{Name: "moved", Tip: "new", Upstream: "origin/moved"},
		{Name: "origin/main", Tip: "d", Remote: true},
	}
	panel.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: "/r", Branches: branches})
	when := time.Now().Add(-3 * time.Hour)
	panel.SetBranchFacts([]gitrepo.BranchFact{
		{Name: "main", Tip: "a", Ahead: 2, Behind: 11, Subject: "Show the branches", When: when},
		{Name: "feature/login", Tip: "b", Subject: "Ask for the password", When: when},
		{Name: "own", Tip: "c", Subject: "Try a parser", When: when},
		{Name: "apart", Tip: "e", Subject: "Start", When: when},
		{Name: "moved", Tip: "old", Subject: "An old commit", When: when},
		{Name: "origin/main", Remote: true, Tip: "d", Subject: "From the server", When: when},
	})
	row := func(name string, width int) string {
		t.Helper()
		for _, item := range panel.branches.Items() {
			if item.Label == name {
				buf := surface.NewCellBuffer(width, 1)
				panel.paintBranchRow(buf, 0, 0, width, item, ui.StateDefault, ui.PaintContext{}, panel.tokens)
				var text strings.Builder
				for _, c := range buf.Row(0) {
					if c.Width > 0 {
						text.WriteRune(max(c.Char, ' '))
					}
				}
				return text.String()
			}
		}
		t.Fatalf("no row %s", name)
		return ""
	}
	for name, want := range map[string][]string{
		"main":          {"↑2 ↓11", "Show the branches", " 3h ", "→ origin/main"},
		"feature/login": {"Up to date", "Ask for the password", "→ origin/feature/login"},
		"own":           {"Only here", "Try a parser"},
		"apart":         {"Not linked"},
		"origin/main":   {"From the server"},
	} {
		for _, text := range want {
			if got := row(name, 120); !strings.Contains(got, text) {
				t.Errorf("%s has no %q: %q", name, text, got)
			}
		}
	}
	if got := row("moved", 120); strings.Contains(got, "old commit") {
		t.Errorf("a fact about another commit shows: %q", got)
	}
	column := func(name, text string) int {
		before, _, _ := strings.Cut(row(name, 120), text)
		return rendering.VisibleWidth(before)
	}
	if a, b, c := column("main", "Show"), column("own", "Try"), column("origin/main", "From"); a != b || b != c {
		t.Errorf("the last commits start at %d, %d and %d", a, b, c)
	}
	for _, width := range []int{14, 30, 50, 80} {
		if got := row("feature/login", width); rendering.VisibleWidth(got) != width || !strings.Contains(got, "feature/l") {
			t.Errorf("%d columns: %q", width, got)
		}
	}
}
