package settingspages

import (
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/imagepreview"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

// catalogDocument shows one read-only Markdown document. The shared chat
// screen owns scrolling, selection, copy, link gestures and the scrollbar.
type catalogDocument struct {
	*shellchat.Screen
	catalogProjection
	submit       func(func() *CatalogLayout)
	active       *CatalogLayout
	retry        bool
	themeVersion uint64
}

type catalogProjection struct {
	tokens                           *ui.TokenSet
	pictures                         chatprojection.PictureSource
	key, text, title, subtitle, icon string
	parsed                           *markdownlive.ReadDocument
	layout, images                   *markdownlive.ReadLayout
	row                              chatprojection.MessageRow
	width                            int
	pending                          bool
}

// CatalogLayout carries the result of one owned projection. A worker never
// touches the mounted screen or its mutable theme and selection.
type CatalogLayout struct {
	catalogProjection
	cancelled atomic.Bool
}

func newCatalogDocument(c *capabilityCatalog) *catalogDocument {
	s := shellchat.NewWithID(c.tokens.Theme(), c.owner.controlID("settings/capabilities/document"))
	s.SetDocument(true)
	s.SetSurfaceBackground(pageSurface)
	return &catalogDocument{Screen: s, catalogProjection: catalogProjection{tokens: c.tokens}, themeVersion: c.tokens.Version}
}

// SetCatalogScheduler binds expensive projections to the shell's joined workers.
func (s *WorkspaceSettingsSurface) SetCatalogScheduler(run func(func() *CatalogLayout)) {
	s.capCatalog.document.submit = run
}

// ApplyCatalogLayout accepts only this page's outstanding work. A newer
// width or document gets the next slot, not a second concurrent worker.
func (s *WorkspaceSettingsSurface) ApplyCatalogLayout(result *CatalogLayout) bool {
	d := s.capCatalog.document
	if result == nil || result != d.active {
		return false
	}
	d.active = nil
	if !result.cancelled.Load() && result.width == max(1, d.Bounds().W-ui.ScrollbarWidth) {
		d.row, d.width, d.pending, d.parsed = result.row, result.width, result.pending, result.parsed
		if d.pending && d.retry {
			d.width = 0
		}
	}
	return !d.Bounds().Empty()
}

func (d *catalogDocument) invalidate() {
	if d.active != nil {
		d.active.cancelled.Store(true)
	}
	d.width, d.pending = 0, false
	d.layout, d.images = &markdownlive.ReadLayout{}, &markdownlive.ReadLayout{}
}

// SetCatalogPictures binds the shell's current, worker-backed picture source.
func (s *WorkspaceSettingsSurface) SetCatalogPictures(source chatprojection.PictureSource) {
	d := s.capCatalog.document
	d.pictures = source
	d.invalidate()
}

// SetCatalogClipboard routes document copy through the shell's clipboard.
func (s *WorkspaceSettingsSurface) SetCatalogClipboard(copy func(string) tea.Cmd) {
	s.capCatalog.document.SetClipboardCopy(copy)
}

// CatalogPicturesReady requests layout only for a reader awaiting a picture.
func (s *WorkspaceSettingsSurface) CatalogPicturesReady() bool {
	d := s.capCatalog.document
	if d.active != nil {
		d.retry = true
	}
	if !d.pending {
		return false
	}
	d.width = 0
	return !d.Bounds().Empty()
}

func (d *catalogDocument) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil || tokens == d.tokens && tokens.Version == d.themeVersion {
		return
	}
	d.tokens, d.themeVersion = tokens, tokens.Version
	d.invalidate()
	d.Screen.SetTheme(tokens.Theme())
	d.Screen.SetTokens(tokens)
}

func (d *catalogDocument) show(key, text, title, subtitle, icon string) {
	if key == d.key && text == d.text && title == d.title && subtitle == d.subtitle && icon == d.icon {
		return
	}
	d.CancelPointerCapture()
	if d.key != key {
		d.ScrollModel().ScrollTo(0)
	}
	d.key, d.text, d.title, d.subtitle, d.icon = key, text, title, subtitle, icon
	d.invalidate()
	d.parsed = nil
	d.row = chatprojection.MessageRow{ID: key, Version: d.row.Version + 1, ToggleLine: -1, Lines: []string{"Reading…"}, Native: chatprojection.TextRows("Reading…", 16, nil)}
}

