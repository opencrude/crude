package viewmodel

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"crude/workspace/terminalruntime"

	"crude/internal/terminalvt"
	"crude/tui/rendering"
	"crude/tui/screens/shellterm"
	"crude/tui/screens/termdock"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/wm"
)

func TestTerminalDockShortWindowMatrix(t *testing.T) {
	app := newTestApp(t)
	app.width = 80
	screen := app.ensureTermScreen("compact-matrix", "compact")
	app.terminals.dock.Mount("compact-matrix", screen)
	t.Cleanup(func() { app.terminals.dropScreen("compact-matrix") })

	// The dock hides when the usable band (between the header and the status
	// bar) cannot render a terminal. Derive the boundary from the current
	// frame geometry instead of hardcoding the legacy row offsets.
	minSafeHeight := app.chromeBottomRows() + app.termDockTopRow() + termdock.MinRenderableHeight
	for height := minSafeHeight - 1; height <= minSafeHeight+6; height++ {
		t.Run(strconv.Itoa(height), func(t *testing.T) {
			app.height = height
			app.terminals.dockHeight = defaultTermDockHeight
			lay := app.computeContentLayout()

			if height < minSafeHeight {
				if !lay.TermDockRect.Empty() || app.termDockVisible() {
					t.Fatalf("height=%d: unsafe dock remained visible: %v", height, lay.TermDockRect)
				}
				return
			}
			dock := lay.TermDockRect
			if dock.Empty() {
				t.Fatalf("height=%d: usable dock was hidden", height)
			}
			if dock.Y < app.termDockTopRow() {
				t.Fatalf("height=%d: dock overlaps header: %v", height, dock)
			}
			if dock.Y+dock.H != height-app.chromeBottomRows() {
				t.Fatalf("height=%d: dock=%v does not end above status", height, dock)
			}
			if dock.H < termdock.MinRenderableHeight {
				t.Fatalf(
					"height=%d: dock height=%d leaves no usable terminal body; minimum=%d",
					height,
					dock.H,
					termdock.MinRenderableHeight,
				)
			}
			app.terminals.dock.Layout(ui.LayoutContext{}, ui.Rect{W: dock.W, H: dock.H})
			if body := app.terminals.dock.Active().Bounds(); body.H < terminalruntime.MinRows {
				t.Fatalf("height=%d: terminal body=%v", height, body)
			}
		})
	}
}

func TestTerminalOutputMaterializesScreenBeforeExplicitRegistration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("in-app PTYs are unix-only")
	}
	app := newTestApp(t)
	mgr := wsOf(app).TermMgr
	info, err := createAppTerminal(t, app, terminalruntime.CreateOptions{
		Command: "/bin/cat",
		CWD:     t.TempDir(),
		Cols:    40,
		Rows:    10,
		Title:   "cat",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		app.terminals.dropScreen(info.ID)
		mgr.Close(info.ID)
	})
	app.terminals.dropScreen(info.ID)
	if app.terminals.screens[info.ID] != nil {
		t.Fatal("fixture unexpectedly registered a terminal screen")
	}

	feedAppTerminal(t, app, info.ID, []byte("startup banner\r\n\x1b]2;ready\x07"))
	screen := app.terminals.screens[info.ID]
	if screen == nil {
		t.Fatal("first output was dropped instead of materializing the screen")
	}
	projection, err := termSvc(app).Rows(info.ID, terminalvt.RowRequest{Start: -1})
	if err != nil || projection.Info.Title != "ready" || !strings.Contains(terminalProjectionText(projection), "startup banner") {
		t.Fatalf("first output was not parsed: title=%q text=%q err=%v", projection.Info.Title, terminalProjectionText(projection), err)
	}
	if screen.Title() != info.DisplayName() {
		t.Fatalf("application output changed the terminal name: got %q want %q", screen.Title(), info.DisplayName())
	}
}

func TestFloatingTerminalBellUsesFrameAttentionIcon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("in-app PTYs are unix-only")
	}
	app := newFullTestApp(t)
	app.width, app.height = 120, 40
	mgr := wsOf(app).TermMgr
	info, err := createAppTerminal(t, app, terminalruntime.CreateOptions{
		Command: "/bin/cat",
		CWD:     t.TempDir(),
		Cols:    40,
		Rows:    10,
		Title:   "cat",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		app.discardTerminalUI()
		mgr.Close(info.ID)
	})

	app.promoteTerminal(info.ID)
	fw := app.overlayHost.Window(ui.TerminalOverlayID(info.ID))
	screen := app.terminals.screens[info.ID]
	if fw == nil || screen == nil {
		t.Fatal("floating terminal projection missing")
	}
	app.windowManager.ClearFocus()
	app.markTerminalBell(info.ID)
	if !screen.HasAttention() {
		t.Fatal("unfocused floating BEL did not record attention")
	}
	if !floatingTerminalFrameHasAttention(t, fw) {
		t.Fatal("unfocused floating BEL was not exposed in WindowFrame chrome")
	}

	app.windowManager.FocusWindow(fw.ID)
	app.tickTerminalCursors(time.Now())
	if screen.HasAttention() {
		t.Fatal("focusing the floating terminal did not clear attention")
	}
	if floatingTerminalFrameHasAttention(t, fw) {
		t.Fatal("focused floating terminal kept a stale attention icon")
	}
}

func TestTerminalManagerErrorsReachFeedback(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*App)
		want string
	}{
		{
			name: "write",
			run: func(app *App) {
				runTerminalCommand(t, app, app.terminalCommand(shellterm.Command{ID: "missing", Kind: shellterm.CommandPaste, Paste: []byte("x")}))
			},
			want: "Could not send input to the terminal.",
		},
		{
			name: "resize",
			run: func(app *App) {
				runTerminalCommand(t, app, app.terminalCommand(shellterm.Command{ID: "missing", Kind: shellterm.CommandResize, Cols: 1, Rows: 1}))
			},
			want: "Could not resize the terminal.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(t)
			tc.run(app)
			got := rendering.StripAnsi(testStatusText(app))
			if !strings.Contains(got, tc.want) {
				t.Fatalf("status=%q want substring %q", got, tc.want)
			}
		})
	}
}

func floatingTerminalFrameHasAttention(t *testing.T, window *wm.FloatingWindow) bool {
	t.Helper()
	frame, ok := window.Content.(*ui.WindowFrameWidget)
	if !ok || frame.Host() == nil {
		t.Fatalf("floating content has type %T", window.Content)
	}
	w, h := window.Size()
	frame.Host().Resize(w, h)
	buf := surface.NewCellBuffer(w, h)
	frame.Host().Paint(buf)
	for y := range min(h, 3) { // the title stands in a border or below it
		for x := range w {
			if buf.Get(x, y).Char == '•' {
				return true
			}
		}
	}
	return false
}
