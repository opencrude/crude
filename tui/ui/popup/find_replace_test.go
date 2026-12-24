package popup

import (
	"testing"

	"crude/tui/ui"
)

// The window goes on with the last search of a document and gives back what
// the person changed.
func TestFindReplaceStateHoldsAQuery(t *testing.T) {
	want := ui.FindQuery{Text: "hello", Replace: "world", CaseSensitive: true, WholeWord: true}
	st := &FindReplaceState{}
	st.SetFind(want)
	if got := st.Find(); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	st.SetQuery("goodbye")
	st.Regex = true
	want.Text, want.Regex = "goodbye", true
	if got := st.Find(); got != want {
		t.Fatalf("after a change: got %+v, want %+v", got, want)
	}
}

// TestFindReplace_RuneSafeCursor verifies that TextEdit-backed
// find/replace correctly handles multi-byte input (CJK, emoji)
// without panicking or corrupting the cursor.
func TestFindReplace_RuneSafeCursor(t *testing.T) {
	st := &FindReplaceState{}
	st.SetQuery("日本語")
	if got := st.FindEdit().Cursor(); got != 3 {
		t.Errorf("expected cursor at rune 3 after typing 3 CJK chars, got %d", got)
	}
	if st.Query() != "日本語" {
		t.Errorf("Query corrupted: got %q, want %q", st.Query(), "日本語")
	}
}
