package pdfview

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/tui/pdfdoc"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
)

// doubleClick is the longest gap between the clicks of a double click.
const doubleClick = 400 * time.Millisecond

// viewerButton keeps the view's keys working while a toolbar button has
// focus.
type viewerButton struct {
	*panelchrome.ViewerButton
	owner *Screen
}

// Handle moves focus along the toolbar with Tab and gives other keys to the
// view first.
func (b *viewerButton) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		if evt.Key.Code == tea.KeyTab {
			for i, button := range b.owner.buttons {
				if button != b {
					continue
				}
				next := i + 1
				if evt.Key.Mod.Contains(tea.ModShift) {
					next = i - 1
				}
				if next < 0 || next >= len(b.owner.buttons) {
					return focusResult(b.owner.ID())
				}
				return focusResult(b.owner.buttons[next].ID())
			}
		}
		if evt.Key.Code != tea.KeyEnter && evt.Key.Code != tea.KeySpace {
			if result := b.owner.Handle(ctx, evt); result.Handled {
				return result
			}
		}
	}
	return b.ViewerButton.Handle(ctx, evt)
}

func focusResult(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id},
		Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

var painted = ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}

// moved returns the result of an input that moved the view.
func (s *Screen) moved() ui.EventResult {
	s.request()
	s.refreshStatus()
	res := painted
	res.Cmd = s.animationCmd()
	return res
}

// scrollBy moves the view by dx, dy document pixels. With animate the view
// glides there over a few frames; a terminal that redraws pictures in full
// (Sixel) jumps, because each frame would send the pictures again.
func (s *Screen) scrollBy(dx, dy float64, animate bool) {
	if !s.animating {
		s.targetX, s.targetY = s.scrollX, s.scrollY
	}
	s.scrollTo(s.targetX+dx, s.targetY+dy, animate)
}

// scrollTo moves the view to document pixel (x, y).
func (s *Screen) scrollTo(x, y float64, animate bool) {
	s.targetX, s.targetY = x, y
	s.clampTarget()
	if !animate || s.graphics == tea.ImageSixel {
		s.scrollX, s.scrollY = s.targetX, s.targetY
		s.animating = false
		return
	}
	s.animating = s.targetX != s.scrollX || s.targetY != s.scrollY
}

// animationCmd returns the next frame of a running animation, once.
func (s *Screen) animationCmd() tea.Cmd {
	if !s.animating || s.frameSeq != 0 && s.frameSeq&1 == 1 {
		return nil
	}
	s.frameSeq++ // odd: a frame is on its way
	seq, owner := s.frameSeq, s
	return tea.Tick(frameInterval, func(time.Time) tea.Msg { return Msg{owner: owner, frame: seq} })
}

// stepAnimation moves the view a part of the way to its target.
func (s *Screen) stepAnimation(seq uint64) (bool, tea.Cmd) {
	if seq != s.frameSeq {
		return false, nil
	}
	s.frameSeq++ // even: no frame on its way
	if !s.animating {
		return false, nil
	}
	const ease = 0.35
	s.scrollX += (s.targetX - s.scrollX) * ease
	s.scrollY += (s.targetY - s.scrollY) * ease
	if math.Abs(s.targetX-s.scrollX) < 0.5 && math.Abs(s.targetY-s.scrollY) < 0.5 {
		s.scrollX, s.scrollY = s.targetX, s.targetY
		s.animating = false
	}
	s.request()
	s.refreshStatus()
	return true, s.animationCmd()
}

// zoomTo sets the zoom, keeping the place under view cell (ax, ay) still.
func (s *Screen) zoomTo(scale float64, ax, ay float64) {
	scale = clampScale(scale)
	if s.doc == nil || scale == s.scale && s.mode == fitNone {
		return
	}
	s.mode, s.scale = fitNone, scale
	s.relayoutAt(ax, ay)
}

func (s *Screen) setFit(mode fitMode) {
	if s.doc == nil {
		return
	}
	s.mode = mode
	s.relayout()
}

