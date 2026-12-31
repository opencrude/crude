package viewmodel

import (
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/tui/wm"
)

// Transient editor aids share chrome and dismissal. Their request owners keep
// cancellation and source validation; WindowFrame/OverlayHost keep interaction.
func (m *App) newEditorPopover(id ui.OverlayID, title string, body ui.Component, focus ui.ComponentID, bounds ui.Rect) (*ui.WindowFrameWidget, *wm.FloatingWindow) {
	frame := ui.NewWindowFrameWidget(m.Theme, ui.ComponentID(string(id)+"/frame"),
		ui.FramePopover, title, body, nil, false, bounds.W, bounds.H)
	if focus != "" {
		frame.Focus(focus)
	}
	window := wm.NewFloatingWindow(string(id), "", frame, bounds.W, bounds.H,
		wm.WithDecoration(false), wm.WithMovable(false), wm.WithResizable(false),
		wm.WithClosable(false), wm.WithFocusable(true), wm.WithModal(false),
		wm.WithClickOutside(wm.ClickOutsideCloseRoute))
	window.SetPosition(bounds.X, bounds.Y)
	return frame, window
}

// Editor aids retain their original source point. The caller supplies the
// source check: semantic requests need canonical text, but local edits do not.
type editorPopoverAnchor struct {
	editor        *editor.Editor
	matches       func() bool
	generation    uint64
	width, height int
	// point is the source position the popover belongs to: the caret, or
	// the symbol under a resting pointer.
	point editor.Position
}

func (m *App) editorPopoverAnchor(ed *editor.Editor, width, height int) *editorPopoverAnchor {
	if ed == nil {
		return nil
	}
	source, current := ed.CurrentInsightSource()
	if !current {
		return nil
	}
	revision, selection := ed.Revision(), currentCodeActionSelection(ed)
	return m.anchorEditorPopover(ed, width, height, func() bool {
		return ed.Revision() == revision && ed.MatchesInsightSource(source) && selection == currentCodeActionSelection(ed)
	})
}

func (m *App) anchorEditorPopover(ed *editor.Editor, width, height int, matches func() bool) *editorPopoverAnchor {
	return &editorPopoverAnchor{editor: ed, matches: matches, generation: m.workspaces.switchGen.Load(),
		width: width, height: height, point: editor.Position{Line: ed.CursorLine(), Col: ed.CursorCol()}}
}

// textPromptSize bounds the prompts of openEditorTextPrompt.
const (
	textPromptWidth  = 70
	textPromptHeight = 10
)

func (a *editorPopoverAnchor) current(m *App) bool {
	return a != nil && m.EditorState.Editor == a.editor && a.editor.IsOpen() &&
		a.generation == m.workspaces.switchGen.Load() && a.matches()
}

func (m *App) positionSourcePopover(id ui.OverlayID, a *editorPopoverAnchor) bool {
	window := m.overlayHost.Window(id)
	if window == nil || a == nil {
		return false
	}
	root := window.Content.(interface{ Root() ui.Component }).Root().(*ui.WindowFrame)
	size := root.Measure(ui.LayoutContext{}, ui.Constraints{
		MaxW: min(a.width, max(1, m.width-4)), MaxH: min(a.height, max(1, m.height-4)),
	})
	bounds, visible := m.editorPositionHelpBounds(a.editor, a.point, size.W, size.H)
	if !visible {
		m.overlayHost.Close(id)
		return false
	}
	if x, y := window.Position(); x != bounds.X || y != bounds.Y {
		window.SetPosition(bounds.X, bounds.Y)
	}
	if w, h := window.Size(); w != bounds.W || h != bounds.H {
		window.SetSize(bounds.W, bounds.H)
	}
	return true
}

func (m *App) syncSourcePopovers() {
	for _, popup := range []struct {
		id     ui.OverlayID
		anchor *editorPopoverAnchor
	}{
		{ui.OverlayTextPrompt, m.editor.textPromptAnchor},
		{ui.OverlaySymbolHover, m.lsp.popup.Hover},
		{ui.OverlayOutline, m.lsp.popup.Outline},
	} {
		if popup.anchor != nil && !popup.anchor.current(m) {
			m.overlayHost.Close(popup.id)
		}
	}
}

func (m *App) positionSourcePopovers() {
	m.positionSourcePopover(ui.OverlayTextPrompt, m.editor.textPromptAnchor)
	m.positionSourcePopover(ui.OverlaySymbolHover, m.lsp.popup.Hover)
	m.positionSourcePopover(ui.OverlayOutline, m.lsp.popup.Outline)
}

// openEditorTextPrompt asks for one line beside the anchor. A nil anchor is a
// source that the core has not confirmed yet.
func (m *App) openEditorTextPrompt(anchor *editorPopoverAnchor, kind ui.TextPromptKind, title, prompt, initial string, onSubmit func(string) error) {
	if anchor == nil {
		m.Feedback.NotifyInfo("Crude is still sending your last edit. Try again in a moment.")
		return
	}
	state := ui.NewTextPromptState(kind, title, prompt, initial)
	state.OnSubmit = onSubmit
	m.mountEditorTextPrompt(state, anchor)
}

// newTextPromptPopover holds a text prompt beside its place in the editor. The
// first line of the prompt is its title, except for a finger.
func (m *App) newTextPromptPopover(state *ui.TextPromptState) (*ui.WindowFrameWidget, *wm.FloatingWindow) {
	frame, window := m.newEditorPopover(ui.OverlayTextPrompt, state.Title, ui.TextPromptBody(m.Theme, state), ui.TextPromptFieldID,
		ui.Rect{W: ui.TextPromptPopupWidth(state), H: ui.TextPromptPopupHeight(state)})
	if !m.touchViewer() {
		frame.Frame().SetTitleInBody()
	}
	return frame, window
}

func (m *App) mountEditorTextPrompt(state *ui.TextPromptState, anchor *editorPopoverAnchor) {
	m.closeTextPrompt()
	_, window := m.newTextPromptPopover(state)
	anchor.width = ui.TextPromptPopupWidth(state)
	m.overlayHost.Open(ui.OverlayTextPrompt, window, ui.PopoverPolicy(true), func() {
		if m.TextPrompt == state {
			m.TextPrompt = nil
			m.editor.textPromptAnchor = nil
		}
	})
	m.TextPrompt, m.editor.textPromptAnchor = state, anchor
	m.positionSourcePopover(ui.OverlayTextPrompt, anchor)
}
