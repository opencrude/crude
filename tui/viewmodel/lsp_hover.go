package viewmodel

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/chatprojection"
	"crude/tui/editor"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/insight"
)

// Symbol documentation follows VS Code's verified defaults: the pointer rests
// 300 ms on source text before the server is asked (editor.hover.delay), and
// a card the pointer left closes 300 ms later (editor.hover.hidingDelay).
// Pointer motion alone never sends a request.
const (
	symbolHoverDelay     = 300 * time.Millisecond
	symbolHoverHideDelay = 300 * time.Millisecond
	symbolHoverMaxWidth  = 90
	symbolHoverMaxHeight = 18
)

// symbolHoverRequest is the one documentation question of the focused editor:
// a resting pointer, or Alt+K at the caret. Typing, scrolling, a click, a
// source change, a tab or workspace switch and another pointer target retire
// it; a stale answer is dropped.
type symbolHoverRequest struct {
	editor     *editor.Editor
	service    shellport.LSPService
	generation uint64
	revision   uint64
	path       string
	target     editor.PointerTarget
	pointer    bool
	line, col  int
	width      int
	theme      *theme.Theme
	paths      *rendering.ProjectPaths
	// pictures prepares the documentation's images on the request's worker.
	pictures *documentPictures
	ctx      context.Context
	cancel   context.CancelFunc
	started  bool
}

// symbolHoverCard is the open documentation card and the source it covers.
// A pointer card stays while the pointer is inside [start, end) or on the
// card; a card that includes problems closes when they are republished.
type symbolHoverCard struct {
	editor     *editor.Editor
	pointer    bool
	start, end editor.Position
	problems   bool
	factID     string
	hiding     bool
	// reader shows the card's problems and documentation.
	reader *richReader
}

type symbolHoverDueMsg struct{ owner *symbolHoverRequest }
type symbolHoverHideMsg struct{ sequence uint64 }
type lspHoverResultMsg struct {
	owner *symbolHoverRequest
	hover insight.LSPHover
	rows  []chatprojection.PaintLine
	err   error
}

func (l *lspFeature) retireSymbolHover() {
	if r := l.hover; r != nil {
		l.hover = nil
		r.cancel()
	}
}

func (l *lspFeature) retirePointerHover() {
	if r := l.hover; r != nil && r.pointer {
		l.retireSymbolHover()
	}
}

func (m *App) closeSymbolHoverCard() {
	if m.overlayHost != nil {
		m.overlayHost.Close(ui.OverlaySymbolHover)
	}
	m.lsp.popup.Hover, m.lsp.hoverCard = nil, nil
}

// symbolHoverPassive reports a pointer card the user has not clicked. A
// clicked card is a focused reader and stays until Escape or a click outside.
func (m *App) symbolHoverPassive() bool {
	card := m.lsp.hoverCard
	if card == nil || !card.pointer || m.overlayHost == nil {
		return false
	}
	fw := m.overlayHost.Window(ui.OverlaySymbolHover)
	return fw != nil && m.focusedPopup() != fw
}

// dismissPointerHover is the response to typing, scrolling and clicking.
func (m *App) dismissPointerHover() {
	m.lsp.retirePointerHover()
	if m.symbolHoverPassive() {
		m.closeSymbolHoverCard()
	}
}

func symbolHoverModifierKey(msg tea.KeyPressMsg) bool {
	switch msg.Code {
	case tea.KeyLeftShift, tea.KeyRightShift, tea.KeyLeftCtrl, tea.KeyRightCtrl, tea.KeyLeftAlt, tea.KeyRightAlt,
		tea.KeyLeftSuper, tea.KeyRightSuper, tea.KeyLeftHyper, tea.KeyRightHyper, tea.KeyLeftMeta, tea.KeyRightMeta,
		tea.KeyIsoLevel3Shift, tea.KeyIsoLevel5Shift:
		return true
	}
	return false
}

// symbolHoverKey runs first for every key press. A key retires a resting
// pointer's question; a passive card closes, and Escape closing it is consumed.
func (m *App) symbolHoverKey(msg tea.KeyPressMsg) bool {
	if symbolHoverModifierKey(msg) {
		return false
	}
	m.lsp.retirePointerHover()
	if !m.symbolHoverPassive() || m.readerCoveredByMenu(ui.OverlaySymbolHover) {
		return false
	}
	m.closeSymbolHoverCard()
	return msg.Code == tea.KeyEsc
}

