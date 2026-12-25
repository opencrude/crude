package tea

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/lucasb-eyer/go-colorful"
)

type cursedRenderer struct {
	toldFrame                   uint64 // the last published frame whose View.Written ran
	w                           io.Writer
	buf                         bytes.Buffer // updates buffer to be flushed to [w]
	scr                         *uv.TerminalRenderer
	cellbuf                     uv.ScreenBuffer
	directbuf                   uv.ScreenBuffer // conversion buffer, owned by the event loop
	surfaceFrame                uint64
	snapshotToken               uv.SnapshotToken
	deltaRows                   snapshotRows
	rowBase                     bool     // writer's cellbuf has the consumed row generations
	sourceRows                  []uint64 // producer-owned row generations
	consumedRows                []uint64 // writer-owned row generations
	producedView                View     // producer's previous publication
	frames                      [3]rendererFrame
	producer, pending, consumer *rendererFrame
	framePending                bool
	published                   uint64
	snapshotHold, outputWrite   time.Duration
	flushbuf                    bytes.Buffer // renderer-owned envelope; retain actual frame capacity
	lastView                    *View
	env                         []string
	term                        string // the terminal type $TERM
	width, height               int
	mu                          sync.Mutex
	viewMu                      sync.Mutex // mailbox exchange only; never grid conversion or comparison
	pendingSize                 *[2]int
	probeRow                    int
	probeSequence               string
	textRows                    []scaledRow
	written                     int // bytes written by the last flush
	profile                     colorprofile.Profile
	logger                      uv.Logger
	view                        View
	onMouseView                 func(MouseMsg) Cmd // last presented handler, guarded by viewMu
	hardTabs                    bool               // whether to use hard tabs to optimize cursor movements
	backspace                   bool               // whether to use backspace to optimize cursor movements
	mapnl                       bool
	syncdUpdates                bool // whether to use synchronized output mode for updates
	// Host BiDi mode (host_bidi.go): what the application wants, whether
	// explicit mode is written, and the terminal's DECRPM report.
	bidiWanted, bidiApplied, bidiKnown bool
	bidiHost                           ansi.ModeSetting
	bidiPending                        bool                      // a mode change waits for the next flush
	starting                           bool                      // indicates whether the renderer is starting after being stopped
	kittyImages                        map[uint32]ImagePlacement // last successfully flushed resource set
	kittyStaged                        bool
	kittyHidden, kittyNextHidden       []hiddenUpload   // committed and pending hidden resources
	kittyUncertain                     []ImagePlacement // exact IDs possibly sent by a failed write
	kittyInvalid                       bool             // clear/reset/screen switch requires reupload
	kittyReveal                        bool             // first placement needs one extra pass
	kittyTmux                          bool
	// Sixel physical graphics history: what each terminal cell shows after
	// the last successful write, and scratch for the frame in progress.
	sixelShown, sixelNext, sixelDesired []sixelCell
	sixelAny                            bool // sixelShown has pixels
	sixelPending                        bool // a wanted raster is not ready
	sixelBases                          []sixelPrepared
	sixelHold                           []image.Rectangle // pending tiles keep their cells
	sixelAttempt                        []image.Rectangle // painted this frame
	sixelTextDamage                     []uv.CellSpan
	sixelUncertain                      []image.Rectangle
	sixelInvalid                        bool
	sixelWork                           *sixelWork
	sixelPrepared                       uint64
	graphicsWake                        func()
}

// rendererFrame is exclusively owned by the producer, the mailbox, or the
// writer. Exchanging those three slots never waits for the writer to process a
// grid. Row generations let a reused slot catch up without copying unchanged
// rows, including when several publications were conflated.
type rendererFrame struct {
	buffer   uv.ScreenBuffer
	rows     []uint64
	view     View
	sequence uint64
}

var _ renderer = &cursedRenderer{}

func newCursedRenderer(w io.Writer, env []string, width, height int) (s *cursedRenderer) {
	s = new(cursedRenderer)
	s.w = w
	s.env = env
	s.term = uv.Environ(env).Getenv("TERM")
	s.kittyTmux = uv.Environ(env).Getenv("TMUX") != ""
	s.width, s.height = width, height // This needs to happen before [cursedRenderer.reset].
	s.producer, s.pending, s.consumer = &s.frames[0], &s.frames[1], &s.frames[2]
	for i := range s.frames {
		s.frames[i].buffer = uv.NewScreenBuffer(width, height)
		s.frames[i].rows = make([]uint64, height)
	}
	s.cellbuf = uv.NewScreenBuffer(s.width, s.height)
	// Crude (and modern terminals: Kitty, Ghostty, WezTerm, Contour, foot,
	// Windows Terminal grapheme mode) measure layout with grapheme clusters.
	// UV defaults to WcWidth which disagrees on emoji/ZWJ and causes
	// scrollbar/padding artifacts. Lock both sides to GraphemeWidth from
	// frame 0; do not wait for mode 2027 negotiation.
	s.cellbuf.Method = ansi.GraphemeWidth
	reset(s)
	return
}

// setLogger sets the logger for the renderer.
func (s *cursedRenderer) setLogger(logger uv.Logger) {
	s.mu.Lock()
	s.logger = logger
	s.mu.Unlock()
}

// setOptimizations sets the cursor movement optimizations.
func (s *cursedRenderer) setOptimizations(hardTabs, backspace, mapnl bool) {
	s.mu.Lock()
	s.hardTabs = hardTabs
	s.backspace = backspace
	s.mapnl = mapnl
	if s.hardTabs {
		s.scr.SetTabStops(s.width)
	} else {
		s.scr.SetTabStops(-1)
	}
	s.scr.SetBackspace(s.backspace)
	s.scr.SetMapNewline(s.mapnl)
	s.mu.Unlock()
}

const stopFileDrops = "\x1b]72;t=A\x1b\\\x1b]72;t=o:x=2\x1b\\"

func startFileDrops(remote bool) string {
	const accept = "\x1b]72;t=a;text/uri-list\x1b\\"
	if remote {
		// Unknown machine ID versions request remote transfer. Never send
		// this machine's hardware identity to a terminal.
		return accept + "\x1b]72;t=a:x=1;0:remote\x1b\\\x1b]72;t=o:x=2\x1b\\"
	}
	return accept + "\x1b]72;t=o:x=1\x1b\\"
}

