package sceneview

import (
	"image/color"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/tui/scene3d"
	"crude/tui/surface"
	"crude/tui/ui"
)

// frames collects what the worker posts.
type frames chan FrameMsg

func (f frames) post(msg tea.Msg) {
	if m, ok := msg.(FrameMsg); ok {
		f <- m
	}
}

// next waits for the next frame.
func (f frames) next(t *testing.T) FrameMsg {
	t.Helper()
	select {
	case m := <-f:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no frame arrived")
		return FrameMsg{}
	}
}

// settle applies frames until a full-detail frame of the newest view is
// shown.
func settle(t *testing.T, s *Screen, f frames) {
	t.Helper()
	for {
		m := f.next(t)
		s.Apply(m)
		if m.Generation == s.generation && m.frame.detail {
			return
		}
	}
}

func cube() *scene3d.Scene {
	m := &scene3d.Mesh{Name: "cube", Color: color.RGBA{R: 200, G: 120, B: 40, A: 255}}
	for i := range 8 {
		m.Positions = append(m.Positions, scene3d.Vec3{X: float64(i & 1), Y: float64(i >> 1 & 1), Z: float64(i >> 2 & 1)})
	}
	for _, q := range [][4]uint32{{0, 1, 3, 2}, {4, 6, 7, 5}, {0, 4, 5, 1}, {2, 3, 7, 6}, {0, 2, 6, 4}, {1, 5, 7, 3}} {
		m.Triangles = append(m.Triangles, [3]uint32{q[0], q[1], q[2]}, [3]uint32{q[0], q[2], q[3]})
	}
	return &scene3d.Scene{Title: "Cube", Meshes: []*scene3d.Mesh{m}, Unsupported: []string{"cone"}}
}

func mount(t *testing.T, w, h int) (*Screen, *ui.Host, frames) {
	t.Helper()
	f := make(frames, 64)
	s := New(nil, "pane/scene", f.post)
	t.Cleanup(s.Close)
	host := ui.NewHost(nil, s)
	host.Resize(w, h)
	host.Layout()
	host.Focus(s.ID())
	return s, host, f
}

func paint(host *ui.Host, w, h int) *surface.CellBuffer {
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	return buf
}

func text(buf *surface.CellBuffer) string {
	var out strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Content != "" {
				out.WriteString(c.Content)
			} else if c.Char != 0 {
				out.WriteRune(c.Char)
			}
		}
		out.WriteByte('\n')
	}
	return out.String()
}

func TestEmptyAndLoadingStatesAndStatusLine(t *testing.T) {
	s, host, f := mount(t, 60, 12)
	if got := text(paint(host, 60, 12)); !strings.Contains(got, "No 3D scene") {
		t.Fatalf("empty pane:\n%s", got)
	}
	s.SetScene(cube())
	if got := text(paint(host, 60, 12)); !strings.Contains(got, "Drawing the scene") {
		t.Fatalf("loading pane:\n%s", got)
	}
	settle(t, s, f)
	if s.Status() != "Cube · 12 triangles · Not shown: cone" {
		t.Fatalf("status %q", s.Status())
	}
	got := text(paint(host, 60, 12))
	if !strings.Contains(got, "Cube · 12") || strings.Contains(got, "Drawing") || !strings.ContainsRune(got, '▀') {
		t.Fatalf("drawn pane:\n%s", got)
	}
	if count(1234567, "triangle") != "1,234,567 triangles" || count(1, "point") != "1 point" {
		t.Fatal("count formatting")
	}
}

