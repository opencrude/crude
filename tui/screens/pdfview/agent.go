package pdfview

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/tui/imagepreview"
	"crude/tui/pdfdoc"
	"crude/tui/recolor"
	"crude/tui/rendering"
	"crude/tui/theme"
)

// This file is the view as an agent uses it. Page numbers start at 1 and
// places are points from the page's top left, as in the saved annotations.
// Everything that reads the document returns a function for a worker; only
// ApplyEdits and Go change the view, on Update.

const (
	// MaxPictureSide is the longest side of a picture for a model.
	MaxPictureSide = 1568
	// maxPictureScale is 288 dots per inch: small print stays legible.
	maxPictureScale = 4
	maxAgentEdits   = 64
	// maxBookBytes leaves room for JSON escapes below the storage limit.
	maxBookBytes   = 12 << 20
	maxSelection   = 8 << 10
	maxFoundPlaces = 40
)

// Area is a rectangle on a page: left, top, right, bottom.
type Area [4]float64

func boxArea(b pdfdoc.Box) Area {
	r := func(v float64) float64 { return math.Round(v*10) / 10 }
	return Area{r(b.X0), r(b.Y0), r(b.X1), r(b.Y1)}
}

// PageArea is an area and its page.
type PageArea struct {
	Page int  `json:"page"`
	Area Area `json:"area"`
}

// ViewState is what the reader sees now.
type ViewState struct {
	State       string          `json:"state"` // ready, opening, password or failed
	Title       string          `json:"title,omitempty"`
	Pages       int             `json:"pages,omitempty"`
	Page        int             `json:"page,omitempty"`
	Label       string          `json:"page_label,omitempty"`
	Size        [2]float64      `json:"page_size,omitzero"`
	Zoom        int             `json:"zoom_percent,omitempty"`
	TextMode    bool            `json:"text_mode,omitempty"`
	Visible     []PageArea      `json:"visible,omitempty"`
	Selection   *SelectionState `json:"selection,omitempty"`
	Asked       []PageArea      `json:"asked_about,omitempty"` // newest last
	Annotations int             `json:"annotations"`
	Private     bool            `json:"annotations_saved"`
}

// SelectionState is the text that the reader selected.
type SelectionState struct {
	Text  string     `json:"text"`
	Areas []PageArea `json:"areas"`
	Cut   bool       `json:"text_cut,omitempty"`
}

// Fence names the open document and its annotations. A change to either one
// makes an earlier inspection stale.
func (s *Screen) Fence() (revision, epoch uint64) {
	if s.notes != nil {
		revision = s.notes.version
	}
	return revision, max(1, s.openGen)
}

// State describes the view without reading the file.
func (s *Screen) State() ViewState {
	switch {
	case s.askPassword:
		return ViewState{State: "password"}
	case s.openErr != nil:
		return ViewState{State: "failed"}
	case s.doc == nil || len(s.layout.pages) == 0:
		return ViewState{State: "opening"}
	}
	page := s.layout.currentPage(s.scrollY)
	info := s.info.Pages[page]
	out := ViewState{State: "ready", Title: s.info.Title, Pages: len(s.info.Pages), Page: page + 1, Label: info.Label,
		Asked: s.asked, Size: [2]float64{info.W, info.H}, Zoom: int(math.Round(s.scale / actualSize * 100)), TextMode: s.reading.page != nil}
	l := s.layout
	first, last := l.visiblePages(s.scrollY, s.scrollY+float64(l.viewH)-1)
	for p := first; p <= last && p < len(l.pages); p++ {
		x0, y0 := l.toDoc(p, 0, 0)
		b := pdfdoc.Box{X0: (s.scrollX - x0) / l.scale, Y0: (s.scrollY - y0) / l.scale,
			X1: (s.scrollX + float64(l.viewW) - x0) / l.scale, Y1: (s.scrollY + float64(l.viewH) - y0) / l.scale}
		if b = s.clip(p, b); !b.Empty() {
			out.Visible = append(out.Visible, PageArea{p + 1, boxArea(b)})
		}
	}
	if notes := s.selectedNotes(); len(notes) > 0 {
		sel := &SelectionState{Text: s.selectedText()}
		if len(sel.Text) > maxSelection {
			sel.Text, sel.Cut = strings.ToValidUTF8(sel.Text[:maxSelection], ""), true
		}
		for _, n := range notes {
			sel.Areas = append(sel.Areas, PageArea{n.Page + 1, boxArea(unionBoxes(n.Boxes))})
		}
		out.Selection = sel
	}
	if s.notes != nil {
		out.Annotations, out.Private = len(s.notes.items), s.notes.store != nil
	}
	return out
}

