package ui

import (
	"fmt"
	"slices"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/types/setting"
)

// ListItem retains a select option's presentation without changing the model ID.
func (o FormOption) ListItem() ListItem {
	return ListItem{ID: o.ID, Label: o.Label, Detail: o.Detail, Disabled: o.Disabled, Payload: o.ID, model: o.model}
}

var modelIcons = [...]ActionIcon{
	{Text: "Image", Nerd: "\uf03e"},    // nf-fa-image
	{Text: "PDF", Nerd: "\uf1c1"},      // nf-fa-file_pdf
	{Text: "Video", Nerd: "\uf03d"},    // nf-fa-video_camera
	{Text: "Audio", Nerd: "\uf001"},    // nf-fa-music
	{Text: "Tools", Nerd: "\uf0ad"},    // nf-fa-wrench
	{Text: "Decision", Nerd: "\ueab3"}, // nf-cod-checklist
}

var compactModelLabels = [len(modelIcons)]string{"Img", "PDF", "Vid", "Aud", "Tool", "Dec"}

// modelRate keeps fractional cents in a catalog rate. A small nonzero
// price must not turn into a free input or output when space is tight.
func modelRate(perToken float64) string {
	rate := perToken * 1_000_000
	if rate > 0 && rate < 0.000001 {
		return "<$0.000001"
	}
	text := strings.TrimRight(fmt.Sprintf("$%.6f", rate), "0")
	if _, fraction, ok := strings.Cut(text, "."); ok && len(fraction) < 2 {
		text += strings.Repeat("0", 2-len(fraction))
	}
	return text
}

type modelChoice struct {
	columns                                           *modelColumns
	context, output, inputPrice, outputPrice, summary string
	packedWidth                                       int
	enabled                                           [len(modelIcons)]bool
}

func (r *modelChoice) setCapabilities(model setting.ModelEntry) {
	var labels []string
	packed := 0
	for i, icon := range modelIcons {
		switch icon.Text {
		case "Tools":
			r.enabled[i] = model.SupportsTools
		case "Decision":
			r.enabled[i] = model.Decision
		default:
			r.enabled[i] = slices.Contains(model.Modalities, strings.ToLower(icon.Text))
		}
		if r.enabled[i] {
			labels = append(labels, icon.Text)
			packed += rendering.VisibleWidth(compactModelLabels[i]) + 1
		}
	}
	r.packedWidth = max(0, packed-1)
	r.columns.packedWidth = max(r.columns.packedWidth, r.packedWidth)
	r.summary = strings.Join(labels, TableSep)
}

// The full catalog sets column widths once. Filtering, focus and scroll never
// change the column positions. A missing value leaves its own slot empty.
type modelColumns struct {
	context, output, price int
	inRate, outRate        int
	packedWidth            int
	decision               bool
}

func (c *modelColumns) measure(r modelChoice) {
	if r.context != "" {
		c.context = max(c.context, 7, rendering.VisibleWidth(r.context))
	}
	if r.output != "" {
		c.output = max(c.output, 7, rendering.VisibleWidth(r.output))
	}
	if r.inputPrice != "" {
		c.price = max(c.price, 8, rendering.VisibleWidth(r.inputPrice), rendering.VisibleWidth(r.outputPrice))
		c.inRate = max(c.inRate, rendering.VisibleWidth("In/1M"), rendering.VisibleWidth(strings.TrimSuffix(r.inputPrice, ".00")))
		c.outRate = max(c.outRate, rendering.VisibleWidth("Out/1M"), rendering.VisibleWidth(strings.TrimSuffix(r.outputPrice, ".00")))
	}
}

// HasModelHeader reports whether the current rows have model columns.
// Status messages and names-only catalogs have no table header.
func (l *List) HasModelHeader() bool {
	return len(l.items) > 0 && l.items[0].model != nil
}