// goToPage shows the top of a page.
func (s *Screen) goToPage(page int, animate bool) {
	if page < 0 || page >= len(s.layout.pages) {
		return
	}
	p := s.layout.pages[page]
	s.scrollTo(s.targetX, float64(p.y-s.layout.gap), animate)
}

// goToPlace shows a place on a page: y points from the top of the page,
// or the top of the page when y is negative.
func (s *Screen) goToPlace(page int, y float64, animate bool) {
	if page < 0 || page >= len(s.layout.pages) {
		return
	}
	if y < 0 {
		s.goToPage(page, animate)
		return
	}
	_, dy := s.layout.toDoc(page, 0, y)
	s.scrollTo(s.targetX, dy-float64(s.layout.cellH), animate)
}

// revealMatch brings match i into view, with room around it. A match on a
// page whose text is not read yet shows once the text arrives.
func (s *Screen) revealMatch(i int) {
	if i < 0 || i >= len(s.matches) {
		return
	}
	m := s.matches[i]
	boxes := s.matchBoxes(m)
	if len(boxes) == 0 {
		s.pendingShow = i
		if s.texts[m.page] == nil {
			s.goToPage(m.page, true)
		}
		s.request()
		return
	}
	b := boxes[0]
	for _, o := range boxes[1:] {
		b = b.Union(o)
	}
	x0, y0 := s.layout.toDoc(m.page, b.X0, b.Y0)
	x1, y1 := s.layout.toDoc(m.page, b.X1, b.Y1)
	vw := float64(s.viewport.W * s.layout.cellW)
	vh := float64(s.viewport.H * s.layout.cellH)
	tx, ty := s.targetX, s.targetY
	if !s.animating {
		tx, ty = s.scrollX, s.scrollY
	}
	if y0 < ty || y1 > ty+vh {
		ty = (y0+y1)/2 - vh/3
	}
	if x0 < tx || x1 > tx+vw {
		tx = (x0+x1)/2 - vw/2
	}
	s.scrollTo(tx, ty, true)
	s.request()
}

// HandleAction runs the toolbar actions.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case findAction, outlineAction, zoomInAction, zoomOutAction, fitAction, pageAction:
	default:
		return ui.EventResult{}
	}
	if s.doc == nil || len(s.layout.pages) == 0 {
		return ui.EventResult{Handled: true}
	}
	cx, cy := float64(s.viewport.W)/2, float64(s.viewport.H)/2
	switch action.ID {
	case findAction:
		s.openFind()
		return painted
	case outlineAction:
		s.toggleOutline()
		return painted
	case zoomInAction:
		s.zoomTo(s.scale*zoomStep, cx, cy)
	case zoomOutAction:
		s.zoomTo(s.scale/zoomStep, cx, cy)
	case fitAction:
		if s.mode == fitWidth {
			s.setFit(fitPage)
		} else {
			s.setFit(fitWidth)
		}
	case pageAction:
		s.jumping, s.jumpText = true, ""
		return painted
	}
	return s.moved()
}

func (s *Screen) openFind() {
	s.finding = true
	s.outlineOpen = false
	if text := s.selectedText(); text != "" && !strings.ContainsAny(text, "\n") && len(text) < 200 {
		s.query.Text = text
		s.startSearch()
		s.refreshMarks()
	}
}

// AcceptsText lets a phone open its keyboard for the find, page and
// password rows.
func (s *Screen) AcceptsText() bool { return s.entryRow() }

// PasteActive reports whether a paste has somewhere to go.
func (s *Screen) PasteActive() bool { return !s.closed && s.AcceptsText() }

// PasteText adds pasted text to the row being typed in.
func (s *Screen) PasteText(text string) {
	text = strings.ReplaceAll(ui.PastedLineBreaks(text), "\n", " ")
	switch {
	case s.askPassword:
		s.password += text
		s.passwordErr = false
	case s.jumping:
		s.jumpText += text
	case s.finding:
		s.query.Text += text
		s.startSearch()
	}
}

