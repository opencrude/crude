package gitmerge

import (
	"context"
	"strings"
	"testing"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/diffview"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func conflictFile(t *testing.T) gitrepo.ConflictFile {
	t.Helper()
	var text strings.Builder
	for i := 1; i <= 10; i++ {
		text.WriteString("context line\n")
	}
	text.WriteString("<<<<<<< HEAD\nmine\n=======\ntheirs\n>>>>>>> feature\nmiddle\n<<<<<<< HEAD\na\n=======\nb\n>>>>>>> feature\nend\n")
	segments, err := gitrepo.ParseConflicts(text.String())
	if err != nil {
		t.Fatal(err)
	}
	return gitrepo.ConflictFile{Path: "a.go", Fingerprint: "f1", Segments: segments}
}

func newTestResolver(t *testing.T) (*Resolver, *ui.Host, *[]Decision) {
	t.Helper()
	var decisions []Decision
	r := New(ui.NewTokenSet(theme.DefaultDark()), func(d Decision) tea.Cmd {
		decisions = append(decisions, d)
		return nil
	})
	r.SetConflicts(gitrepo.OperationMerge, []string{"a.go", "b.go"})
	file := conflictFile(t)
	prepared, err := Prepare(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	r.SetFile(file, prepared)
	host := ui.NewHost(theme.DefaultDark(), r)
	host.Resize(140, 30)
	host.Layout()
	host.Focus(r.DocumentID())
	return r, host, &decisions
}

func key(host *ui.Host, text string) {
	msg := tea.KeyPressMsg{Code: rune(text[0]), Text: text}
	if text == "ctrl+s" {
		msg = tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	}
	host.Handle(msg)
}

func TestResolverDividerResizesConflictList(t *testing.T) {
	r, host, decisions := newTestResolver(t)
	x, y := r.files.Bounds().W, 4
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: x + 12, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: x + 12, Y: y, Button: tea.MouseLeft})
	host.Layout()
	if r.files.Bounds().W != x+12 || r.viewer.Bounds().X != x+13 {
		t.Fatalf("list and comparison did not resize together: %v %v", r.files.Bounds(), r.viewer.Bounds())
	}
	if len(*decisions) != 0 {
		t.Fatalf("resizing made a conflict decision: %v", *decisions)
	}
}

// Each conflict is one change of the shared comparison: current on the
// left, incoming on the right.
func TestResolverShowsEachConflictAsOneChange(t *testing.T) {
	r, _, _ := newTestResolver(t)
	if got := len(r.viewer.Choices()); got != 2 {
		t.Fatalf("changes = %d, want one per conflict", got)
	}
	if c := r.viewer.Comparison(); c.BeforeLabel != "Current · HEAD" || c.AfterLabel != "Incoming · feature" {
		t.Fatalf("labels %q / %q", c.BeforeLabel, c.AfterLabel)
	}
}

// The shared keys decide the current conflict and move between conflicts;
// Save is offered only once every conflict is decided.
func TestResolverKeyboardDecidesAndSaves(t *testing.T) {
	r, host, decisions := newTestResolver(t)
	key(host, "ctrl+s")
	if len(*decisions) != 0 {
		t.Fatal("saved with undecided conflicts")
	}
	key(host, "1")
	key(host, "n")
	key(host, "3")
	if got := r.Choices(); got[0] != gitrepo.ChooseCurrent || got[1] != gitrepo.ChooseBoth {
		t.Fatalf("choices = %v", got)
	}
	key(host, "ctrl+s")
	if len(*decisions) != 1 || (*decisions)[0].Kind != DecideSave || (*decisions)[0].Fingerprint != "f1" || len((*decisions)[0].Choices) != 2 {
		t.Fatalf("decisions = %+v", *decisions)
	}
	key(host, "e")
	if last := (*decisions)[len(*decisions)-1]; last.Kind != DecideOpen || last.Line != 17 {
		t.Fatalf("open decision = %+v, want line 17, the second conflict marker", last)
	}
}