// start implements renderer.
func (s *cursedRenderer) start() {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Mark that we're starting. This is used to restore some state when
	// starting the renderer again after it was stopped.
	s.starting = true

	if s.lastView == nil {
		return
	}

	if s.lastView.AltScreen {
		enableAltScreen(s, true, true)
	}
	enableTextCursor(s, s.lastView.Cursor != nil)
	if s.lastView.Cursor != nil {
		if s.lastView.Cursor.Color != nil {
			col, ok := colorful.MakeColor(s.lastView.Cursor.Color)
			if ok {
				_, _ = s.scr.WriteString(ansi.SetCursorColor(col.Hex()))
			}
		}
		curStyle := encodeCursorStyle(s.lastView.Cursor.Shape, s.lastView.Cursor.Blink)
		if curStyle != 0 && curStyle != 1 {
			_, _ = s.scr.WriteString(ansi.SetCursorStyle(curStyle))
		}
	}
	if s.lastView.ForegroundColor != nil {
		col, ok := colorful.MakeColor(s.lastView.ForegroundColor)
		if ok {
			_, _ = s.scr.WriteString(ansi.SetForegroundColor(col.Hex()))
		}
	}
	if s.lastView.BackgroundColor != nil {
		col, ok := colorful.MakeColor(s.lastView.BackgroundColor)
		if ok {
			_, _ = s.scr.WriteString(ansi.SetBackgroundColor(col.Hex()))
		}
	}
	if !s.lastView.DisableBracketedPasteMode {
		_, _ = s.scr.WriteString(ansi.SetModeBracketedPaste)
	}
	if s.lastView.FileDrops {
		_, _ = s.scr.WriteString(startFileDrops(s.lastView.RemoteFileDrops))
	}
	if s.lastView.ReportFocus {
		_, _ = s.scr.WriteString(ansi.SetModeFocusEvent)
	}
	switch s.lastView.MouseMode {
	case MouseModeNone:
	case MouseModeCellMotion:
		_, _ = s.scr.WriteString(ansi.SetModeMouseButtonEvent + ansi.SetModeMouseExtSgr)
	case MouseModeAllMotion:
		_, _ = s.scr.WriteString(ansi.SetModeMouseAnyEvent + ansi.SetModeMouseExtSgr)
	}
	if s.lastView.WindowTitle != "" {
		_, _ = s.scr.WriteString(ansi.SetWindowTitle(s.lastView.WindowTitle))
	}
	if s.lastView.IconName != "" {
		_, _ = s.scr.WriteString(ansi.SetIconName(s.lastView.IconName))
	}
	if s.lastView.ProgressBar != nil {
		setProgressBar(s, s.lastView.ProgressBar)
	}
	// Enable modifyOtherKeys and Kitty keyboard protocol.
	// Both can coexist; terminals ignore what they don't support.
	_, _ = s.scr.WriteString(ansi.SetModifyOtherKeys2)

	kittyFlags := keyboardEnhancementsFlags(s.lastView.KeyboardEnhancements)
	_, _ = s.scr.WriteString(ansi.KittyKeyboard(kittyFlags, 1))

	// Ask terminals that support Unicode Core (mode 2027) to use grapheme
	// clustering for cell widths. Ignored by terminals that don't support it;
	// those that already use grapheme widths natively (Ghostty, modern Kitty,
	// WT grapheme mode) stay consistent with cellbuf.Method = GraphemeWidth.
	if s.cellbuf.Method == ansi.GraphemeWidth {
		_, _ = s.scr.WriteString(ansi.SetModeUnicodeCore)
	}
	// Re-enter explicit BiDi mode after a suspend.
	s.syncHostBidiLocked(false)
}

// close implements renderer.
func (s *cursedRenderer) close() (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.viewMu.Lock()
	work := s.sixelWork
	s.sixelWork, s.sixelPrepared = nil, 0
	s.viewMu.Unlock()
	if work != nil {
		work.cancel()
		// Clear the physical screen without waiting for a resample in flight.
		// Join it before a new terminal lifetime can start.
		defer func() { <-work.done }()
	}
	s.deleteKittyImages()
	s.clearSixels()

	// Exit the altScreen and show cursor before closing. It's important that
	// we don't change the [cursedRenderer] altScreen and cursorHidden states
	// so that we can restore them when we start the renderer again. This is
	// used when the user suspends the program and then resumes it.
	if lv := s.lastView; lv != nil { //nolint:nestif
		// NOTE: The Kitty keyboard specs specify that the terminal should have
		// two registries for the main and alt screens. We disable keyboard
		// enhancements whenever we enter/exit alt screen mode in
		// [cursedRenderer.flush].
		// Here, we reset the keyboard protocol of the last screen used
		// assuming the other screen is already reset when we switched screens.
		_, _ = s.buf.WriteString(ansi.ResetModifyOtherKeys)
		_, _ = s.buf.WriteString(ansi.KittyKeyboard(0, 1))

		// Go to the bottom of the screen.
		// We need to go to the bottom of the screen regardless of whether
		// we're in alt screen mode or not to avoid leaving the cursor in the
		// middle in terminals that don't support alt screen mode.
		s.scr.MoveTo(0, s.cellbuf.Height()-1)
		_ = s.scr.Flush() // we need to flush to write the cursor movement
		if lv.AltScreen {
			enableAltScreen(s, false, true)
		} else {
			_, _ = s.scr.WriteString(ansi.EraseScreenBelow)
		}
		if lv.Cursor == nil {
			enableTextCursor(s, true)
		}
		if !lv.DisableBracketedPasteMode {
			_, _ = s.scr.WriteString(ansi.ResetModeBracketedPaste)
		}
		if lv.FileDrops {
			_, _ = s.scr.WriteString(stopFileDrops)
		}
		if lv.ReportFocus {
			_, _ = s.scr.WriteString(ansi.ResetModeFocusEvent)
		}
		switch lv.MouseMode {
		case MouseModeNone:
		case MouseModeCellMotion, MouseModeAllMotion:
			_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent +
				ansi.ResetModeMouseAnyEvent +
				ansi.ResetModeMouseExtSgr)
		}

		if lv.WindowTitle != "" {
			// Clear the window title if it was set.
			_, _ = s.scr.WriteString(ansi.SetWindowTitle(""))
		}
		if lv.IconName != "" {
			// Clear the icon name if it was set.
			_, _ = s.scr.WriteString(ansi.SetIconName(""))
		}
		if lc := lv.Cursor; lc != nil {
			curShape := encodeCursorStyle(lc.Shape, lc.Blink)
			if curShape != 0 && curShape != 1 {
				// Reset the cursor style to default if it was set to something other
				// blinking block.
				_, _ = s.scr.WriteString(ansi.SetCursorStyle(0))
			}

			if lc.Color != nil {
				_, _ = s.scr.WriteString(ansi.ResetCursorColor)
			}
		}

		if lv.BackgroundColor != nil {
			_, _ = s.scr.WriteString(ansi.ResetBackgroundColor)
		}
		if lv.ForegroundColor != nil {
			_, _ = s.scr.WriteString(ansi.ResetForegroundColor)
		}
		if lv.ProgressBar != nil && lv.ProgressBar.State != ProgressBarNone {
			_, _ = s.scr.WriteString(ansi.ResetProgressBar)
		}
	}

	if s.cellbuf.Method == ansi.GraphemeWidth {
		// Make sure to turn off Unicode mode (2027)
		_, _ = s.scr.WriteString(ansi.ResetModeUnicodeCore)
	}
	s.restoreHostBidiLocked()

	if err := s.scr.Flush(); err != nil {
		return fmt.Errorf("bubbletea: error closing screen writer: %w", err)
	}

	if s.buf.Len() > 0 {
		if s.logger != nil {
			s.logger.Printf("output: %q", s.buf.String())
		}
		if _, err := io.Copy(s.w, &s.buf); err != nil {
			return fmt.Errorf("bubbletea: error writing to screen: %w", err)
		}
		s.buf.Reset()
	}

	s.kittyHidden, s.kittyNextHidden = nil, nil
	s.kittyStaged = true
	s.commitKittyImages(nil)
	s.kittyReveal = false
	s.forgetSixels()
	x, y := s.scr.Position()

	// We want to clear the renderer state but not the cursor position. This is
	// because we might be putting the tea process in the background, run some
	// other process, and then return to the tea process. We want to keep the
	// cursor position so that we can continue where we left off.
	reset(s)
	s.scr.SetPosition(x, y)

	return nil
}

