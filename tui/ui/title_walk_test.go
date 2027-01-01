package ui

import (
	"strings"
	"testing"
	"time"

	"crude/tui/surface"
	"crude/tui/theme"
)

// A cut title rests, walks one column at a time to its last character, waits
// there and starts again. Each step comes exactly when NextStep says.
func TestTitleWalkShowsTheWholeTitle(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	tokens := NewTokenSet(th)
	ink, fill := tokens.Color(ColorFg), tokens.Color(ColorBg)
	const title, width = "Sidebar redesign approved and delivered", 20
	var walk TitleWalk
	paint := func(text string, frame int) string {
		buf := surface.NewCellBuffer(width+4, 1)
		walk.Begin()
		if end := walk.Write(buf, 2, 0, width, text, ink, fill, 0, tokens, frame); end > 2+width {
			t.Fatalf("the title at %d ends at column %d", frame, end)
		}
		var out strings.Builder
		for _, c := range buf.Row(0)[2 : 2+width] {
			out.WriteRune(c.Char)
		}
		return strings.TrimRight(out.String(), " ")
	}
	const start = 50_000
	if got := paint(title, start); got != title[:width] || !walk.Walking() {
		t.Fatalf("first paint = %q, walking %t", got, walk.Walking())
	}
	frame := start
	for column := 1; column <= len(title)-width; column++ {
		wait := int(walk.NextStep(frame) / time.Millisecond)
		if got := paint(title, frame+wait-1); got != strings.TrimRight(title[column-1:column-1+width], " ") {
			t.Fatalf("before step %d = %q", column, got)
		}
		frame += wait
		if got := paint(title, frame); got != strings.TrimRight(title[column:column+width], " ") {
			t.Fatalf("step %d = %q", column, got)
		}
	}
	if !strings.HasSuffix(paint(title, frame), "delivered") {
		t.Fatal("the walk did not reach the end")
	}
	frame += int(walk.NextStep(frame) / time.Millisecond)
	if got := paint(title, frame); got != title[:width] {
		t.Fatalf("the next round starts with %q", got)
	}
	// Another row starts from its own beginning, and a title that fits rests.
	frame += 5000
	if got := paint("Another title that is too long for the row", frame); got != "Another title that i" {
		t.Fatalf("another title = %q", got)
	}
	if got := paint("Short", frame); got != "Short" || walk.Walking() {
		t.Fatalf("a short title = %q, walking %t", got, walk.Walking())
	}
	for at := frame; at < frame+20_000; at += 130 {
		paint("日本語のとても長いタイトルです、全部は入りません", at)
	}
}