// ModelDetailsBelow reports whether a priced catalog needs a second line
// for limits and capabilities. The choice is stable across filtered rows.
func (l *List) ModelDetailsBelow(width int) bool {
	if !l.HasModelHeader() {
		return false
	}
	c := l.items[0].model.columns
	if c.price == 0 || c.packedWidth == 0 && c.context == 0 && c.output == 0 {
		return false
	}
	return CompactWidth(width) || width < c.capabilities(l.tokens.NerdFont(), false).width+TableMinGap+minModelLabel+2*(c.price+TableMinGap)
}

// minModelLabel is the name space retained alongside desktop columns.
const minModelLabel = 18

// PaintModelHeader uses the same inset and column plan as the selectable
// rows. It belongs outside the list's scroll and hit regions.
func (l *List) PaintModelHeader(buf *surface.CellBuffer, x, y int) {
	if !l.HasModelHeader() {
		return
	}
	inset := l.itemIndent()
	ink := l.tokens.Color(ColorMuted)
	l.items[0].model.paint(buf, x+inset, y, l.Bounds().W-inset, "Model", ink, ink, l.rowBg(), cell.AttrBold, l.tokens.NerdFont(), true, l.stride())
}

type modelCapabilities struct {
	text       [len(modelIcons)]string
	slots      [len(modelIcons)]int
	width, gap int
}

func (c *modelColumns) capabilities(nerd, compact bool) modelCapabilities {
	layout := modelCapabilities{gap: TableMinGap}
	if compact && !nerd {
		layout.gap = 1
	}
	n := len(modelIcons)
	if !c.decision {
		n--
	}
	for i, icon := range modelIcons[:n] {
		text := icon.ForFont(nerd)
		if compact && !nerd {
			text = compactModelLabels[i]
		}
		layout.text[i] = text
		layout.slots[i] = rendering.VisibleWidth(text) + layout.gap
		layout.width += layout.slots[i]
	}
	layout.width -= layout.gap
	if nerd {
		// The last glyph can draw into the next cell. Keep that cell on
		// the row's background, separate from the scrollbar gutter.
		layout.width++
	}
	return layout
}

func (r *modelChoice) paintCapabilities(buf *surface.CellBuffer, x, y int, ink, bg cell.Color, layout modelCapabilities, packed bool) {
	for i, text := range layout.text {
		if r.enabled[i] {
			buf.WriteString(x, y, text, ink, bg, 0)
		}
		if !packed || r.enabled[i] {
			x += layout.slots[i]
		}
	}
}

func (r *modelChoice) paint(buf *surface.CellBuffer, x, y, width int, label string, fg, muted, bg cell.Color, attr cell.Attrs, nerd, header bool, stride int) {
	if width <= 0 {
		return
	}
	if r.columns.price > 0 && stride == 2 {
		r.paintRates(buf, x, y, width, label, fg, bg, attr, header)
		return
	}
	compact := width < 52
	layout := r.columns.capabilities(nerd, compact)
	caps, gap := layout.width, layout.gap
	// On a narrow plain-text list, an extra Decision slot can crowd out
	// every label. Keep the group aligned but collapse unused slots in it.
	const minName = 13
	packed := compact && !nerd && width-caps-gap < minName && r.columns.packedWidth > 0
	if packed {
		caps = max(rendering.VisibleWidth("Capabilities"), r.columns.packedWidth)
		// When the scrollbar takes the last cell of a readable name,
		// use spare space in this row's packed group, never the gutter.
		if !header {
			caps = min(caps, max(r.packedWidth, width-minName-gap))
		}
	}
	room := width - caps - gap
	// Reserve the price pair before optional token limits.
	widths := [...]int{r.columns.context, r.columns.output, r.columns.price, r.columns.price}
	reserve := func(w int) bool {
		if w == 0 || room-w-TableMinGap < minModelLabel {
			return false
		}
		room -= w + TableMinGap
		return true
	}
	if widths[2] > 0 && !reserve(2*widths[2]+TableMinGap) {
		r.paintRatePair(buf, x, y, width, label, fg, bg, attr, header)
		return
	}
	if room < 8 {
		buf.WriteString(x, y, rendering.TruncateVisual(label, width, "…"), fg, bg, attr)
		return
	}
	if !reserve(widths[0]) {
		widths[0] = 0
	}
	if !reserve(widths[1]) {
		widths[1] = 0
	}
	buf.WriteString(x, y, rendering.TruncateVisual(label, room, "…"), fg, bg, attr)
	x += room + gap
	values := [...]string{r.context, r.output, r.inputPrice, r.outputPrice}
	if header {
		values = [...]string{"Context", "Max out", "In / 1M", "Out / 1M"}
	}
	for i, w := range widths {
		if w > 0 {
			text := values[i]
			buf.WriteString(x+w-rendering.VisibleWidth(text), y, text, muted, bg, 0)
			x += w + TableMinGap
		}
	}
	if header {
		buf.WriteString(x, y, rendering.TruncateVisual("Capabilities", caps, "…"), muted, bg, attr)
		return
	}
	r.paintCapabilities(buf, x, y, muted, bg, layout, packed)
}