func (card *symbolHoverCard) covers(pos editor.Position) bool {
	before := func(a, b editor.Position) bool { return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col }
	return !before(pos, card.start) && before(pos, card.end)
}

// symbolHoverCoversPointer reports that the open card already shows what the
// pointer rests on, so the problem card must not open over it.
func (m *App) symbolHoverCoversPointer(ed *editor.Editor) bool {
	card := m.lsp.hoverCard
	if card == nil || card.editor != ed {
		return false
	}
	target, ok := ed.PointerTarget()
	return ok && card.covers(target.Pos)
}

// clearEditorPointer forgets the source under the pointer when the pointer is
// over a window or outside the editor.
func (m *App) clearEditorPointer() {
	if m.EditorState != nil && m.EditorState.Editor != nil {
		m.EditorState.Editor.ClearPointerTarget()
	}
}

// symbolHoverPointerMoved runs after the editor recorded a pointer motion.
func (m *App) symbolHoverPointerMoved() tea.Cmd {
	if m.EditorState == nil || m.EditorState.Editor == nil {
		return m.symbolHoverPointerLeft()
	}
	ed := m.EditorState.Editor
	target, ok := ed.PointerTarget()
	if !ok {
		return m.symbolHoverPointerLeft()
	}
	if card := m.lsp.hoverCard; card != nil && card.pointer && card.editor == ed && card.covers(target.Pos) {
		m.lsp.retirePointerHover()
		m.keepSymbolHoverCard()
		return nil
	}
	if r := m.lsp.hover; r != nil && (!r.pointer || r.editor == ed && r.target.Pos.Line == target.Pos.Line &&
		r.target.Start == target.Start && r.target.End == target.End && r.revision == ed.Revision()) {
		return m.hideSymbolHoverCardLater()
	}
	m.lsp.retirePointerHover()
	hide := m.hideSymbolHoverCardLater()
	service := m.symbolHoverService(ed)
	if service == nil || !service.Settings().Hover || !service.AssistanceCapabilities(ed.FilePath()).Hover {
		return hide
	}
	r := m.newSymbolHoverRequest(ed, service, target, true)
	m.lsp.hover = r
	return tea.Batch(hide, tea.Tick(symbolHoverDelay, func(time.Time) tea.Msg { return symbolHoverDueMsg{r} }))
}

// symbolHoverPointerLeft runs when the pointer is not over source text: the
// question is retired and a passive card starts its hiding delay.
func (m *App) symbolHoverPointerLeft() tea.Cmd {
	m.lsp.retirePointerHover()
	return m.hideSymbolHoverCardLater()
}

// symbolHoverPointerOnCard keeps the card the pointer moved into.
func (m *App) symbolHoverPointerOnCard() {
	m.lsp.retirePointerHover()
	m.keepSymbolHoverCard()
}

func (m *App) keepSymbolHoverCard() {
	if card := m.lsp.hoverCard; card != nil && card.hiding {
		card.hiding = false
		m.lsp.hoverHideSequence++
	}
}

func (m *App) hideSymbolHoverCardLater() tea.Cmd {
	card := m.lsp.hoverCard
	if card == nil || card.hiding || !m.symbolHoverPassive() {
		return nil
	}
	card.hiding = true
	m.lsp.hoverHideSequence++
	sequence := m.lsp.hoverHideSequence
	return tea.Tick(symbolHoverHideDelay, func(time.Time) tea.Msg { return symbolHoverHideMsg{sequence} })
}

func (m *App) handleSymbolHoverHide(msg symbolHoverHideMsg) {
	if card := m.lsp.hoverCard; card != nil && card.hiding && msg.sequence == m.lsp.hoverHideSequence && m.symbolHoverPassive() {
		m.closeSymbolHoverCard()
	}
}

func (m *App) symbolHoverService(ed *editor.Editor) shellport.LSPService {
	if m.ws == nil || ed == nil || !ed.IsOpen() || m.asyncIOStopped.Load() {
		return nil
	}
	return m.ws.LSPMgr()
}

