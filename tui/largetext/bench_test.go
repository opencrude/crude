package largetext

import (
	"bytes"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/screens/markdownlive"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// benchView opens a document of about 62 MB in a live view of a phone-sized
// pane.
func benchView(b *testing.B) (*Doc, *disk, *markdownlive.View, func()) {
	b.Helper()
	f := &disk{data: sample(600000)}
	d := openDisk(b, f)
	v := markdownlive.New(theme.DefaultDark(), "live", nil)
	v.BindText(d)
	v.Layout(ui.LayoutContext{}, ui.Rect{W: 60, H: 40})
	buf := surface.NewCellBuffer(60, 40)
	paint := func() {
		v.Paint(buf, 0, 0, ui.PaintContext{})
		settle(b, d, f)
	}
	paint()
	return d, f, v, paint
}

// BenchmarkLargeJump measures a jump to a far place of a large file and the
// first paint there: the part moves, the text parses and the view paints.
func BenchmarkLargeJump(b *testing.B) {
	d, _, _, paint := benchView(b)
	step := d.Len() / 97
	at := int64(0)
	b.ResetTimer()
	for b.Loop() {
		at = (at + step) % d.Len()
		d.Jump(at)
		paint()
		paint()
	}
}

// BenchmarkLargePageDown measures one Page Down and its paint, the steady
// cost of reading a large file from top to bottom.
func BenchmarkLargePageDown(b *testing.B) {
	d, _, v, paint := benchView(b)
	key := tea.KeyPressMsg{Code: tea.KeyPgDown}
	b.ResetTimer()
	for b.Loop() {
		v.HandleKey(key)
		paint()
		if _, c := d.Caret(); c >= d.Len()-1 {
			d.Jump(0)
			paint()
		}
	}
}

// BenchmarkLargeTyping measures one typed character in the middle of a large
// file and the paint after it.
func BenchmarkLargeTyping(b *testing.B) {
	d, _, _, paint := benchView(b)
	d.Jump(d.Len() / 2)
	paint()
	paint()
	b.ResetTimer()
	for b.Loop() {
		if err := d.Type("a"); err != nil {
			b.Fatal(err)
		}
		paint()
	}
}

// BenchmarkLargeFind measures a search for text that is not in a large file,
// which reads the whole file once.
func BenchmarkLargeFind(b *testing.B) {
	d, f, _, _ := benchView(b)
	b.ResetTimer()
	for b.Loop() {
		st := d.Find("no such text", false, 0, true)
		for st == FindRunning {
			settle(b, d, f)
			st = d.FindStep()
		}
		if st != FindMissing {
			b.Fatalf("find gave %v", st)
		}
	}
}

// BenchmarkLargeSaveApply measures only the UI work after a save. The
// history contains 500 separate corrections spread across the document.
func BenchmarkLargeSaveApply(b *testing.B) {
	f := &disk{data: sample(1200)}
	d := openDisk(b, f)
	for i := 499; i >= 0; i-- {
		d.SelectOffsets(i*100, i*100+1)
		if err := d.Type("!"); err != nil {
			b.Fatal(err)
		}
	}
	save, err := d.StartSave()
	if err != nil {
		b.Fatal(err)
	}
	res, err := save.Write(b.Context(), f)
	if err != nil {
		b.Fatal(err)
	}
	// Replay the same completed worker result, not the disk write.
	// Restore the evicted page so each commit invalidates the same data.
	first := d.pages[0]
	b.ResetTimer()
	for b.Loop() {
		pending := *d
		pending.pages[0] = first
		if err := pending.Saved(save, res, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkUnbrokenJump measures a jump into one long minified source line.
func BenchmarkUnbrokenJump(b *testing.B) {
	f := &disk{data: bytes.Repeat([]byte("1234567890,"), 2<<20)}
	first, _ := f.ReadFileRange(b.Context(), coreprotocol.FileRangeRequest{Limit: PageSize})
	d := Open(first, false, Plain)
	v := markdownlive.New(theme.DefaultDark(), "live", nil)
	defer v.Close()
	v.SetSyntax(markdownlive.Source, "")
	v.BindText(d)
	v.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 24})
	buf := surface.NewCellBuffer(80, 24)
	var at int64
	for b.Loop() {
		at = (at + 915633) % d.Len()
		d.Jump(at)
		settle(b, d, f)
		v.Paint(buf, 0, 0, ui.PaintContext{})
	}
}