// Handle takes keys, the pointer and pastes. Opening or closing an entry
// row repaints the status row it takes over.
func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	rows := s.entryRow()
	res := s.handle(ctx, evt)
	if s.entryRow() != rows {
		res.Handled = true
		res.Invalidate |= ui.InvalidatePaint
	}
	return res
}

// entryRow reports whether the top row is a row being typed in.
func (s *Screen) entryRow() bool { return s.finding || s.jumping || s.askPassword }

func (s *Screen) handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	switch evt.Kind {
	case ui.EventKey:
		return s.handleKey(ctx, evt.Key)
	case ui.EventMouseClick:
		return s.handleClick(ctx, evt.MouseClick)
	case ui.EventMouseMotion:
		return s.handleMotion(ctx)
	case ui.EventMouseRelease:
		return s.handleRelease(ctx)
	case ui.EventMouseWheel:
		return s.handleWheel(ctx, evt.MouseWheel)
	case ui.EventCustom:
		switch m := evt.Custom.(type) {
		case tea.PasteMsg:
			if s.AcceptsText() {
				s.PasteText(m.Content)
				return painted
			}
		case tea.BlurMsg:
			if s.selecting || s.panning || s.barDrag {
				s.CancelPointerCapture()
				return painted
			}
		}
	}
	return ui.EventResult{}
}

// CancelPointerCapture ends a drag.
func (s *Screen) CancelPointerCapture() {
	s.selecting, s.panning, s.barDrag = false, false, false
}

func (s *Screen) handleKey(ctx ui.EventContext, k tea.KeyPressMsg) ui.EventResult {
	s.CancelPointerCapture()
	s.notice = ""
	if ui.IsPasteChord(k) && s.AcceptsText() {
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ui.ActionTextPaste, Payload: ui.ClipboardPasteTarget(s)}}
	}
	switch {
	case s.askPassword:
		return s.passwordKey(k)
	case s.jumping:
		return s.jumpKey(k)
	case s.outlineOpen:
		if res := s.outlineKey(k); res.Handled {
			return res
		}
	case s.finding:
		if res := s.findKey(k); res.Handled {
			return res
		}
	}
	if s.doc == nil || len(s.layout.pages) == 0 {
		if k.String() == "esc" {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: CloseAction}}
		}
		return ui.EventResult{}
	}
	if ui.IsCopyChord(ui.EditorClipboardKey(k)) || k.String() == "ctrl+y" {
		return s.copySelection(ctx)
	}
	l := s.layout
	line := float64(3 * l.cellH)
	page := float64(max(1, s.viewport.H-2) * l.cellH)
	cx, cy := float64(s.viewport.W)/2, float64(s.viewport.H)/2
	switch key := k.String(); key {
	case "esc":
		if s.hasSel {
			s.clearSelection()
			return painted
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: CloseAction}}
	case "tab", "shift+tab":
		// Tab goes to the first tool the strip shows, Shift+Tab to the last.
		var shown []*viewerButton
		for _, b := range s.buttons {
			if !b.Bounds().Empty() {
				shown = append(shown, b)
			}
		}
		if len(shown) == 0 {
			return ui.EventResult{}
		}
		index := 0
		if k.Mod.Contains(tea.ModShift) {
			index = len(shown) - 1
		}
		return focusResult(shown[index].ID())
	case "ctrl+f", "/":
		s.openFind()
		return painted
	case "o":
		s.toggleOutline()
		return painted
	case "ctrl+a":
		s.selectPage(l.currentPage(s.scrollY))
		return painted
	case "n", "f3":
		s.stepMatch(true)
		return s.moved()
	case "N", "shift+n", "shift+f3":
		s.stepMatch(false)
		return s.moved()
	case "j", "down":
		s.scrollBy(0, line, true)
	case "k", "up":
		s.scrollBy(0, -line, true)
	case "h", "left":
		s.scrollBy(-line, 0, true)
	case "l", "right":
		s.scrollBy(line, 0, true)
	case "ctrl+d":
		s.scrollBy(0, page/2, true)
	case "ctrl+u":
		s.scrollBy(0, -page/2, true)
	case "pgdown", "space", " ":
		s.scrollBy(0, page, true)
	case "pgup", "shift+space":
		s.scrollBy(0, -page, true)
	case "home", "g", "ctrl+home":
		s.scrollTo(0, 0, true)
	case "end", "G", "shift+g", "ctrl+end":
		_, my := l.maxScroll()
		s.scrollTo(s.targetX, my, true)
	case "]", "ctrl+pgdown":
		s.goToPage(l.currentPage(s.scrollY)+1, true)
	case "[", "ctrl+pgup":
		s.goToPage(l.currentPage(s.scrollY)-1, true)
	case "+", "=", "ctrl+=", "ctrl++":
		s.zoomTo(s.scale*zoomStep, cx, cy)
	case "-", "_", "ctrl+-":
		s.zoomTo(s.scale/zoomStep, cx, cy)
	case "0", "ctrl+0":
		s.zoomTo(actualSize, cx, cy)
	case "w":
		s.setFit(fitWidth)
	case "f":
		s.setFit(fitPage)
	case ":", "ctrl+g":
		s.jumping, s.jumpText = true, ""
		return painted
	default:
		if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
			s.jumping, s.jumpText = true, key
			return painted
		}
		return ui.EventResult{}
	}
	return s.moved()
}

