package ui

import (
	"strings"
	"testing"

	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
)

// A list of accounts on a phone: each has its logo, the names stand on one
// column, and a service with the name of the account is not said twice.
func TestPhoneTableShowsIconsAndNoRepeatedName(t *testing.T) {
	table := NewTable("accounts", NewTokenSet(theme.DefaultDark()))
	table.SetColumns([]TableColumn{{ID: "name"}, {ID: "service"}, {ID: "state"}})
	logo := fileicons.AgentLogo("claude")
	table.SetRows([]TableRow{
		{ID: "a", Cells: []TableCell{{Text: "Claude", Icon: logo}, {Text: "Claude"}, {Text: "Sign-in stored"}}},
		{ID: "b", Cells: []TableCell{{Text: "Work", Icon: AgentIcon.Nerd}, {Text: "OpenAI"}, {Text: "No credentials"}}},
	})
	table.Layout(LayoutContext{Touch: true, Compact: true}, Rect{W: 41, H: 12})
	buf := surface.NewCellBuffer(41, 12)
	table.Paint(buf, 0, 0, PaintContext{})
	row := func(y int) string {
		var b strings.Builder
		for x := 4; x < 41; x++ {
			b.WriteRune(max(' ', buf.Get(x, y).Char))
		}
		return b.String()
	}
	if got := strings.TrimSpace(row(2)); got != "Sign-in stored" {
		t.Errorf("the second line of an account is %q", got)
	}
	if got := strings.TrimSpace(row(6)); got != "OpenAI"+TableSep+"No credentials" {
		t.Errorf("the second line of an account is %q", got)
	}
	for _, y := range []int{1, 5} {
		if buf.Get(0, y).IsBlank() {
			t.Errorf("row %d has no icon: %q", y, row(y))
		}
	}
	if a, b := buf.Get(4, 1).Char, buf.Get(4, 5).Char; a != 'C' || b != 'W' {
		t.Errorf("the names start with %c and %c on column 4", a, b)
	}
}
