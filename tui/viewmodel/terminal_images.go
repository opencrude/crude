package viewmodel

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/cell"
	"crude/tui/ui"
)

type terminalImageState struct {
	// fewColors: 16 colors or none, so fills cannot separate panels.
	fewColors             bool
	probeID               uint32
	lateProbeID           uint32 // a probe without an answer in time
	started               bool
	supported             bool
	placeholders          bool
	sixel                 bool
	sixelCopy             bool
	sixelProbeID          uint32
	profileKnown          bool
	trueColor             bool
	cellWidth, cellHeight int
}

type terminalImageProbeTimeoutMsg struct{ id uint32 }

// Probe the actual output terminal, not TERM/TERM_PROGRAM guesses. Some
// terminals accept a one-pixel upload but ignore U=1 and print our markers.
// Ask about U explicitly before the placement, with a separate reply ID.
func (m *App) probeTerminalImages() tea.Cmd {
	state := &m.terminals.images
	var cleanup string
	if state.probeID != 0 {
		cleanup = terminalImageSequence(fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", state.probeID))
	}
	state.started = true
	state.lateProbeID = 0
	state.supported = false
	state.placeholders = false
	state.sixel = false
	state.sixelCopy = false
	m.refreshPaneImageGraphics()
	// Some implementations reply with ID zero above signed 32-bit range.
	state.probeID = uint32(rand.Int32N(1<<31-2)) + 1
	id := state.probeID
	state.sixelProbeID = id
	features := fmt.Sprintf("\x1b_Ga=q,i=%d,e=T,U=1\x1b\\", id+1)
	query := fmt.Sprintf("\x1b_Ga=T,U=1,f=32,s=1,v=1,c=1,r=1,i=%d;AAAAAA==\x1b\\", id)
	return tea.Batch(tea.Raw(cleanup+ansi.RequestPrimaryDeviceAttributes+terminalImageSequence(features)+terminalImageSequence(query)+terminalImageSizeQuery()), tea.Tick(time.Second, func(time.Time) tea.Msg {
		return terminalImageProbeTimeoutMsg{id: id}
	}))
}

func terminalImageSizeQuery() string { return ansi.WindowOp(16) + ansi.WindowOp(14) }

func terminalImageSequence(sequence string) string {
	if os.Getenv("TMUX") != "" {
		return ansi.TmuxPassthrough(sequence)
	}
	return sequence
}

func (m *App) handleTerminalImageMessage(msg tea.Msg) (tea.Cmd, bool) {
	state := &m.terminals.images
	refresh := false
	switch msg := msg.(type) {
	case uv.PrimaryDeviceAttributesEvent:
		// DA1 feature 4 advertises Sixel. Do not infer support from WT_SESSION
		// or TERM: SSH, multiplexers and older terminals can change the path.
		if state.sixelProbeID != 0 && len(msg) > 0 {
			state.sixelProbeID = 0
			// tmux claims Sixel for every terminal behind it. It answers as
			// a VT100, puts text in place of a picture that the terminal
			// cannot draw, and erases a picture at the next text on its
			// rows. Kitty pictures pass through it, so they still count.
			state.sixel = slices.Contains(msg[1:], 4) && msg[0] != 1 && os.Getenv("TMUX") == ""
			// DECCRA usually promises only text. Windows Terminal also
			// copies Sixel pixels. Require its direct connection and the
			// live report of both graphics and rectangle operations.
			state.sixelCopy = state.sixel && msg[0] == 61 && slices.Contains(msg[1:], 28) &&
				os.Getenv("WT_SESSION") != "" && os.Getenv("TMUX") == "" && os.Getenv("STY") == "" &&
				os.Getenv("SSH_CONNECTION") == ""
			m.refreshPaneImageGraphics()
		}
		return nil, true
	case uv.KittyGraphicsEvent:
		if id := max(state.probeID, state.lateProbeID); id != 0 && msg.Options.ID == int(id+1) {
			state.placeholders = msg.Options.VirtualPlacement && strings.TrimSpace(string(msg.Payload)) == "OK"
			return nil, true
		}
		id := state.probeID
		if id == 0 {
			id = state.lateProbeID
		}
		if id == 0 || uint32(msg.Options.ID) != id {
			return nil, true // never expose a terminal response as composer input
		}
		state.probeID, state.lateProbeID = 0, 0
		state.supported = strings.TrimSpace(string(msg.Payload)) == "OK"
		m.refreshPaneImageGraphics()
		return tea.Raw(terminalImageSequence(fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", id))), true
	case terminalImageProbeTimeoutMsg:
		if state.sixelProbeID == msg.id {
			state.sixelProbeID = 0
		}
		if state.probeID != msg.id {
			return nil, true
		}
		// A browser on a phone that still starts, or a slow link, answers
		// later. That answer still counts.
		state.probeID, state.lateProbeID = 0, msg.id
		state.supported = false
		m.refreshPaneImageGraphics()
		// A nonresponsive or passthrough-blocked terminal keeps its cell preview.
		return tea.Raw(terminalImageSequence(fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", msg.id))), true
	case uv.CellSizeEvent:
		if msg.Width > 0 && msg.Height > 0 && msg.Width <= 1024 && msg.Height <= 1024 {
			state.cellWidth, state.cellHeight = msg.Width, msg.Height
			refresh = true
		}
	case uv.PixelSizeEvent:
		if m.width > 0 && m.height > 0 && msg.Width >= m.width && msg.Height >= m.height {
			state.cellWidth, state.cellHeight = msg.Width/m.width, msg.Height/m.height
			refresh = true
		}
	case tea.ColorProfileMsg:
		// Foreground RGB encodes image identity, not a visual theme color.
		// Downsampling (including NO_COLOR) must not turn it into another ID.
		state.profileKnown, state.trueColor = true, msg.Profile == colorprofile.TrueColor
		if few := msg.Profile < colorprofile.ANSI256; few != state.fewColors {
			state.fewColors = few
			m.applyLines()
		}
		refresh = true
	case tea.ResumeMsg:
		return m.probeTerminalImages(), true
	default:
		return nil, false
	}
	if refresh {
		m.refreshPaneImageGraphics()
	}
	return nil, true
}

func (s terminalImageState) protocol() tea.ImageProtocol {
	if s.cellWidth <= 0 || s.cellHeight <= 0 {
		return tea.ImageNone
	}
	// Legacy Kitty implementations predate feature queries. Keep their
	// placement path when there is no independently advertised alternative.
	if s.supported && (!s.sixel || s.placeholders) && (!s.profileKnown || s.trueColor) {
		return tea.ImageKitty
	}
	if s.sixel {
		return tea.ImageSixel
	}
	return tea.ImageNone
}

// refreshPaneImageGraphics publishes the terminal's graphics: the root host
// and every window paint pictures with them, image tabs place their images
// with them, and text pictures are prepared again for them.
func (m *App) refreshPaneImageGraphics() {
	graphics := m.terminalGraphics()
	if graphics != m.images.pictures.drawn.graphics {
		m.shellLog("INFO", "DISPLAY", "image_geometry", "columns", m.width, "rows", m.height,
			"cell_width_px", graphics.CellWidth, "cell_height_px", graphics.CellHeight, "protocol", int(graphics.Protocol))
	}
	if m.rootHost != nil {
		m.rootHost.SetImageGraphics(graphics)
	}
	if m.renderCtx != nil {
		m.renderCtx.ImageProtocol, m.renderCtx.ImageCellWidth, m.renderCtx.ImageCellHeight = graphics.Protocol, graphics.CellWidth, graphics.CellHeight
	}
	if m.windowManager != nil {
		for _, fw := range m.windowManager.Windows() {
			fw.MarkContentDirty()
		}
	}
	m.refreshPictures()
	if m.panes.layout == nil {
		return
	}
	changed := false
	for _, view := range m.panes.layout.views {
		if view.image != nil && m.configureImageGraphics(view.image) {
			changed = true
		}
		if view.scene != nil && m.configureSceneGraphics(view.scene) {
			changed = true
		}
		if view.pdf != nil && m.configurePDFGraphics(view.pdf) {
			changed = true
		}
		if view.notebook != nil && m.configureNotebookGraphics(view.notebook) {
			// Notebook placements and picture sources are chosen by layout, not
			// paint. A late capability reply must replace any cell-only preview.
			if m.rootHost != nil {
				m.rootHost.MarkLayout()
			}
			changed = true
		}
	}
	if changed {
		if m.rootHost != nil {
			m.rootHost.MarkComponentPaint(m.panes.layout.ID())
		}
		for _, pane := range m.panes.layout.windows {
			pane.fw.MarkContentDirty()
		}
	}
}

// showSelectionWithoutColor reverses the selected cells of a finished frame in
// a terminal with few colors or none. The fill that shows a selection in other
// terminals is lost there, and with it the row that the keys act on.
func (m *App) showSelectionWithoutColor() {
	if !m.terminals.images.fewColors {
		return
	}
	var fills []cell.Color
	for _, tokens := range []*ui.TokenSet{m.rootHost.Tokens(), m.settings.window.tokens} {
		if tokens == nil {
			continue
		}
		for _, fill := range []cell.Color{tokens.TreeCursorBg(), tokens.Color(ui.ColorSelection), tokens.Color(ui.ColorTextSelection), tokens.Color(ui.ColorAccent), tokens.Color(ui.ColorAccent2)} {
			if !fill.IsDefault() && !slices.ContainsFunc(fills, fill.Equal) {
				fills = append(fills, fill)
			}
		}
	}
	buf := m.compositor.Composited()
	for y := range buf.Height() {
		row := buf.Row(y)
		for x := range row {
			if c := &row[x]; slices.ContainsFunc(fills, c.BG.Equal) {
				// The caret is reversed already, and stays different. Bold ink
				// would give the text another shade than its row.
				c.FG, c.BG, c.Attr = cell.NoColor, cell.NoColor, c.Attr&^cell.AttrBold^cell.AttrReverse
			}
		}
	}
}