func (s *Screen) clip(page int, b pdfdoc.Box) pdfdoc.Box {
	size := s.info.Pages[page]
	return pdfdoc.Box{X0: max(0, b.X0), Y0: max(0, b.Y0), X1: min(size.W, b.X1), Y1: min(size.H, b.Y1)}
}

func unionBoxes(boxes []pdfdoc.Box) pdfdoc.Box {
	var out pdfdoc.Box
	for _, b := range boxes {
		out = out.Union(b)
	}
	return out
}

// pageIndex checks a page number from an agent.
func (s *Screen) pageIndex(page int) (int, error) {
	if s.renderer == nil || s.doc == nil {
		return 0, errors.New("the PDF is not open yet")
	}
	if page < 1 || page > len(s.info.Pages) {
		return 0, fmt.Errorf("choose a page from 1 to %d", len(s.info.Pages))
	}
	return page - 1, nil
}

func (r *renderer) loadText(ctx context.Context, page int) (*pdfdoc.PageText, error) {
	key := fmt.Sprintf("%s/%d", r.content, page)
	text, err := r.library.pages.Load(ctx, key, func(ctx context.Context) (*pdfdoc.PageText, error) { return r.doc.Text(ctx, page) })
	if err != nil {
		r.library.pages.Forget(key)
	}
	return text, err
}

// TextLine is one line of a page and where it is.
type TextLine struct {
	Text string `json:"text"`
	Area Area   `json:"area"`
}

// PageLines is the text of a page in reading order. A scan has none.
type PageLines struct {
	Page  int        `json:"page"`
	Size  [2]float64 `json:"page_size"`
	Lines []TextLine `json:"lines"`
	Next  int        `json:"next_line,omitempty"`
}

// ReadLines returns a worker that reads a page from a line, up to a number of
// bytes. Next is the line to continue at, or zero at the end.
func (s *Screen) ReadLines(page, from, limit int) (func(context.Context) (PageLines, error), error) {
	p, err := s.pageIndex(page)
	if err != nil {
		return nil, err
	}
	r := s.renderer
	return func(ctx context.Context) (PageLines, error) {
		text, err := r.loadText(ctx, p)
		if err != nil {
			return PageLines{}, err
		}
		size, err := r.pageSize(ctx, p)
		if err != nil {
			return PageLines{}, err
		}
		out := PageLines{Page: page, Size: [2]float64{size.W, size.H}, Lines: []TextLine{}}
		line, used, start := 0, 0, 0
		for i := 0; i <= len(text.Text); i++ {
			if i < len(text.Text) && text.Text[i] != '\n' {
				continue
			}
			value := strings.TrimSpace(string(text.Text[start:i]))
			if value != "" {
				if line >= from {
					if used += len(value) + 48; used > limit && len(out.Lines) > 0 {
						out.Next = line
						return out, nil
					}
					out.Lines = append(out.Lines, TextLine{value, boxArea(unionBoxes(text.Boxes[start:i]))})
				}
				line++
			}
			start = i + 1
		}
		return out, nil
	}, nil
}

func (r *renderer) pageSize(ctx context.Context, page int) (pdfdoc.Page, error) {
	if p := r.doc.Info().Pages[page]; p.W > 0 {
		return p, nil
	}
	pages, err := r.doc.Measure(ctx, page, page+1)
	if err != nil {
		return pdfdoc.Page{}, err
	}
	return pages[0], nil
}

// FoundPlace is a place where the document has some text.
type FoundPlace struct {
	Page int    `json:"page"`
	Area Area   `json:"area"`
	Line string `json:"line"`
}