// Match the synchronous budget of the completion documentation reader.
const inlineCatalogMarkdown = 16 << 10

func (d *catalogDocument) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	if bounds.Empty() && d.active != nil {
		d.active.cancelled.Store(true)
	}
	if !bounds.Empty() {
		d.SetTokens(d.tokens)
		width := max(1, bounds.W-ui.ScrollbarWidth)
		if d.width != width {
			if d.submit == nil || len(d.text) <= inlineCatalogMarkdown {
				d.project(width)
			} else if d.active == nil {
				job := &CatalogLayout{catalogProjection: d.catalogProjection}
				th := *d.tokens.Theme()
				job.tokens = ui.NewTokenSet(&th)
				d.active, d.retry = job, false
				d.submit(func() *CatalogLayout {
					if !job.cancelled.Load() {
						job.project(width)
					}
					return job
				})
			}
		}
		n := len(d.row.Lines)
		d.SyncScrollMetrics(bounds.H, n)
		d.SetMessages([]chatprojection.MessageRow{d.row}, shellchat.PaintParams{
			Generation: d.row.Version, Compose: shellchat.ComposeParams{Theme: d.tokens.Theme(), InnerW: bounds.W, MainSBVisible: n > bounds.H},
		})
	}
	d.Screen.Layout(ctx, bounds)
}

// An external document cannot ask the shell to read a local file, either
// as a picture or as the destination of a link. Web links keep their normal
// Open Link confirmation.
func (d *catalogProjection) image(destination string, width int) (*ui.Picture, bool) {
	if d.pictures == nil || !imagepreview.IsDataURI(destination) {
		return nil, false
	}
	watch := chatprojection.PictureWatch{Source: d.pictures, Layout: d.images}
	return watch.Picture(rendering.MarkdownImage{Destination: destination}, width)
}

func (d *catalogProjection) project(width int) {
	if d.parsed == nil {
		d.parsed = markdownlive.ParseRead(rendering.SanitizeForTerminal(d.text))
	}
	reader := markdownlive.Reader{Labels: ui.FileLabels{Tokens: d.tokens}, Images: d.image, Layout: d.layout}
	if source, ok := d.pictures.(interface {
		MarkdownPictures() *markdownlive.ReadPictures
	}); ok {
		reader.Pictures = source.MarkdownPictures()
	}
	rows, _, pending := reader.Read(d.parsed, width)
	for _, row := range rows {
		for i := range row.Runs {
			run := &row.Runs[i]
			if run.Link.File() {
				run.Link, run.Attr, run.FG = nil, run.Attr&^ui.LinkAttr, d.tokens.Color(ui.ColorFg)
			}
			if !imagepreview.IsDataURI(run.Image) {
				run.Image = ""
			}
		}
	}
	d.pending, d.width = pending, width
	lines := d.heading(width)
	lines = append(lines, chatprojection.DocumentRows(rows, width, rendering.MarkdownLinks{})...)
	d.row = chatprojection.MessageRow{ID: d.key, ToggleLine: -1, Version: d.row.Version + 1, Native: lines, Lines: make([]string, len(lines))}
	for i, line := range lines {
		d.row.Lines[i] = line.PlainText()
	}
}

