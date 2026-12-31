package ui

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/types/setting"
)

// ListItem retains a select option's presentation without changing the model ID.
func (o FormOption) ListItem() ListItem {
	return ListItem{ID: o.ID, Label: o.Label, Detail: o.Detail, CompactDetail: o.CompactDetail, Disabled: o.Disabled, Payload: o.ID, model: o.model}
}

// ModelMenuItem retains model columns and matches the same ID and details as a form.
func (o FormOption) ModelMenuItem() ContextMenuItem {
	detail := ""
	if o.Label != o.ID {
		detail = o.ID
	}
	return ContextMenuItem{ID: o.ID, Label: o.Label, Detail: detail, SearchText: o.ID + " " + o.Detail, model: o.model}
}

var modelIcons = [...]ActionIcon{
	{Text: "Image", Nerd: "\uf03e"},                // nf-fa-image
	{Text: "PDF", Nerd: "\uf1c1"},                  // nf-fa-file_pdf
	{Text: "Video", Nerd: "\uf03d"},                // nf-fa-video_camera
	{Text: "Audio", Nerd: "\uf001"},                // nf-fa-music
	{Text: "Tools", Nerd: "\uf0ad"},                // nf-fa-wrench
	{Text: "Decision", Nerd: CheckCircleIcon.Nerd}, // nf-fa-check_circle
}

var compactModelLabels = [...]string{"Img", "PDF", "Vid", "Aud", "Tool", "Dec"}
var modelRateLabels = [...]string{"In", "Out", "Cache"}

// A scalar zero alone is not evidence that the account offers a free rate.
func modelRate(perToken float64) string {
	rate := perToken * 1_000_000
	switch {
	case rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0):
		return ""
	case rate < 0.000001:
		return "<$0.000001"
	case rate >= 1_000_000:
		return "$" + strconv.FormatFloat(rate, 'g', 6, 64)
	}
	text := strings.TrimRight(strconv.FormatFloat(rate, 'f', 6, 64), "0")
	if _, fraction, ok := strings.Cut(text, "."); ok && len(fraction) < 2 {
		text += strings.Repeat("0", 2-len(fraction))
	}
	return "$" + text
}

type modelChoice struct {
	columns             *modelColumns
	id, context, output string
	prices              [len(modelRateLabels)]string
	enabled             [len(modelIcons)]bool
	packedWidth         int
}

// EndpointChoice describes one selectable routing ID. A nil rate is unknown.
type EndpointChoice struct {
	ID, Detail                           string
	Input, Output, CacheRead, CacheWrite *float64
}

// EndpointOptions uses the model picker's price columns and compact layouts.
// The ID remains the selection and filter key, separate from price and uptime.
func EndpointOptions(choices []EndpointChoice) []FormOption {
	columns := &modelColumns{heading: "Provider", exactNames: true}
	options := make([]FormOption, 0, len(choices))
	for _, choice := range choices {
		row := modelChoice{columns: columns, id: choice.Detail}
		var details []string
		for i, rate := range []*float64{choice.Input, choice.Output, choice.CacheRead} {
			if rate != nil {
				details = row.addRate(details, i, *rate, true)
			}
		}
		if choice.CacheWrite != nil {
			rate := listedModelRate(*choice.CacheWrite, true)
			if rate != "" {
				if row.id != "" {
					row.id += TableSep
				}
				row.id += "Write " + rate + "/1M"
			}
		}
		if row.id != "" {
			details = append(details, row.id)
		}
		columns.measure(choice.ID, row)
		options = append(options, FormOption{ID: choice.ID, Label: choice.ID, Detail: strings.Join(details, TableSep), model: &row})
	}
	return options
}

func listedModelRate(rate float64, known bool) string {
	if known && rate == 0 {
		return "$0.00"
	}
	return modelRate(rate)
}

func (r *modelChoice) addRate(details []string, index int, rate float64, known bool) []string {
	price := listedModelRate(rate, known)
	if price == "" {
		return details
	}
	r.prices[index] = price
	label := strings.ToLower(modelRateLabels[index])
	if index == 2 {
		label = "cached read"
	}
	return append(details, label+" "+price+" per 1M")
}