func TestDragOrbitsAndRequestsMotionThenFullDetail(t *testing.T) {
	s, host, f := mount(t, 45, 21)
	s.SetScene(cube())
	settle(t, s, f)
	before, gen := s.Camera(), s.generation
	host.Handle(tea.MouseClickMsg{X: 10, Y: 10, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: 14, Y: 12, Button: tea.MouseLeft})
	after := s.Camera()
	if after.Back == before.Back || after.Target != before.Target {
		t.Fatalf("left drag did not orbit: %+v -> %+v", before, after)
	}
	if s.generation != gen+1 {
		t.Fatal("drag did not request a frame")
	}
	m := f.next(t)
	if m.Generation != s.generation || m.frame.detail {
		t.Fatalf("drag frame: generation %d detail %v", m.Generation, m.frame.detail)
	}
	if !s.Apply(m) {
		t.Fatal("motion frame rejected")
	}
	// With the pointer still, the worker draws the same view at full
	// detail after the input settles.
	m = f.next(t)
	if m.Generation != s.generation || !m.frame.detail || !s.Apply(m) {
		t.Fatal("no full-detail frame after the drag settled")
	}
	// Release draws full detail at once.
	host.Handle(tea.MouseReleaseMsg{X: 14, Y: 12, Button: tea.MouseLeft})
	if m = f.next(t); !m.frame.detail {
		t.Fatal("release did not request full detail")
	}
	// A coalesced drag can arrive as just press and release.
	cam := s.Camera()
	host.Handle(tea.MouseClickMsg{X: 18, Y: 10, Button: tea.MouseMiddle})
	host.Handle(tea.MouseReleaseMsg{X: 11, Y: 10, Button: tea.MouseMiddle})
	if s.Camera().Target == cam.Target || s.Camera().Back != cam.Back || host.HasPointerCapture() {
		t.Fatal("horizontal pan lost its release position")
	}
	// Right drag and Shift+left drag pan.
	for _, click := range []tea.MouseClickMsg{{X: 10, Y: 10, Button: tea.MouseRight}, {X: 10, Y: 10, Button: tea.MouseLeft, Mod: tea.ModShift}, {X: 10, Y: 10, Button: tea.MouseMiddle}} {
		cam := s.Camera()
		host.Handle(click)
		host.Handle(tea.MouseMotionMsg{X: 15, Y: 10})
		host.Handle(tea.MouseReleaseMsg{X: 15, Y: 10, Button: click.Button})
		if got := s.Camera(); got.Target == cam.Target || got.Back != cam.Back {
			t.Fatalf("%v drag did not pan", click)
		}
	}
}

// Drags in one direction carry the model over its top and around, and
// Ctrl+drag turns the picture with the pointer.
func TestDragTurnsTheModelOverItsTop(t *testing.T) {
	s, host, _ := mount(t, 45, 21)
	s.SetScene(cube())
	first := s.Camera()
	drag := func(x0, y0, x1, y1 int, mod tea.KeyMod) {
		host.Handle(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft, Mod: mod})
		host.Handle(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft, Mod: mod})
		host.Handle(tea.MouseReleaseMsg{X: x1, Y: y1, Button: tea.MouseLeft, Mod: mod})
	}
	over := false
	for range 12 {
		drag(20, 6, 20, 12, 0)
		over = over || s.Camera().Top.Dot(first.Up) < -.5
	}
	if !over {
		t.Fatal("vertical drags stopped at the top of the model")
	}
	key(host, '0')
	// From the right of the middle to below it: a quarter turn clockwise.
	middle := s.viewport.X + s.viewport.W/2
	drag(middle+8, s.viewport.Y+s.viewport.H/2, middle, s.viewport.Y+s.viewport.H/2+6, tea.ModCtrl)
	turned := s.Camera()
	if turned.Back != first.Back || turned.Top.Dot(first.Top.Cross(first.Back)) > -.9 {
		t.Fatalf("Ctrl+drag did not turn the picture clockwise: %+v -> %+v", first, turned)
	}
}

func TestWheelZoomsAtThePointer(t *testing.T) {
	s, host, _ := mount(t, 45, 21)
	s.SetScene(cube())
	d := s.Camera().Distance
	host.Handle(tea.MouseWheelMsg{X: 30, Y: 5, Button: tea.MouseWheelUp})
	if c := s.Camera(); c.Distance >= d || c.Target == scene3d.NewCamera(cube()).Target {
		t.Fatal("wheel up did not zoom in towards the pointer")
	}
	host.Handle(tea.MouseWheelMsg{X: 20, Y: 10, Button: tea.MouseWheelDown})
	if s.Camera().Distance <= d/zoomStep {
		t.Fatal("wheel down did not zoom out")
	}
	if host.Handle(tea.MouseWheelMsg{X: 20, Y: 0, Button: tea.MouseWheelUp}).Handled {
		t.Fatal("wheel over the toolbar zoomed the view")
	}
}

