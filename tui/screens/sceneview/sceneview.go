// Package sceneview provides an interactive 3D scene pane. The user turns,
// moves and zooms the view with the pointer or the keyboard. Frames are drawn
// by scene3d on a worker goroutine and shown as Kitty or Sixel images, or as
// a cell preview when the terminal draws no images.
package sceneview

import (
	"math"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/scene3d"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	// CloseAction asks the shell to close this pane. The Screen never closes
	// itself; the owner calls Close when it unmounts the pane.
	CloseAction = "sceneview.close"

	resetAction   = "sceneview.reset"
	zoomOutAction = "sceneview.zoom-out"
	zoomInAction  = "sceneview.zoom-in"
	styleAction   = "sceneview.style"
)

// Motion and frame budgets.
const (
	// burstGap separates input steps: a wheel or key step less than this
	// after the previous one continues a burst and draws a motion frame.
	burstGap = settleDelay
	// sixelMotionPixels bounds a Sixel frame that changes on every motion
	// step. The terminal writer sends a Sixel image at the full pixel size of
	// its cells, so a larger pane shows the cell preview while it moves.
	// This is the shell's limit for moving Sixel images.
	sixelMotionPixels = 640_000
	// fullPixels bounds a frame at full detail. The terminal scales it to
	// the pane.
	fullPixels = 4_000_000
	// zoomStep is the zoom factor of one wheel notch or key press.
	zoomStep = 1.2
	// keyTurn is the angle of one arrow key press, in radians.
	keyTurn = math.Pi / 12
)

type dragMode uint8

const (
	dragNone dragMode = iota
	dragOrbit
	dragRoll
	dragPan
)

// Screen shows one scene3d.Scene. It owns the camera and the view options;
// a worker goroutine owns drawing. The scene must not change after SetScene.
type Screen struct {
	ui.Base
	tokens *ui.TokenSet
	worker *frameWorker
	now    func() time.Time

	scene    *scene3d.Scene
	camera   scene3d.Camera
	style    scene3d.Style
	axes     bool
	graphics tea.ImageProtocol
	// cellWidth and cellHeight are the measured cell size in pixels; zero
	// when the terminal did not report it.
	cellWidth, cellHeight int
	viewport              ui.Rect

	generation uint64 // the newest requested view
	installed  uint64 // the view the picture shows
	floor      uint64 // frames older than this show another scene
	shown      *frame
	requested  requestKey
	lastStep   time.Time
	closed     bool

	drag         dragMode
	dragX, dragY int

	status, tabTitle string
	// The status row stands above a figure in a notebook and scrolls with it.
	// The shell's header shows the status of a scene in a tab.
	statusRow, statusRoom int
	buttons               [4]*sceneButton
	children              []panelchrome.ViewerTool
	strip                 panelchrome.ViewerStrip
}

// requestKey is the state other than the camera that a frame depends on.
type requestKey struct {
	cols, rows            int
	protocol              tea.ImageProtocol
	cellWidth, cellHeight int
	background            cell.Color
	style                 scene3d.Style
	axes                  bool
	scene                 *scene3d.Scene
}

var (
	_ ui.Component               = (*Screen)(nil)
	_ ui.ActionHandler           = (*Screen)(nil)
	_ ui.PointerCaptureCanceller = (*Screen)(nil)
	_ ui.ImagePlacer             = (*Screen)(nil)
)

// New returns an empty scene pane. post delivers finished frames from the
// worker goroutine; the owner passes each FrameMsg back with Apply.
func New(th *theme.Theme, id ui.ComponentID, post func(tea.Msg)) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	if post == nil {
		post = func(tea.Msg) {}
	}
	s := &Screen{Base: ui.NewBase(id), tokens: ui.NewTokenSet(th), worker: newFrameWorker(post),
		now: time.Now, graphics: tea.ImageNone, axes: true}
	for i, spec := range []struct{ segment, label, shortcut, icon, fallback, action string }{
		{"reset", "Reset view", "0", "", "0", resetAction},
		{"zoom-out", "Zoom out", "-", "", "-", zoomOutAction},
		{"zoom-in", "Zoom in", "+", "", "+", zoomInAction},
		{"style", "Change style", "W", "", "W", styleAction},
	} {
		b := &sceneButton{ViewerButton: panelchrome.NewViewerButton(ui.NewID(id, spec.segment), id, spec.action,
			spec.label, spec.shortcut, spec.icon, spec.fallback), owner: s}
		switch spec.action {
		case zoomOutAction, zoomInAction:
			b.SetTouchGroup(panelchrome.MouseOnly)
		}
		s.buttons[i] = b
		s.children = append(s.children, b)
	}
	s.SetTokens(s.tokens)
	s.refreshStatus()
	return s
}