func (r *modelChoice) setCapabilities(model setting.ModelEntry) []string {
	var labels []string
	var packedWidth int
	for i, icon := range modelIcons {
		switch icon.Text {
		case "Tools":
			r.enabled[i] = model.SupportsTools
		case "Decision":
			r.enabled[i] = model.Decision
		default:
			kind := strings.ToLower(icon.Text)
			supported, known := model.ModalitySupport[kind]
			r.enabled[i] = supported || !known && slices.Contains(model.Modalities, kind)
		}
		if r.enabled[i] {
			labels = append(labels, strings.ToLower(icon.Text))
			r.columns.enabled[i] = true
			packedWidth += rendering.VisibleWidth(compactModelLabels[i]) + 1
		}
	}
	r.packedWidth = max(0, packedWidth-1)
	r.columns.packedWidth = max(r.columns.packedWidth, r.packedWidth)
	return labels
}

// The full catalog sets column widths once. Filtering, focus and scroll never
// change those widths. A missing value leaves its own slot empty.
type modelColumns struct {
	heading                                string
	exactNames                             bool
	name, id, context, output, packedWidth int
	prices, shortPrices                    [len(modelRateLabels)]int
	enabled                                [len(modelIcons)]bool
}

func (c *modelColumns) measure(label string, r modelChoice) {
	c.name = max(c.name, rendering.VisibleWidth(label))
	c.id = max(c.id, rendering.VisibleWidth(r.id))
	if r.context != "" {
		c.context = max(c.context, len("Context"), rendering.VisibleWidth(r.context))
	}
	if r.output != "" {
		c.output = max(c.output, len("Max out"), rendering.VisibleWidth(r.output))
	}
	for i, price := range r.prices {
		if price != "" {
			c.prices[i] = max(c.prices[i], len(modelRateLabels[i])+len("/1M"), rendering.VisibleWidth(price))
			c.shortPrices[i] = max(c.shortPrices[i], len(modelRateLabels[i])+len("/1M"), rendering.VisibleWidth(shortModelRate(price)))
		}
	}
}

func shortModelRate(rate string) string { return strings.TrimSuffix(rate, ".00") }

const (
	minModelLabel  = 18
	longModelLabel = 40
)

func modelWidth(widths []int) (w int) {
	for _, n := range widths {
		if n > 0 {
			w += n + TableMinGap
		}
	}
	return w
}

func (c *modelColumns) preferredWidth(nerd bool) int {
	_, _, fixed := c.wideColumns(nerd)
	// Do not make a short catalog choose its compact layout when the
	// parent has room for all its labelled columns.
	return max(compactWidthLimit+1, c.id, max(minModelLabel, c.name)+fixed+modelWidth([]int{c.context, c.output}))
}

// ModelPickerWidth measures the full catalog, excluding the host's gutters.
// A plain list without model columns uses the host's normal list width.
func ModelPickerWidth(options []FormOption, tokens *TokenSet) int {
	for _, option := range options {
		if option.model != nil {
			return option.model.columns.preferredWidth(tokens.NerdFont())
		}
	}
	return 0
}

// The name and the ID use separate lines. The first line always reserves
// the same prices and capability slots in the menu, dropdown and dock.
func (c *modelColumns) wideColumns(nerd bool) (caps modelCapabilities, capWidth, fixed int) {
	caps = c.capabilities(nerd, false)
	fixed = modelWidth(c.prices[:])
	if caps.width > 0 {
		capWidth = max(caps.width, len("Capabilities"))
		fixed += capWidth + TableMinGap
	}
	return
}

func (l *List) modelColumns() *modelColumns {
	for _, item := range l.items {
		if item.model != nil {
			return item.model.columns
		}
	}
	return nil
}

// ModelRows reports whether this list contains catalog rows with details.
func (l *List) ModelRows() bool { return l.modelColumns() != nil }

// ModelRowLayout sets one shared geometry for model rows, including their hit
// area. Width is the list width after the scrollbar gutter; height includes a
// possible header. Reserve extra row height for touch without moving columns.
// It returns the number of lines per choice and whether to lay out a header.
func (l *List) ModelRowLayout(width, height int, touch bool) (int, bool) {
	return l.layoutModelRows(width, height, touch, 0)
}

// modelTouchRoom is how many models a tall list must still show when a blank
// line stands between them.
const modelTouchRoom = 5