// findKey edits the find row. Keys it does not use move the view.
func (s *Screen) findKey(k tea.KeyPressMsg) ui.EventResult {
	changed := func() ui.EventResult {
		s.startSearch()
		s.refreshMarks()
		s.refreshStatus()
		return s.moved()
	}
	switch k.String() {
	case "esc":
		s.finding = false
		s.query.Text = ""
		s.startSearch()
		s.refreshMarks()
		s.refreshStatus()
		return s.moved()
	case "enter", "f3":
		s.stepMatch(true)
		return s.moved()
	case "shift+enter", "shift+f3":
		s.stepMatch(false)
		return s.moved()
	case "backspace":
		if r := []rune(s.query.Text); len(r) > 0 {
			s.query.Text = string(r[:len(r)-1])
			return changed()
		}
		return painted
	case "ctrl+u":
		s.query.Text = ""
		return changed()
	case "alt+c":
		s.query.CaseSensitive = !s.query.CaseSensitive
		return changed()
	case "alt+w":
		s.query.WholeWord = !s.query.WholeWord
		return changed()
	case "alt+r":
		s.query.Regex = !s.query.Regex
		return changed()
	case "ctrl+f":
		return painted
	}
	if k.Text != "" && k.Mod&^tea.ModShift == 0 {
		s.query.Text += k.Text
		return changed()
	}
	return ui.EventResult{}
}

func (s *Screen) jumpKey(k tea.KeyPressMsg) ui.EventResult {
	switch k.String() {
	case "esc":
		s.jumping = false
	case "enter":
		s.jumping = false
		if p, ok := s.pageByName(s.jumpText); ok {
			s.goToPage(p, true)
			return s.moved()
		}
		if s.jumpText != "" {
			s.notice = "There is no page " + s.jumpText
		}
	case "backspace":
		if r := []rune(s.jumpText); len(r) > 0 {
			s.jumpText = string(r[:len(r)-1])
		}
	default:
		if k.Text != "" && k.Mod&^tea.ModShift == 0 {
			s.jumpText += k.Text
		}
	}
	return painted
}

// pageByName finds a page by its number or by its printed label, such as
// "iv" or "A-3".
func (s *Screen) pageByName(name string) (int, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, false
	}
	for i, p := range s.info.Pages {
		if p.Label != "" && strings.EqualFold(p.Label, name) {
			return i, true
		}
	}
	if n, err := strconv.Atoi(name); err == nil && n >= 1 && n <= len(s.info.Pages) {
		return n - 1, true
	}
	return 0, false
}