// writeString implements renderer.
func (s *cursedRenderer) writeString(str string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.scr.WriteString(str) //nolint:wrapcheck
}

func (s *cursedRenderer) probeWidths(row int, sequence string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probeRow, s.probeSequence = row, sequence
}

// flush implements renderer.
func (s *cursedRenderer) flush(closing bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.written = 0
	s.snapshotHold, s.outputWrite = 0, 0
	view, unchanged := s.drawFrame(closing)
	if unchanged && !s.kittyReveal {
		s.wrote(&view, closing)
		return nil
	}
	// Kitty may compose the frame that introduces graphics before its layers
	// are visible. A reveal in the same write can be coalesced with that frame.
	// Consume the request only on a subsequent pass of the paced writer.
	reveal := s.kittyReveal && !closing
	s.kittyReveal = false

	// Alt screen mode.
	shouldUpdateAltScreen := (s.lastView == nil && view.AltScreen) || (s.lastView != nil && s.lastView.AltScreen != view.AltScreen)
	oldScreenPrefix := 0
	// Delete old-screen resources before switching. Recreate on the new screen
	// below, before any placeholder cells. Never send a terminal-wide deletion.
	if shouldUpdateAltScreen && (len(s.kittyImages) > 0 || len(s.kittyUncertain) > 0 || len(s.kittyHidden) > 0) {
		s.deleteKittyImages()
		if err := s.scr.Flush(); err != nil {
			return fmt.Errorf("bubbletea: error flushing image deletion: %w", err)
		}
		oldScreenPrefix = s.buf.Len()
	}
	if shouldUpdateAltScreen {
		// We want to enter/exit altscreen mode but defer writing the actual
		// sequences until we flush the rest of the updates. This is because we
		// control the cursor visibility and we need to ensure that happens
		// after entering/exiting alt screen mode. Some terminals have
		// different cursor visibility states for main and alt screen modes and
		// this ensures we handle that correctly.
		enableAltScreen(s, view.AltScreen, false)
	}

	// bracketed paste mode.
	if s.lastView == nil || view.DisableBracketedPasteMode != s.lastView.DisableBracketedPasteMode {
		if !view.DisableBracketedPasteMode {
			_, _ = s.scr.WriteString(ansi.SetModeBracketedPaste)
		} else if s.lastView != nil {
			_, _ = s.scr.WriteString(ansi.ResetModeBracketedPaste)
		}
	}

	if s.lastView == nil || view.FileDrops != s.lastView.FileDrops || view.RemoteFileDrops != s.lastView.RemoteFileDrops {
		if view.FileDrops {
			_, _ = s.scr.WriteString(startFileDrops(view.RemoteFileDrops))
		} else if s.lastView != nil && s.lastView.FileDrops {
			_, _ = s.scr.WriteString(stopFileDrops)
		}
	}

	// report focus events mode.
	if s.lastView == nil || s.lastView.ReportFocus != view.ReportFocus {
		if view.ReportFocus {
			_, _ = s.scr.WriteString(ansi.SetModeFocusEvent)
		} else if s.lastView != nil {
			_, _ = s.scr.WriteString(ansi.ResetModeFocusEvent)
		}
	}

	// mouse events mode.
	if s.lastView == nil || view.MouseMode != s.lastView.MouseMode {
		switch view.MouseMode {
		case MouseModeNone:
			if s.lastView != nil && s.lastView.MouseMode != MouseModeNone {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent +
					ansi.ResetModeMouseAnyEvent +
					ansi.ResetModeMouseExtSgr)
			}
		case MouseModeCellMotion:
			if s.lastView != nil && s.lastView.MouseMode == MouseModeAllMotion {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseAnyEvent)
			}
			_, _ = s.scr.WriteString(ansi.SetModeMouseButtonEvent + ansi.SetModeMouseExtSgr)
		case MouseModeAllMotion:
			if s.lastView != nil && s.lastView.MouseMode == MouseModeCellMotion {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent)
			}
			_, _ = s.scr.WriteString(ansi.SetModeMouseAnyEvent + ansi.SetModeMouseExtSgr)
		}
	}

	// Set window title.
	if s.lastView == nil || view.WindowTitle != s.lastView.WindowTitle {
		if s.lastView != nil || view.WindowTitle != "" {
			_, _ = s.scr.WriteString(ansi.SetWindowTitle(view.WindowTitle))
		}
	}
	if s.lastView == nil || view.IconName != s.lastView.IconName {
		if s.lastView != nil || view.IconName != "" {
			_, _ = s.scr.WriteString(ansi.SetIconName(view.IconName))
		}
	}

	// kitty keyboard protocol
	if s.lastView == nil || view.KeyboardEnhancements != s.lastView.KeyboardEnhancements ||
		view.AltScreen != s.lastView.AltScreen {
		// NOTE: We need to reset the keyboard protocol when switching
		// between main and alt screen. This is because the specs specify
		// two different states for the main and alt screen.

		// Enable modifyOtherKeys and Kitty keyboard protocol.
		_, _ = s.scr.WriteString(ansi.SetModifyOtherKeys2)

		kittyFlags := keyboardEnhancementsFlags(view.KeyboardEnhancements)
		_, _ = s.scr.WriteString(ansi.KittyKeyboard(kittyFlags, 1))
		if !closing {
			// Request keyboard enhancements when they change
			_, _ = s.scr.WriteString(ansi.RequestKittyKeyboard)
		}
	}

	// Set terminal colors.
	var (
		cc, lcc  color.Color
		lfg, lbg color.Color
	)
	if view.Cursor != nil {
		cc = view.Cursor.Color
	}
	if s.lastView != nil {
		if s.lastView.Cursor != nil {
			lcc = s.lastView.Cursor.Color
		}
		lfg = s.lastView.ForegroundColor
		lbg = s.lastView.BackgroundColor
	}
	for _, c := range []struct {
		newColor color.Color
		oldColor color.Color
		reset    string
		setter   func(string) string
	}{
		{newColor: cc, oldColor: lcc, reset: ansi.ResetCursorColor, setter: ansi.SetCursorColor},
		{newColor: view.ForegroundColor, oldColor: lfg, reset: ansi.ResetForegroundColor, setter: ansi.SetForegroundColor},
		{newColor: view.BackgroundColor, oldColor: lbg, reset: ansi.ResetBackgroundColor, setter: ansi.SetBackgroundColor},
	} {
		if c.newColor != c.oldColor {
			if c.newColor == nil {
				// Reset the color if it was set to nil.
				_, _ = s.scr.WriteString(c.reset)
			} else {
				// Set the color.
				col, ok := colorful.MakeColor(c.newColor)
				if ok {
					_, _ = s.scr.WriteString(c.setter(col.Hex()))
				}
			}
		}
	}

	// Set cursor shape and blink if set.
	var ccStyle, lcStyle int
	var lcur *Cursor
	ccur := view.Cursor
	if lv := s.lastView; lv != nil {
		lcur = lv.Cursor
	}
	if ccur != nil {
		ccStyle = encodeCursorStyle(ccur.Shape, ccur.Blink)
	}
	if lcur != nil {
		lcStyle = encodeCursorStyle(lcur.Shape, lcur.Blink)
	}
	if ccStyle != lcStyle {
		_, _ = s.scr.WriteString(ansi.SetCursorStyle(ccStyle))
	}

	// Render progress bar if it's changed.
	if (s.lastView == nil && view.ProgressBar != nil && view.ProgressBar.State != ProgressBarNone) ||
		(s.lastView != nil && (s.lastView.ProgressBar == nil) != (view.ProgressBar == nil)) ||
		(s.lastView != nil && s.lastView.ProgressBar != nil && view.ProgressBar != nil && *s.lastView.ProgressBar != *view.ProgressBar) {
		// Render or clear the progress bar if it was added or removed.
		setProgressBar(s, view.ProgressBar)
	}

	// Restore both scratch rows for a sizing probe, even for an
	// unchanged view, without erasing the screen for every round trip.
	probing := !closing && s.probeSequence != "" && s.height == s.probeRow && s.width > widthProbeFence
	if probing {
		_, _ = s.scr.WriteString(s.probeSequence)
		y := s.probeRow - 1
		if strings.Contains(s.probeSequence, "\x1b]66;") {
			s.scr.InvalidateArea(uv.Rect(0, y-1, s.width, 1))
			s.cellbuf.TouchLine(0, y-1, s.width)
		}
		s.scr.InvalidateArea(uv.Rect(0, y, s.width, 1))
		s.cellbuf.TouchLine(0, y, s.width)
	}
	s.probeSequence = ""
	s.reconcileKittyImages(view.Images, s.kittyInvalid || shouldUpdateAltScreen, oldScreenPrefix > 0)
	s.sixelInvalid = s.sixelInvalid || shouldUpdateAltScreen
	tiles := view.sixels
	if closing {
		// The final text flush must not schedule or upload images just before
		// close restores the terminal. Keep the desired view for resume.
		tiles = nil
	}
	graphics := s.planSixels(tiles)
	scaled := s.prepareScaledText(view.TextSizing && view.AltScreen && !closing, shouldUpdateAltScreen)
	// Text scroll operations cannot preserve Sixel graphics on every terminal.
	s.scr.SetScrollOptim(runtime.GOOS != "windows" && !graphics && !probing && !scaled)

	// Render text first. Physical text damage can extend farther than the
	// changed cells (line erases, cell shifts), but need not touch the whole
	// row. Cursor moves never rewrite cells while graphics may be visible.
	if graphics || scaled {
		s.sixelTextDamage = slices.Grow(s.sixelTextDamage[:0], s.cellbuf.Height())[:s.cellbuf.Height()]
		s.scr.RenderWithDamage(s.cellbuf.RenderBuffer, s.sixelTextDamage)
		if graphics {
			s.paintSixels(tiles, view.SixelCopy && view.AltScreen && !s.kittyTmux)
		}
		if scaled {
			s.paintScaledText()
		}
	} else {
		s.scr.Render(s.cellbuf.RenderBuffer)
	}

	if cur := view.Cursor; cur != nil {
		// MoveTo must come after [uv.TerminalRenderer.Render] because the
		// cursor position might get updated during rendering.
		s.scr.MoveTo(view.Cursor.X, view.Cursor.Y)
	} else if !view.AltScreen {
		// We don't want the cursor to be dangling at the end of the line in
		// inline mode because it can cause unwanted line wraps in some
		// terminals. So we move it to the beginning of the next line if
		// necessary.
		// This is only needed when the cursor is hidden because when it's
		// visible, we already set its position above.
		x, y := s.scr.Position()
		if x >= s.width-1 {
			s.scr.MoveTo(0, y)
		}
	}

	if err := s.scr.Flush(); err != nil {
		return fmt.Errorf("bubbletea: error flushing screen writer: %w", err)
	}

	// Check if we have any render updates to flush.
	hasUpdates := s.buf.Len() > 0

	// Cursor visibility.
	didShowCursor := s.lastView != nil && s.lastView.Cursor != nil
	showCursor := view.Cursor != nil
	hideCursor := !showCursor
	shouldUpdateCursorVis := (s.lastView == nil || didShowCursor != showCursor) || shouldUpdateAltScreen

	// Build final output buffer with synchronized output or hide/show cursor
	// updates. But first, enter/exit alt screen mode if needed.
	//
	// Here, we have two scenarios:
	// 1. Synchronized output updates are supported. In this case, we want to
	//  wrap all updates, unless it's just a cursor visibility change, in
	//  synchronized output mode. This is because synchronized output mode
	//  takes care of rendering the updates atomically. In the case of
	//  just a cursor visibility change, we don't need to enter
	//  synchronized output mode because it's just a single sequence to
	//  flush out to the terminal.
	//
	// 2. We don't have synchronized output updates support. In this case, and
	//  if the cursor is visible or should be visible, we wrap the updates
	//  with hide/show cursor sequences to try and mitigate cursor
	//  flickering. This is terminal dependent and may still result in
	//  flickering in some terminals. It's the best effort we can do instead
	//  of showing the cursor flying around the screen during updates.

	s.flushbuf.Reset()
	buf := &s.flushbuf
	if oldScreenPrefix > 0 {
		buf.Write(s.buf.Next(oldScreenPrefix))
	}
	if shouldUpdateAltScreen {
		// We always disable keyboard enhancements when switching screens
		// because the terminal is expected to have two different keyboard
		// registries for main and alt screens.
		_, _ = buf.WriteString(ansi.ResetModifyOtherKeys)
		_, _ = buf.WriteString(ansi.KittyKeyboard(0, 1))
		if view.AltScreen {
			// Entering alt screen mode.
			buf.WriteString(ansi.SetModeAltScreenSaveCursor)
		} else {
			// Exiting alt screen mode.
			buf.WriteString(ansi.ResetModeAltScreenSaveCursor)
		}
	}

	if s.syncdUpdates || probing {
		if hasUpdates {
			// We have synchronized output updates enabled.
			buf.WriteString(ansi.SetModeSynchronizedOutput)
		}
		if shouldUpdateCursorVis && hideCursor {
			// Do we need to update the cursor visibility to hidden? If so, do
			// it here before writing any updates to the buffer.
			_, _ = buf.WriteString(ansi.ResetModeTextCursorEnable)
		}
	} else if (shouldUpdateCursorVis && hideCursor) || (hasUpdates && showCursor && didShowCursor) {
		_, _ = buf.WriteString(ansi.ResetModeTextCursorEnable)
	}

	if hasUpdates {
		buf.Write(s.buf.Bytes())
	}

	if s.syncdUpdates || probing {
		if shouldUpdateCursorVis && showCursor {
			// Do we need to update the cursor visibility to visible? If so, do
			// it here after writing any updates to the buffer.
			_, _ = buf.WriteString(ansi.SetModeTextCursorEnable)
		}
		if hasUpdates {
			// Close synchronized output mode.
			buf.WriteString(ansi.ResetModeSynchronizedOutput)
		}
		if reveal && !hasUpdates {
			buf.WriteString(ansi.SetModeSynchronizedOutput)
			buf.WriteString(ansi.ResetModeSynchronizedOutput)
		}
	} else if (shouldUpdateCursorVis && showCursor) || (hasUpdates && showCursor && didShowCursor) {
		_, _ = buf.WriteString(ansi.SetModeTextCursorEnable)
	}

	// Reset internal screen renderer buffer.
	s.buf.Reset()

	// If our updates flush buffer has content, write it to the output writer.
	s.written = buf.Len()
	if buf.Len() > 0 {
		if s.logger != nil {
			s.logger.Printf("output: %q", buf.String())
		}
		writeStart := time.Now()
		_, err := io.Copy(s.w, buf)
		s.outputWrite = time.Since(writeStart)
		if err != nil {
			if scaled {
				s.scr.Erase()
				s.textRows = nil
				s.lastView = nil
			}
			s.failKittyImages(view.Images)
			s.failSixels()
			return fmt.Errorf("bubbletea: error flushing update to the writer: %w", err)
		}
	}

	s.commitKittyImages(view.Images)
	s.commitSixels(graphics)
	s.kittyReveal = s.kittyReveal && s.syncdUpdates && !closing
	if s.kittyReveal && s.graphicsWake != nil {
		s.graphicsWake()
	}
	if s.lastView == nil {
		s.lastView = new(View)
	}
	*s.lastView = view
	s.viewMu.Lock()
	s.onMouseView = view.OnMouse
	s.viewMu.Unlock()
	s.wrote(&view, closing)

	return nil
}