// FindPlaces returns a worker that looks for text from a page to the end.
// Case and line breaks do not matter. next is the page to continue at.
func (s *Screen) FindPlaces(query string, page int) (func(context.Context) (places []FoundPlace, next int, err error), error) {
	from, err := s.pageIndex(page)
	if err != nil {
		return nil, err
	}
	want := foldText([]rune(query))
	if len(want.runes) == 0 {
		return nil, errors.New("enter the text to find")
	}
	r, count := s.renderer, len(s.info.Pages)
	return func(ctx context.Context) ([]FoundPlace, int, error) {
		places := []FoundPlace{}
		for p := from; p < count; p++ {
			if len(places) >= maxFoundPlaces {
				return places, p + 1, nil
			}
			plain, err := r.doc.Plain(ctx, p)
			if err != nil {
				return nil, 0, err
			}
			if start, _ := foldText([]rune(plain)).find(want, 0); start < 0 {
				continue
			}
			text, err := r.loadText(ctx, p)
			if err != nil {
				return nil, 0, err
			}
			folded := foldText(text.Text)
			for at := 0; len(places) < maxFoundPlaces; {
				start, end := folded.find(want, at)
				if start < 0 {
					break
				}
				a, _ := lineAround(text, folded.index[start])
				_, b := lineAround(text, folded.index[end-1])
				places = append(places, FoundPlace{p + 1, boxArea(unionBoxes(runBoxes(text, folded.index[start], folded.index[end-1]+1))),
					strings.Join(strings.Fields(string(text.Text[a:b])), " ")})
				at = end
			}
		}
		return places, 0, nil
	}, nil
}

// foldedText compares text without case, line breaks or runs of spaces.
// index maps each rune back to the page's own text.
type foldedText struct {
	runes []rune
	index []int
}

func foldText(text []rune) foldedText {
	out := foldedText{make([]rune, 0, len(text)), make([]int, 0, len(text))}
	for i, r := range text {
		if unicode.IsSpace(r) {
			if n := len(out.runes); n == 0 || out.runes[n-1] == ' ' {
				continue
			}
			r = ' '
		}
		out.runes = append(out.runes, unicode.ToLower(r))
		out.index = append(out.index, i)
	}
	if n := len(out.runes); n > 0 && out.runes[n-1] == ' ' {
		out.runes, out.index = out.runes[:n-1], out.index[:n-1]
	}
	return out
}

func (t foldedText) find(want foldedText, from int) (int, int) {
	for i := from; i+len(want.runes) <= len(t.runes); i++ {
		if slices.Equal(t.runes[i:i+len(want.runes)], want.runes) {
			return i, i + len(want.runes)
		}
	}
	return -1, -1
}

// Picture returns a worker that draws a page, or an area of it, with the
// annotations and selection that the reader has on it. It uses the printed
// colors: a drawing made from it matches the page in any theme. grid adds
// lines that are labeled in points, so a place can be read off the picture.
func (s *Screen) Picture(page int, area Area, grid bool) (func(context.Context) (*image.RGBA, PageArea, error), error) {
	p, err := s.pageIndex(page)
	if err != nil {
		return nil, err
	}
	for _, v := range area {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("the area is not valid")
		}
	}
	var notes, selected []*annotation
	if s.notes != nil {
		notes = slices.Clone(s.notes.pages[p])
	}
	for _, n := range s.selectedNotes() {
		if n.Page == p {
			selected = append(selected, n)
		}
	}
	r, colors := s.renderer, s.colors()
	colors.page = recolor.Theme{}
	return func(ctx context.Context) (*image.RGBA, PageArea, error) {
		size, err := r.pageSize(ctx, p)
		if err != nil {
			return nil, PageArea{}, err
		}
		box := pdfdoc.Box{X1: size.W, Y1: size.H}
		if area != (Area{}) {
			box = pdfdoc.Box{X0: max(0, area[0]), Y0: max(0, area[1]), X1: min(size.W, area[2]), Y1: min(size.H, area[3])}
		}
		if box.X1-box.X0 < 1 || box.Y1-box.Y0 < 1 {
			return nil, PageArea{}, fmt.Errorf("the area is outside the page, which is %.0f × %.0f points", size.W, size.H)
		}
		scale := min(maxPictureScale, MaxPictureSide/max(box.X1-box.X0, box.Y1-box.Y0))
		whole := image.Rect(0, 0, int(math.Ceil(size.W*scale)), int(math.Ceil(size.H*scale)))
		clip := image.Rect(int(box.X0*scale), int(box.Y0*scale), int(math.Ceil(box.X1*scale)), int(math.Ceil(box.Y1*scale))).Intersect(whole)
		sheet := image.NewRGBA(image.Rectangle{Max: clip.Size()})
		fill(sheet, sheet.Rect, paper)
		if err := r.doc.Render(ctx, p, scale, clip, sheet, image.Point{}); err != nil {
			return nil, PageArea{}, err
		}
		j := &tileJob{rect: clip, whole: clip, scale: scale, colors: colors}
		add := func(notes []*annotation, kind markKind) {
			for _, n := range notes {
				if n.Kind == drawing {
					j.marks = append(j.marks, placeDrawing(n, n.X*scale, n.Y*scale, scale))
				}
				for _, b := range n.Boxes {
					j.marks = append(j.marks, mark{int(b.X0 * scale), int(b.Y0 * scale), int(math.Ceil(b.X1 * scale)), int(math.Ceil(b.Y1 * scale)), kind, nil, n.Color})
				}
			}
		}
		add(notes, markSaved)
		add(selected, markSelection)
		j.marks = clipMarks(nil, j.marks, clip)
		done, err := r.tinted(ctx, j, sheet, image.Point{})
		if err != nil {
			return nil, PageArea{}, err
		}
		over := noteText(notes)
		if grid {
			over += pointGrid(box, scale)
		}
		overlay(ctx, done.pixels, over, clip, scale)
		return done.pixels, PageArea{page, boxArea(box)}, ctx.Err()
	}, nil
}