func (l *List) layoutModelRows(width, height int, touch bool, right int) (int, bool) {
	stride := 1
	if touch && height >= 2 {
		stride = 2
	}
	l.modelLayout = modelLayout{}
	if c := l.modelColumns(); c != nil {
		inset := 0
		if icon := l.items[0].Icon; icon != "" {
			inset = rendering.VisibleWidth(icon) + 1
		}
		contentW := max(0, width-l.itemIndent()-right-inset)
		nerd := l.tokens.NerdFont()
		l.modelLayout = c.layout(contentW, height, nerd)
		if l.modelLayout.header && stride >= height {
			// A touch target must still fit when captions would take its
			// last line. Use the same labelled rates as the short layout.
			l.modelLayout = c.layout(contentW, 1, nerd)
		}
		l.modelLayout.inset = inset
		l.modelLayout.heading = mapNonEmpty(c.heading, "Model")
		stride = max(stride, l.modelLayout.height)
		if touch && height >= modelTouchRoom*(stride+1) {
			stride++ // a blank line between the models, for the finger and the eye
		}
	}
	l.SetRowStride(stride)
	return stride, l.modelLayout.header
}

// PaintModelHeader paints at the list inset, outside its scroll and hit area.
func (l *List) PaintModelHeader(buf *surface.CellBuffer, x, y int) {
	if !l.modelLayout.header {
		return
	}
	ink := l.tokens.Color(ColorMuted)
	l.modelLayout.paintColumns(buf, x+l.inset+l.itemIndent()+l.modelLayout.inset, y, nil, l.modelLayout.heading, ink, ink, l.rowBg(), cell.AttrBold, true)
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
	for i, icon := range modelIcons {
		if !c.enabled[i] {
			continue
		}
		text := icon.ForFont(nerd)
		if compact && !nerd {
			text = compactModelLabels[i]
		}
		layout.text[i] = text
		layout.slots[i] = rendering.VisibleWidth(text) + layout.gap
		layout.width += layout.slots[i]
	}
	if layout.width > 0 {
		layout.width -= layout.gap
		if nerd {
			// The final Nerd Font glyph may draw into the padding cell.
			layout.width++
		}
	}
	return layout
}

func (r *modelChoice) paintCapabilities(buf *surface.CellBuffer, x, y, width int, ink, bg cell.Color, layout modelCapabilities, packed bool) {
	right := x + width
	for i, text := range layout.text {
		if r.enabled[i] && x+rendering.VisibleWidth(text) <= right {
			buf.WriteString(x, y, text, ink, bg, 0)
		}
		if !packed || r.enabled[i] {
			x += layout.slots[i]
		}
	}
}

type modelLayout struct {
	heading                              string
	inset                                int
	width, height, name, context, output int
	prices                               [len(modelRateLabels)]int
	inline, header, wide                 bool
	priceBelow                           int
	caps                                 modelCapabilities
	packed                               bool
	capWidth                             int
}

func (c *modelColumns) layout(width, available int, nerd bool) modelLayout {
	p := modelLayout{width: width, name: width, height: 1}
	wideCaps, wideCapWidth, fixed := c.wideColumns(nerd)
	priced := modelWidth(c.prices[:]) > 0
	// A routing ID can differ only at the end. Unlike a display name it
	// has no second ID line, so move the prices before clipping its suffix.
	fitsName := func(priceWidth int) bool {
		return !c.exactNames || c.name+priceWidth <= width
	}
	if !CompactWidth(width) && width >= min(max(minModelLabel, c.name), longModelLabel)+fixed && fitsName(modelWidth(c.prices[:])) {
		p.wide, p.caps, p.capWidth, p.prices = true, wideCaps, wideCapWidth, c.prices
		p.name -= fixed
		// A cut name can hide the only difference between two models, so the
		// names come first, up to a length that no list has to show in full.
		name := max(minModelLabel, min(c.name, longModelLabel))
		for i, n := range []int{c.context, c.output} {
			if n > 0 && p.name-n-TableMinGap >= name {
				p.name -= n + TableMinGap
				if i == 0 {
					p.context = n
				} else {
					p.output = n
				}
			}
		}
	} else {
		p.caps = c.capabilities(nerd, true)
		p.capWidth = min(p.caps.width, width)
		if !nerd && p.capWidth > width-12 {
			p.packed = true
			p.capWidth = min(c.packedWidth, width)
		}
		priceWidth := modelWidth(c.shortPrices[:])
		// Keep a short model ID beside a price pair. With a third rate
		// a tiny fragment of the name is less useful than another line.
		if priced && priceWidth+min(14, c.name) <= width && available >= 4 && fitsName(priceWidth) {
			p.prices = c.shortPrices
			p.name -= priceWidth
		} else if priced && available >= 2 && priceWidth <= width {
			// Use a complete line for prices rather than replacing the name
			// with a few cells of text. Captions share those same columns.
			p.prices, p.priceBelow = c.shortPrices, 1
			p.name = max(0, width-priceWidth)
		} else if priced && available >= 2 {
			// At very narrow widths, break between complete named rates.
			p.priceBelow = min(available-1, c.rateLineCount(width))
		} else {
			p.inline = priced
		}
	}
	p.height += p.priceBelow
	caption := !p.inline && (p.wide || modelWidth(p.prices[:]) > 0)
	detailSpace := available - p.height
	if priced && caption {
		detailSpace-- // Preserve the price labels before optional details.
	}
	if detailSpace > 0 && (c.id > 0 || !p.wide && (p.capWidth > 0 || c.context > 0 || c.output > 0)) {
		p.height++
	}
	p.header = caption && available >= p.height+1
	if priced && !p.header && p.prices != [len(modelRateLabels)]int{} {
		// When the captions cannot fit, label the rates in the row itself.
		p.prices, p.inline = [len(modelRateLabels)]int{}, true
	}
	return p
}

