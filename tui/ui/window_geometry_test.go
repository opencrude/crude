package ui

import (
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/wm"
)

func TestTitleRowCloseAndDragFollowPaint(t *testing.T) {
	for _, size := range []struct {
		w, h, row int
		lines     bool
	}{{32, 10, 1, false}, {32, 6, 0, false}, {32, 10, 0, true}, {3, 9, 1, false}} {
		th := theme.DefaultDark()
		th.Lines = size.lines
		th.Tree.Config.UseNerdFont = new(false)
		frame := NewWindowFrameWidget(th, "frame", FrameWindow, "Files", &testFrameBody{Base: NewBase("body")}, nil, true, size.w, size.h)
		// Standard WM decoration has a five-column minimum. A dialog
		// with its own frame can use all three cells for Close.
		win := wm.NewFloatingWindow("files", "Files", frame, size.w, size.h, wm.WithDecoration(size.w >= 5))
		if w, h := win.Size(); w != size.w || h != size.h {
			t.Fatalf("unexpected window size %dx%d", w, h)
		}
		win.SetPosition(6, 4)
		surf := surface.NewSurface("files", size.w, size.h, cell.TransparentBlank())
		frame.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
		row := stripRow(surf.Buffer(), size.row, size.w)
		closeX := -1
		for x, r := range []rune(row) {
			if r == 'x' {
				closeX = x
			}
		}
		if closeX < 1 || closeX+1 >= size.w {
			t.Errorf("%+v: missing close mark on %q", size, row)
			continue
		}
		for x := range size.w {
			close := x >= closeX-1 && x <= closeX+1
			drag := !close && x > 0 && x < size.w-1
			if win.IsOnCloseButton(6+x, 4+size.row) != close || win.IsOnTitleBar(6+x, 4+size.row) != drag {
				t.Errorf("%+v: wrong close or drag target at %d in %q", size, x, row)
				break
			}
		}
		if win.IsOnTitleBar(7, 5+size.row) || win.IsOnCloseButton(6+closeX, 5+size.row) {
			t.Error("the title bar consumes a body row")
		}
	}
}

func TestTitledPopoverFitsEveryContentRow(t *testing.T) {
	for _, lines := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Lines = lines
		tokens := NewTokenSet(th)
		for _, rows := range []int{1, 3, 4, 5, 13, 14, 15, 20} {
			frame := NewWindowFrame("f", FramePopover, tokens)
			frame.SetTitle("Hints")
			h := PopoverHeight(rows, tokens)
			frame.Layout(LayoutContext{}, Rect{W: 32, H: h})
			if got := frame.ContentBounds().H; got != rows {
				t.Errorf("lines=%t: %d rows in height %d, want %d", lines, got, h, rows)
			}
		}
	}
}

type cornerBody struct{ testFrameBody }

func (*cornerBody) RoundBoxes() []Rect {
	return []Rect{{X: 1, Y: 1, W: 6, H: 3}, {X: 9, Y: 2, W: 7, H: 4}}
}

func TestHostRoundBoxesTrackMountedContent(t *testing.T) {
	th := theme.DefaultDark()
	frame := NewWindowFrame("frame", FrameWindow, NewTokenSet(th))
	frame.SetTitle("Details")
	body := &cornerBody{testFrameBody{Base: NewBase("cards")}}
	frame.SetContent(body)
	host := NewHost(th, frame)
	for _, height := range []int{14, 6, 1} {
		host.Resize(44, height)
		host.Layout()
		boxes := host.RoundBoxes(nil)
		if height == 1 {
			if len(boxes) != 0 {
				t.Errorf("invisible cards still decorated: %+v", boxes)
			}
			continue
		}
		at, ok := host.ScreenRect(body.ID())
		if !ok || len(boxes) != 2 {
			t.Fatalf("no visible pair: %+v", boxes)
		}
		for i, want := range body.RoundBoxes() {
			want.X += at.X
			want.Y += at.Y
			if boxes[i].Rect != want || boxes[i].Key() != []string{"cards", "cards#1"}[i] {
				t.Errorf("wrong corner placement or identity: %v %q", boxes[i].Rect, boxes[i].Key())
			}
		}
	}
}