// heading keeps an owner picture beside the title, not above the content.
// The name and its facts wrap, even on a phone.
func (d *catalogProjection) heading(width int) []chatprojection.PaintLine {
	if d.title == "" {
		return nil
	}
	var rows []chatprojection.PaintLine
	inset := 0
	if width >= 24 {
		pic, pending := d.image(d.icon, min(8, width/4))
		d.pending = d.pending || pending
		if pic != nil && pic.Cols < width-2 {
			rows = chatprojection.PictureRows(pic, "", nil, 0, width)
			inset = pic.Cols + 2
			for i := range rows {
				rows[i].Spans[0].Action = &ui.Action{ID: ui.ImageLinkActionID, Payload: ui.ImageLink{Destination: d.icon}}
			}
		}
	}
	y := 0
	for i, value := range []string{d.title, d.subtitle} {
		span := chatprojection.RowSpan{Role: ui.ColorMuted}
		if i == 0 {
			span.Role, span.Attr = ui.ColorFg, cell.AttrBold
		}
		lines := rendering.WordWrap(rendering.SanitizeForTerminal(value), width-inset)
		if i == 1 {
			lines = wrapFacts(value, width-inset)
		}
		for _, line := range lines {
			if y == len(rows) {
				rows = append(rows, chatprojection.PaintLine{})
			}
			left := max(0, inset-rendering.VisibleWidth(rows[y].PlainText()))
			span.Text = strings.Repeat(" ", left) + line
			rows[y].Spans = append(rows[y].Spans, span)
			y++
		}
	}
	return append(rows, chatprojection.PaintLine{})
}

var _ ui.TextClipboardTarget = (*catalogDocument)(nil)

func (d *catalogDocument) TextValue() string {
	return chatprojection.CopySelection([]chatprojection.MessageRow{d.row}, 0, 0, len(d.row.Lines), 0)
}
func (*catalogDocument) TextEditable() bool      { return false }
func (*catalogDocument) TextSecret() bool        { return false }
func (*catalogDocument) ReplaceTextValue(string) {}
func (d *catalogDocument) TextSelection() (string, bool) {
	return d.SelectedText(), d.HasActiveSelection()
}
func (d *catalogDocument) ClearTextSelection()     { d.ClearSelection() }
func (*catalogDocument) DeleteTextSelection() bool { return false }

// showOverview separates the publisher's Markdown from the settings and
// review forms. The latter must always display literal values.
func (c *capabilityCatalog) showOverview(entry captypes.Entry) {
	var sections []string
	if standing := captypes.StandingOf(entry); !entry.Installed && standing.Word != "" {
		sections = append(sections, "**"+standing.Word+".** "+sentence(entry.Reason))
	}
	if entry.Description != "" {
		sections = append(sections, entry.Description)
	}
	var facts []string
	for _, pair := range [][2]string{{"Source", c.sourceName(entry)}, {"Version", entry.Version}, {"Updated", entry.Updated}} {
		if pair[1] != "" {
			facts = append(facts, "**"+pair[0]+"**  "+strings.Join(strings.Fields(pair[1]), " "))
		}
	}
	if !entry.Installed && c.kind == captypes.KindMCP {
		facts = append(facts, "**Runs on**  "+runsOn(entry))
	}
	if len(facts) > 0 {
		sections = append(sections, strings.Join(facts, "  \n"))
	}
	var links []string
	for _, pair := range [][2]string{{"Website", entry.Website}, {"Repository", entry.Repository}} {
		if link := cell.NewLink(pair[1], ""); link != nil && !link.File() && !strings.ContainsAny(pair[1], "<>") {
			links = append(links, "["+pair[0]+"](<"+pair[1]+">)")
		}
	}
	if len(links) > 0 {
		sections = append(sections, strings.Join(links, "  ·  "))
	}
	if p := c.pendingHere(); p != nil && p.Operation == "details" {
		sections = append(sections, "Reading details…")
	}
	if entry.Document != "" {
		sections = append(sections, "---", entry.Document)
	}
	var meta []string
	for _, value := range []string{captypes.PublisherName(entry), installCount(entry.Popularity), starCount(entry.Stars)} {
		if value != "" {
			meta = append(meta, value)
		}
	}
	c.document.show(c.viewKey(), boundedCapabilityText(strings.Join(sections, "\n\n")), entry.Name, strings.Join(meta, " · "), entry.Picture)
}

func starCount(value int64) string {
	if value <= 0 {
		return ""
	}
	if value == 1 {
		return "1 GitHub star"
	}
	return rendering.FormatCount(int(value)) + " GitHub stars"
}