func (s *Screen) passwordKey(k tea.KeyPressMsg) ui.EventResult {
	switch k.String() {
	case "esc":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: CloseAction}}
	case "enter":
		if s.password != "" && !s.opening {
			s.startOpen()
		}
	case "backspace":
		if r := []rune(s.password); len(r) > 0 {
			s.password = string(r[:len(r)-1])
		}
	default:
		if k.Text != "" && k.Mod&^tea.ModShift == 0 {
			s.password += k.Text
			s.passwordErr = false
		}
	}
	return painted
}

// viewPoint returns the document pixel under local cell (x, y).
func (s *Screen) viewPoint(x, y int) (float64, float64) {
	l := s.layout
	sx, sy := s.view()
	return float64(sx) + (float64(x-s.viewport.X)+.5)*float64(l.cellW),
		float64(sy) + (float64(y-s.viewport.Y)+.5)*float64(l.cellH)
}

func (s *Screen) handleClick(ctx ui.EventContext, click tea.MouseClickMsg) ui.EventResult {
	x, y := ctx.LocalX, ctx.LocalY
	if s.outlineOpen {
		return s.outlineClick(x, y)
	}
	if s.doc == nil || len(s.layout.pages) == 0 {
		return ui.EventResult{}
	}
	if s.barX >= 0 && x == s.barX && y >= s.viewport.Y && y < s.viewport.Y+s.viewport.H {
		s.barDrag = true
		s.barTo(y)
		res := s.moved()
		res.Action = &ui.Action{ID: "ui.capture"}
		return res
	}
	if !s.viewport.Contains(x, y) {
		return ui.EventResult{}
	}
	switch {
	case click.Button == tea.MouseMiddle, click.Button == tea.MouseRight,
		click.Button == tea.MouseLeft && click.Mod.Contains(tea.ModShift|tea.ModAlt):
		s.panning, s.panX, s.panY = true, x, y
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.capture"}}
	case click.Button != tea.MouseLeft:
		return ui.EventResult{}
	}
	now := s.now()
	if now.Sub(s.lastClick) < doubleClick && s.clickAt == [2]int{x, y} {
		s.clicks++
	} else {
		s.clicks = 1
	}
	s.lastClick, s.clickAt = now, [2]int{x, y}
	px, py := s.viewPoint(x, y)
	page, ux, uy, ok := s.layout.toPage(px, py)
	if s.clicks == 1 && ok {
		if res, hit := s.followLink(page, ux, uy); hit {
			return res
		}
	}
	pt := s.texts[page]
	if !ok || pt == nil || pt.text == nil {
		// Away from text a drag moves the view, as a finger does.
		s.clearSelection()
		s.panning, s.panX, s.panY = true, x, y
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.capture"}, Invalidate: ui.InvalidatePaint}
	}
	i := nearestRune(pt.text, ux, uy)
	switch s.clicks {
	case 1:
		s.selFrom, s.selTo, s.hasSel, s.selecting = textPos{page, i}, textPos{page, i}, false, true
	case 2:
		a, b := wordAround(pt.text.Text, i)
		s.selFrom, s.selTo, s.hasSel, s.selecting = textPos{page, a}, textPos{page, b}, b > a, true
	default:
		a, b := lineAround(pt.text, i)
		s.selFrom, s.selTo, s.hasSel, s.selecting = textPos{page, a}, textPos{page, b}, b > a, true
		s.clicks = 3
	}
	s.marksVersion++
	s.refreshMarks()
	return s.moved()
}

// followLink opens a link at a page point: a place in the document goes
// there, a web address goes to the shell, which asks before it opens.
func (s *Screen) followLink(page int, x, y float64) (ui.EventResult, bool) {
	pt := s.texts[page]
	if pt == nil || pt.text == nil {
		return ui.EventResult{}, false
	}
	for _, link := range pt.text.Links {
		for _, b := range link.Boxes {
			if !b.Contains(x, y) {
				continue
			}
			if link.URL != "" {
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: ui.WebLinkActionID, Payload: link.URL}}, true
			}
			if link.Page >= 0 {
				s.goToPlace(link.Page, link.Y, true)
				return s.moved(), true
			}
		}
	}
	return ui.EventResult{}, false
}

