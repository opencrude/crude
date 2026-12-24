package settingspages

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

// capabilityCaption is the text about the selected row below a table: what a
// skill or tool does, or how a server is. A column would cut that text off.
type capabilityCaption struct {
	rule *ui.ProgressRule
	text ui.Rect
	// width and lines keep the height of the longest text, so the caption
	// does not move with the selection. Width 0 measures again.
	width, lines int
}

// captionMinRows is the shortest page that has room for a caption.
const captionMinRows = 10

// captioned places a table and the caption of its selected row right below its
// last row. A phone opens a row to read about it.
func (c *capabilityCatalog) captioned(ctx ui.LayoutContext, table *ui.Table, bar *ui.ScrollbarControl, r ui.Rect) {
	if lines := min(c.captionLines(table, r.W), r.H/3); lines > 0 && r.H >= captionMinRows && !c.owner.finger {
		rows := min(1+len(table.Rows()), r.H-lines-1)
		c.place(ctx, c.caption.rule, ui.Rect{Y: r.Y + rows, W: r.W, H: 1})
		c.caption.text = ui.Rect{Y: r.Y + rows + 1, W: r.W, H: lines}
		r.H = rows
	}
	c.scrolledTable(ctx, table, bar, r)
}

func (c *capabilityCatalog) captionLines(table *ui.Table, width int) int {
	if c.caption.width != width {
		c.caption.width, c.caption.lines = width, 0
		for _, row := range table.Rows() {
			if text := c.about(row); text != "" {
				c.caption.lines = max(c.caption.lines, len(wrapLines(text, width)))
			}
		}
	}
	return c.caption.lines
}

func wrapLines(text string, width int) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		lines = append(lines, rendering.WordWrap(line, max(1, width))...)
	}
	return lines
}

func (c *capabilityCatalog) paintCaption(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	r := c.caption.text
	if r.Empty() {
		return
	}
	table := c.table
	if c.inItem() {
		table = c.items
	}
	row, ok := table.Selected()
	if !ok {
		return
	}
	lines := wrapLines(c.about(row), r.W)
	if len(lines) > r.H {
		lines = append(lines[:r.H-1], strings.Join(lines[r.H-1:], " "))
	}
	for i, line := range lines {
		buf.WriteString(x+r.X, y+r.Y+i, rendering.TruncateVisual(line, r.W, "…"), c.tokens.Color(ui.ColorMuted), bg, 0)
	}
}

// about is the text of one row's caption.
func (c *capabilityCatalog) about(row ui.TableRow) string {
	oneLine := func(text string) string { return strings.Join(strings.Fields(text), " ") }
	switch value := row.Payload.(type) {
	case captypes.Tool:
		return oneLine(value.Description)
	case captypes.Prompt:
		return oneLine(value.Description)
	case captypes.Resource:
		return strings.TrimSpace(value.URI + "\n" + oneLine(value.Description))
	case captypes.Entry:
		switch c.kind {
		case captypes.KindSkill:
			return oneLine(mapDefault(value.Reason, value.Description))
		case captypes.KindMCP:
			return oneLine(c.serverStatus(value))
		}
		return value.Path + "\n" + mapState(c.model.capabilities.Sources[value.ID].Trusted, "You can install from this source.", "You cannot install from it. Open it to allow installs.")
	}
	return ""
}