func (m *App) newSymbolHoverRequest(ed *editor.Editor, service shellport.LSPService, target editor.PointerTarget, pointer bool) *symbolHoverRequest {
	base, generation := m.lspRequestContext()
	ctx, cancel := context.WithCancel(base)
	line, col := ed.LSPPosition(target.Pos)
	return &symbolHoverRequest{editor: ed, service: service, generation: generation, revision: ed.Revision(),
		path: ed.FilePath(), target: target, pointer: pointer, line: line, col: col,
		width: m.readerWidth(), theme: m.Theme, paths: m.fileLabels().Paths, pictures: m.readerPictures(ctx), ctx: ctx, cancel: cancel}
}

// requestLSPHoverCmd is Alt+K: the focused reader at the caret.
func (m *App) requestLSPHoverCmd() tea.Cmd {
	if m.EditorState == nil {
		return nil
	}
	ed := m.EditorState.Editor
	service := m.symbolHoverService(ed)
	if service == nil || !service.ServerReady() {
		return nil
	}
	if caps := service.AssistanceCapabilities(ed.FilePath()); caps.Producer.InstanceID != "" && !caps.Hover {
		m.Feedback.NotifyInfo("No symbol documentation")
		return nil
	}
	caret := editor.Position{Line: ed.CursorLine(), Col: ed.CursorCol()}
	m.lsp.retireSymbolHover()
	r := m.newSymbolHoverRequest(ed, service, editor.PointerTarget{Pos: caret, Start: caret.Col, End: caret.Col + 1}, false)
	m.lsp.hover = r
	return m.startSymbolHover(symbolHoverDueMsg{r})
}

func (m *App) symbolHoverCurrent(r *symbolHoverRequest) bool {
	return r != nil && m.lsp.hover == r && r.ctx.Err() == nil && m.ws != nil && m.ws.LSPMgr() == r.service &&
		m.acceptsLSPDocument(r.generation, r.path, r.editor, r.revision)
}

// startSymbolHover asks the server and lays out its Markdown off the UI
// goroutine, at the width the card will have.
func (m *App) startSymbolHover(msg symbolHoverDueMsg) tea.Cmd {
	r := msg.owner
	if !m.symbolHoverCurrent(r) || r.started {
		return nil
	}
	r.started = true
	return m.clientIOCommand(r.ctx, func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		hover, err := r.service.RequestHover(ctx, r.path, r.line, r.col)
		out := lspHoverResultMsg{owner: r, hover: hover, err: err}
		if err == nil {
			out.rows = documentationRows(hover.Text, hover.Markdown, r.width, r.theme, r.pictures, r.paths)
		}
		return out
	})
}

// documentationRows lays out server documentation for a reader width cells
// wide: Markdown through the chat's Markdown renderer, with its links and its
// pictures; plain text with the links it names. Control characters show as
// escapes, never reaching the terminal. Run it off the UI goroutine.
func documentationRows(text string, markdown bool, width int, th *theme.Theme, pictures chatprojection.PictureSource, paths *rendering.ProjectPaths) []chatprojection.PaintLine {
	text = literalControls(text)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if th == nil {
		th = theme.DefaultDark()
	}
	labels := ui.FileLabels{Paths: paths, Tokens: ui.NewTokenSet(th)}
	if !markdown {
		return chatprojection.ProjectTextRows(strings.Trim(text, "\r\n"), width, nil, labels)
	}
	return chatprojection.MarkdownRows(rendering.MakeProjectMarkdown(width, th, labels.LinkLabel), labels.Tokens, text, rendering.MarkdownLinks{}, pictures, width)
}

