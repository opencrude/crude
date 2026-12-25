package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// slidingPage keeps the rows that Crude sends ahead, as the browser page does.
type slidingPage struct {
	t    *testing.T
	app  *App
	now  termstream.Ahead
	rows map[int]string
}

func newSlidingPage(t *testing.T, app *App) *slidingPage {
	t.Helper()
	p := &slidingPage{t: t, app: app, rows: map[int]string{}}
	app.viewer.hosted.Ahead = p.take
	return p
}

func (p *slidingPage) take(state termstream.Ahead) {
	if state.Reset || state.ID != p.now.ID {
		clear(p.rows)
	}
	if state.Moved != 0 {
		moved := make(map[int]string, len(p.rows))
		for row, text := range p.rows {
			moved[row+state.Moved] = text
		}
		p.rows = moved
	}
	for _, run := range state.Rows {
		// A reset in a line would show the terminal's own background there.
		for line := range strings.SplitSeq(run.ANSI, "\r\n") {
			if text := strings.TrimSuffix(line, "\x1b[0m"); strings.Contains(text, "\x1b[0m") || !strings.HasPrefix(text, "\x1b[") {
				p.t.Fatalf("row %d has cells without a background: %q", run.First, line)
			}
		}
		lines := strings.Split(run.ANSI, "\r\n")
		if len(lines) != run.Count {
			p.t.Fatalf("%d lines for %d rows", len(lines), run.Count)
		}
		for i, line := range lines {
			if w := rendering.VisibleWidth(rendering.StripAnsi(line)); w != state.W {
				p.t.Fatalf("row %d has %d columns, not %d: %q", run.First+i, w, state.W, rendering.StripAnsi(line))
			}
			p.rows[run.First+i] = rendering.StripAnsi(line)
		}
	}
	p.now = state
}

// frames shows some frames, as the clock of the shell does.
func (p *slidingPage) frames(count int) {
	p.t.Helper()
	for i := range count {
		if p.app.presentImmediateFrame(); i%2 == 0 {
			p.app.forceFrame() // the next one finds nothing to paint again
		}
		if view := p.app.View(); view.Written != nil {
			view.Written()
		}
	}
}

// matches checks that the page's rows are what the screen shows, except under
// what stands still over them.
func (p *slidingPage) matches(when string) {
	p.t.Helper()
	buf := p.app.mainSurf.Buffer()
	fixed := func(x, y int) bool {
		return slices.ContainsFunc(p.now.Fixed, func(b termstream.AheadBox) bool {
			return x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H
		})
	}
	for y := range p.now.H {
		var line strings.Builder
		for x := p.now.X; x < p.now.X+p.now.W && !fixed(x, p.now.Y+y); x++ {
			if c := buf.Get(x, p.now.Y+y); c.Width > 0 {
				if c.Content != "" {
					line.WriteString(c.Content)
				} else if c.Char != 0 {
					line.WriteRune(c.Char)
				} else {
					line.WriteByte(' ')
				}
			}
		}
		if got := p.rows[p.now.Offset+y]; !strings.HasPrefix(got, strings.TrimRight(line.String(), " ")) {
			p.t.Fatalf("%s: content row %d is %q on the page and %q on the screen", when, p.now.Offset+y, got, line.String())
		}
	}
}

func (p *slidingPage) has(first, last int) bool {
	for row := first; row < last; row++ {
		if _, ok := p.rows[row]; !ok {
			return false
		}
	}
	return true
}

