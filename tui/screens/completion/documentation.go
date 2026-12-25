package completion

import (
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/shellchat"
	"crude/tui/theme"
	"crude/tui/ui"
)

// maxMarkdownDocumentation bounds the documentation rendered as Markdown on
// the UI goroutine; longer documentation shows as text with its links.
const maxMarkdownDocumentation = 16 << 10

// documentation shows the chosen row's documentation through the chat's row
// screen, so Markdown renders, links open and pictures show exactly as in a
// chat reply or a symbol documentation card. It changes only key routing.
type documentation struct {
	*shellchat.Screen
	screen   *Screen
	th       *theme.Theme
	pictures chatprojection.PictureSource
	measured *markdownlive.ReadLayout
	paths    *rendering.ProjectPaths
	// rows are laid out for one entry at one width, when layout asks.
	valid      bool
	width      int
	rows       []chatprojection.PaintLine
	plain      []string
	pending    bool
	source     uint64
	generation uint64
}

var documentationSources atomic.Uint64

// SetProjectPaths binds documentation links without changing the completion text.
func (s *Screen) SetProjectPaths(paths *rendering.ProjectPaths) {
	if s.text.paths != paths {
		s.text.paths = paths
		s.text.invalidate()
		s.contentRev++
	}
}

func newDocumentation(th *theme.Theme, screen *Screen) *documentation {
	reader := shellchat.NewWithID(th, TextID)
	reader.SetDocument(true)
	reader.SetSurfaceBackground(ui.ColorPopupBg)
	return &documentation{Screen: reader, screen: screen, th: th, source: 1<<60 + documentationSources.Add(1)}
}

// invalidate shows another entry's documentation from its start.
func (d *documentation) invalidate() {
	d.measured = nil
	d.CancelPointerCapture()
	d.ClearSelection()
	d.ScrollModel().ScrollTo(0)
	d.rebuild()
}

// rebuild lays out the rows again. A change takes effect at once, as a text
// control's content does; the parent lays out again only when the size of
// the documentation changes.
func (d *documentation) rebuild() {
	d.valid = false
	if b := d.Bounds(); b.W > 0 && b.H > 0 {
		d.layoutRows(ui.LayoutContext{}, b)
	}
}

// rowsFor returns the chosen entry's rows for a text width.
func (d *documentation) rowsFor(width int) []chatprojection.PaintLine {
	width = max(1, width)
	if d.valid && d.width == width {
		return d.rows
	}
	watch := &chatprojection.PictureWatch{Source: d.pictures, Layout: d.measured}
	var source chatprojection.PictureSource
	if d.pictures != nil {
		source = watch
	}
	e, selected := d.screen.Entry(d.screen.SelectedID())
	d.rows = entryRows(e, selected, width, d.th, source, d.paths)
	d.measured = watch.Layout
	d.plain = make([]string, len(d.rows))
	for i, row := range d.rows {
		d.plain[i] = row.PlainText()
	}
	d.valid, d.width, d.pending = true, width, watch.Pending
	d.generation++
	return d.rows
}

// entryRows lays out one entry: its label, detail and state, then its
// documentation. Markdown documentation renders as Markdown; plain
// documentation keeps its text and gets the links it names.
func entryRows(e Entry, selected bool, width int, th *theme.Theme, pictures chatprojection.PictureSource, paths *rendering.ProjectPaths) []chatprojection.PaintLine {
	if !selected {
		return chatprojection.TextRows("No completion selected.", width, nil)
	}
	head := []string{literal(e.Label)}
	if e.Detail != "" {
		head = append(head, literal(e.Detail))
	}
	if e.DocumentationState != "" {
		head = append(head, singleLine(e.DocumentationState))
	}
	rows := chatprojection.TextRows(strings.Join(head, "\n"), width, nil)
	rows = append(rows, chatprojection.MarkdownBlockSeparator(width))
	doc := literal(e.Documentation)
	labels := ui.FileLabels{Paths: paths, Tokens: ui.NewTokenSet(th)}
	switch {
	case strings.TrimSpace(doc) == "":
		return append(rows, chatprojection.TextRows("No documentation available.", width, nil)...)
	case e.Markdown && len(doc) <= maxMarkdownDocumentation:
		if th == nil {
			th = theme.DefaultDark()
		}
		return append(rows, chatprojection.MarkdownRows(rendering.MakeProjectMarkdown(width, th, labels.LinkLabel), labels.Tokens, doc, rendering.MarkdownLinks{}, pictures, width)...)
	default:
		return append(rows, chatprojection.ProjectTextRows(strings.Trim(doc, "\r\n"), width, nil, labels)...)
	}
}

// layoutRows publishes the rows for the documentation's bounds. The text
// keeps room for a scrollbar, so it does not rewrap when one appears.
func (d *documentation) layoutRows(ctx ui.LayoutContext, bounds ui.Rect) {
	rows := d.rowsFor(bounds.W - ui.ScrollbarWidth)
	d.SyncScrollMetrics(bounds.H, len(rows))
	d.SetMessages([]chatprojection.MessageRow{{ID: "documentation", ToggleLine: -1, Version: d.generation, Lines: d.plain, Native: rows}},
		shellchat.PaintParams{SourceID: d.source, Generation: d.generation,
			Compose: shellchat.ComposeParams{InnerW: bounds.W, Theme: d.th, MainSBVisible: len(rows) > bounds.H}})
	d.Layout(ctx, bounds)
}

func (d *documentation) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() {
		if e.Key.Code == tea.KeyEsc {
			return ui.EventResult{}
		}
		if plainCharacter(e.Key) {
			return ui.EventResult{}
		}
		if e.Key.Mod == tea.ModCtrl && (e.Key.Code == tea.KeyPgUp || e.Key.Code == tea.KeyPgDown) {
			e.Key.Mod = 0
			return d.Screen.Handle(ctx, e)
		}
		if e.Key.Mod == 0 {
			switch e.Key.Code {
			case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd,
				tea.KeyEnter, tea.KeyTab:
				return d.screen.list.Handle(ctx, e)
			}
		}
	}
	return d.Screen.Handle(ctx, e)
}
