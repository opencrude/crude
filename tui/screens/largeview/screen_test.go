package largeview

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/largetext"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

type fakeFiles struct {
	mu      sync.Mutex
	data    []byte
	version int
}

func (f *fakeFiles) ReadFileRange(_ context.Context, in coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := fmt.Sprint(f.version)
	if in.Version != "" && in.Version != v {
		return coreprotocol.FileRange{}, &coreprotocol.Fault{Code: coreprotocol.FaultFileChanged, Message: "changed"}
	}
	s := min(in.Offset, int64(len(f.data)))
	e := min(s+int64(in.Limit), int64(len(f.data)))
	return coreprotocol.FileRange{Path: in.Path, Offset: s, Data: bytes.Clone(f.data[s:e]), Total: int64(len(f.data)), Version: v}, nil
}

func (f *fakeFiles) SpliceFile(_ context.Context, in coreprotocol.FileSpliceRequest) (coreprotocol.FileSpliceResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if in.Version != fmt.Sprint(f.version) {
		return coreprotocol.FileSpliceResult{}, &coreprotocol.Fault{Code: coreprotocol.FaultFileChanged, Message: "changed"}
	}
	var out []byte
	for _, p := range in.Pieces {
		if p.Length > 0 {
			out = append(out, f.data[p.Offset:p.Offset+p.Length]...)
		}
		out = append(out, p.Data...)
	}
	f.data = out
	f.version++
	return coreprotocol.FileSpliceResult{Path: in.Path, Total: int64(len(out)), Version: fmt.Sprint(f.version)}, nil
}

type harness struct {
	t     *testing.T
	s     *Screen
	msgs  chan tea.Msg
	files *fakeFiles
}

func newHarness(t *testing.T, data []byte) *harness {
	t.Helper()
	return newHarnessFor(t, data, "/w/big.md", largetext.Markdown, "")
}