// noteText draws comments and text boxes, which the terminal shows in its own
// font, as SVG in points.
func noteText(notes []*annotation) string {
	const size, line, column = 9.0, 12.0, 5.42 // points of a bundled monospace
	var b strings.Builder
	for _, n := range notes {
		if n.Kind != textBox && n.Kind != comment {
			continue
		}
		lines := rendering.WrapText(rendering.SanitizeForTerminal(n.Text), 34)
		ink, back := theme.Inks[0].Hex(), theme.Note.Hex()
		if n.Kind == comment {
			back = theme.Pin.Hex()
		}
		wide := 0
		for _, l := range lines {
			wide = max(wide, rendering.VisibleWidth(l))
		}
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s" stroke="%s" stroke-width="0.5"/>`,
			n.X, n.Y, float64(wide)*column+8, float64(len(lines))*line+4, back, ink)
		for i, l := range lines {
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" font-family="DejaVu Sans Mono" font-size="%.0f" fill="%s" xml:space="preserve">%s</text>`,
				n.X+4, n.Y+line*float64(i+1), size, ink, escapeXML(l))
		}
	}
	return b.String()
}

// pointGrid draws lines at round distances, about 70 pixels apart, with their
// distance from the page's top left.
func pointGrid(box pdfdoc.Box, scale float64) string {
	step := 500.0
	for _, s := range []float64{10, 20, 50, 100, 200} {
		if s*scale >= 70 {
			step = s
			break
		}
	}
	px := 1 / scale
	var b strings.Builder
	line := func(x0, y0, x1, y1, tx, ty, at float64) {
		fmt.Fprintf(&b, `<path d="M%.2f %.2fL%.2f %.2f" stroke="%s" stroke-opacity="0.4" stroke-width="%.3f"/>`, x0, y0, x1, y1, theme.Ruler.Hex(), px)
		label := fmt.Sprintf("%.0f", at)
		fmt.Fprintf(&b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" fill="white" fill-opacity="0.85"/>`, tx, ty, float64(len(label))*7.3*px+4*px, 14*px)
		fmt.Fprintf(&b, `<text x="%.2f" y="%.2f" font-family="DejaVu Sans Mono" font-size="%.3f" fill="%s">%s</text>`, tx+2*px, ty+11*px, 12*px, theme.Ruler.Hex(), label)
	}
	for x := math.Ceil(box.X0/step) * step; x < box.X1; x += step {
		line(x, box.Y0, x, box.Y1, x+px, box.Y0+px, x)
	}
	for y := math.Ceil(box.Y0/step) * step; y < box.Y1; y += step {
		line(box.X0, y, box.X1, y, box.X0+px, y+px, y)
	}
	return b.String()
}

// overlay draws SVG in page points over a picture of the page. A failure
// leaves the picture without it.
func overlay(ctx context.Context, img *image.RGBA, svg string, clip image.Rectangle, scale float64) {
	if svg == "" {
		return
	}
	art := imagepreview.Artwork{SVG: fmt.Sprintf(`<svg viewBox="%.3f %.3f %.3f %.3f">%s</svg>`,
		float64(clip.Min.X)/scale, float64(clip.Min.Y)/scale, float64(clip.Dx())/scale, float64(clip.Dy())/scale, svg)}
	if pic, err := art.Draw(ctx, clip.Size(), image.Rectangle{Max: clip.Size()}); err == nil {
		draw.Draw(img, img.Rect, pic, image.Point{}, draw.Over)
	}
}

func escapeXML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Edit is one change that an agent makes to the annotations.
type Edit struct {
	Action string  `json:"action"` // add, update or delete
	ID     string  `json:"id"`
	Kind   string  `json:"kind"` // highlight, comment, text_box, drawing or bookmark
	Page   int     `json:"page"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Text   string  `json:"text"`
	Quote  string  `json:"quote"`
	Areas  []Area  `json:"areas"`
	SVG    string  `json:"svg"`
	Typst  string  `json:"typst"`
	Size   float64 `json:"font_size"`
	Color  string  `json:"color"` // of a highlight
}

// EditResult is where a change landed. CoversText warns that a drawing or a
// box lies over printed words.
type EditResult struct {
	ID         string `json:"id"`
	Page       int    `json:"page"`
	Area       Area   `json:"area,omitzero"`
	CoversText bool   `json:"covers_text,omitempty"`
	Drawn      bool   `json:"-"` // it has a look of its own to check
}

// EditBatch is a checked set of changes that is applied or refused as one.
type EditBatch struct {
	book    *notebook
	gen     uint64
	author  string
	changes []noteChange
}

type noteChange struct {
	old, next *annotation
	covers    bool
}

var agentKinds = map[string]noteKind{"highlight": highlightNote, "comment": comment, "text_box": textBox, "drawing": drawing, "bookmark": bookmark}

// AgentKind is the kind as the commands name it.
func (k noteKind) agentName() string {
	for name, kind := range agentKinds {
		if kind == k {
			return name
		}
	}
	return ""
}

// PrepareEdits returns a worker that checks edits and draws or typesets what
// they need. Nothing changes until ApplyEdits takes the whole batch.
func (s *Screen) PrepareEdits(edits []Edit, author string, sources *imagepreview.Sources) (func(context.Context) (*EditBatch, error), error) {
	if _, err := s.pageIndex(1); err != nil {
		return nil, err
	}
	b := s.notes
	if b == nil || !b.ready {
		return nil, errors.New("the annotations are still loading")
	}
	if len(edits) == 0 || len(edits) > maxAgentEdits {
		return nil, fmt.Errorf("send 1 to %d edits", maxAgentEdits)
	}
	batch := &EditBatch{book: b, gen: s.openGen, author: author}
	seen := map[string]bool{}
	for i, e := range edits {
		c := noteChange{}
		fail := func(err error) error { return fmt.Errorf("edit %d: %w", i+1, err) }
		if e.Action == "add" {
			kind, ok := agentKinds[e.Kind]
			if !ok {
				return nil, fail(errors.New("choose the kind highlight, comment, text_box, drawing or bookmark"))
			}
			p, err := s.pageIndex(e.Page)
			if err != nil {
				return nil, fail(err)
			}
			c.next = &annotation{Kind: kind, Page: p, X: e.X, Y: e.Y, Text: strings.TrimSpace(e.Text), Author: author}
		} else {
			at := slices.IndexFunc(b.items, func(n *annotation) bool { return n.ID == e.ID })
			if at < 0 || seen[e.ID] {
				return nil, fail(fmt.Errorf("annotation %q is not here; list the annotations again", e.ID))
			}
			seen[e.ID] = true
			c.old = b.items[at]
			switch e.Action {
			case "delete":
			case "update":
				if e.Kind != "" && agentKinds[e.Kind] != c.old.Kind {
					return nil, fail(errors.New("an update cannot change the kind"))
				}
				next := *c.old
				if e.Page != 0 {
					p, err := s.pageIndex(e.Page)
					if err != nil {
						return nil, fail(err)
					}
					next.Page = p
				}
				if e.X != 0 || e.Y != 0 {
					next.X, next.Y = e.X, e.Y
				}
				if e.Text != "" {
					next.Text = strings.TrimSpace(e.Text)
				}
				next.Author = author
				c.next = &next
			default:
				return nil, fail(errors.New("choose the action add, update or delete"))
			}
		}
		batch.changes = append(batch.changes, c)
	}
	r, edits := s.renderer, slices.Clone(edits)
	return func(ctx context.Context) (*EditBatch, error) {
		for i := range batch.changes {
			c := &batch.changes[i]
			if c.next == nil {
				continue
			}
			if err := r.resolveEdit(ctx, c, edits[i], sources); err != nil {
				return nil, fmt.Errorf("edit %d: %w", i+1, err)
			}
		}
		return batch, ctx.Err()
	}, nil
}

func (r *renderer) resolveEdit(ctx context.Context, c *noteChange, e Edit, sources *imagepreview.Sources) error {
	n := c.next
	page, err := r.pageSize(ctx, n.Page)
	if err != nil {
		return err
	}
	if len(n.Text) > 8192 || !utf8.ValidString(n.Text) {
		return errors.New("use at most 8192 bytes of text")
	}
	if e.Color != "" {
		at := slices.IndexFunc(theme.Inks[:], func(i theme.Ink) bool { return strings.EqualFold(i.Name, e.Color) })
		if at < 0 || n.Kind != highlightNote {
			return errors.New("only a highlight has a color, and it must be one from the list")
		}
		n.Color = uint8(at) + 1
	}
	marked := e.Quote != "" || len(e.Areas) > 0
	if marked && n.Kind != highlightNote && n.Kind != comment {
		return errors.New("only a highlight or a comment marks text")
	}
	if marked {
		if err := r.markText(ctx, n, e, page); err != nil {
			return err
		}
	}
	if math.IsNaN(n.X+n.Y) || n.X < 0 || n.Y < 0 || n.X >= page.W || n.Y >= page.H {
		return fmt.Errorf("the place is outside the page, which is %.0f × %.0f points", page.W, page.H)
	}
	switch n.Kind {
	case highlightNote:
		if len(n.Boxes) == 0 {
			return errors.New("a highlight needs a quote from the page or areas")
		}
	case comment, textBox:
		if n.Text == "" {
			return errors.New("enter the text")
		}
		if e.SVG != "" || e.Typst != "" || n.Kind == textBox && (e.Width != 0 || e.Height != 0 || len(e.Text) > 400) {
			return errors.New("a text box or a comment is a short plain note. Write longer text, mathematics or a worked solution as a drawing with typst and width")
		}
	case drawing:
		if err := placeArtwork(ctx, n, e, page, sources); err != nil {
			return err
		}
		if text, err := r.loadText(ctx, n.Page); err == nil {
			c.covers = coversText(text, pdfdoc.Box{X0: n.X, Y0: n.Y, X1: n.X + n.W, Y1: n.Y + n.H})
		}
	}
	return nil
}

func (r *renderer) markText(ctx context.Context, n *annotation, e Edit, page pdfdoc.Page) error {
	if e.Quote == "" {
		if len(e.Areas) > 256 {
			return errors.New("use at most 256 areas")
		}
		n.Boxes = nil
		for _, a := range e.Areas {
			b := pdfdoc.Box{X0: max(0, a[0]), Y0: max(0, a[1]), X1: min(page.W, a[2]), Y1: min(page.H, a[3])}
			if b.Empty() || math.IsNaN(b.X0+b.Y0+b.X1+b.Y1) {
				return errors.New("an area is outside the page")
			}
			n.Boxes = append(n.Boxes, b)
		}
		n.X, n.Y, n.Start, n.End = n.Boxes[0].X0, n.Boxes[0].Y0, 0, 0
		n.Print, n.Seen, n.Lost = "", "", false
		return nil
	}
	text, err := r.loadText(ctx, n.Page)
	if err != nil {
		return err
	}
	folded := foldText(text.Text)
	start, end := folded.find(foldText([]rune(e.Quote)), 0)
	if start < 0 || start == end {
		return fmt.Errorf("the quote is not on page %d; copy it from the page's text", n.Page+1)
	}
	found := highlightRange(n.Page, text, folded.index[start], folded.index[end-1]+1)
	if found == nil {
		return errors.New("the quote has no place on the page")
	}
	n.X, n.Y, n.Boxes, n.Start, n.End = found.X, found.Y, found.Boxes, found.Start, found.End
	n.Print, n.Seen, n.Lost = found.Print, "", false
	return nil
}

// placeArtwork draws or typesets the edit's picture and fits it on the page.
func placeArtwork(ctx context.Context, n *annotation, e Edit, page pdfdoc.Page, sources *imagepreview.Sources) error {
	if e.SVG != "" && e.Typst != "" {
		return errors.New("send svg or typst, not both")
	}
	if math.IsNaN(e.Width+e.Height+e.Size) || e.Width < 0 || e.Height < 0 || e.Size < 0 || e.Size > 144 {
		return errors.New("the size is not valid")
	}
	roomW, roomH := page.W-n.X, page.H-n.Y
	art := imagepreview.Artwork{SVG: n.SVG, W: n.W, H: n.H}
	var err error
	switch {
	case e.SVG != "":
		art, err = imagepreview.NewArtwork(ctx, e.SVG)
		n.Typst = ""
	case e.Typst != "":
		size := e.Size
		if size == 0 {
			size = 11
		}
		art, err = imagepreview.TypesetArtwork(ctx, sources, e.Typst, imagepreview.TypstOptions{Display: true}, min(e.Width, roomW), size)
		if err == nil && e.Width == 0 && art.W > roomW {
			// Wrap a long solution at the page edge instead of shrinking it.
			art, err = imagepreview.TypesetArtwork(ctx, sources, e.Typst, imagepreview.TypstOptions{Display: true}, roomW, size)
		}
		n.Typst = strings.TrimSpace(e.Typst)
		e.Width, e.Height = art.W, art.H
	case n.SVG == "":
		return errors.New("a drawing needs svg or typst")
	case e.Width == 0 && e.Height == 0:
		e.Width, e.Height = n.W, n.H
	}
	if err != nil {
		return err
	}
	if e.Width == 0 {
		e.Width = roomW
		if e.Height == 0 {
			e.Width = min(art.W, roomW)
		}
	}
	if e.Height == 0 {
		e.Height = roomH
	}
	from := *n
	n.W, n.H = art.Fit(min(e.Width, roomW), min(e.Height, roomH))
	n.SVG, n.art = art.SVG, ""
	switch {
	case e.SVG != "":
		n.Ink = nil
		if n.Own, err = art.Colorful(ctx); err != nil {
			return err
		}
	case e.Typst != "" || n.W != from.W || n.H != from.H:
		n.Ink = nil // a resized drawing is no longer the user's strokes
		n.Own = n.Own && e.Typst == ""
	case len(n.Ink) > 0:
		box := unionInk(n.Ink)
		n.moveInk(n.X-box.X0, n.Y-box.Y0)
	}
	if n.W < 1 || n.H < 1 {
		return errors.New("the drawing is too small to see")
	}
	return nil
}

// coversText reports whether a box hides printed characters. A touch at the
// edge of a line does not count.
func coversText(text *pdfdoc.PageText, b pdfdoc.Box) bool {
	for i, c := range text.Boxes {
		if !c.Empty() && !unicode.IsSpace(text.Text[i]) && b.Contains((c.X0+c.X1)/2, (c.Y0+c.Y1)/2) {
			return true
		}
	}
	return false
}

// ApplyEdits installs a prepared batch as one undo step. It refuses all of it
// when the document or an annotation that it changes is not the same.
func (s *Screen) ApplyEdits(batch *EditBatch) ([]EditResult, error) {
	b := s.notes
	if b == nil || batch == nil || b != batch.book || batch.gen != s.openGen {
		return nil, errors.New("the PDF changed; inspect it again")
	}
	next := slices.Clone(b.items)
	total := 0
	for _, c := range batch.changes {
		if c.old == nil {
			next = append(next, c.next)
			continue
		}
		for view := range b.views {
			if view.originalNote == c.old || view.moving == c.old {
				return nil, errors.New("the user is changing one of these annotations; try again later")
			}
		}
		at := slices.Index(next, c.old)
		if at < 0 {
			return nil, errors.New("an annotation changed; list the annotations again")
		}
		if c.next == nil {
			next = slices.Delete(next, at, at+1)
		} else {
			next[at] = c.next
		}
	}
	for _, n := range next {
		total += len(n.SVG) + len(n.Typst) + len(n.Text) + 256
	}
	if total > maxBookBytes {
		return nil, errors.New("this PDF has too many drawings; delete some first")
	}
	b.replace(next)
	out := make([]EditResult, 0, len(batch.changes))
	for _, c := range batch.changes {
		if c.next == nil {
			out = append(out, EditResult{ID: c.old.ID, Page: c.old.Page + 1})
			continue
		}
		out = append(out, EditResult{ID: c.next.ID, Page: c.next.Page + 1, Area: c.next.area(), CoversText: c.covers,
			Drawn: c.next.Kind == drawing || c.next.Kind == textBox})
	}
	s.notice = batch.summary() + " Ctrl+Z to undo."
	if b.store == nil {
		s.notice += " This tab only."
	}
	s.refreshStatus()
	return out, nil
}

func (b *EditBatch) summary() string {
	who := b.author
	if who == "" {
		who = "An agent"
	}
	if len(b.changes) != 1 {
		return fmt.Sprintf("%s made %d changes.", who, len(b.changes))
	}
	c := b.changes[0]
	switch {
	case c.next == nil:
		return fmt.Sprintf("%s removed a %s on page %d.", who, strings.ToLower(string(c.old.Kind)), c.old.Page+1)
	case c.old != nil:
		return fmt.Sprintf("%s changed a %s on page %d.", who, strings.ToLower(string(c.next.Kind)), c.next.Page+1)
	}
	return fmt.Sprintf("%s added a %s on page %d.", who, strings.ToLower(string(c.next.Kind)), c.next.Page+1)
}

// replace installs a new list as one step. Only the changed range is kept
// for Undo and indexed again.
func (b *notebook) replace(next []*annotation) {
	first := 0
	for first < len(b.items) && first < len(next) && b.items[first] == next[first] {
		first++
	}
	oldEnd, newEnd := len(b.items), len(next)
	for oldEnd > first && newEnd > first && b.items[oldEnd-1] == next[newEnd-1] {
		oldEnd--
		newEnd--
	}
	e := noteEdit{index: first, before: slices.Clone(b.items[first:oldEnd]), after: slices.Clone(next[first:newEnd])}
	if len(e.before) == 0 && len(e.after) == 0 {
		return
	}
	b.name(e.after...)
	b.record(e)
}

func (n *annotation) area() Area {
	switch {
	case n.Kind == drawing:
		return boxArea(pdfdoc.Box{X0: n.X, Y0: n.Y, X1: n.X + n.W, Y1: n.Y + n.H})
	case len(n.Boxes) > 0:
		return boxArea(unionBoxes(n.Boxes))
	}
	return boxArea(pdfdoc.Box{X0: n.X, Y0: n.Y, X1: n.X, Y1: n.Y})
}

// Note is a saved annotation as an agent reads it. SVG sources stay out;
// Picture shows how a drawing looks.
type Note struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Page   int    `json:"page"`
	Area   Area   `json:"area"`
	Text   string `json:"text,omitempty"`
	Typst  string `json:"typst,omitempty"`
	Color  string `json:"color,omitempty"`
	Author string `json:"author,omitempty"`
}

// ListNotes returns annotations in page order. page zero means every page.
func (s *Screen) ListNotes(page, offset, limit int) (notes []Note, next int) {
	notes = []Note{}
	if s.notes == nil {
		return notes, 0
	}
	items := slices.Clone(s.notes.items)
	if page > 0 {
		items = slices.Clone(s.notes.pages[page-1])
	}
	slices.SortStableFunc(items, func(a, b *annotation) int { return a.Page - b.Page })
	used := 0
	for i := max(0, offset); i < len(items); i++ {
		n := items[i]
		used += len(n.Text) + len(n.Typst) + 160
		if len(notes) > 0 && (len(notes) >= limit || used > 40<<10) {
			return notes, i
		}
		color := ""
		if n.Color > 0 && n.Color <= theme.InkCount {
			color = strings.ToLower(theme.Inks[n.Color-1].Name)
		}
		notes = append(notes, Note{n.ID, n.Kind.agentName(), n.Page + 1, n.area(), n.Text, n.Typst, color, n.Author})
	}
	return notes, 0
}

// Go shows a place. area, when set, is brought into view whole when it fits.
// zoom is a percentage, or zero to keep the reader's zoom. The reader's
// selection stays.
func (s *Screen) Go(page int, area Area, zoom int) error {
	p, err := s.pageIndex(page)
	if err != nil {
		return err
	}
	if zoom != 0 && (zoom < 10 || zoom > 900) {
		return errors.New("choose a zoom from 10 to 900 percent")
	}
	for _, v := range area {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return errors.New("the area is not valid")
		}
	}
	if s.editing != nil || s.selecting {
		return errors.New("the user is working in this PDF; try again later")
	}
	if zoom != 0 {
		// The agent does not know the size of the pane: a zoom that would cut
		// the sides of its area gives way.
		scale := float64(zoom) / 100 * actualSize
		if w := area[2] - area[0]; w > 0 {
			scale = min(scale, float64(s.layout.viewW-2*s.layout.cellW)/w)
		}
		s.zoomTo(scale, float64(s.viewport.W)/2, float64(s.viewport.H)/3)
	}
	s.reveal(p, area, false)
	s.request()
	s.refreshStatus()
	return nil
}
