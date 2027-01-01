package gitreview

import (
	"slices"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/diffview"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func change(path, before, after string, area gitrepo.ChangeArea) gitrepo.ChangeComparison {
	c := gitrepo.Change{Path: path, AbsolutePath: "/repo/" + path, Area: area, Code: "M"}
	return gitrepo.ChangeComparison{Change: c, Comparison: gitrepo.Comparison{
		RepositoryRoot: "/repo", Path: path, AbsolutePath: "/repo/" + path, Area: area,
		Before: []byte(before), After: []byte(after), BeforePresent: true, AfterPresent: true, Fingerprint: "fp-" + path,
	}}
}

func numbered(n int, replace map[int]string) string {
	var text strings.Builder
	for line := 1; line <= n; line++ {
		if value, ok := replace[line]; ok {
			text.WriteString(value)
			text.WriteString("\n")
			continue
		}
		text.WriteString("line ")
		text.WriteString(string(rune('a' + line%26)))
		text.WriteString("\n")
	}
	return text.String()
}

func reviewFiles() []gitdiff.File {
	return gitdiff.PrepareChanges([]gitrepo.ChangeComparison{
		change("src/main.go", numbered(40, nil), numbered(40, map[int]string{20: "changed twenty"}), gitrepo.AreaWorking),
		change("src/util.go", numbered(10, nil), numbered(10, map[int]string{2: "changed two"}), gitrepo.AreaStaged),
		change("notes/readme.md", "a\n", "b\n", gitrepo.AreaWorking),
	})
}

func render(t *testing.T, screen *Screen, width, height int) (*ui.Host, string) {
	t.Helper()
	host := ui.NewHost(screen.th, screen)
	screen.SetFocusHandler(host.Focus, host.Focused)
	host.Resize(width, height)
	host.Layout()
	buf := surface.NewCellBuffer(width, height)
	host.Paint(buf)
	return host, bufferText(buf)
}

func bufferText(buf *surface.CellBuffer) string {
	var text strings.Builder
	for row := 0; row < buf.Height(); row++ {
		for column := 0; column < buf.Width(); column++ {
			current := buf.Get(column, row)
			switch {
			case current.Content != "":
				text.WriteString(current.Content)
			case current.Char == 0:
				text.WriteByte(' ')
			case current.Width > 0:
				text.WriteRune(current.Char)
			}
		}
		text.WriteByte('\n')
	}
	return text.String()
}

func TestReviewStacksEveryFileWithNavigatorAndControls(t *testing.T) {
	th := theme.DefaultDark()
	nerd := true
	th.Tree.Config.UseNerdFont = &nerd
	screen := New(th)
	screen.ShowChanges(reviewFiles(), "main")
	host, text := render(t, screen, 160, 60)
	for _, want := range []string{"3 files  +3 −3", "main", ui.UnfoldIcon.Nerd, ui.FoldIcon.Nerd, unifiedIcon.Nerd, ui.RefreshIcon.Nerd, "\ue627  util.go", "\ue627  main.go", "readme.md", "Unstage", "Stage", "Discard"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in review:\n%s", want, text)
		}
	}
	if strings.Contains(text, "changed twenty") || strings.Contains(text, "changed two") {
		t.Fatal("review shows hunks before the user expands files")
	}
	host.Focus(screen.DocumentID())
	reach := func(id ui.ComponentID) {
		t.Helper()
		for range 12 {
			if host.Focused() == id {
				return
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		}
		t.Fatalf("Tab does not reach %s", id)
	}
	reach(screen.bar.expand.ID())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Layout()
	buf := surface.NewCellBuffer(160, 60)
	host.Paint(buf)
	text = bufferText(buf)
	for _, want := range []string{"changed two", "changed twenty", "unchanged lines"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expand all did not show %q", want)
		}
	}
	if strings.Index(text, "changed two") > strings.Index(text, "changed twenty") {
		t.Fatalf("staged file is not listed before working changes:\n%s", text)
	}
	reach(screen.bar.collapse.ID())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Layout()
	host.Paint(buf)
	if strings.Contains(bufferText(buf), "changed two") {
		t.Fatal("collapse all did not hide the hunks")
	}
	reach(screen.DocumentID())
	th = theme.DefaultDark()
	th.Tree.Config.UseNerdFont = &nerd
	th.Tree.Config.ShowIcons = false
	host.SetTheme(th)
	host.Layout()
	host.Paint(buf)
	if text := bufferText(buf); strings.Contains(text, "\ue627") || !strings.Contains(text, "util.go") {
		t.Fatal("turning off File icons must leave the file label without its icon")
	}
}