func (s *Screen) handleMotion(ctx ui.EventContext) ui.EventResult {
	x, y := ctx.LocalX, ctx.LocalY
	switch {
	case s.barDrag:
		s.barTo(y)
		return s.moved()
	case s.panning:
		dx, dy := x-s.panX, y-s.panY
		s.panX, s.panY = x, y
		if dx == 0 && dy == 0 {
			return ui.EventResult{Handled: true}
		}
		s.scrollBy(-float64(dx*s.layout.cellW), -float64(dy*s.layout.cellH), false)
		return s.moved()
	case s.selecting:
		// Dragging past the top or bottom edge scrolls.
		if y < s.viewport.Y {
			s.scrollBy(0, -float64(2*s.layout.cellH), false)
		} else if y >= s.viewport.Y+s.viewport.H {
			s.scrollBy(0, float64(2*s.layout.cellH), false)
		}
		px, py := s.viewPoint(min(max(x, s.viewport.X), s.viewport.X+s.viewport.W-1),
			min(max(y, s.viewport.Y), s.viewport.Y+s.viewport.H-1))
		page, ux, uy, _ := s.layout.toPage(px, py)
		pt := s.texts[page]
		if pt == nil || pt.text == nil {
			return s.moved()
		}
		to := textPos{page, nearestRune(pt.text, ux, uy)}
		if s.clicks == 2 {
			// Extend by whole words.
			a, b := wordAround(pt.text.Text, to.index)
			if from, _ := orderPos(s.selFrom, to); from == to {
				to.index = a
			} else {
				to.index = b
			}
		}
		if s.clicks == 1 && to.index >= s.selFrom.index && to.page == s.selFrom.page {
			to.index++
		}
		s.selTo = to
		s.hasSel = s.selFrom != s.selTo
		s.marksVersion++
		s.refreshMarks()
		return s.moved()
	}
	return ui.EventResult{}
}

func (s *Screen) handleRelease(_ ui.EventContext) ui.EventResult {
	if !s.selecting && !s.panning && !s.barDrag {
		return ui.EventResult{}
	}
	s.CancelPointerCapture()
	return s.moved()
}

func (s *Screen) handleWheel(ctx ui.EventContext, wheel tea.MouseWheelMsg) ui.EventResult {
	if s.outlineOpen {
		return s.outlineWheel(wheel)
	}
	if s.doc == nil || len(s.layout.pages) == 0 || !s.viewport.Contains(ctx.LocalX, ctx.LocalY) && ctx.LocalX != s.barX {
		return ui.EventResult{}
	}
	l := s.layout
	step := float64(3 * l.cellH)
	horizontal := float64(6 * l.cellW)
	if wheel.Mod.Contains(tea.ModCtrl) {
		ax, ay := float64(ctx.LocalX-s.viewport.X)+.5, float64(ctx.LocalY-s.viewport.Y)+.5
		switch wheel.Button {
		case tea.MouseWheelUp:
			s.zoomTo(s.scale*1.1, ax, ay)
		case tea.MouseWheelDown:
			s.zoomTo(s.scale/1.1, ax, ay)
		default:
			return ui.EventResult{}
		}
		return s.moved()
	}
	shift := wheel.Mod.Contains(tea.ModShift)
	switch {
	case wheel.Button == tea.MouseWheelUp && !shift:
		s.scrollBy(0, -step, true)
	case wheel.Button == tea.MouseWheelDown && !shift:
		s.scrollBy(0, step, true)
	case wheel.Button == tea.MouseWheelLeft, wheel.Button == tea.MouseWheelUp && shift:
		s.scrollBy(-horizontal, 0, true)
	case wheel.Button == tea.MouseWheelRight, wheel.Button == tea.MouseWheelDown && shift:
		s.scrollBy(horizontal, 0, true)
	default:
		return ui.EventResult{}
	}
	return s.moved()
}