func TestApplyRejectsStaleFramesAndFramesOfOtherScreens(t *testing.T) {
	s, host, f := mount(t, 45, 21)
	s.SetScene(cube())
	settle(t, s, f)
	shown := s.installed
	other := FrameMsg{ID: "pane/other", Generation: s.generation, frame: &frame{detail: true}}
	if s.Apply(other) {
		t.Fatal("accepted another screen's frame")
	}
	stale := FrameMsg{ID: s.ID(), Generation: shown - 1, frame: &frame{detail: true}}
	if shown > 1 && s.Apply(stale) {
		t.Fatal("accepted an older generation")
	}
	if s.Apply(FrameMsg{ID: s.ID(), Generation: shown, frame: &frame{detail: false}}) {
		t.Fatal("a motion frame replaced the full-detail frame of the same view")
	}
	if s.Apply(FrameMsg{ID: s.ID(), Generation: s.generation + 1, frame: &frame{detail: true}}) {
		t.Fatal("accepted a generation that was never requested")
	}
	// Frames of the previous scene never show after SetScene.
	key(host, 'l')
	old := f.next(t)
	s.SetScene(cube())
	if s.Apply(old) {
		t.Fatal("accepted a frame of the previous scene")
	}
	// A newer frame than the shown one is accepted even when an even newer
	// view was requested meanwhile, so a fast drag shows progress.
	settle(t, s, f)
	key(host, 'l')
	first := f.next(t)
	key(host, 'l')
	if !s.Apply(first) {
		t.Fatal("rejected a frame newer than the shown one")
	}
}

func key(host *ui.Host, code rune) ui.EventResult {
	return host.Handle(tea.KeyPressMsg{Code: code, Text: string(code)})
}

func TestKeyboardBindings(t *testing.T) {
	s, host, _ := mount(t, 45, 21)
	s.SetScene(cube())
	home := s.Camera()
	steps := []struct {
		msg   tea.KeyPressMsg
		check func(before, after scene3d.Camera) bool
	}{
		{tea.KeyPressMsg{Code: tea.KeyLeft}, func(b, a scene3d.Camera) bool { return a.Back != b.Back }},
		{tea.KeyPressMsg{Code: 'l', Text: "l"}, func(b, a scene3d.Camera) bool { return a.Back != b.Back }},
		{tea.KeyPressMsg{Code: tea.KeyUp}, func(b, a scene3d.Camera) bool { return a.Back.Dot(b.Top) > 0 }},
		{tea.KeyPressMsg{Code: 'j', Text: "j"}, func(b, a scene3d.Camera) bool { return a.Back.Dot(b.Top) < 0 }},
		{tea.KeyPressMsg{Code: '.', Text: "."}, func(b, a scene3d.Camera) bool { return a.Back == b.Back && a.Top != b.Top }},
		{tea.KeyPressMsg{Code: ',', Text: ","}, func(b, a scene3d.Camera) bool { return a.Back == b.Back && a.Top != b.Top }},
		{tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModShift}, func(b, a scene3d.Camera) bool { return a.Target != b.Target && a.Back == b.Back }},
		{tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift}, func(b, a scene3d.Camera) bool { return a.Target != b.Target }},
		{tea.KeyPressMsg{Code: '+', Text: "+"}, func(b, a scene3d.Camera) bool { return a.Distance < b.Distance }},
		{tea.KeyPressMsg{Code: '-', Text: "-"}, func(b, a scene3d.Camera) bool { return a.Distance > b.Distance }},
	}
	for _, step := range steps {
		before := s.Camera()
		if !host.Handle(step.msg).Handled || !step.check(before, s.Camera()) {
			t.Fatalf("%s did not move the view", step.msg)
		}
	}
	for _, reset := range []rune{'0', 'r'} {
		key(host, 'h')
		key(host, reset)
		if s.Camera() != home {
			t.Fatalf("%q did not reset the view", reset)
		}
	}
	key(host, 'w')
	if s.style != scene3d.Wireframe || !strings.Contains(s.Status(), "Wireframe") {
		t.Fatal("w did not change the style")
	}
	key(host, 'w')
	key(host, 'w')
	if s.style != scene3d.Solid {
		t.Fatal("styles do not cycle")
	}
	key(host, 'a')
	if s.axes {
		t.Fatal("a did not hide the axes")
	}
	if r := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}); r.Action == nil || r.Action.ID != CloseAction {
		t.Fatal("Esc did not ask to close")
	}
	if r := host.Handle(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}); r.Handled {
		t.Fatal("the pane consumed the shell's Ctrl+W")
	}
}