// rateLineCount is an upper bound shared by all rows. Missing rates leave
// unused space on a given row, rather than changing the scroll geometry.
func (c *modelColumns) rateLineCount(width int) int {
	lines, used := 1, 0
	for i, n := range c.shortPrices {
		if n > 0 {
			n += len(modelRateLabels[i]) + len(" /1M") + 1
			if used > 0 && used+TableMinGap+n > width {
				lines, used = lines+1, 0
			}
			used += n + TableMinGap
		}
	}
	return lines
}

func (p modelLayout) paintColumns(buf *surface.CellBuffer, x, y int, r *modelChoice, label string, fg, muted, bg cell.Color, attr cell.Attrs, header bool) {
	if header && p.name < rendering.VisibleWidth(label) {
		// If prices occupy a separate line, keep their complete captions
		// rather than displaying a stray ellipsis in the remaining cell.
		label = ""
	}
	buf.WriteString(x, y, rendering.TruncateMiddleVisual(label, p.name, "…"), fg, bg, attr)
	x += p.name
	write := func(width int, value string) {
		if width == 0 {
			return
		}
		end := x + TableMinGap + width
		buf.WriteString(end-rendering.VisibleWidth(value), y, value, muted, bg, 0)
		x = end
	}
	if header {
		write(p.context, "Context")
		write(p.output, "Max out")
		for i, n := range p.prices {
			write(n, modelRateLabels[i]+"/1M")
		}
		if p.wide && p.capWidth > 0 {
			buf.WriteString(x+TableMinGap, y, "Capabilities", muted, bg, attr)
		}
		return
	}
	write(p.context, r.context)
	write(p.output, r.output)
	for i, n := range p.prices {
		value := r.prices[i]
		if !p.wide {
			value = shortModelRate(value)
		}
		write(n, value)
	}
	if p.wide && p.capWidth > 0 {
		r.paintCapabilities(buf, x+TableMinGap+p.capWidth-p.caps.width, y, p.caps.width, muted, bg, p.caps, false)
	}
}

func (p modelLayout) paint(buf *surface.CellBuffer, x, y, line int, r *modelChoice, label string, fg, muted, bg cell.Color, attr cell.Attrs) {
	if p.width <= 0 || line >= p.height {
		return
	}
	if line == 0 {
		switch {
		case p.height == 1 && !p.wide && r.prices == [len(modelRateLabels)]string{} && p.capWidth > 0:
			// A shallow deck has no second line. Keep the compact capability
			// labels beside the name, packing away unused slots first.
			caps := p.capWidth
			packed := p.packed
			if p.caps.gap == 1 && p.width-caps-1 < rendering.VisibleWidth(label) {
				caps, packed = min(caps, r.packedWidth), true
			}
			caps = min(caps, max(0, p.width-minModelLabel-1))
			buf.WriteString(x, y, rendering.TruncateMiddleVisual(label, max(0, p.width-caps-1), "…"), fg, bg, attr)
			r.paintCapabilities(buf, x+p.width-caps, y, caps, muted, bg, p.caps, packed)
		case p.priceBelow > 0:
			buf.WriteString(x, y, rendering.TruncateMiddleVisual(label, p.width, "…"), fg, bg, attr)
		case p.inline:
			r.paintInlineRates(buf, x, y, p.width, label, fg, muted, bg, attr)
		default:
			p.paintColumns(buf, x, y, r, label, fg, muted, bg, attr, false)
		}
		return
	}
	if line <= p.priceBelow {
		if p.priceBelow == 1 && modelWidth(p.prices[:]) == 0 {
			r.paintInlineRates(buf, x, y, p.width, "", fg, muted, bg, 0)
		} else if modelWidth(p.prices[:]) == 0 {
			r.paintNamedRates(buf, x, y, p.width, line-1, muted, bg)
		} else {
			p.paintColumns(buf, x, y, r, "", fg, muted, bg, attr, false)
		}
		return
	}
	p.paintDetails(buf, x, y, r, muted, bg)
}