func newHarnessFor(t *testing.T, data []byte, path string, syntax largetext.Syntax, lexer string) *harness {
	t.Helper()
	files := &fakeFiles{data: data}
	first, err := files.ReadFileRange(context.Background(), coreprotocol.FileRangeRequest{Path: path, Limit: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, msgs: make(chan tea.Msg, 4096), files: files}
	h.s = New(theme.DefaultDark(), "large", files, first, false, syntax, lexer, func(m tea.Msg) { h.msgs <- m })
	t.Cleanup(h.s.Close)
	h.s.Layout(ui.LayoutContext{}, ui.Rect{W: 70, H: 30})
	return h
}

// frame paints, then applies worker results until none come for a moment.
func (h *harness) frame() string {
	h.t.Helper()
	text := h.paint()
	for {
		select {
		case m := <-h.msgs:
			if msg, ok := m.(Msg); ok {
				h.s.Apply(msg)
			}
			text = h.paint()
		case <-time.After(150 * time.Millisecond):
			return text
		}
	}
}

func (h *harness) paint() string {
	b := h.s.Bounds()
	buf := surface.NewCellBuffer(b.W, b.H)
	h.s.Paint(buf, 0, 0, ui.PaintContext{})
	h.s.Live().Paint(buf, 0, 0, ui.PaintContext{})
	var out strings.Builder
	for y := range b.H {
		for x := range b.W {
			c := buf.Get(x, y)
			switch {
			case c.Content != "":
				out.WriteString(c.Content)
			case c.Char != 0:
				out.WriteRune(c.Char)
			}
		}
		out.WriteByte('\n')
	}
	return out.String()
}

func (h *harness) key(k tea.KeyPressMsg) {
	h.s.Handle(ui.EventContext{}, ui.KeyEvent(k))
}

func (h *harness) typeText(text string) {
	for _, r := range text {
		h.key(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func bigDoc(n int) []byte {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "## Part %d\n\nA line with `code` and $x^%d$ math.\n\n", i, i%10)
	}
	return []byte(b.String())
}

func TestLargeFindFinishesOnCachedPages(t *testing.T) {
	h := newHarness(t, bytes.Repeat([]byte("# Title\n\n"), 4<<20))
	h.key(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	h.typeText("missing")
	for range 2 {
		h.key(tea.KeyPressMsg{Code: tea.KeyEnter})
		if text := h.frame(); !strings.Contains(text, "No match") {
			t.Fatalf("search stopped: %s", h.s.findNote)
		}
	}
}

func TestLargeScreenEditsFindsAndSaves(t *testing.T) {
	data := bigDoc(60000)
	h := newHarness(t, data)
	text := h.frame()
	if !strings.Contains(text, "Part 0") || !strings.Contains(text, "big.md") {
		t.Fatalf("the first screen is wrong:\n%s", text)
	}
	h.typeText("Hello ")
	if text := h.frame(); !strings.Contains(text, "Hello") || !strings.Contains(text, "Unsaved") {
		t.Fatalf("typing did not show:\n%s", text)
	}
	h.key(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	h.typeText("Part 59990\n")
	text = h.frame()
	if !strings.Contains(text, "Part 59990") {
		t.Fatalf("find did not move to the match:\n%s", text)
	}
	h.key(tea.KeyPressMsg{Code: tea.KeyEsc})
	h.key(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	text = h.frame()
	if strings.Contains(text, "Unsaved") || !strings.Contains(text, "Saved") {
		t.Fatalf("save did not finish:\n%s", text)
	}
	h.files.mu.Lock()
	saved := string(h.files.data)
	h.files.mu.Unlock()
	if !strings.HasPrefix(saved, "Hello ## Part 0") || len(saved) != len(data)+len("Hello ") {
		t.Fatalf("the saved file starts %q and has %d bytes", saved[:30], len(saved))
	}
	// Undo after the save works over the new file.
	h.key(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	if text := h.frame(); !strings.Contains(text, "Unsaved") {
		t.Fatalf("undo after the save did nothing:\n%s", text)
	}
}

func TestLargeScreenScrollbarJumpsAndWheelScrolls(t *testing.T) {
	h := newHarness(t, bigDoc(60000))
	h.frame()
	b := h.s.Bounds()
	// A press near the bottom of the scrollbar jumps near the end.
	h.s.Handle(ui.EventContext{LocalX: b.W - 1, LocalY: b.H - 3}, ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}})
	h.s.Handle(ui.EventContext{LocalX: b.W - 1, LocalY: b.H - 3}, ui.Event{Kind: ui.EventMouseRelease, MouseRelease: tea.MouseReleaseMsg{Button: tea.MouseLeft}})
	text := h.frame()
	start, _ := h.s.Doc().Span()
	if start == 0 || !strings.Contains(text, "Part 5") || !strings.Contains(text, "9") {
		t.Fatalf("the scrollbar did not jump (start %d):\n%s", start, text)
	}
	before := h.s.Live().TopOffset()
	for range 20 {
		h.s.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventMouseWheel, MouseWheel: tea.MouseWheelMsg{Button: tea.MouseWheelUp}})
	}
	h.frame()
	if after := h.s.Live().TopOffset(); after >= before {
		t.Fatalf("the wheel did not scroll up: %d to %d", before, after)
	}
	last := h.s.Live().Bounds()
	bottom := ui.EventContext{LocalX: last.X + last.W - 1, LocalY: last.Y + last.H - 1}
	h.s.Handle(bottom, ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}})
	h.s.Handle(bottom, ui.Event{Kind: ui.EventMouseRelease, MouseRelease: tea.MouseReleaseMsg{Button: tea.MouseLeft}})
	if got := h.frame(); !strings.Contains(got, "Part 59999") {
		t.Fatalf("jump to end left the final page blank:\n%s", got)
	}
}

func TestLargeScreenShowsSourceWithLineNumbers(t *testing.T) {
	var b strings.Builder
	for i := range 300000 {
		fmt.Fprintf(&b, "# not a heading %06d *not bold*\n", i+1)
	}
	h := newHarnessFor(t, []byte(b.String()), "/w/big.log", largetext.Plain, "")
	text := h.frame()
	if !strings.Contains(text, "1 # not a heading 000001 *not bold*") {
		t.Fatalf("the first screen does not show numbered source:\n%s", text)
	}
	h.key(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	h.typeText("heading 250000")
	h.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	text = h.frame()
	if !strings.Contains(text, "250000 # not a heading 250000 *not bold*") {
		t.Fatalf("the line number after a jump is wrong:\n%s", text)
	}
}