// Reloading the same bytes keeps the choices made so far.
func TestResolverKeepsChoicesForTheSameFile(t *testing.T) {
	r, host, _ := newTestResolver(t)
	key(host, "2")
	file := conflictFile(t)
	prepared, _ := Prepare(context.Background(), file)
	r.SetFile(file, prepared)
	if got := r.Choices(); got[0] != gitrepo.ChooseIncoming {
		t.Fatalf("choices lost: %v", got)
	}
	file.Fingerprint = "f2"
	r.SetFile(file, prepared)
	if got := r.viewer.Choices(); got[0] != diffview.ChoiceNone {
		t.Fatalf("changed bytes must restart the choices: %v", got)
	}
}

// A file no longer conflicted leaves the dialog; with nothing left, the
// completing action is offered.
func TestResolverFollowsResolvedFiles(t *testing.T) {
	r, _, decisions := newTestResolver(t)
	r.SetConflicts(gitrepo.OperationMerge, []string{"b.go"})
	if _, loaded := r.File(); loaded {
		t.Fatal("a resolved file stayed loaded")
	}
	r.act(actionComplete)
	if len(*decisions) != 0 {
		t.Fatal("completion offered with a conflict left")
	}
	r.SetConflicts(gitrepo.OperationMerge, nil)
	r.act(actionComplete)
	if len(*decisions) != 1 || (*decisions)[0].Kind != DecideComplete {
		t.Fatalf("decisions = %+v", *decisions)
	}
}

func TestSuggestionsPreserveManualDecisions(t *testing.T) {
	r, host, decisions := newTestResolver(t)
	key(host, "1")
	choices := []gitrepo.ConflictChoice{gitrepo.ChooseIncoming, gitrepo.ChooseBoth}
	if r.Suggest("b.go", "f1", choices) || r.Suggest("a.go", "older", choices) || r.Suggest("a.go", "f1", choices[:1]) {
		t.Fatal("accepted an unrelated suggestion")
	}
	if !r.Suggest("a.go", "f1", choices) {
		t.Fatal("undecided region did not receive a suggestion")
	}
	if got := r.Choices(); got[0] != gitrepo.ChooseCurrent || got[1] != gitrepo.ChooseBoth || len(*decisions) != 0 {
		t.Fatalf("suggestion overwrote an answer or wrote the file: %v", got)
	}
	key(host, "ctrl+s")
	if len(*decisions) != 1 || (*decisions)[0].Kind != DecideSave {
		t.Fatal("explicit review did not save")
	}
}

func TestResultBetweenSourcesReflectsUnwrittenChoices(t *testing.T) {
	r, host, decisions := newTestResolver(t)
	paint := func() string {
		host.Layout()
		b := surface.NewCellBuffer(140, 30)
		host.Paint(b)
		var text strings.Builder
		for y := range 30 {
			for x := range 140 {
				ch := b.Get(x, y).Char
				if ch == 0 {
					ch = ' '
				}
				text.WriteRune(ch)
			}
			text.WriteByte('\n')
		}
		return text.String()
	}
	preview := func() string {
		text := paint()
		lines := strings.Split(text, "\n")
		for i, row := range lines {
			a, b, c := strings.Index(row, "Current ·"), strings.Index(row, "Result"), strings.Index(row, "Incoming ·")
			if a >= 0 && b > a && c > b {
				// Find the same columns by cell, not by UTF-8 byte offset.
				left, right := len([]rune(row[:b]))-1, len([]rune(row[:c]))-1
				var out strings.Builder
				for _, line := range lines[i+1 : len(lines)-3] {
					out.WriteString(string([]rune(line)[left:right]))
					out.WriteByte('\n')
				}
				return out.String()
			}
		}
		t.Fatalf("missing three aligned versions:\n%s", text)
		return ""
	}
	if got := preview(); !strings.Contains(got, "Choose a side") || strings.Contains(got, "mine") {
		t.Fatal(got)
	}
	key(host, "1")
	if got := preview(); !strings.Contains(got, "mine") || strings.Contains(got, "theirs") {
		t.Fatal(got)
	}
	key(host, "3")
	if got := preview(); !strings.Contains(got, "mine") || strings.Index(got, "theirs") < strings.Index(got, "mine") {
		t.Fatal(got)
	}
	key(host, "2")
	if got := preview(); strings.Contains(got, "mine") || !strings.Contains(got, "theirs") {
		t.Fatal(got)
	}
	if len(*decisions) != 0 || r.Choices()[1] != gitrepo.ChooseNone {
		t.Fatal("preview changed another conflict or submitted the file")
	}
}