func TestReviewScopeIsAPermanentTabFilter(t *testing.T) {
	screen := New(theme.DefaultDark())
	screen.ShowChanges(reviewFiles(), "main")
	screen.SetScope("src/")
	host, text := render(t, screen, 160, 60)
	if strings.Contains(text, "readme.md") || !strings.Contains(text, "main.go") || !strings.Contains(text, "All changes") {
		t.Fatalf("scope did not filter to src:\n%s", text)
	}
	if screen.Title() != "src" {
		t.Fatalf("title=%q", screen.Title())
	}
	host.Focus(screen.ID())
	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if screen.Scope() != "src" || result.Action == nil || result.Action.ID != ActionReturn {
		t.Fatalf("Esc must return from the tab, keeping its scope: %+v", result.Action)
	}
}

func TestReviewInstancesHaveDistinctIdentities(t *testing.T) {
	first, second := NewWithID(theme.DefaultDark(), "gitreview/1"), NewWithID(theme.DefaultDark(), "gitreview/2")
	if first.DocumentID() == second.DocumentID() || first.DividerID() == second.DividerID() {
		t.Fatal("two review tabs share component identities")
	}
}

func TestReviewNavigatorDividerDrags(t *testing.T) {
	screen := New(theme.DefaultDark())
	screen.ShowChanges(reviewFiles(), "main")
	host, _ := render(t, screen, 160, 40)
	if screen.navigator.Bounds().W != 0 {
		t.Fatal("closed files are listed twice")
	}
	screen.document.SetAllCollapsed(false)
	host.MarkLayout()
	host.Layout()
	before := screen.navigator.Bounds().W
	divider := screen.divider.Bounds()
	host.Handle(tea.MouseClickMsg{X: divider.X, Y: divider.Y + 3, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: divider.X + 10, Y: divider.Y + 3, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: divider.X + 10, Y: divider.Y + 3, Button: tea.MouseLeft})
	host.Layout()
	if after := screen.navigator.Bounds().W; after != before+10 {
		t.Fatalf("navigator width %d → %d, want +10", before, after)
	}
}

func TestReviewFileIntentCarriesExactComparison(t *testing.T) {
	screen := New(theme.DefaultDark())
	screen.ShowChanges(reviewFiles(), "main")
	host, _ := render(t, screen, 160, 60)
	host.Focus(screen.DocumentID())
	result := host.Handle(tea.KeyPressMsg{Code: 's', Text: "s"})
	if result.Action == nil || result.Action.ID != gitdiff.ActionFile {
		t.Fatalf("stage key produced %+v", result.Action)
	}
	intent := result.Action.Payload.(gitdiff.FileIntent)
	if intent.Op != gitdiff.OpUnstage || intent.Comparison.Fingerprint != "fp-src/util.go" {
		t.Fatalf("first (staged) file intent=%+v", intent)
	}
}

func TestReviewCommitIsReadOnly(t *testing.T) {
	screen := New(theme.DefaultDark())
	files := gitdiff.PrepareComparisons([]gitrepo.Comparison{{Path: "a.go", Before: []byte("x\n"), After: []byte("y\n"), BeforePresent: true, AfterPresent: true, Historical: true}})
	screen.ShowCommit(gitrepo.CommitEvidence{Commit: gitrepo.CommitSummary{ShortHash: "abc1234", Subject: "Fix it"}}, files)
	host, text := render(t, screen, 140, 30)
	if !strings.Contains(text, "abc1234") || !strings.Contains(text, "Fix it") || strings.Contains(text, "Discard") || strings.Contains(text, " Stage ") {
		t.Fatalf("commit review:\n%s", text)
	}
	host.Focus(screen.DocumentID())
	if result := host.Handle(tea.KeyPressMsg{Code: 's', Text: "s"}); result.Action != nil {
		t.Fatalf("read-only commit emitted %+v", result.Action)
	}
}