// SetScene shows s from its initial view. Passing nil clears the pane. The
// caller must not change s afterwards: the worker reads it while drawing.
func (s *Screen) SetScene(scene *scene3d.Scene) {
	s.scene = scene
	s.camera = scene3d.NewCamera(scene)
	s.shown, s.installed, s.floor = nil, 0, s.generation+1
	s.CancelPointerCapture()
	s.refreshStatus()
	s.request(false)
}

// ReplaceScene shows a new version of the scene, as after its file changed
// on disk. The current view stays; Reset goes to the first view of the new
// scene. The picture of the old scene stays until the first frame of the new
// one arrives, so the pane does not flash. Passing nil clears the pane. The
// caller must not change scene afterwards.
func (s *Screen) ReplaceScene(scene *scene3d.Scene) {
	if scene == nil || s.scene == nil {
		s.SetScene(scene)
		return
	}
	s.scene = scene
	s.camera.Rehome(scene3d.NewCamera(scene))
	s.floor = s.generation + 1
	s.refreshStatus()
	s.request(false)
}

// Scene returns the scene the pane shows.
func (s *Screen) Scene() *scene3d.Scene { return s.scene }

// Camera returns the current view.
func (s *Screen) Camera() scene3d.Camera { return s.camera }

// SetImageGraphics sets measured cell pixels and confirmed protocol support.
// It reports whether inputs changed, so callers can invalidate their Host.
// Unknown cell geometry always uses the cell preview.
func (s *Screen) SetImageGraphics(protocol tea.ImageProtocol, cellWidth, cellHeight int) bool {
	cellWidth, cellHeight = max(0, cellWidth), max(0, cellHeight)
	if s.graphics == protocol && s.cellWidth == cellWidth && s.cellHeight == cellHeight {
		return false
	}
	s.graphics, s.cellWidth, s.cellHeight = protocol, cellWidth, cellHeight
	s.CancelPointerCapture()
	s.refreshStatus()
	s.request(false)
	return true
}

// Apply installs a finished frame when it is from this screen and newer than
// the frame shown. A full-detail frame also replaces the motion frame of the
// same view. It reports whether the pane must paint again.
func (s *Screen) Apply(msg FrameMsg) bool {
	if s.closed || msg.ID != s.ID() || msg.frame == nil || msg.Generation > s.generation ||
		msg.Generation < s.installed || msg.Generation < s.floor {
		return false
	}
	if msg.Generation == s.installed && s.shown != nil && (s.shown.detail || !msg.frame.detail) {
		return false
	}
	s.shown, s.installed = msg.frame, msg.Generation
	s.refreshStatus()
	return true
}

// Close stops the worker. Frames that arrive later are ignored.
func (s *Screen) Close() {
	s.closed = true
	s.worker.close()
}

// SetTabTitle tells the scene that a tab shows it under this title. The
// status then has no row and does not repeat the title. Notebook figures keep
// both.
func (s *Screen) SetTabTitle(title string) { s.tabTitle = title }

// Status describes the scene.
func (s *Screen) Status() string {
	if s.tabTitle != "" && s.scene != nil && s.tabTitle == s.scene.Title {
		return strings.TrimPrefix(s.status, s.tabTitle+" · ")
	}
	return s.status
}

// Notice returns no message: a scene's actions show their own result.
func (s *Screen) Notice() (text string, attention bool) { return "", false }

// SetTokens applies theme tokens. A new background draws a new frame; the
// same tokens again, as a shell sets them on every layout, draw nothing.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	s.tokens = tokens
	for _, b := range s.buttons {
		b.SetTokens(tokens)
	}
	if s.key() != s.requested {
		s.request(false)
	}
}

// Children returns the toolbar buttons.
func (s *Screen) Children() []ui.Component { return s.strip.Children() }