func TestToolbarButtonsAndFocus(t *testing.T) {
	s, host, _ := mount(t, 60, 12)
	s.SetScene(cube())
	host.Layout()
	paint(host, 60, 12)
	press := func(i int) {
		b := s.buttons[i].Bounds()
		host.Handle(tea.MouseClickMsg{X: b.X + 1, Y: b.Y, Button: tea.MouseLeft})
		host.Handle(tea.MouseReleaseMsg{X: b.X + 1, Y: b.Y, Button: tea.MouseLeft})
	}
	d := s.Camera().Distance
	press(2)
	if s.Camera().Distance >= d {
		t.Fatal("Zoom in button did nothing")
	}
	press(1)
	press(1)
	if s.Camera().Distance <= d {
		t.Fatal("Zoom out button did nothing")
	}
	press(0)
	if s.Camera().Distance != d {
		t.Fatal("Reset view button did nothing")
	}
	press(3)
	if s.style != scene3d.Wireframe {
		t.Fatal("Change style button did nothing")
	}
	host.Focus(s.ID())
	for _, id := range []ui.ComponentID{s.buttons[0].ID(), s.buttons[1].ID(), s.buttons[2].ID(), s.buttons[3].ID(), s.ID()} {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		if host.Focused() != id {
			t.Fatalf("Tab focus=%s, want %s", host.Focused(), id)
		}
	}
	host.Focus(s.buttons[1].ID())
	before := s.Camera()
	host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if s.Camera().Back == before.Back {
		t.Fatal("view keys do not work while a toolbar button has focus")
	}
	if sem := s.Semantics(); sem.Label != "3D scene" || !strings.Contains(sem.Description, "Drag") {
		t.Fatalf("semantics %+v", sem)
	}
}

func TestNativeKittyPaintsPlaceholdersAndPreviewOtherwise(t *testing.T) {
	s, host, f := mount(t, 45, 21)
	s.SetScene(cube())
	settle(t, s, f)
	if len(s.AppendImagePlacements(nil)) != 0 {
		t.Fatal("published a placement without graphics")
	}
	if w, h := s.shown.picture.Pixels.Bounds().Dx(), s.shown.picture.Pixels.Bounds().Dy(); w != 40 || h != 40 {
		t.Fatalf("preview frame %d × %d, want one pixel per half cell (40 × 40)", w, h)
	}
	if !s.SetImageGraphics(tea.ImageKitty, 8, 16) || s.SetImageGraphics(tea.ImageKitty, 8, 16) {
		t.Fatal("graphics change result is not stable")
	}
	// Until the native frame arrives, the old preview frame keeps painting.
	if got := text(paint(host, 45, 21)); strings.ContainsRune(got, kitty.Placeholder) {
		t.Fatal("a preview frame painted placeholders")
	}
	settle(t, s, f)
	p := s.shown.picture
	if b := p.Pixels.Bounds(); b.Dx() != 320 || b.Dy() != 320 || !p.Resource.Supports(tea.ImageKitty) {
		t.Fatalf("native frame %v, want 320 × 320 with a PNG", b)
	}
	placements := s.AppendImagePlacements(nil)
	if len(placements) != 1 || placements[0].Image != p.Resource || placements[0].Columns != 40 || placements[0].Rows != 20 {
		t.Fatalf("placements %+v", placements)
	}
	buf := paint(host, 45, 21)
	if buf.Get(5, 1).Char != kitty.Placeholder || buf.Get(44, 20).Char != kitty.Placeholder {
		t.Fatal("native frame did not paint placeholders over the whole view")
	}
	// A motion frame is drawn at half the pixel density on each axis.
	host.Handle(tea.MouseClickMsg{X: 10, Y: 10, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: 12, Y: 10})
	m := f.next(t)
	if b := m.frame.picture.Pixels.Bounds(); m.frame.detail || b.Dx() != 160 || b.Dy() != 160 || m.frame.picture.Resource == nil {
		t.Fatalf("motion frame %v detail %v", b, m.frame.detail)
	}
	host.Handle(tea.MouseReleaseMsg{X: 12, Y: 10, Button: tea.MouseLeft})
	settle(t, s, f)
	// A smaller view keeps the old frame as a preview until its own frame
	// arrives: placeholders of the wrong size never paint.
	host.Resize(30, 10)
	host.Layout()
	if len(s.AppendImagePlacements(nil)) != 0 || strings.ContainsRune(text(paint(host, 30, 10)), kitty.Placeholder) {
		t.Fatal("a frame of the old size painted placeholders")
	}
	settle(t, s, f)
	if got := s.AppendImagePlacements(nil); len(got) != 1 || got[0].Columns != 25 || got[0].Rows != 9 {
		t.Fatalf("narrow placement %+v", got)
	}
	if !strings.Contains(text(paint(host, 30, 10)), "Cube") {
		t.Fatal("the narrow toolbar lost the status")
	}
}