// wrote tells the view's owner that its output is written.
func (s *cursedRenderer) wrote(view *View, closing bool) {
	if view.Written != nil && !closing && s.toldFrame != s.consumer.sequence {
		s.toldFrame = s.consumer.sequence
		view.Written()
	}
}

// render implements renderer.
func (s *cursedRenderer) render(v View) {
	previous := s.producedView
	if v.Surface != nil {
		bounds := v.Surface.Bounds()
		w, h := max(0, bounds.Dx()), max(0, bounds.Dy())
		var token uv.SnapshotToken
		if versioned, ok := v.Surface.(uv.SnapshotSurface); ok {
			token = versioned.SnapshotToken()
		}
		sized := s.directbuf.RenderBuffer != nil && s.directbuf.Width() == w && s.directbuf.Height() == h
		if token.Owner == nil || token.Generation == 0 || token != s.snapshotToken ||
			!imagePlacementsEqual(v.Images, previous.Images) || !sized {
			if s.directbuf.RenderBuffer == nil {
				s.directbuf = uv.NewScreenBuffer(w, h)
			} else if !sized {
				s.directbuf.Resize(w, h)
			}
			s.directbuf.Method = ansi.GraphemeWidth
			// Copy every new completed generation. A repeated publication reuses
			// these detached cells, never the producer's mutable buffer. When
			// they hold the producer's previous generation, only changed rows
			// are copied; anything unproven redraws the whole snapshot.
			delta, ok := v.Surface.(uv.DeltaSurface)
			// Sixel extraction replaces marker cells with blanks in directbuf.
			// Such a buffer is not the exact prior producer generation, even
			// when its token matches. Redraw before extracting the next tiles.
			s.deltaRows.snapshotScreen = snapshotScreen{s.directbuf.Buffer}
			if len(s.deltaRows.rows) != h {
				s.deltaRows.rows = make([]bool, h)
				s.sourceRows = make([]uint64, h)
			}
			clear(s.deltaRows.rows)
			full := !ok || !sized || len(previous.sixels) != 0 || token.Owner == nil || token == s.snapshotToken ||
				!delta.DrawSince(&s.deltaRows, s.directbuf.Bounds(), s.snapshotToken)
			if full {
				s.directbuf.Clear()
				v.Surface.Draw(s.deltaRows.snapshotScreen, s.directbuf.Bounds())
			}
			v.sixels = snapshotSixelTiles(s.directbuf.Buffer, v.Images)
			s.surfaceFrame++
			for y := range s.sourceRows {
				if full || s.deltaRows.rows[y] || len(v.sixels) != 0 {
					s.sourceRows[y] = s.surfaceFrame
				}
			}
		} else {
			v.sixels = previous.sixels
		}
		s.snapshotToken = token
		v.surfaceFrame = s.surfaceFrame
	} else {
		s.snapshotToken = uv.SnapshotToken{}
	}
	if v.Cursor != nil {
		cursor := *v.Cursor
		v.Cursor = &cursor
	}
	if v.ProgressBar != nil {
		progress := *v.ProgressBar
		v.ProgressBar = &progress
	}
	if len(v.Images) > 0 {
		if imagePlacementsEqual(v.Images, previous.Images) {
			v.Images = previous.Images
		} else {
			v.Images = append([]ImagePlacement(nil), v.Images...)
		}
	}
	// The producer still owns its conversion buffer and this slot. No consumer
	// can read either until the short mailbox exchange below.
	frame := s.producer
	if v.Surface != nil {
		w, h := s.directbuf.Width(), s.directbuf.Height()
		if frame.buffer.RenderBuffer == nil {
			frame.buffer = uv.NewScreenBuffer(w, h)
		} else if frame.buffer.Width() != w || frame.buffer.Height() != h {
			frame.buffer.Resize(w, h)
			frame.rows = nil
		}
		if len(frame.rows) != h {
			frame.rows = make([]uint64, h)
		}
		frame.buffer.Method = ansi.GraphemeWidth
		for y, generation := range s.sourceRows {
			if frame.rows[y] != generation {
				copy(frame.buffer.Lines[y], s.directbuf.Lines[y])
				frame.rows[y] = generation
			}
		}
	}
	s.producedView = v
	frame.view = v
	s.viewMu.Lock()
	s.published++
	frame.sequence = s.published
	s.producer, s.pending = s.pending, frame
	s.framePending = true
	if w := s.sixelWork; w != nil {
		// These tiles already come from the detached producer surface.
		// Cancel obsolete work here, while a slow terminal write cannot
		// hold us back. For string views the writer does extraction.
		if v.Surface != nil && v.surfaceFrame != previous.surfaceFrame {
			w.publish(v.sixels)
		} else if v.Surface == nil && (previous.Surface != nil || v.Content != previous.Content || !imagePlacementsEqual(v.Images, previous.Images)) {
			w.publish(nil)
		}
	}
	s.view = v
	s.viewMu.Unlock()
}

