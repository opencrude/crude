package largetext

import (
	"bytes"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/screens/markdownlive"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func paintText(v *markdownlive.View) string {
	b := v.Bounds()
	buf := surface.NewCellBuffer(b.W, b.H)
	v.Paint(buf, 0, 0, ui.PaintContext{})
	var s strings.Builder
	for y := range b.H {
		for x := range b.W - ui.ScrollbarWidth {
			c := buf.Get(x, y)
			switch {
			case c.Content != "":
				s.WriteString(c.Content)
			case c.Char != 0:
				s.WriteRune(c.Char)
			}
		}
		s.WriteByte('\n')
	}
	return s.String()
}

// TestLiveViewScrollsThroughALargeDocument pages down from the start of
// a document much larger than one part to its end: the view moves from
// part to part and shows each section in turn.
func TestLiveViewScrollsThroughALargeDocument(t *testing.T) {
	f := &disk{data: sample(40000)}
	d := openDisk(t, f)
	v := markdownlive.New(theme.DefaultDark(), "live", nil)
	v.BindText(d)
	v.Layout(ui.LayoutContext{}, ui.Rect{W: 60, H: 40})
	frame := func() string {
		out := paintText(v)
		settle(t, d, f)
		return out
	}
	if !strings.Contains(frame(), "Section 0") {
		t.Fatal("the first section is not in view")
	}
	pgdown := tea.KeyPressMsg{Code: tea.KeyPgDown}
	seen := 0
	last := -1
	for range 20000 {
		v.HandleKey(pgdown)
		text := frame()
		_, after, found := strings.Cut(text, "Section ")
		if !found {
			continue
		}
		var n int
		for _, r := range after {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		if n < last {
			t.Fatalf("the view went back from section %d to %d", last, n)
		}
		if n > last {
			seen++
			last = n
		}
		if strings.Contains(text, "Section 39999") {
			break
		}
	}
	if last < 39997 {
		t.Fatalf("paging stopped at section %d", last)
	}
	start, _ := d.Span()
	if start == 0 {
		t.Fatal("the view never moved to a later part")
	}
	// Ctrl+Home jumps back to the start of the document.
	v.HandleKey(tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl})
	frame()
	if text := frame(); !strings.Contains(text, "Section 0") {
		t.Fatalf("Ctrl+Home did not go to the start:\n%s", text)
	}
	// Typing at the start changes the document.
	if err := d.Type("X"); err != nil {
		t.Fatal(err)
	}
	if text := frame(); !strings.Contains(text, "X") {
		t.Fatalf("the typed text is not in view:\n%s", text)
	}
}

func TestDelayedThumbLatestDestinationAndResize(t *testing.T) {
	f := &disk{data: sample(72000)}
	d := openDisk(t, f)
	v := markdownlive.New(theme.DefaultDark(), "live", nil)
	defer v.Close()
	v.BindText(d)
	v.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 24})
	first := paintText(v)
	thumb := func(y int) {
		c := ui.EventContext{LocalX: 79, LocalY: y}
		v.Handle(c, ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}})
		v.Handle(c, ui.Event{Kind: ui.EventMouseRelease, MouseRelease: tea.MouseReleaseMsg{Button: tea.MouseLeft}})
	}
	thumb(23)
	if got := paintText(v); got != first {
		t.Error("pending thumb replaced the displayed content")
	}
	thumb(0)
	settle(t, d, f)
	if got := paintText(v); got != first {
		t.Errorf("stale EOF request displaced the latest landing: %q", got[:min(75, len(got))])
	}
	thumb(12)
	settle(t, d, f)
	paintText(v)
	paintText(v)
	start, _ := d.Span()
	got := start + int64(v.TopOffset())
	want := d.Len() * 12 / 23
	if got < want-150 || got > want+150 {
		t.Errorf("midpoint landed at %d, want near %d", got, want)
	}
	for range 8 {
		v.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventMouseWheel, MouseWheel: tea.MouseWheelMsg{Button: tea.MouseWheelDown}})
	}
	paintText(v)
	before := v.TopOffset()
	v.Layout(ui.LayoutContext{}, ui.Rect{W: 44, H: 13})
	paintText(v)
	if delta := v.TopOffset() - before; delta < -120 || delta > 120 {
		t.Errorf("resize snapped back to caret: top changed by %d bytes", delta)
	}
}

// Keep the clock and the viewport independent of an eight-GiB file's
// unread interior. The deferred read from an older drag arrives last.
func TestEightGiBOutOfOrderScroll(t *testing.T) {
	const size = int64(8) << 30
	page := func(off int64) []byte {
		b := bytes.Repeat([]byte("123456789 abcde\n"), PageSize/16)
		if off == size-PageSize {
			copy(b[len(b)-16:], "Last row of log\n")
		}
		return b
	}
	d := Open(coreprotocol.FileRange{Version: "v1", Total: size, Data: page(0)}, false, Plain)
	v := markdownlive.New(theme.DefaultDark(), "log", nil)
	defer v.Close()
	v.SetSyntax(markdownlive.Source, "")
	v.BindText(d)
	v.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 20})
	_ = paintText(v)
	v.ScrollDocument(size / 3)
	stale := d.Requests()
	if len(stale) != 1 {
		t.Fatalf("first drag read %d pages", len(stale))
	}
	v.ScrollDocument(size)
	now := d.Requests()
	if len(now) != 1 || now[0] != size-PageSize {
		t.Fatalf("EOF read %v", now)
	}
	d.ApplyPage(now[0], page(now[0]), "v1", nil)
	got := paintText(v)
	if !strings.Contains(got, "Last row of log") {
		t.Fatalf("lost EOF: %.180q", got)
	}
	d.ApplyPage(stale[0], page(stale[0]), "v1", nil)
	if next := paintText(v); next != got || v.WindowTop() != size {
		t.Fatal("stale drag changed EOF")
	}
	for i := 1; i < 100; i++ {
		v.ScrollDocument(int64(i) * size / 100)
		_ = d.Requests()
		if len(d.inflight) > 2 || len(d.wanted) > 2 {
			t.Fatalf("unbounded drag queue: %d + %d", len(d.inflight), len(d.wanted))
		}
	}
}