// A very short picker may only have one selectable line per model. Keep the
// complete price group wherever it fits and trim only the name.
func (r *modelChoice) paintInlineRates(buf *surface.CellBuffer, x, y, width int, label string, fg, muted, bg cell.Color, attr cell.Attrs) {
	var full, compact []string
	for i, price := range r.prices {
		if price == "" {
			continue
		}
		price = shortModelRate(price)
		full = append(full, modelRateLabels[i]+" "+price)
		compact = append(compact, modelRateLabels[i][:1]+price)
	}
	if len(full) > 0 {
		choices := []string{strings.Join(full, " ") + " /1M", strings.Join(compact, " ") + "/1M"}
		if r.columns.shortPrices[2] == 0 && r.prices[0] != "" && r.prices[1] != "" {
			// Keep the familiar input/output pair when every rate is
			// present and its order is unambiguous.
			choices[0] = shortModelRate(r.prices[0]) + "/" + shortModelRate(r.prices[1]) + " per 1M"
		}
		for _, rates := range choices {
			w := rendering.VisibleWidth(rates)
			if w > width || label != "" && width-w < 3 {
				continue
			}
			buf.WriteString(x+width-w, y, rates, muted, bg, 0)
			width = max(0, width-w-1)
			break
		}
	}
	// With only a few cells left beside inline prices, a recognizable
	// prefix is more useful than two letters and a single trailing glyph.
	truncate := rendering.TruncateMiddleVisual
	if width < 6 {
		truncate = rendering.TruncateVisual
	}
	buf.WriteString(x, y, truncate(label, width, "…"), fg, bg, attr)
}

func (r *modelChoice) paintNamedRates(buf *surface.CellBuffer, x, y, width, line int, ink, bg cell.Color) {
	row, used := 0, 0
	for i, price := range r.prices {
		if price == "" {
			continue
		}
		text := modelRateLabels[i] + " " + shortModelRate(price) + " /1M"
		w := rendering.VisibleWidth(text)
		if used > 0 && used+w > width {
			row, used = row+1, 0
		}
		if row == line && w <= width {
			buf.WriteString(x+used, y, text, ink, bg, 0)
		}
		used += w + TableMinGap
	}
}

func (p modelLayout) paintDetails(buf *surface.CellBuffer, x, y int, r *modelChoice, ink, bg cell.Color) {
	right := x + p.width
	if !p.wide && p.capWidth > 0 {
		caps, packed := p.capWidth, p.packed
		if r.id != "" && p.width-caps-1 < min(12, rendering.VisibleWidth(r.id)) {
			// A short, distinct model ID can use spare capability cells in
			// this row. Keep the same aligned slots elsewhere.
			if packed {
				caps = min(caps, r.packedWidth)
			}
		}
		right -= caps
		r.paintCapabilities(buf, right, y, caps, ink, bg, p.caps, packed)
		right--
	}
	if r.id != "" {
		buf.WriteString(x, y, rendering.TruncateMiddleVisual(r.id, max(0, right-x), "…"), ink, bg, 0)
		x += rendering.VisibleWidth(r.id) + TableMinGap
	}
	if !p.wide {
		if text := r.context + " ctx"; r.context != "" && x+rendering.VisibleWidth(text) <= right {
			buf.WriteString(x, y, text, ink, bg, 0)
			x += rendering.VisibleWidth(text) + TableMinGap
		}
		if text := r.output + " out"; r.output != "" && x+rendering.VisibleWidth(text) <= right {
			buf.WriteString(x, y, text, ink, bg, 0)
		}
	}
}