type snapshotScreen struct{ *uv.Buffer }

func (snapshotScreen) WidthMethod() uv.WidthMethod { return ansi.GraphemeWidth }

// SetCellRow replaces a complete, valid row in the producer snapshot. The
// caller owns its scratch row; copy now, before it is reused for the next row
// or Update. This deliberately is not a method on UV's damage-tracking screen.
func (s snapshotScreen) SetCellRow(y int, row []uv.Cell) {
	if y < 0 || y >= len(s.Lines) || len(row) != len(s.Lines[y]) {
		return
	}
	copy(s.Lines[y], row)
}

// snapshotRows records changed rows in one conversion into the producer buffer.
// CellAt exposes a mutable cell, so reads through that API are conservative.
type snapshotRows struct {
	snapshotScreen
	rows []bool
}

func (d *snapshotRows) mark(y int) {
	if y >= 0 && y < len(d.rows) {
		d.rows[y] = true
	}
}
func (d *snapshotRows) SetCell(x, y int, c *uv.Cell) { d.mark(y); d.snapshotScreen.SetCell(x, y, c) }
func (d *snapshotRows) CellAt(x, y int) *uv.Cell     { d.mark(y); return d.snapshotScreen.CellAt(x, y) }
func (d *snapshotRows) SetCellRow(y int, row []uv.Cell) {
	d.mark(y)
	d.snapshotScreen.SetCellRow(y, row)
}

