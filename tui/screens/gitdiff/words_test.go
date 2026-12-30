package gitdiff

import (
	"slices"
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func changed(t *testing.T, before, after string) (inOld, inNew []string) {
	t.Helper()
	a, b := newWordLine(before), newWordLine(after)
	x, y := changedWords(&a, &b)
	for _, s := range x {
		inOld = append(inOld, before[s.start:s.end])
	}
	for _, s := range y {
		inNew = append(inNew, after[s.start:s.end])
	}
	return inOld, inNew
}

func TestChangedWordsMarkOnlyWhatDiffers(t *testing.T) {
	for _, c := range []struct {
		name, before, after string
		old, new            []string
	}{
		{"one word", "return errors.New(\"use before\")\n", "return errors.New(\"take before\")\n", []string{"use"}, []string{"take"}},
		{"a phrase is one mark", "// to its account, and so does a voice.\n", "// to its account.\n", []string{", and so does a voice"}, nil},
		{"an addition", "if chosen == nil {\n", "if chosen == nil || empty {\n", nil, []string{"|| empty"}},
		{"a new indent has no mark", "\tx := one(two)\n", "\t\tx := one(two)\n", nil, nil},
		{"space inside the line is the change", "a: 1\n", "a:   1\n", []string{" "}, []string{"   "}},
		{"line endings are not words", "same words here\r\n", "same words here\n", nil, nil},
		{"right to left", "نام مالک خودرو\n", "نام راننده خودرو\n", []string{"مالک"}, []string{"راننده"}},
	} {
		old, new := changed(t, c.before, c.after)
		if !slices.Equal(old, c.old) || !slices.Equal(new, c.new) {
			t.Errorf("%s: %q %q, want %q %q", c.name, old, new, c.old, c.new)
		}
	}
}

// An edited line stands beside what it was, also when lines came before it.
func TestSplitPutsAnEditedLineBesideItself(t *testing.T) {
	before := "start\nif len(candidates) > 1 {\nend\n"
	after := "start\nfirst new line\nsecond new line\nif len(candidates) > 2 {\nend\n"
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{comparisonItem("a.txt", before, after, gitrepo.AreaWorking)}))
	document.SetPresentation(Split)
	text := paint(document, 140, 12)
	row := rowWith(t, strings.Split(text, "\n"), "> 1 {")
	if line := strings.Split(text, "\n")[row]; !strings.Contains(line, "> 2 {") {
		t.Fatalf("the edited line stands alone:\n%s", text)
	}
	// The number that changed is marked, the words that stayed are not.
	buf := surface.NewCellBuffer(140, 12)
	document.Paint(buf, 0, 0, ui.PaintContext{})
	at := document.sourceRect(sideNew).X
	same, mark := buf.Get(at, row).BG, buf.Get(at+strings.Index("if len(candidates) > 2 {", "2"), row).BG
	if same == mark || same != document.tokens.Color(ui.ColorDiffAdditionBg) {
		t.Fatalf("marks: %v and %v", same, mark)
	}
}

// Two lines that share only common words are two lines, and a huge change is
// paired in order without comparing every line with every other one.
func TestUnlikeLinesHaveNoMarks(t *testing.T) {
	like := func(a, b string) float64 {
		x, y := newWordLine(a), newWordLine(b)
		return likeness(&x, &y)
	}
	if l := like("}\n", "} else if model := candidates[0].Model; model != \"\" {\n"); l >= alike {
		t.Errorf("a bracket is like a long line: %v", l)
	}
	if l := like("return fields\n", "description = \"Choose an account.\"\n"); l >= alike {
		t.Errorf("unrelated lines: %v", l)
	}
	if l := like("if chosen == nil {\n", "if chosen == nil || route == (setting.VoiceRoute{}) {\n"); l < alike {
		t.Errorf("a line that grew: %v", l)
	}
	many := make([]wordLine, 100)
	for i := range many {
		many[i] = newWordLine("the same line")
	}
	if got := mates(many, many); got[0] != -1 {
		t.Errorf("%d pairs were compared", len(many)*len(many))
	}
	if got := mates(many[:3], many[:3]); !slices.Equal(got, []int{0, 1, 2}) {
		t.Errorf("equal lines pair as %v", got)
	}
}

func BenchmarkPrepareEditedLines(b *testing.B) {
	before, after := strings.Builder{}, strings.Builder{}
	for i := range 2000 {
		before.WriteString("	description = \"Automatic uses the account of the agent\"\n")
		after.WriteString("	description = \"Automatic uses the account of the agent\"\n")
		if i%20 == 0 {
			for range 10 {
				before.WriteString("	if len(candidates) > 1 && route.AccountID == \"\" {\n")
				after.WriteString("	if len(candidates) > 0 && route.Account == \"\" {\n")
			}
		}
	}
	item := comparisonItem("a.go", before.String(), after.String(), gitrepo.AreaWorking)
	b.ReportAllocs()
	for b.Loop() {
		if files := PrepareChanges([]gitrepo.ChangeComparison{item}); len(files[0].blocks) == 0 {
			b.Fatal("no change")
		}
	}
}
