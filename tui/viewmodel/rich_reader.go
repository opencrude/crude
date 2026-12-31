package viewmodel

import (
	"strings"
	"sync/atomic"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/screens/shellchat"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
)

// richReader is the reader of every editor popover: symbol documentation,
// parameter information and problems. It is the chat's row screen in
// document mode, so its text links, selects, copies and shows pictures
// exactly as a chat reply and the Markdown preview do. Its rows are laid out
// off the UI goroutine for a fixed width.
type richReader struct {
	*shellchat.Screen
	th         *theme.Theme
	rows       []chatprojection.PaintLine
	plain      []string
	text       string
	width      int
	layoutW    int
	display    chatprojection.MessageRow
	source     uint64
	generation uint64
	actionRows int // of the buttons that the window has below the text
}

var richReaderSources atomic.Uint64

func (m *App) newRichReader(id ui.ComponentID, rows []chatprojection.PaintLine) *richReader {
	screen := shellchat.NewWithID(m.Theme, id)
	screen.SetDocument(true)
	screen.SetSurfaceBackground(ui.ColorPopupBg)
	screen.SetClipboardCopy(m.clipboardCopyCommand)
	r := &richReader{Screen: screen, th: m.Theme, source: 1<<61 + richReaderSources.Add(1)}
	r.rows = rows
	r.width = rowsContentWidth(rows)
	r.plain = make([]string, len(rows))
	for i, row := range rows {
		r.plain[i] = row.PlainText()
	}
	r.text = chatprojection.CopySelection([]chatprojection.MessageRow{{Lines: r.plain, Native: rows}}, 0, 0, len(rows), 0)
	return r
}

// Rows are the reader's content.
func (r *richReader) Rows() []chatprojection.PaintLine { return r.rows }

// Text is the reader's content as plain text.
func (r *richReader) Text() string { return r.text }

// The reader joins the shared text clipboard menu: right-click offers Copy
// selection and Copy, as every read-only text control does.
var _ ui.TextClipboardTarget = (*richReader)(nil)

// TextValue is the reader's whole text.
func (r *richReader) TextValue() string { return r.Text() }

// TextEditable is false: readers are read-only.
func (*richReader) TextEditable() bool { return false }

// TextSecret is false: readers show no secrets.
func (*richReader) TextSecret() bool { return false }

// ReplaceTextValue does nothing: readers are read-only.
func (*richReader) ReplaceTextValue(string) {}

// TextSelection is the selected text, if any.
func (r *richReader) TextSelection() (string, bool) {
	if !r.HasActiveSelection() {
		return "", false
	}
	return r.SelectedText(), true
}

// ClearTextSelection drops the selection.
func (r *richReader) ClearTextSelection() { r.ClearSelection() }

// DeleteTextSelection does nothing: readers are read-only.
func (*richReader) DeleteTextSelection() bool { return false }

// ContentWidth is the widest row, without layout padding at its end.
func (r *richReader) ContentWidth() int {
	return r.width
}

func rowsContentWidth(rows []chatprojection.PaintLine) int {
	width := 0
	for _, row := range rows {
		width = max(width, rendering.VisibleWidth(strings.TrimRight(row.PlainText(), " ")))
		if picture, _, x := row.Picture(); picture != nil {
			width = max(width, x+picture.Cols)
		}
	}
	return width
}

// Measure leaves one column for overflow. Layout uses the same text width
// whether or not a scrollbar is visible.
func (r *richReader) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	rows := r.rowsAt(cs.MaxW)
	h := max(1, len(rows.Lines))
	if cs.MaxH > 0 {
		h = min(h, cs.MaxH)
	}
	w := r.ContentWidth() + ui.ScrollbarWidth
	return cs.ClampSize(ui.Size{W: max(1, w), H: h})
}

// Layout publishes the rows for the reader's bounds before the screen lays
// out its list and scrollbar.
func (r *richReader) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	rows := r.rowsAt(bounds.W)
	track := len(rows.Lines) > bounds.H
	r.SyncScrollMetrics(bounds.H, len(rows.Lines))
	r.SetMessages([]chatprojection.MessageRow{rows},
		shellchat.PaintParams{SourceID: r.source, Generation: r.generation,
			Compose: shellchat.ComposeParams{InnerW: bounds.W, Theme: r.th, MainSBVisible: track}})
	r.Screen.Layout(ctx, bounds)
}

// rowsAt reflows prepared rows only when the popover gets narrower than
// their content. Painting never clips a long message after a shell resize.
func (r *richReader) rowsAt(bodyWidth int) chatprojection.MessageRow {
	width := r.width
	if bodyWidth > 0 {
		width = min(width, max(1, bodyWidth-ui.ScrollbarWidth))
	}
	if r.generation != 0 && width == r.layoutW {
		return r.display
	}
	rows, plain := r.rows, r.plain
	if width < r.width {
		rows = chatprojection.ReflowReaderRows(rows, width)
		plain = make([]string, len(rows))
		for i, line := range rows {
			plain[i] = line.PlainText()
		}
	}
	r.generation++
	r.layoutW = width
	r.display = chatprojection.MessageRow{ID: "reader", ToggleLine: -1, Version: r.generation, Lines: plain, Native: rows}
	return r.display
}

// readerWidth is the width of an editor popover's text: the widest popover,
// without its frame and scrollbar.
func (m *App) readerWidth() int {
	return max(1, min(symbolHoverMaxWidth, max(1, m.width-4))-ui.TooltipChrome-ui.ScrollbarWidth)
}

// readerFrameWidth is the popover width that shows title and rows.
func readerFrameWidth(title string, rows []chatprojection.PaintLine) int {
	return min(symbolHoverMaxWidth, max(ui.TooltipFrameWidth(title, symbolHoverMaxWidth), rowsContentWidth(rows)+ui.TooltipChrome+ui.ScrollbarWidth))
}

// diagnosticRows lays out problems for a reader: each problem's severity label
// in its color, its message with the links it names, and its source.
func diagnosticRows(diags []insight.LSPDiagnostic, width int, labels ui.FileLabels) ([]chatprojection.PaintLine, int) {
	text, severity, colors := diagnosticReaderText(diags, labels.Tokens.NerdFont())
	return chatprojection.ProjectTextRows(text, width, colors, labels), severity
}