// takeFrame transfers an immutable snapshot to the writer. The previous writer
// slot becomes mailbox scratch, never the slot the producer is filling.
func (s *cursedRenderer) takeFrame() (*rendererFrame, *[2]int) {
	s.viewMu.Lock()
	held := time.Now()
	if s.framePending {
		s.consumer, s.pending = s.pending, s.consumer
		s.framePending = false
	}
	frame, size := s.consumer, s.pendingSize
	s.pendingSize = nil
	s.snapshotHold = time.Since(held)
	s.viewMu.Unlock()
	return frame, size
}

// drawFrame prepares the writer's grid without holding the producer mailbox.
// A slow resize, comparison, text layout or descheduled writer cannot hold the
// next UI handoff. Terminal output remains owned by the same single writer.
func (s *cursedRenderer) drawFrame(closing bool) (View, bool) {
	frame, size := s.takeFrame()
	view := frame.view
	resized := size != nil
	if size != nil {
		s.applyResize(size[0], size[1])
	}
	frameArea := uv.Rect(0, 0, s.width, s.height)
	var content *uv.StyledString
	if view.Surface != nil {
		if !view.AltScreen {
			frameArea.Max.Y = frame.buffer.Height()
		}
	} else {
		content = uv.NewStyledString(view.Content)
		if len(view.Content) == 0 {
			frameArea.Max.Y = 0
		}
		if !view.AltScreen {
			frameArea.Max.Y = content.Height()
		}
	}
	if s.starting && s.hardTabs {
		_, _ = s.scr.WriteString(ansi.SetTabEvery8Columns)
	}
	sixelReady := s.sixelWork != nil && s.sixelWork.revision.Load() != s.sixelPrepared
	if !resized && !s.starting && !s.kittyInvalid && !s.sixelInvalid && !sixelReady && !s.bidiPending && s.probeSequence == "" &&
		!closing && viewEquals(s.lastView, &view) && frameArea == s.cellbuf.Bounds() {
		return view, true
	}
	s.starting = false
	s.bidiPending = false
	if frameArea != s.cellbuf.Bounds() {
		s.rowBase = false
		s.scr.Erase()
		s.cellbuf.Touched = nil
		s.cellbuf.Resize(frameArea.Dx(), frameArea.Dy())
	}
	if view.Surface != nil {
		if frame.buffer.Bounds() == s.cellbuf.Bounds() {
			if len(s.consumedRows) != len(frame.rows) {
				s.consumedRows = make([]uint64, len(frame.rows))
				s.rowBase = false
			}
			if s.rowBase && !resized && !s.sixelAny && len(view.Images) == 0 {
				for y, generation := range frame.rows {
					if generation != s.consumedRows[y] {
						s.cellbuf.ReplaceRow(y, frame.buffer.Lines[y])
					}
				}
			} else {
				s.cellbuf.Replace(frame.buffer.Buffer)
			}
			copy(s.consumedRows, frame.rows)
			s.rowBase = len(view.Images) == 0 && frameArea.Dy() <= s.height
		} else {
			s.rowBase = false
			// Terminal resize can precede the model's new geometry. Never
			// retain stale cells outside the latest complete source snapshot.
			s.cellbuf.Clear()
			frame.buffer.Draw(s.cellbuf, s.cellbuf.Bounds())
			for y := 0; y < s.cellbuf.Height(); y++ {
				s.cellbuf.TouchLine(0, y, s.cellbuf.Width())
			}
		}
	} else {
		s.rowBase = false
		s.cellbuf.Clear()
		content.Draw(s.cellbuf, s.cellbuf.Bounds())
		s.snapshotSixelContent(&view)
	}
	if frameHeight := frameArea.Dy(); frameHeight > s.height {
		s.cellbuf.Lines = s.cellbuf.Lines[frameHeight-s.height:]
	}
	view.sixels = clipSixelTiles(view.sixels, s.cellbuf.Bounds())
	tiles := view.sixels
	if closing {
		tiles = nil
	}
	// Only worker ownership/publication needs the mailbox lock. A producer may
	// have published while this frame was prepared; never replace its newer
	// raster request with this consumed frame's clipped tiles.
	s.viewMu.Lock()
	held := time.Now()
	if s.sixelWork == nil && len(tiles) > 0 {
		s.sixelWork = newSixelWork(s.graphicsWake, s.kittyTmux)
	}
	if w := s.sixelWork; w != nil {
		if frame.sequence == s.published {
			w.publish(tiles)
		} else {
			w.publish(s.view.sixels)
		}
	}
	s.snapshotHold += time.Since(held)
	s.viewMu.Unlock()
	return view, false
}