// Measure fills the space it is given.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the scene beside the tool strip. A new
// size draws a new frame; a burst of sizes, as in a divider drag, draws
// motion frames until it settles.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.LayoutSlice(ctx, r, 0, r.H)
}

// LayoutSlice mounts only the visible rows of a figure. Its projection and
// camera use the full height; scrolling changes neither the request nor the
// image identity. A negative viewport origin maps local input to scene pixels.
func (s *Screen) LayoutSlice(ctx ui.LayoutContext, r ui.Rect, first, height int) {
	r.W, r.H = max(0, r.W), max(0, r.H)
	if r != s.Bounds() {
		s.CancelPointerCapture()
	}
	s.SetBounds(r)
	body := s.strip.Layout(ctx, s.ID(), s.tokens, ui.Rect{W: r.W, H: r.H}, s.children)
	_, inner := ui.ContentInset(body.W, s.tokens.PadLR())
	top := 0
	if s.statusRow, s.statusRoom = -first, 0; s.tabTitle == "" {
		top, s.statusRoom = min(1, height), inner
	}
	s.viewport = ui.Rect{X: body.X, Y: top - first, W: body.W, H: max(0, height-top)}
	if s.key() != s.requested {
		s.request(s.step())
	}
}

// pixelSize returns the pane's size in pixels at full detail and the
// measured cell size, or 1 × 2 per cell when the terminal did not report it.
func (s *Screen) pixelSize() (w, h, cw, ch int) {
	cw, ch = s.cellWidth, s.cellHeight
	if cw <= 0 || ch <= 0 {
		cw, ch = 1, 2
	}
	return s.viewport.W * cw, s.viewport.H * ch, cw, ch
}

func (s *Screen) background() cell.Color { return s.tokens.Color(ui.ColorBg) }

func (s *Screen) key() requestKey {
	return requestKey{cols: s.viewport.W, rows: s.viewport.H, protocol: s.graphics, cellWidth: s.cellWidth,
		cellHeight: s.cellHeight, background: s.background(), style: s.style, axes: s.axes, scene: s.scene}
}

// native reports whether the terminal can draw a frame of the whole view.
func (s *Screen) native() bool {
	g := ui.ImageGraphics{Protocol: s.graphics, CellWidth: s.cellWidth, CellHeight: s.cellHeight}
	if g.Protocol != tea.ImageKitty && g.Protocol != tea.ImageSixel || g.CellWidth <= 0 || g.CellHeight <= 0 || s.viewport.Empty() {
		return false
	}
	return g.Protocol != tea.ImageSixel || tea.SixelSizeSupported(s.viewport.W, s.viewport.H, g.CellWidth, g.CellHeight)
}

// step records a wheel, key or resize step and reports whether it continues
// a burst, which draws motion frames.
func (s *Screen) step() bool {
	now := s.now()
	gap := now.Sub(s.lastStep)
	burst := !s.lastStep.IsZero() && gap >= 0 && gap < burstGap
	s.lastStep = now
	return burst
}

// request asks the worker for the current view. The worker drops older
// requests it has not started, so a fast drag never queues frames.
func (s *Screen) request(motion bool) {
	if s.worker == nil || s.closed {
		return
	}
	s.requested = s.key()
	if s.scene == nil || s.viewport.Empty() {
		return
	}
	s.generation++
	w, h, _, ch := s.pixelSize()
	native := s.native()
	req := frameRequest{
		id: s.ID(), generation: s.generation, scene: s.scene, camera: s.camera,
		protocol: s.graphics, native: native, cols: s.viewport.W, rows: s.viewport.H, motion: motion,
		previewWidth: s.viewport.W, previewHeight: s.viewport.H * 2,
		options: scene3d.Options{Width: w, Height: h, MaxPixels: fullPixels, Background: rendering.CellPixelColor(s.background()),
			Style: s.style, Axes: s.axes, Scale: math.Max(.5, float64(ch)/16)},
	}
	if native {
		// Half the pixel density on each axis while the view moves.
		req.motionPixels = max(1, w*h/4)
		if s.graphics == tea.ImageSixel {
			if w*h > sixelMotionPixels {
				req.motionPixels = 0
			}
		}
	}
	s.worker.submit(req)
}

