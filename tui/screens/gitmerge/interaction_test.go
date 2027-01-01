package gitmerge

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/workspace/gitrepo"
)

func TestRememberUnwrittenDecisionsPerConflictFile(t *testing.T) {
	r, host, _ := newTestResolver(t)
	file := conflictFile(t)
	other := file
	other.Path = "b.go"
	other.Fingerprint = "f2"
	show := func(file gitrepo.ConflictFile) {
		p, err := Prepare(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		r.SetLoading(file.Path)
		r.SetFile(file, p)
		host.Layout()
	}
	key(host, "2")
	show(other)
	if r.Choices()[0] != gitrepo.ChooseNone {
		t.Fatal("wrong file inherited a decision")
	}
	key(host, "3")
	show(file)
	if r.Choices()[0] != gitrepo.ChooseIncoming {
		t.Fatal("switching files lost the unsaved decision")
	}
	show(other)
	if r.Choices()[0] != gitrepo.ChooseBoth {
		t.Fatal("second decision lost")
	}
	file.Fingerprint = "changed"
	show(file)
	if r.Choices()[0] != gitrepo.ChooseNone {
		t.Fatal("stale decision survived a new version")
	}
	r.SetConflicts(gitrepo.OperationMerge, []string{"a.go"})
	r.SetConflicts(gitrepo.OperationMerge, []string{"a.go", "b.go"})
	show(other)
	if r.Choices()[0] != gitrepo.ChooseNone {
		t.Fatal("an unrelated later conflict reused an old decision")
	}
}

func TestNarrowResolverCanSelectAnotherFile(t *testing.T) {
	_, host, decisions := newTestResolver(t)
	host.Resize(48, 20)
	host.Layout()
	click := func(want string) {
		t.Helper()
		host.Layout()
		buf := surface.NewCellBuffer(48, 20)
		host.Paint(buf)
		var text strings.Builder
		for y := range 20 {
			var row []rune
			for x := range 48 {
				ch := buf.Get(x, y).Char
				if ch == 0 {
					ch = ' '
				}
				row = append(row, ch)
			}
			text.WriteString(string(row) + "\n")
			if before, _, ok := strings.Cut(string(row), want); ok {
				x := len([]rune(before)) + 1
				host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
				return
			}
		}
		t.Fatalf("missing %q:\n%s", want, text.String())
	}
	click("Files")
	click("b.go")
	if len(*decisions) != 1 || (*decisions)[0].Kind != DecideSelect || (*decisions)[0].Path != "b.go" {
		t.Fatal(*decisions)
	}
}
