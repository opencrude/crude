package localhistory

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/localhistory"
)

// On a phone Local History is two pages. The first lists the changes as touch
// rows that name their files. A tap opens the change: what happened, its
// diff, then Undo and Restore on the bottom margin. The app bar has the title
// and Back (PhoneTitle).

// phoneTitleRows is the most rows of the title of a change.
const phoneTitleRows = 2

// eventIcons tell the changes of agents, of the person and of Crude apart.
var eventIcons = map[string]ui.ActionIcon{
	"after_message":         {Nerd: "\U000f06a9"},
	"baseline":              {Nerd: "\U000f02da"},
	"after_restore":         {Nerd: "\U000f099b"},
	"safety_before_restore": {Nerd: "\U000f0498"},
	"safety":                {Nerd: "\U000f0498"},
	"manual":                {Nerd: "\U000f0100"},
}

// outsideIcon marks a change that no agent made.
var outsideIcon = ui.ActionIcon{Nerd: "\U000f03eb"}

// setPhone gives the panel its phone pages or its desktop layout.
func (p *Panel) setPhone(on bool) {
	if p.phone == on {
		return
	}
	p.phone = on
	p.events.SetActivateOnClick(on)
	p.syncEvents()
	p.sync()
}

// PhoneTitle names the open change's page, or is empty on the list.
func (p *Panel) PhoneTitle() string {
	if !p.previewOnly {
		return ""
	}
	if p.mode == ModeAgent {
		return "File edit"
	}
	return "Change"
}

// phoneEvent is the row of a change: what happened, then when and to which
// files.
func (p *Panel) phoneEvent(row ui.ListItem, event localhistory.Event) ui.ListItem {
	icon, ok := eventIcons[event.Kind]
	if !ok {
		icon = outsideIcon
	}
	row.Icon = icon.ForFont(p.tokens.NerdFont())
	row.Label = strings.TrimSuffix(row.Label, " · "+fileCount(len(event.Paths)))
	switch n := len(event.Paths); n {
	case 0:
	case 1:
		row.Detail += " · " + baseName(event.Paths[0])
	default:
		row.Detail += " · " + baseName(event.Paths[0]) + " and " + countLabel(n-1, "more file")
	}
	return row
}

func baseName(path string) string { return path[strings.LastIndexByte(path, '/')+1:] }

// PhoneMenu implements ui.PhoneMenu: the other views of the history.
func (p *Panel) PhoneMenu() []ui.ActionBarButton {
	if p.previewOnly {
		return nil
	}
	var menu []ui.ActionBarButton
	for _, button := range p.viewButtons() {
		action := ActionKept
		if button == p.showAll {
			action = ActionShowAll
		}
		menu = append(menu, ui.ActionBarButton{Label: button.Label(), Action: action, Enabled: !button.Disabled()})
	}
	return menu
}

func (p *Panel) layoutPhone(ctx ui.LayoutContext, width, height int) {
	p.wide = false
	p.receipts.SetActivateOnClick(true)
	if p.previewOnly {
		p.layoutPhoneChange(ctx, width, height)
		return
	}
	header := ui.Rect{W: width, H: min(ui.PhoneTargetRows, height)}
	if marked := p.RowList().Marks().Count(); marked > 0 {
		p.selection.LayoutSelection(ctx, header, 0, marked)
	} else {
		w := min(width, p.filter.Measure(ctx, ui.Loose(width, header.H)).W)
		p.filter.Layout(ctx, ui.Rect{X: width - w, W: w, H: header.H})
		p.statusRow = ui.Rect{W: max(0, width-w-2)}
		p.statusRow.H = min(len(p.phoneStatus(p.statusRow.W)), header.H)
		p.statusRow.Y = (header.H - p.statusRow.H) / 2
	}
	y := header.H + 1
	list, bar := p.activeList()
	r := ui.Rect{Y: y, W: width, H: max(0, height-y)}
	list.Layout(ctx, r)
	if bar.NeededForViewport(r.H) {
		bar.Layout(ctx, ui.Rect{X: r.W - 1, Y: r.Y, W: 1, H: r.H})
	}
}

// layoutPhoneChange gives the diff all the rows between the title and the
// actions.
func (p *Panel) layoutPhoneChange(ctx ui.LayoutContext, width, height int) {
	title := min(len(p.phoneTitle(width)), height)
	p.headerRow = ui.Rect{W: width, H: min(title+1, height)}
	p.metaW = width
	if p.mode == ModeTimeline && p.previewAfter != "" {
		p.metaW = placeEnd(ctx, ui.Rect{Y: title, W: width, H: 1}, []*ui.Button{p.more}, 10)
	}
	bottom := height
	buttons := p.rowButtons()
	labels := make([]string, len(buttons))
	for i, button := range buttons {
		labels[i] = button.Label()
	}
	if h := ui.TouchButtonsHeight(width, labels); h > 0 && h <= height/3 {
		bottom -= h + 1
		for i, r := range ui.TouchButtonRects(width, labels) {
			r.Y += bottom
			buttons[i].Layout(ctx, r)
		}
		bottom--
	}
	// A diff fills the screen from edge to edge and keeps its own margins.
	inset, full := ctx.DockRule(width)
	top := p.headerRow.H + 1
	p.preview.Layout(ctx, ui.Rect{X: -inset, Y: top, W: full, H: max(0, bottom-top)})
}

// phoneTitle is the title of the open change in lines.
func (p *Panel) phoneTitle(width int) []string {
	lines := rendering.WordWrap(p.headerTitle(), max(1, width))
	return lines[:min(len(lines), phoneTitleRows)]
}

// phoneStatus is what the list holds, or why it is empty, in lines.
func (p *Panel) phoneStatus(width int) []string {
	text, _ := p.statusText()
	if text == "" {
		return nil
	}
	if first, _, ok := strings.Cut(text, " · "); ok && len(p.RowList().Items()) > 0 && rendering.VisibleWidth(text) > width {
		text = first // the size on disk is in Storage
	}
	return rendering.WordWrap(text, max(1, width))
}

func (p *Panel) paintPhone(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	if row := p.statusRow; !row.Empty() {
		_, role := p.statusText()
		for i, line := range p.phoneStatus(row.W)[:row.H] {
			buf.WriteString(x+row.X, y+row.Y+i, line, p.tokens.Color(role), bg, 0)
		}
	}
	if row := p.headerRow; !row.Empty() {
		title := p.phoneTitle(row.W)
		for i, line := range title {
			buf.WriteString(x+row.X, y+row.Y+i, rendering.TruncateVisual(line, row.W, "…"), p.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
			ui.LeadTitle(buf, x+row.X, y+row.Y+i, x+row.X+row.W)
		}
		buf.WriteString(x+row.X, y+row.Y+len(title), rendering.TruncateVisual(p.headerMeta(), p.metaW, "…"), p.tokens.Color(ui.ColorMuted), bg, 0)
		ui.LeadNote(buf, x+row.X, y+row.Y+len(title), x+row.X+row.W)
	}
}