// shownNative reports whether the shown frame paints as terminal image
// placeholders: it was drawn natively for the current protocol and grid.
func (s *Screen) shownNative() bool {
	if s.shown == nil || s.shown.picture == nil {
		return false
	}
	p := s.shown.picture
	g := ui.ImageGraphics{Protocol: s.graphics, CellWidth: s.cellWidth, CellHeight: s.cellHeight}
	return p.Cols == s.viewport.W && p.Rows == s.viewport.H && s.shown.protocol == s.graphics && g.Native(p)
}

// AppendImagePlacements publishes the frame when the terminal draws it.
func (s *Screen) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if s.viewport.Y < s.Bounds().H && s.viewport.Y+s.viewport.H > 0 && s.shownNative() {
		g := ui.ImageGraphics{Protocol: s.graphics, CellWidth: s.cellWidth, CellHeight: s.cellHeight}
		out = append(out, g.Placement(s.shown.picture))
	}
	return out
}

// Paint draws a figure's status row, the frame and the empty or loading
// message.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	bg := s.background()
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	ox, oy = ox+r.X, oy+r.Y
	pad, inner := ui.ContentInset(s.viewport.W, s.tokens.PadLR())
	pad += s.viewport.X
	muted := s.tokens.Color(ui.ColorMuted)
	if s.statusRoom > 0 && s.scene != nil && s.statusRow >= 0 && s.statusRow < r.H {
		buf.WriteString(ox+pad, oy+s.statusRow, rendering.TruncateVisual(s.status, s.statusRoom, "…"), muted, bg, 0)
	}
	v := s.viewport
	if v.Empty() {
		return
	}
	message := ""
	switch {
	case s.scene == nil:
		message = "No 3D scene"
	case s.shown == nil:
		message = "Drawing the scene"
	}
	if message != "" {
		if y := v.Y + v.H/2; y >= 0 && y < r.H {
			buf.WriteString(ox+pad, oy+y, rendering.TruncateVisual(message, inner, "…"), muted, bg, 0)
		}
		return
	}
	p := s.shown.picture
	native := s.shownNative()
	for row := max(0, -v.Y); row < min(p.Rows, v.H, r.H-v.Y); row++ {
		p.PaintRow(buf, ox+v.X, oy+v.Y+row, row, v.W, native, bg)
	}
}

func (s *Screen) refreshStatus() {
	if s.scene == nil {
		s.status = "No 3D scene"
		s.setButtons(false)
		return
	}
	var parts []string
	if s.scene.Title != "" {
		parts = append(parts, s.scene.Title)
	}
	if n := s.scene.TriangleCount(); n > 0 {
		parts = append(parts, count(n, "triangle"))
	}
	if n := s.scene.PointCount(); n > 0 {
		parts = append(parts, count(n, "point"))
	}
	if n := s.scene.SegmentCount(); n > 0 && s.scene.TriangleCount() == 0 {
		parts = append(parts, count(n, "line segment"))
	}
	if s.style != scene3d.Solid {
		parts = append(parts, s.style.String())
	}
	if s.shown != nil && !s.shownNative() && s.graphics != tea.ImageNone {
		parts = append(parts, "Reduced detail")
	}
	if len(s.scene.Unsupported) > 0 {
		parts = append(parts, "Not shown: "+strings.Join(s.scene.Unsupported, ", "))
	}
	s.status = strings.Join(parts, " · ")
	s.setButtons(true)
	home := s.camera
	home.Reset()
	s.buttons[0].SetDisabled(home == s.camera)
	for i, factor := range []float64{1 / zoomStep, zoomStep} {
		next := s.camera
		next.Zoom(factor)
		s.buttons[i+1].SetDisabled(next.Distance == s.camera.Distance)
	}
	switch s.style.Next() {
	case scene3d.Solid:
		s.buttons[3].SetPresentation("Show solid faces", "\uf1b2", "S")
	case scene3d.SolidAndWireframe:
		s.buttons[3].SetPresentation("Show faces and edges", "\uf1b3", "E")
	case scene3d.Wireframe:
		s.buttons[3].SetPresentation("Show wireframe", "\uf0ce", "W")
	}
}

func (s *Screen) setButtons(enabled bool) {
	for _, b := range s.buttons {
		b.SetDisabled(!enabled)
	}
}

// count writes n with thousands separators and the noun in the right number.
func count(n int, noun string) string {
	digits := strconv.Itoa(n)
	var b strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	if n != 1 {
		noun += "s"
	}
	return b.String() + " " + noun
}