func TestSixelMotionStaysWithinTheMovingImageBudget(t *testing.T) {
	s, host, f := mount(t, 45, 21)
	s.SetScene(cube())
	s.SetImageGraphics(tea.ImageSixel, 8, 16) // 320 × 320 pixels: native while moving
	settle(t, s, f)
	if s.shown.picture.Resource == nil || !s.shown.picture.Resource.Supports(tea.ImageSixel) {
		t.Fatal("full Sixel frame has no pixels for the terminal")
	}
	if p := s.AppendImagePlacements(nil); len(p) != 1 || p[0].Protocol != tea.ImageSixel || p[0].CellWidth != 8 {
		t.Fatalf("Sixel placement %+v", p)
	}
	host.Handle(tea.MouseClickMsg{X: 10, Y: 10, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: 12, Y: 10})
	if m := f.next(t); m.frame.picture.Resource == nil {
		t.Fatal("a small Sixel pane dropped to the preview while moving")
	}
	host.Handle(tea.MouseReleaseMsg{X: 12, Y: 10, Button: tea.MouseLeft})
	settle(t, s, f)

	// 120 × 40 cells of 10 × 20 pixels are 960,000 pixels: over the budget,
	// so motion frames are cell previews and the settled frame is native.
	s2, host2, f2 := mount(t, 125, 41)
	s2.SetScene(cube())
	s2.SetImageGraphics(tea.ImageSixel, 10, 20)
	settle(t, s2, f2)
	host2.Handle(tea.MouseClickMsg{X: 10, Y: 10, Button: tea.MouseLeft})
	host2.Handle(tea.MouseMotionMsg{X: 12, Y: 10})
	m := f2.next(t)
	if m.frame.picture.Resource != nil || m.frame.detail {
		t.Fatal("a large Sixel pane sent a native image on every motion step")
	}
	if b := m.frame.picture.Pixels.Bounds(); b.Dx() != 120 || b.Dy() != 80 {
		t.Fatalf("Sixel motion preview %v", b)
	}
	s2.Apply(m)
	if strings.ContainsRune(text(paint(host2, 125, 41)), kitty.Placeholder) {
		t.Fatal("the motion preview painted placeholders")
	}
	if m = f2.next(t); !m.frame.detail || m.frame.picture.Resource == nil {
		t.Fatal("the settled Sixel frame is not native")
	}
}

func TestDesktopSizeFrameMatchesThePaneInPixels(t *testing.T) {
	s, host, f := mount(t, 160, 48)
	s.SetScene(cube())
	s.SetImageGraphics(tea.ImageKitty, 9, 18)
	settle(t, s, f)
	if b := s.shown.picture.Pixels.Bounds(); b.Dx() != 155*9 || b.Dy() != 47*18 {
		t.Fatalf("desktop frame %v", b)
	}
	buf := paint(host, 160, 48)
	if buf.Get(80, 30).Char != kitty.Placeholder {
		t.Fatal("desktop frame not painted natively")
	}
}