// reset implements renderer.
func (s *cursedRenderer) reset() {
	s.mu.Lock()
	reset(s)
	s.mu.Unlock()
}

func reset(s *cursedRenderer) {
	s.buf.Reset()
	s.starting = true
	s.kittyInvalid = len(s.kittyImages) > 0 || len(s.kittyUncertain) > 0 || len(s.kittyHidden) > 0
	s.sixelInvalid = s.sixelAny || len(s.sixelUncertain) > 0
	scr := uv.NewTerminalRenderer(&s.buf, s.env)
	scr.SetColorProfile(s.profile)
	scr.SetRelativeCursor(true) // Always start in inline mode
	scr.SetFullscreen(false)    // Always start in inline mode
	if s.lastView != nil && s.lastView.AltScreen {
		// reset may happen while still on the alternate screen. close/start
		// separately own physical mode changes during suspend/resume.
		scr.SetFullscreen(true)
		scr.SetRelativeCursor(false)
	}
	if s.hardTabs {
		scr.SetTabStops(s.width)
	} else {
		scr.SetTabStops(-1)
	}
	scr.SetBackspace(s.backspace)
	scr.SetMapNewline(s.mapnl)
	scr.SetScrollOptim(runtime.GOOS != "windows") // disable scroll optimization on Windows due to bugs in some terminals
	s.scr = scr
	// A new terminal diff has no physical-screen history. The producer's
	// retained snapshot may be byte-identical to cellbuf after resume, so
	// Replace alone cannot mark it dirty. Repaint every retained row once;
	// preserve inline cursor position rather than erasing unrelated output.
	for y := 0; y < s.cellbuf.Height(); y++ {
		s.cellbuf.TouchLine(0, y, s.cellbuf.Width())
	}
}

// setColorProfile implements renderer.
func (s *cursedRenderer) setColorProfile(p colorprofile.Profile) {
	s.mu.Lock()
	s.profile = p
	s.scr.SetColorProfile(p)
	s.mu.Unlock()
}

// resize implements renderer.
func (s *cursedRenderer) resize(w, h int) {
	// The event loop records the size under viewMu; the next flush applies it
	// before drawing, so a resize never waits for a terminal write (Crude).
	s.viewMu.Lock()
	s.pendingSize = &[2]int{w, h}
	s.viewMu.Unlock()
}

// applyResize marks the screen for a full redraw at the new size. Called
// with s.mu held. Alt screen terminals may scroll on resize, so the old
// content is never trusted.
func (s *cursedRenderer) applyResize(w, h int) {
	s.scr.Erase()
	s.textRows = nil
	s.sixelInvalid = true
	s.width, s.height = w, h
	s.scr.Resize(s.width, s.height)
}

// clearScreen implements renderer.
func (s *cursedRenderer) clearScreen() {
	s.mu.Lock()
	// Move the cursor to the top left corner of the screen and trigger a full
	// screen redraw.
	s.scr.MoveTo(0, 0)
	s.scr.Erase()
	s.textRows = nil
	s.kittyInvalid = len(s.kittyImages) > 0 || len(s.kittyUncertain) > 0 || len(s.kittyHidden) > 0
	s.sixelInvalid = s.sixelAny || len(s.sixelUncertain) > 0
	s.mu.Unlock()
}

// enableAltScreen sets the alt screen mode.
// Note that this writes to the buffer directly if write is true.
func enableAltScreen(s *cursedRenderer, enable bool, write bool) {
	if enable {
		enterAltScreen(s, write)
	} else {
		exitAltScreen(s, write)
	}
}

func enterAltScreen(s *cursedRenderer, write bool) {
	s.scr.SaveCursor()
	if write {
		s.buf.WriteString(ansi.SetModeAltScreenSaveCursor)
	}
	s.scr.SetFullscreen(true)
	s.scr.SetRelativeCursor(false)
	s.scr.Erase()
}

func exitAltScreen(s *cursedRenderer, write bool) {
	s.scr.Erase()
	s.scr.SetRelativeCursor(true)
	s.scr.SetFullscreen(false)
	if write {
		s.buf.WriteString(ansi.ResetModeAltScreenSaveCursor)
	}
	s.scr.RestoreCursor()
}

// enableTextCursor sets the text cursor mode.
func enableTextCursor(s *cursedRenderer, enable bool) {
	if enable {
		_, _ = s.scr.WriteString(ansi.SetModeTextCursorEnable)
	} else {
		_, _ = s.scr.WriteString(ansi.ResetModeTextCursorEnable)
	}
}

