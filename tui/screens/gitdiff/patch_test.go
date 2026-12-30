package gitdiff

import (
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// A review that has only a patch shows its lines under their real numbers, one
// header per file, and colors every kind of change.
func TestPatchFilesShowsAPatchUnderItsOwnNumbers(t *testing.T) {
	files, err := PatchFiles("--- a/src/one.go\n+++ b/src/one.go\n@@ -118,3 +120,4 @@ func f() {\n keep\n--- not a header\n+first\n+second\n end\n" +
		"@@ -900 +903 @@\n-old\n\\ No newline at end of file\n+old\n" +
		"diff --git a/new.txt b/new.txt\nnew file mode 100644\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+hello\n")
	if err != nil || len(files) != 2 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	one, created := files[0], files[1]
	if one.Path() != "src/one.go" || one.Code() != "M" || one.Added != 3 || one.Removed != 2 || created.Path() != "new.txt" || created.Code() != "A" {
		t.Fatalf("one %q %s +%d -%d, created %q %s", one.Path(), one.Code(), one.Added, one.Removed, created.Path(), created.Code())
	}
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetReviewOnly(ui.ColorPopupBg)
	document.SetFiles(files[:1])
	host := ui.NewHost(theme.DefaultDark(), document)
	host.Resize(acrossW, acrossH)
	text := acrossText(host)
	for _, want := range []string{"Lines 120–123", "Line 903", "118 120", "119     −", "121 +  first", "122 +  second", "120 123", "900     −", "903 +", "no newline at the end"} {
		if !strings.Contains(strings.ReplaceAll(text, "  first", " first"), strings.ReplaceAll(want, "+  ", "+ ")) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "unchanged") || strings.Contains(text, "Open") {
		t.Fatalf("a patch has no hidden lines and no actions:\n%s", text)
	}
	if document.OpenRows() != document.rows.Len() {
		t.Fatalf("OpenRows is %d, the document has %d", document.OpenRows(), document.rows.Len())
	}
	if _, err := PatchFiles("--- a/x\n+++ b/x\n@@ -1,5 +1,5 @@\n-cut\n"); err == nil {
		t.Fatal("a cut patch was accepted as the whole change")
	}
}

// A dialog that asks about a small change shows it. A change that does not fit
// starts as a list of files.
func TestReviewOpensAChangeThatFits(t *testing.T) {
	patch := "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+first change\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-old\n+second change\n"
	for _, test := range []struct {
		height int
		open   bool
	}{{16, true}, {9, false}} {
		files, err := PatchFiles(patch)
		if err != nil {
			t.Fatal(err)
		}
		review := NewReview("review", ui.NewTokenSet(theme.DefaultDark()))
		review.Set("Rename it in 2 files.", files)
		host := ui.NewHost(theme.DefaultDark(), review)
		host.Resize(acrossW, test.height)
		host.Layout()
		buf := surface.NewCellBuffer(acrossW, test.height)
		host.Paint(buf)
		var text strings.Builder
		for y := range test.height {
			for x := range acrossW {
				text.WriteRune(max(' ', buf.Get(x, y).Char))
			}
			text.WriteByte('\n')
		}
		if open := strings.Contains(text.String(), "first change") && strings.Contains(text.String(), "second change"); open != test.open || !strings.Contains(text.String(), "b.go") {
			t.Fatalf("%d rows: open=%v, want %v:\n%s", test.height, open, test.open, text.String())
		}
	}
}