func literalControls(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (m *App) handleLSPHoverResult(msg lspHoverResultMsg) {
	r := msg.owner
	if !m.symbolHoverCurrent(r) {
		return
	}
	m.lsp.hover = nil
	r.cancel()
	if msg.err != nil {
		if !r.pointer {
			m.Feedback.NotifyFailure("Could not get information about this symbol", msg.err)
		}
		return
	}
	m.openSymbolHoverCard(r, msg.rows, msg.hover.Range)
}

// openSymbolHoverCard shows the problems at the point first, then the
// symbol's signature and documentation, in the shared editor reader.
func (m *App) openSymbolHoverCard(r *symbolHoverRequest, docs []chatprojection.PaintLine, wire *insight.LSPNavigationRange) {
	ed, pos := r.editor, r.target.Pos
	diags := ed.DiagnosticsAt(pos.Line, pos.Col)
	if len(docs) == 0 && (r.pointer || len(diags) == 0) {
		// A pointer card without documentation adds nothing to the problem
		// card; passive hover never says that there is no information.
		if !r.pointer {
			m.Feedback.NotifyInfo("No symbol documentation")
		}
		return
	}
	rows := docs
	title, accent, factID := "Symbol documentation", ui.ColorBorder, ""
	if len(diags) > 0 {
		slices.SortStableFunc(diags, func(a, b insight.LSPDiagnostic) int { return cmp.Compare(a.Severity, b.Severity) })
		problems, severity := diagnosticRows(diags, r.width, m.fileLabels())
		rows = problems
		if len(docs) > 0 {
			rows = append(append(append([]chatprojection.PaintLine(nil), problems...), chatprojection.MarkdownBlockSeparator(r.width)), docs...)
		}
		title = diagnosticSeverityLabel(severity)
		if len(diags) > 1 {
			title = "Diagnostics"
		}
		switch severity {
		case editor.DiagError:
			accent = ui.ColorError
		case editor.DiagWarning:
			accent = ui.ColorWarning
		}
		factID, _ = ed.DiagnosticCursor()
	}
	start, end := editor.Position{Line: pos.Line, Col: r.target.Start}, editor.Position{Line: pos.Line, Col: r.target.End}
	if wire != nil {
		if s, e, err := ed.LSPVisualRange(*wire); err == nil && (pos.Line > s.Line || pos.Line == s.Line && pos.Col >= s.Col) &&
			(pos.Line < e.Line || pos.Line == e.Line && pos.Col < e.Col) {
			start, end = s, e
		}
	}
	point := pos
	if r.pointer {
		// The card belongs to the symbol, not to the cell under the pointer.
		if _, _, visible := ed.PositionScreenPosition(start, 0, 0); visible {
			point = start
		}
	}
	reader := m.newRichReader("lsp-hover/reader", rows)
	var actions *ui.ActionBar
	if len(diags) > 0 && !r.pointer {
		actions = m.problemActions(reader)
	}
	width := readerFrameWidth(title, rows)
	anchor := m.editorPopoverAnchor(ed, width, symbolHoverMaxHeight)
	if anchor == nil {
		return
	}
	anchor.point = point
	bounds, visible := m.editorReaderBounds(ed, point, reader, width)
	if !visible || bounds.W <= ui.TooltipChrome || bounds.H < 3 {
		return
	}
	m.clearDiagHoverPopup()
	m.closeSymbolHoverCard()
	var focus ui.ComponentID
	if !r.pointer {
		focus = reader.ID()
	}
	frame, fw := m.newEditorPopover(ui.OverlaySymbolHover, title, reader, focus, bounds)
	if accent != ui.ColorBorder {
		frame.Frame().SetBorderAccent(accent)
	}
	if actions != nil {
		frame.Frame().SetActions(actions)
		frame.Host().MarkLayout()
	}
	card := &symbolHoverCard{editor: ed, pointer: r.pointer, start: start, end: end, problems: len(diags) > 0, factID: factID, reader: reader}
	policy := ui.PopoverPolicy(true)
	policy.Passive = r.pointer
	m.overlayHost.Open(ui.OverlaySymbolHover, fw, policy, func() {
		if m.lsp.popup.Hover == anchor {
			m.lsp.popup.Hover = nil
		}
		if m.lsp.hoverCard == card {
			m.lsp.hoverCard = nil
		}
	})
	m.lsp.popup.Hover, m.lsp.hoverCard = anchor, card
}

// syncSymbolHover retires a card whose problems were republished. Source,
// caret, tab and workspace changes are retired by syncSourcePopovers.
func (m *App) syncSymbolHover() {
	card := m.lsp.hoverCard
	if card == nil {
		return
	}
	if m.overlayHost == nil || m.overlayHost.Window(ui.OverlaySymbolHover) == nil {
		m.lsp.hoverCard = nil
		return
	}
	if card.problems {
		if id, current := card.editor.DiagnosticCursor(); !current || id != card.factID {
			m.closeSymbolHoverCard()
		}
	}
}

func (m *App) isSymbolHoverWindow(fw *wm.FloatingWindow) bool {
	return fw != nil && fw.ID == string(ui.OverlaySymbolHover)
}
