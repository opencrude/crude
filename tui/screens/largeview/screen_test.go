package largeview

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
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
	if in.Search != nil {
		match, err := fileindex.Find(context.Background(), bytes.NewReader(f.data), in.Offset, int64(len(f.data)), *in.Search)
		return coreprotocol.FileRange{Match: match, Version: v, Total: int64(len(f.data))}, err
	}
	if in.Index != nil {
		index, err := fileindex.Scan(context.Background(), bytes.NewReader(f.data), in.Offset, int64(len(f.data)), *in.Index)
		return coreprotocol.FileRange{Index: index, Offset: in.Offset, Total: int64(len(f.data)), Version: in.Version}, err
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

func newHarnessFor(t *testing.T, data []byte, path string, syntax fileindex.Syntax, lexer string) *harness {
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
	deadline := time.After(10 * time.Second)
	for {
		select {
		case m := <-h.msgs:
			if msg, ok := m.(Msg); ok {
				h.s.Apply(msg)
			}
			text = h.paint()
		case <-time.After(150 * time.Millisecond):
			if h.s.search == nil && !h.s.find.stepping && !h.s.Doc().Loading() && !h.s.Doc().Saving() {
				return text
			}
		case <-deadline:
			h.t.Fatalf("file action did not settle: %+v", h.s.FindState())
		}
	}
}

func (h *harness) paint() string {
	b := h.s.Bounds()
	h.s.Layout(ui.LayoutContext{}, b)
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
	h.s.SetFind(ui.FindQuery{Text: "missing"})
	for range 2 {
		h.frame()
		if state := h.s.FindState(); state != (ui.FindState{Current: -1, Plain: true}) {
			t.Fatalf("search stopped: %+v", state)
		}
		h.s.StepFind(true)
	}
}

func TestLargeScreenEditsFindsAndSaves(t *testing.T) {
	data := bigDoc(60000)
	h := newHarness(t, data)
	text := h.frame()
	if !strings.Contains(text, "Part 0") || strings.Contains(text, "big.md") || h.s.Live().Bounds().H != h.s.Bounds().H {
		t.Fatalf("the first screen is wrong:\n%s", text)
	}
	h.typeText("Hello ")
	if text := h.frame(); !strings.Contains(text, "Hello") || !strings.Contains(h.s.Status(), "Unsaved") {
		t.Fatalf("typing did not show:\n%s", text)
	}
	h.s.SetFind(ui.FindQuery{Text: "part 59990"})
	text = h.frame()
	if !strings.Contains(text, "Part 59990") {
		t.Fatalf("find did not move to the match:\n%s", text)
	}
	h.s.CloseFind()
	h.key(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	text = h.frame()
	if notice, attention := h.s.Notice(); strings.Contains(h.s.Status(), "Unsaved") || notice != "Saved" || attention {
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
	if text := h.frame(); !strings.Contains(h.s.Status(), "Unsaved") {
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
	h.s.SetFind(ui.FindQuery{Text: "heading 250000"})
	text = h.frame()
	if !strings.Contains(text, "250000 # not a heading 250000 *not bold*") {
		t.Fatalf("the line number after a jump is wrong:\n%s", text)
	}
}

// Typing searches from where Find opened, a step wraps, and a search that was
// closed or replaced never moves the caret.
func TestFindStepsWrapsAndDropsLateResults(t *testing.T) {
	h := newHarnessFor(t, bytes.Repeat([]byte("alpha beta\n"), 200000), "/w/records.log", largetext.Plain, "")
	s := h.s
	host := ui.NewHost(nil, s)
	host.Resize(38, 10)
	host.Layout()
	r, _ := host.ScreenRect(s.tools[0].ID())
	if res := host.Handle(tea.MouseClickMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft}); res.Action == nil || res.Action.ID != ui.ActionOpenFind {
		t.Fatalf("the Find tool asked for %+v", res.Action)
	}
	for _, typed := range []string{"b", "be", "beta"} {
		s.SetFind(ui.FindQuery{Text: typed})
		h.frame()
	}
	if a, _ := s.doc.Caret(); a != 6 || s.SelectedText() != "beta" {
		t.Fatalf("typing selected %q at %d", s.SelectedText(), a)
	}
	if state := s.FindState(); state.Count == 0 || state.Status != "At 0%" {
		t.Fatalf("state %+v", state)
	}
	s.StepFind(false)
	h.frame()
	if a, _ := s.doc.Caret(); a < 1<<20 || s.FindState().Status != "At 99%" {
		t.Fatalf("Previous did not wrap: %d, %+v", a, s.FindState())
	}
	s.SetFind(ui.FindQuery{Text: "Beta", CaseSensitive: true})
	h.frame()
	if state := s.FindState(); state.Count != 0 {
		t.Fatalf("the exact case found %+v", state)
	}
	s.SetFind(ui.FindQuery{Text: "alpha"})
	old := s.search
	s.CloseFind()
	if s.search != nil {
		t.Fatal("close did not stop the search")
	}
	if paint, _ := s.Apply(Msg{owner: s, ID: s.ID(), gen: s.gen, search: old, page: 2, percent: 100}); paint {
		t.Fatal("a stale hit moved the caret")
	}
}

// A reader that tracks the bytes scanned for indexing, including repeated
// reads of the same regions. Requests use the real host scanner.
type growingFile struct {
	fakeFiles
	indexed atomic.Int64
}

func (f *growingFile) ReadFileRange(ctx context.Context, in coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error) {
	got, err := f.fakeFiles.ReadFileRange(ctx, in)
	if err == nil && in.Index != nil {
		f.indexed.Add(got.Index.Next.Off - in.Offset)
	}
	return got, err
}
func TestGrowingFileContinuesIndex(t *testing.T) {
	full := os.Getenv("CRUDE_LARGE_GIB") == "1"
	n, steps := 17, 5
	if full {
		n, steps = 1024, 50
	}
	const record = "record 1234567\r\n"
	data := make([]byte, n<<20, (n<<20)+4096)
	block := bytes.Repeat([]byte(record), (1<<20)/len(record))
	for i := range n {
		copy(data[i<<20:], block)
	}
	f := &growingFile{data: data}
	first, err := f.ReadFileRange(t.Context(), coreprotocol.FileRangeRequest{Path: "stream.log", Limit: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	in := make(chan tea.Msg, 256)
	s := New(nil, "stream", f, first, false, largetext.Plain, "", func(msg tea.Msg) { in <- msg })
	defer s.Close()
	s.Layout(ui.LayoutContext{}, ui.Rect{W: 54, H: 11})
	drain := func(d time.Duration) {
		timeout := time.NewTimer(d)
		defer timeout.Stop()
		for {
			select {
			case msg := <-in:
				s.Apply(msg.(Msg))
			case <-timeout.C:
				return
			}
		}
	}
	// A busy machine can need longer than a step, so what must happen has a
	// condition and not a time.
	until := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); !done(); {
			if time.Now().After(deadline) {
				t.Fatalf("%s: scanned=%d done=%v", what, s.scanned, s.indexDone)
			}
			drain(10 * time.Millisecond)
		}
	}
	jumped := false
	for i := range steps {
		f.mu.Lock()
		f.data = append(f.data, record...)
		f.version++
		f.mu.Unlock()
		s.Refresh()
		drain(200 * time.Millisecond)
		if i > steps/2 && s.indexDone {
			if err := s.GoToLine(450000, 0); err != nil {
				t.Fatal(err)
			}
			jumped = true
		}
	}
	until("the index of the growing file", func() bool {
		n, ok := s.Doc().Lines()
		return s.indexDone && ok && n == int64(len(f.data)/len(record)+1)
	})
	if !jumped {
		if err := s.GoToLine(450000, 0); err != nil {
			t.Fatal(err)
		}
	}
	until("the jump", func() bool { _, at := s.Doc().Caret(); return at == 450000*16 })
	if n, ok := s.Doc().Lines(); !s.indexDone || !ok || n != int64(len(f.data)/len(record)+1) {
		t.Fatalf("never indexed the growing file: scanned=%d done=%v lines=%d", s.scanned, s.indexDone, n)
	}
	if _, at := s.Doc().Caret(); at != 450000*16 {
		t.Fatalf("jump not completed: %d", at)
	}
	if got := f.indexed.Load(); got > int64(len(f.data))+(32<<20) {
		t.Fatalf("reread unchanged bytes: %d for %d", got, len(f.data))
	}
	t.Logf("%d appends: %d bytes indexed for %d bytes", steps, f.indexed.Load(), len(f.data))
}