// The message of a commit takes no row until the person asks for it.
func TestCommitMessageOpensOnRequest(t *testing.T) {
	screen := New(theme.DefaultDark())
	files := gitdiff.PrepareComparisons([]gitrepo.Comparison{{Path: "a.go", Before: []byte("x\n"), After: []byte("y\n"), BeforePresent: true, AfterPresent: true, Historical: true}})
	message := "Fix it\n\n" + strings.Repeat("Why it was broken.\n\n", 30)
	screen.ShowCommit(gitrepo.CommitEvidence{Commit: gitrepo.CommitSummary{Hash: "abc1234", ShortHash: "abc1234", Subject: "Fix it", Author: "Ada", When: time.Now()}, Message: message}, files)
	host, text := render(t, screen, 140, 30)
	file := func(text string) int {
		return slices.IndexFunc(strings.Split(text, "\n"), func(row string) bool { return strings.Contains(row, "a.go") })
	}
	if strings.Contains(text, "Why it was broken.") || file(text) != 1 {
		t.Fatalf("the message is open, or the file is on row %d:\n%s", file(text), text)
	}
	host.Focus(screen.DocumentID())
	press := func() string {
		host.Handle(tea.KeyPressMsg{Code: 'm', Text: "m"})
		host.MarkLayout()
		buf := surface.NewCellBuffer(140, 30)
		host.Paint(buf)
		return bufferText(buf)
	}
	text = press()
	if !strings.Contains(text, "Why it was broken.") || !strings.Contains(text, "Ada") || strings.Count(text, "Fix it") != 1 || file(text) > 17 {
		t.Fatalf("the open message, with the file on row %d:\n%s", file(text), text)
	}
	if text = press(); strings.Contains(text, "Why it was broken.") || file(text) != 1 {
		t.Fatalf("the message stayed open:\n%s", text)
	}
}

// The shell shows the Find window; the review marks and counts its matches, and
// has the keys again when the search ends.
func TestReviewIsSearchedByTheFindWindow(t *testing.T) {
	screen := New(theme.DefaultDark())
	screen.ShowChanges(reviewFiles(), "main")
	host, _ := render(t, screen, 160, 40)
	screen.SetFocusHandler(host.Focus, host.Focused)
	host.Focus(screen.DocumentID())
	host.Handle(tea.KeyPressMsg{Code: 'Z', Text: "Z"})
	result := host.Handle(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	if result.Action == nil || result.Action.ID != ui.ActionOpenFind {
		t.Fatalf("Ctrl+F asked for %+v", result.Action)
	}
	screen.SetFind(ui.FindQuery{Text: "Changed"})
	settle := func() {
		if command := screen.document.SearchCommand(); command != nil {
			command().(diffview.SearchReadyMsg).Apply()
		}
	}
	settle()
	t.Cleanup(screen.document.WaitSearch)
	if got := screen.FindState(); got.Count != 2 || got.Current != 0 {
		t.Fatalf("state %+v", got)
	}
	screen.StepFind(true)
	if got := screen.FindState(); got.Current != 1 {
		t.Fatalf("after a step %+v", got)
	}
	screen.SetFind(ui.FindQuery{Text: "Changed", CaseSensitive: true})
	settle()
	if got := screen.FindState(); got.Count != 0 {
		t.Fatalf("with the exact case %+v", got)
	}
	host.Focus("")
	screen.CloseFind()
	if screen.document.FindState().Count != 0 || screen.FindQuery().Text != "Changed" || host.Focused() != screen.DocumentID() {
		t.Fatalf("closing kept marks, lost the query or left the focus at %q", host.Focused())
	}
}

func TestReviewKeyboardRefreshRetainsExactScreenOwner(t *testing.T) {
	screen := NewWithID(nil, "gitreview/exact")
	host, _ := render(t, screen, 140, 30)
	host.Focus(screen.DocumentID())
	result := host.Handle(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if result.Action == nil || result.Action.ID != ActionRefresh || result.Action.Payload != screen {
		t.Fatalf("refresh lost owner: %+v", result.Action)
	}
}

func TestCommitFileLabelAndToolbarStaySeparate(t *testing.T) {
	for _, icons := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = new(icons)
		screen := New(th)
		files := gitdiff.PrepareComparisons([]gitrepo.Comparison{{Path: "tui/screens/gitdiff/rows.go", Before: []byte("old\n"), After: []byte("new\nmore\n"), BeforePresent: true, AfterPresent: true, Historical: true}})
		commit := gitrepo.CommitSummary{Hash: "12345678", ShortHash: "12345678"}
		files[0].ExtractFrom = commit
		screen.ShowCommitFile(commit, files)
		_, text := render(t, screen, 108, 32)
		title, _, _ := strings.Cut(text, "\n")
		if !strings.Contains(title, "rows.go") || !strings.Contains(title, "+2 −1") || !strings.Contains(title, "12345678") || strings.Contains(title, ui.CommitIcon.Nerd) != icons {
			t.Fatalf("icons=%t: %q", icons, title)
		}
		if icons && !strings.Contains(title, "M  \ue627") {
			t.Fatal(title)
		}
		if screen.document.Bounds().Y != 2 {
			t.Errorf("toolbar touches code at desktop height: %q", title)
		}
		render(t, screen, 108, 12)
		if screen.document.Bounds().Y != 1 {
			t.Error("short view lost a code row")
		}
	}
}