// The page has the rows around the view before a finger needs them, and a
// scroll to a row brings Crude there, however far and in whatever order.
func TestPageHasTheRowsAroundTheView(t *testing.T) {
	app, screen := findChatApp(t)
	app.registerOverlayHandlers()
	onPhone(t, app)
	page := newSlidingPage(t, app)
	// The clock of this chat gives old messages no time. A row that is not laid
	// out yet does not reach the page.
	page.frames(9)
	if page.has(0, page.now.Content) {
		t.Fatal("the page got rows that are not laid out")
	}
	app.activeMessageList().MaterializeBudget, app.activeMessageList().MaterializeClock = 0, nil
	page.frames(20)
	if page.now.ID == "" || page.now.Step != 1 {
		t.Fatalf("no surface to slide: %+v", page.now)
	}
	page.matches("at the end of the chat")
	if app.viewer.ahead.busy {
		t.Fatal("rows are still missing")
	}
	end := page.now.Offset
	if !page.has(max(0, end-aheadRows), end+page.now.H) {
		var missing []string
		for row := max(0, end-aheadRows); row < end; row++ {
			if _, ok := page.rows[row]; !ok {
				missing = append(missing, fmt.Sprint(row, app.viewer.ahead.known[row] != 0))
			}
		}
		t.Fatalf("the rows above row %d are missing: %v", end, missing)
	}
	finger := phoneFinger{t, app}
	serial := uint64(0)
	for _, row := range []int{end - 7, end - 30, end - 12, end - 12, 3, 0, end / 2, 1 << 20} {
		finger.gesture(termstream.Gesture{Name: termstream.GestureScroll, X: page.now.X + 3, Y: page.now.Y + 3, Row: float64(row) + .4, Serial: serial + 1, Origin: page.now.Origin})
		serial++
		page.frames(12)
		if page.now.Serial != serial {
			t.Fatalf("the page waits for scroll %d and got %d", serial, page.now.Serial)
		}
		if want := max(0, min(row, end)); page.now.Offset != want || screen.ScrollModel().Offset() != want {
			t.Fatalf("a scroll to %d shows row %d, page row %d", row, screen.ScrollModel().Offset(), page.now.Offset)
		}
		page.matches(fmt.Sprint("after a scroll to ", row))
	}
}

// An item that is a touch target takes three rows. Every number that the page
// gets counts rows, so the tree stays under the finger.
func TestPageSlidesTheFileTreeByRows(t *testing.T) {
	root := t.TempDir()
	for i := range 60 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%02d.txt", i)), []byte("text"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	finger := onPhone(t, app)
	model := filetree.NewFileTreeModel(root)
	app.Tree.Model = model
	app.tree.screen.SetModel(model)
	runAppCommand(t, app, app.showPhoneList(activityFiles))
	app.Update(nil)
	page := newSlidingPage(t, app)
	page.frames(20)
	if page.now.Step != ui.PhoneTargetRows || page.now.Content < 60*ui.PhoneTargetRows {
		t.Fatalf("the tree counts %+v", page.now)
	}
	page.matches("at the start of the tree")
	finger.gesture(termstream.Gesture{Name: termstream.GestureScroll, X: page.now.X + 3, Y: page.now.Y + 3, Row: 16.5})
	page.frames(12)
	if page.now.Offset != 15 {
		t.Fatalf("row 16.5 is in the item at row 15, but the tree is at %d", page.now.Offset)
	}
	page.matches("in the tree")
	// The page can show a part of an item that Crude does not show yet. A tap
	// on it opens that file, not what is below the tree on Crude's screen.
	last := page.now.Offset + page.now.H
	finger.gesture(termstream.Gesture{Name: termstream.GestureTap, X: page.now.X + 8, Y: page.now.Y + page.now.H - 1, Row: float64(last) + 1.2})
	page.frames(12)
	if want := fmt.Sprintf("file-%02d.txt", last/ui.PhoneTargetRows); app.EditorState.ActiveView == "" || filepath.Base(app.EditorState.ActiveView) != want {
		t.Fatalf("the tap opened %q, not %s", app.EditorState.ActiveView, want)
	}
	runAppCommand(t, app, app.showPhoneList(activityFiles))
	app.Update(nil)
	page.frames(20)
	app.Update(tea.WindowSizeMsg{Width: phoneTestCols + 7, Height: phoneTestRows})
	page.frames(20)
	page.matches("at another width")
}