// setSyncdUpdates implements renderer.
func (s *cursedRenderer) setSyncdUpdates(syncd bool) {
	s.mu.Lock()
	s.syncdUpdates = syncd
	s.mu.Unlock()
}

// setWidthMethod implements renderer.
func (s *cursedRenderer) setWidthMethod(method ansi.Method) {
	s.mu.Lock()
	if method == ansi.GraphemeWidth {
		// Turn on Unicode mode (2027) for accurate grapheme width calculation.
		// This is needed for proper rendering of wide characters and emojis.
		_, _ = s.scr.WriteString(ansi.SetModeUnicodeCore)
	} else if s.cellbuf.Method == ansi.GraphemeWidth {
		// Turn off Unicode mode if we're switching away from grapheme width
		// calculation to avoid issues with some terminals that might still be
		// in Unicode mode and render characters incorrectly.
		_, _ = s.scr.WriteString(ansi.ResetModeUnicodeCore)
	}
	s.cellbuf.Method = method
	s.mu.Unlock()
}

// insertAbove implements renderer.
func (s *cursedRenderer) insertAbove(str string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(str) == 0 {
		return nil
	}

	var sb strings.Builder
	w, h := s.cellbuf.Width(), s.cellbuf.Height()
	_, y := s.scr.Position()

	// We need to scroll the screen up by the number of lines in the queue.
	sb.WriteByte('\r')
	down := h - y - 1
	if down > 0 {
		sb.WriteString(ansi.CursorDown(down))
	}

	lines := strings.Split(str, "\n")
	offset := len(lines)
	for _, line := range lines {
		lineWidth := ansi.StringWidth(line)
		if w > 0 && lineWidth > w {
			offset += (lineWidth / w)
		}
	}

	// Scroll the screen up by the offset to make room for the new lines.
	sb.WriteString(strings.Repeat("\n", offset))

	// XXX: Now go to the top of the screen, insert new lines, and write
	// the queued strings. It is important to use [Screen.moveCursor]
	// instead of [Screen.move] because we don't want to perform any checks
	// on the cursor position.
	up := offset + h - 1
	sb.WriteString(ansi.CursorUp(up))
	sb.WriteString(ansi.InsertLine(offset))
	for _, line := range lines {
		sb.WriteString(line)
		sb.WriteString(ansi.EraseLineRight)
		sb.WriteString("\r\n")
	}

	s.scr.SetPosition(0, 0)

	if s.logger != nil {
		s.logger.Printf("insert above: %q", sb.String())
	}

	_, err := io.WriteString(s.w, sb.String())
	if err != nil {
		return fmt.Errorf("bubbletea: error writing insert above to the writer: %w", err)
	}

	return nil
}

// onMouse implements renderer.
func (s *cursedRenderer) onMouse(m MouseMsg) Cmd {
	s.viewMu.Lock()
	handler := s.onMouseView
	s.viewMu.Unlock()
	if handler != nil {
		return handler(m)
	}
	return nil
}

func setProgressBar(s *cursedRenderer, pb *ProgressBar) {
	if pb == nil {
		_, _ = s.scr.WriteString(ansi.ResetProgressBar)
		return
	}

	var seq string
	switch pb.State {
	case ProgressBarNone:
		seq = ansi.ResetProgressBar
	case ProgressBarDefault:
		seq = ansi.SetProgressBar(pb.Value)
	case ProgressBarError:
		seq = ansi.SetErrorProgressBar(pb.Value)
	case ProgressBarIndeterminate:
		seq = ansi.SetIndeterminateProgressBar
	case ProgressBarWarning:
		seq = ansi.SetWarningProgressBar(pb.Value)
	}
	if seq != "" {
		_, _ = s.scr.WriteString(seq)
	}
}

func viewEquals(a, b *View) bool {
	if a == nil || b == nil {
		return false
	}

	if a.Content != b.Content ||
		a.TextSizing != b.TextSizing ||
		a.SixelCopy != b.SixelCopy ||
		(a.Surface == nil) != (b.Surface == nil) ||
		a.surfaceFrame != b.surfaceFrame ||
		a.AltScreen != b.AltScreen ||
		a.DisableBracketedPasteMode != b.DisableBracketedPasteMode ||
		a.FileDrops != b.FileDrops || a.RemoteFileDrops != b.RemoteFileDrops ||
		a.ReportFocus != b.ReportFocus ||
		a.MouseMode != b.MouseMode ||
		a.WindowTitle != b.WindowTitle ||
		a.IconName != b.IconName ||
		a.ForegroundColor != b.ForegroundColor ||
		a.BackgroundColor != b.BackgroundColor ||
		a.KeyboardEnhancements != b.KeyboardEnhancements {
		return false
	}
	if !imagePlacementsEqual(a.Images, b.Images) {
		return false
	}

	if (a.Cursor == nil) != (b.Cursor == nil) {
		return false
	}
	if a.Cursor != nil && b.Cursor != nil {
		if a.Cursor.X != b.Cursor.X ||
			a.Cursor.Y != b.Cursor.Y ||
			a.Cursor.Shape != b.Cursor.Shape ||
			a.Cursor.Blink != b.Cursor.Blink ||
			a.Cursor.Color != b.Cursor.Color {
			return false
		}
	}

	if (a.ProgressBar == nil) != (b.ProgressBar == nil) {
		return false
	}
	if a.ProgressBar != nil && b.ProgressBar != nil {
		if *a.ProgressBar != *b.ProgressBar {
			return false
		}
	}

	return true
}

func keyboardEnhancementsFlags(ke KeyboardEnhancements) int {
	flags := 1 // always enable basic key disambiguation
	if ke.ReportEventTypes {
		flags |= ansi.KittyReportEventTypes
	}
	if ke.ReportAlternateKeys {
		flags |= ansi.KittyReportAlternateKeys
	}
	if ke.ReportAllKeysAsEscapeCodes {
		flags |= ansi.KittyReportAllKeysAsEscapeCodes
	}
	if ke.ReportAssociatedText {
		flags |= ansi.KittyReportAssociatedKeys
	}
	return flags
}

// flushedBytes reports the bytes the last flush wrote. Called only from the
// renderer goroutine after flush returns.
func (s *cursedRenderer) flushedBytes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.written
}

// flushSample returns counters from the completed writer pass, never from the
// producer. Hold excludes waiting to acquire the snapshot lock.
func (s *cursedRenderer) flushSample() FlushSample {
	s.mu.Lock()
	defer s.mu.Unlock()
	return FlushSample{Bytes: s.written, SnapshotHold: s.snapshotHold, OutputWrite: s.outputWrite}
}