func (r *modelChoice) paintRates(buf *surface.CellBuffer, x, y, width int, label string, fg, bg cell.Color, attr cell.Attrs, header bool) {
	in, out := strings.TrimSuffix(r.inputPrice, ".00"), strings.TrimSuffix(r.outputPrice, ".00")
	if header {
		in, out = "In/1M", "Out/1M"
	}
	right := x + width
	inputEnd := right - r.columns.outRate - TableMinGap
	nameW := inputEnd - x - r.columns.inRate - 1
	if nameW < 5 {
		r.paintRatePair(buf, x, y, width, label, fg, bg, attr, header)
		return
	}
	buf.WriteString(x, y, rendering.TruncateVisual(label, nameW, "…"), fg, bg, attr)
	buf.WriteString(inputEnd-rendering.VisibleWidth(in), y, in, fg, bg, 0)
	buf.WriteString(right-rendering.VisibleWidth(out), y, out, fg, bg, 0)
}

// Very short pickers and dropdowns only get one line. Reserve the complete
// pair before fitting the label, and include units even without a header.
func (r *modelChoice) paintRatePair(buf *surface.CellBuffer, x, y, width int, label string, fg, bg cell.Color, attr cell.Attrs, header bool) {
	pair := ""
	if header {
		pair = "In/Out per 1M"
	} else if r.inputPrice != "" {
		pair = strings.TrimSuffix(r.inputPrice, ".00") + "/" + strings.TrimSuffix(r.outputPrice, ".00") + " per 1M"
	}
	if w := rendering.VisibleWidth(pair); w > 0 && width-w-1 >= 5 {
		buf.WriteString(x+width-w, y, pair, fg, bg, 0)
		width -= w + 1
	}
	buf.WriteString(x, y, rendering.TruncateVisual(label, width, "…"), fg, bg, attr)
}

func (r *modelChoice) paintDetails(buf *surface.CellBuffer, x, y, width int, muted, bg cell.Color, nerd bool) {
	if width <= 0 || r.columns.price == 0 {
		return
	}
	right := x + width
	if r.packedWidth > 0 {
		layout := r.columns.capabilities(nerd, true)
		packed := !nerd && width-layout.width < r.columns.context+1
		caps := layout.width
		if packed {
			caps = r.packedWidth
		}
		if caps <= width {
			right -= caps
			r.paintCapabilities(buf, right, y, muted, bg, layout, packed)
			right--
		}
	}
	if text := r.context + " ctx"; r.context != "" && x+rendering.VisibleWidth(text) <= right {
		buf.WriteString(x, y, text, muted, bg, 0)
		x += rendering.VisibleWidth(text) + TableMinGap
	}
	if text := r.output + " out"; r.output != "" && x+rendering.VisibleWidth(text) <= right {
		buf.WriteString(x, y, text, muted, bg, 0)
	}
}