// changed returns the result of an input that moved the view.
func (s *Screen) changed(motion bool) ui.EventResult {
	s.request(motion)
	s.refreshStatus()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

// HandleAction runs the toolbar actions.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if s.scene == nil {
		switch action.ID {
		case resetAction, zoomInAction, zoomOutAction, styleAction:
			return ui.EventResult{Handled: true}
		}
		return ui.EventResult{}
	}
	switch action.ID {
	case resetAction:
		s.CancelPointerCapture()
		s.camera.Reset()
		return s.changed(false)
	case zoomInAction:
		s.camera.Zoom(zoomStep)
		return s.changed(s.step())
	case zoomOutAction:
		s.camera.Zoom(1 / zoomStep)
		return s.changed(s.step())
	case styleAction:
		s.style = s.style.Next()
		return s.changed(false)
	}
	return ui.EventResult{}
}

// orbitBy turns the view for a pointer move of dx, dy cells: a drag across
// the shorter side of the view turns it half a circle.
func (s *Screen) orbitBy(dx, dy float64) {
	w, h, cw, ch := s.pixelSize()
	k := math.Pi / float64(max(1, min(w, h)))
	s.camera.Orbit(-dx*float64(cw)*k, dy*float64(ch)*k)
}

// rollBy turns the picture with the pointer around the middle of the view.
func (s *Screen) rollBy(x, y, dx, dy float64) {
	_, _, cw, ch := s.pixelSize()
	cx, cy := float64(s.viewport.X)+float64(s.viewport.W)/2, float64(s.viewport.Y)+float64(s.viewport.H)/2
	angle := func(x, y float64) float64 { return math.Atan2((y+.5-cy)*float64(ch), (x+.5-cx)*float64(cw)) }
	s.camera.Roll(math.Remainder(angle(x, y)-angle(x-dx, y-dy), 2*math.Pi))
}

func (s *Screen) panBy(dx, dy float64) {
	w, h, cw, ch := s.pixelSize()
	s.camera.Pan(dx*float64(cw), dy*float64(ch), w, h)
}

// zoomAt keeps what is at (x, y), in cells, in place.
func (s *Screen) zoomAt(factor, x, y float64) {
	w, h, cw, ch := s.pixelSize()
	s.camera.ZoomAt(factor, (x-float64(s.viewport.X))*float64(cw), (y-float64(s.viewport.Y))*float64(ch), w, h)
}

// Handle turns, moves and zooms the view.
func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	switch evt.Kind {
	case ui.EventKey:
		return s.handleKey(ctx, evt.Key)
	case ui.EventMouseClick:
		if s.scene == nil || !s.viewport.Contains(ctx.LocalX, ctx.LocalY) {
			return ui.EventResult{}
		}
		switch click := evt.MouseClick; {
		case click.Button == tea.MouseLeft && click.Mod.Contains(tea.ModShift),
			click.Button == tea.MouseRight, click.Button == tea.MouseMiddle:
			s.drag = dragPan
		case click.Button == tea.MouseLeft && click.Mod.Contains(tea.ModCtrl):
			s.drag = dragRoll
		case click.Button == tea.MouseLeft:
			s.drag = dragOrbit
		default:
			return ui.EventResult{}
		}
		s.dragX, s.dragY = ctx.LocalX, ctx.LocalY
		// The host captures a left press itself. Ask it to capture the
		// other buttons too, so a drag that ends outside the pane still
		// ends.
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.capture"}}
	case ui.EventMouseMotion, ui.EventMouseRelease:
		if s.drag == dragNone {
			return ui.EventResult{}
		}
		dx, dy := ctx.LocalX-s.dragX, ctx.LocalY-s.dragY
		s.dragX, s.dragY = ctx.LocalX, ctx.LocalY
		if (dx != 0 || dy != 0) && (evt.Kind == ui.EventMouseMotion || s.viewport.Contains(ctx.LocalX, ctx.LocalY)) {
			switch s.drag {
			case dragOrbit:
				s.orbitBy(float64(dx), float64(dy))
			case dragRoll:
				s.rollBy(float64(ctx.LocalX), float64(ctx.LocalY), float64(dx), float64(dy))
			default:
				s.panBy(float64(dx), float64(dy))
			}
		} else if evt.Kind == ui.EventMouseMotion {
			return ui.EventResult{Handled: true}
		}
		if evt.Kind == ui.EventMouseMotion {
			return s.changed(true)
		}
		s.CancelPointerCapture()
		// Draw the final view at full detail now, not after the settle delay.
		return s.changed(false)
	case ui.EventMouseWheel:
		if s.scene == nil || !s.viewport.Contains(ctx.LocalX, ctx.LocalY) {
			return ui.EventResult{}
		}
		factor := zoomStep
		switch evt.MouseWheel.Button {
		case tea.MouseWheelUp:
		case tea.MouseWheelDown:
			factor = 1 / zoomStep
		default:
			return ui.EventResult{}
		}
		s.zoomAt(factor, float64(ctx.LocalX)+.5, float64(ctx.LocalY)+.5)
		return s.changed(s.step())
	case ui.EventCustom:
		if _, ok := evt.Custom.(tea.BlurMsg); ok && s.drag != dragNone {
			s.CancelPointerCapture()
			s.request(false)
		}
	}
	return ui.EventResult{}
}