// barTo scrolls so the scrollbar thumb centres on view row y.
func (s *Screen) barTo(y int) {
	v := s.viewport
	_, my := s.layout.maxScroll()
	f := (float64(y-v.Y) + .5) / float64(max(1, v.H))
	s.scrollTo(s.targetX, math.Max(0, math.Min(1, f))*my, false)
}

// nearestRune returns the rune of a page's text nearest a page point: the
// rune under it, or the nearest on the same line, or the nearest at all.
func nearestRune(t *pdfdoc.PageText, x, y float64) int {
	best, bestD := 0, math.Inf(1)
	for i, b := range t.Boxes {
		if b.Empty() {
			continue
		}
		if b.Contains(x, y) {
			if x > (b.X0+b.X1)/2 {
				return i + 1
			}
			return i
		}
		dy := 0.0
		if y < b.Y0 {
			dy = b.Y0 - y
		} else if y > b.Y1 {
			dy = y - b.Y1
		}
		dx := 0.0
		if x < b.X0 {
			dx = b.X0 - x
		} else if x > b.X1 {
			dx = x - b.X1
		}
		d := dy*1000 + dx
		if d < bestD {
			best, bestD = i, d
			if x > b.X1 {
				best = i + 1
			}
		}
	}
	return min(best, len(t.Boxes))
}

// wordAround returns the word around rune i.
func wordAround(r []rune, i int) (int, int) {
	if len(r) == 0 {
		return 0, 0
	}
	i = min(max(0, i), len(r)-1)
	word := func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' }
	if !word(r[i]) {
		return i, i + 1
	}
	a, b := i, i
	for a > 0 && word(r[a-1]) {
		a--
	}
	for b < len(r) && word(r[b]) {
		b++
	}
	return a, b
}

// lineAround returns the line of text around rune i.
func lineAround(t *pdfdoc.PageText, i int) (int, int) {
	r := t.Text
	if len(r) == 0 {
		return 0, 0
	}
	i = min(max(0, i), len(r)-1)
	a, b := i, i
	for a > 0 && r[a-1] != '\n' {
		a--
	}
	for b < len(r) && r[b] != '\n' {
		b++
	}
	return a, b
}

func (s *Screen) clearSelection() {
	if !s.hasSel && !s.selecting {
		return
	}
	s.hasSel, s.selecting = false, false
	s.marksVersion++
	s.refreshMarks()
}

func (s *Screen) selectPage(page int) {
	pt := s.texts[page]
	if pt == nil || pt.text == nil {
		return
	}
	s.selFrom, s.selTo = textPos{page, 0}, textPos{page, len(pt.text.Text)}
	s.hasSel = s.selTo.index > 0
	s.marksVersion++
	s.refreshMarks()
}

// selectedText returns the selected text, or "" when nothing is selected
// or a page in it is not read yet.
func (s *Screen) selectedText() string {
	if !s.hasSel {
		return ""
	}
	from, to := orderPos(s.selFrom, s.selTo)
	var b strings.Builder
	for page := from.page; page <= to.page; page++ {
		pt := s.texts[page]
		if pt == nil || pt.text == nil {
			return ""
		}
		r := pt.text.Text
		start, end := 0, len(r)
		if page == from.page {
			start = min(from.index, len(r))
		}
		if page == to.page {
			end = min(to.index, len(r))
		}
		if page > from.page {
			b.WriteString("\n\n")
		}
		if start < end {
			b.WriteString(string(r[start:end]))
		}
	}
	return b.String()
}

func (s *Screen) copySelection(ctx ui.EventContext) ui.EventResult {
	text := s.selectedText()
	if text == "" {
		if s.hasSel {
			s.notice = "The selected pages are still being read"
		}
		return painted
	}
	res := painted
	res.Cmd = ctx.CopyText(text)
	s.notice = "Copied"
	return res
}