func TestCloseStopsTheWorker(t *testing.T) {
	baseline := runtime.NumGoroutine()
	f := make(frames, 64)
	s := New(nil, "pane/scene", f.post)
	host := ui.NewHost(nil, s)
	host.Resize(40, 21)
	host.Layout()
	s.SetScene(cube())
	settle(t, s, f)
	s.Close()
	select {
	case <-s.worker.done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
	key(host, 'l')
	select {
	case <-f:
		t.Fatal("a closed screen drew a frame")
	case <-time.After(50 * time.Millisecond):
	}
	if s.Apply(FrameMsg{ID: s.ID(), Generation: s.generation, frame: &frame{detail: true}}) {
		t.Fatal("a closed screen accepted a frame")
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > baseline {
		t.Fatalf("%d goroutines remain, %d before", n, baseline)
	}
	// A screen that never drew closes without starting a goroutine.
	idle := New(nil, "pane/idle", nil)
	idle.Close()
	<-idle.worker.done
}

func TestBurstsOfStepsDrawMotionFrames(t *testing.T) {
	s, host, f := mount(t, 45, 21)
	now := time.Unix(100, 0)
	s.now = func() time.Time { return now }
	s.SetScene(cube())
	settle(t, s, f)
	key(host, 'l')
	if m := f.next(t); !m.frame.detail {
		t.Fatal("a single key step drew a motion frame")
	}
	now = now.Add(50 * time.Millisecond)
	key(host, 'l')
	if m := f.next(t); m.frame.detail {
		t.Fatal("a fast second step did not draw a motion frame")
	}
	if m := f.next(t); !m.frame.detail {
		t.Fatal("the burst did not settle to full detail")
	}
}

// A right or middle drag that ends outside the pane must end: the host keeps
// the pointer for the scene until the release.
func TestEveryDragButtonCapturesThePointer(t *testing.T) {
	s, host, f := mount(t, 45, 21)
	s.SetScene(cube())
	settle(t, s, f)
	for _, button := range []tea.MouseButton{tea.MouseLeft, tea.MouseRight, tea.MouseMiddle} {
		host.Handle(tea.MouseClickMsg{X: 10, Y: 10, Button: button})
		if id, _, ok := host.CapturedPointer(); !ok || id != s.ID() {
			t.Fatalf("%v press did not capture the pointer: %q %v", button, id, ok)
		}
		host.Handle(tea.MouseReleaseMsg{X: 90, Y: 50, Button: button})
		if host.HasPointerCapture() || s.drag != dragNone {
			t.Fatalf("%v release outside the pane did not end the drag", button)
		}
		cam := s.Camera()
		host.Handle(tea.MouseMotionMsg{X: 20, Y: 15})
		if s.Camera() != cam {
			t.Fatalf("pointer motion after the %v release still moved the view", button)
		}
	}
}

// A shell sets the same tokens on every layout. That must not draw a frame.
func TestSameTokensDrawNoFrame(t *testing.T) {
	s, _, f := mount(t, 45, 21)
	s.SetScene(cube())
	settle(t, s, f)
	gen := s.generation
	for range 3 {
		s.SetTokens(s.tokens)
	}
	if s.generation != gen {
		t.Fatalf("setting the same tokens requested %d frames", s.generation-gen)
	}
}

// A changed scene keeps the user's view, keeps the old picture until the new
// one arrives, drops frames of the old scene and resets to the new scene's
// first view.
func TestReplaceSceneKeepsTheViewAndThePictureUntilTheNewFrame(t *testing.T) {
	s, host, f := mount(t, 45, 21)
	s.SetScene(cube())
	settle(t, s, f)
	key(host, 'l')
	key(host, '+')
	settle(t, s, f)
	shown := s.shown
	key(host, 'l')
	old := f.next(t)
	view := s.Camera()

	bigger := cube()
	for i := range bigger.Meshes[0].Positions {
		bigger.Meshes[0].Positions[i] = bigger.Meshes[0].Positions[i].Scale(10)
	}
	bigger.Unsupported = nil
	s.ReplaceScene(bigger)
	if s.Scene() != bigger || s.shown != shown {
		t.Fatal("the new scene did not keep the old picture until its first frame")
	}
	if got := s.Camera(); got.Target != view.Target || got.Distance != view.Distance || got.Back != view.Back || got.Top != view.Top {
		t.Fatalf("the view changed: %+v -> %+v", view, got)
	}
	if strings.Contains(s.Status(), "cone") {
		t.Fatalf("the status still describes the old scene: %q", s.Status())
	}
	if s.Apply(old) {
		t.Fatal("a frame of the old scene was shown after the change")
	}
	settle(t, s, f)
	if s.shown == shown {
		t.Fatal("the new scene drew no frame")
	}
	key(host, '0')
	if want := scene3d.NewCamera(bigger); s.Camera().Distance != want.Distance || s.Camera().Target != want.Target {
		t.Fatalf("Reset did not go to the new scene's first view: %+v, want %+v", s.Camera(), want)
	}
}
