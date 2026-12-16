package viewmodel

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

type terminalImageState struct {
	probeID               uint32
	started               bool
	supported             bool
	sixel                 bool
	sixelProbeID          uint32
	profileKnown          bool
	trueColor             bool
	cellWidth, cellHeight int
}

type terminalImageProbeTimeoutMsg struct{ id uint32 }

// Probe the actual output terminal, not TERM/TERM_PROGRAM guesses. A virtual
// one-pixel placement paints nothing without placeholders. All writes still go
// through Bubble Tea's writer; no extra TTY reader races its input decoder.
func (m *App) probeTerminalImages() tea.Cmd {
	state := &m.terminals.images
	var cleanup string
	if state.probeID != 0 {
		cleanup = terminalImageSequence(fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", state.probeID))
	}
	state.started = true
	state.supported = false
	state.sixel = false
	m.refreshPaneImageGraphics()
	state.probeID = rand.Uint32()
	if state.probeID == 0 {
		state.probeID = 1
	}
	id := state.probeID
	state.sixelProbeID = id
	query := fmt.Sprintf("\x1b_Ga=T,U=1,f=24,s=1,v=1,c=1,r=1,i=%d;AAAA\x1b\\", id)
	return tea.Batch(tea.Raw(cleanup+terminalImageSequence(query)+ansi.RequestPrimaryDeviceAttributes+terminalImageSizeQuery()), tea.Tick(time.Second, func(time.Time) tea.Msg {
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
			for _, attribute := range msg[1:] {
				if attribute == 4 {
					state.sixel = true
				}
			}
			m.refreshPaneImageGraphics()
		}
		return nil, true
	case uv.KittyGraphicsEvent:
		if state.probeID == 0 || uint32(msg.Options.ID) != state.probeID {
			return nil, true // never expose a terminal response as composer input
		}
		id := state.probeID
		state.probeID = 0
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
		state.probeID = 0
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
	if s.supported && (!s.profileKnown || s.trueColor) {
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