func (s *Screen) handleKey(ctx ui.EventContext, key tea.KeyPressMsg) ui.EventResult {
	if s.drag != dragNone {
		s.CancelPointerCapture()
	}
	k := key.String()
	switch k {
	case "esc":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: CloseAction}}
	case "tab", "shift+tab":
		return s.strip.Tab(s.ID(), key.Mod.Contains(tea.ModShift))
	case "+", "=":
		return s.HandleAction(ctx, ui.Action{ID: zoomInAction})
	case "-", "_":
		return s.HandleAction(ctx, ui.Action{ID: zoomOutAction})
	case "0", "r":
		return s.HandleAction(ctx, ui.Action{ID: resetAction})
	case "w":
		return s.HandleAction(ctx, ui.Action{ID: styleAction})
	case "a":
		if s.scene == nil {
			return ui.EventResult{Handled: true}
		}
		s.axes = !s.axes
		return s.changed(false)
	}
	if s.scene == nil {
		return ui.EventResult{}
	}
	w, h, _, _ := s.pixelSize()
	panX, panY := float64(w)/10, float64(h)/10
	switch k {
	case "left", "h":
		s.camera.Orbit(keyTurn, 0)
	case "right", "l":
		s.camera.Orbit(-keyTurn, 0)
	case "up", "k":
		s.camera.Orbit(0, keyTurn)
	case "down", "j":
		s.camera.Orbit(0, -keyTurn)
	case ",":
		s.camera.Roll(-keyTurn)
	case ".":
		s.camera.Roll(keyTurn)
	case "shift+left":
		s.camera.Pan(-panX, 0, w, h)
	case "shift+right":
		s.camera.Pan(panX, 0, w, h)
	case "shift+up":
		s.camera.Pan(0, -panY, w, h)
	case "shift+down":
		s.camera.Pan(0, panY, w, h)
	default:
		return ui.EventResult{}
	}
	return s.changed(s.step())
}

// CancelPointerCapture ends a drag.
func (s *Screen) CancelPointerCapture() { s.drag = dragNone }

// Semantics describes the pane and how to use it.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "3D scene", Value: s.status,
		Description: "Drag to turn the view in any direction. Ctrl+drag or comma and period turn the picture. Right-drag or Shift+drag moves it. Wheel or plus and minus zoom. " +
			"Arrows turn and Shift+arrows move. 0 resets the view. W changes the style. A shows or hides the axes."}
}

// sceneButton keeps the view's keys working while a toolbar button has focus.
type sceneButton struct {
	*panelchrome.ViewerButton
	owner *Screen
}

// Handle moves focus along the toolbar with Tab and gives other keys to the
// view first.
func (b *sceneButton) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		if evt.Key.Code == tea.KeyTab {
			return b.owner.strip.Tab(b.ID(), evt.Key.Mod.Contains(tea.ModShift))
		}
		if evt.Key.Code != tea.KeyEnter && evt.Key.Code != tea.KeySpace {
			if result := b.owner.Handle(ctx, evt); result.Handled {
				return result
			}
		}
	}
	return b.ViewerButton.Handle(ctx, evt)
}

// Tools returns the screen's tool strip.
func (s *Screen) Tools() *panelchrome.ViewerStrip { return &s.strip }
