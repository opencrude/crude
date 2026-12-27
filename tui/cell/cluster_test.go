package cell

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// A cell never holds bytes that a terminal can obey or misread.
func TestCellsHoldOnlySafeText(t *testing.T) {
	for text, want := range map[string]string{
		"a": "a", "é": "é", "e\u0301": "e\u0301", "👩‍👧": "👩‍👧", "\ufffd": "\ufffd",
		"\xff": "\ufffd", "\x7f\u0301": "\ufffd\u0301", "\x1b": "\ufffd", "\u009b": "\ufffd", "e\xcc": "e\ufffd",
	} {
		if got := NewClusterCell(text, 1, Color{}, Color{}, 0).Content; got != want {
			t.Errorf("%q became %q, want %q", text, got, want)
		}
	}
	if n := testing.AllocsPerRun(100, func() { SafeCluster("a"); SafeCluster("語") }); n != 0 {
		t.Errorf("safe text costs %.0f allocations", n)
	}
}

func FuzzCellsHoldOnlySafeText(f *testing.F) {
	f.Add("\x7f\u0301")
	f.Fuzz(func(t *testing.T, text string) {
		if got := SafeCluster(text); !utf8.ValidString(got) || strings.ContainsFunc(got, unicode.IsControl) {
			t.Errorf("%q became %q", text, got)
		}
	})
}
