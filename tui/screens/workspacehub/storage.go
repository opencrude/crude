package workspacehub

import (
	"fmt"
	"strings"
	"time"

	"crude/workspace/projectstore"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

const (
	// StorageID is the Storage page.
	StorageID        ui.ComponentID = "workspace-hub/storage"
	storageMeasureID ui.ComponentID = "workspace-hub/storage/measure"
	// ActionMeasure measures the workspace folder again.
	ActionMeasure = "workspacehub.measure"
	// ActionCleanup asks to clean one kind of data (payload category ID).
	// The owner confirms before anything is removed.
	ActionCleanup = "workspacehub.cleanup"
)

// StorageData is what the Storage tab shows. Busy names the cleanup that is
// running; Notice reports the last cleanup in the user's words.
type StorageData struct {
	Loading    bool
	Problem    string
	Report     projectstore.StorageReport
	Busy       string
	Notice     string
	NoticeRole ui.SemanticColor
	Read       time.Time
}

// category is how the tab names and colors one kind of data, and which
// cleanup, if any, it offers.
type category struct {
	label   string
	role    ui.SemanticColor
	icon    ui.ActionIcon
	cleanup string
	clean   ui.ActionIcon // the cleanup as an icon button
}

// Storage shows how much space Crude keeps for this workspace and offers the
// cleanups that have a safe owner.
type Storage struct {
	ui.Base
	tokens   *ui.TokenSet
	data     StorageData
	measure  *ui.Button
	clean    map[string]*ui.Button
	scroll   pageScroll
	rows     map[string]categoryRows
	labelCol int  // shared by category names and their details
	phone    bool // the cleanups are touch buttons below their text
	now      func() time.Time
}

// PhoneMenu implements ui.PhoneMenu.
func (s *Storage) PhoneMenu() []ui.ActionBarButton {
	return []ui.ActionBarButton{{Label: s.measure.Label(), Action: ActionMeasure, Enabled: !s.data.Loading && s.data.Busy == ""}}
}

// NewStorage builds an empty Storage tab that shows that it is measuring.
func NewStorage(tokens *ui.TokenSet) *Storage {
	s := &Storage{Base: ui.NewBase(StorageID), tokens: tokens, data: StorageData{Loading: true}, clean: map[string]*ui.Button{}, rows: map[string]categoryRows{}, now: time.Now}
	s.measure = ui.NewButton(storageMeasureID, "Measure again", ActionMeasure)
	s.measure.SetVariant(ui.VariantSecondary)
	s.measure.SetWheelTarget(StorageID)
	for id, c := range categories {
		if c.cleanup != "" {
			button := ui.NewButton(ui.NewID(StorageID, "clean-"+id), c.cleanup, ActionCleanup+":"+id)
			button.SetVariant(ui.VariantSecondary)
			button.SetWheelTarget(StorageID)
			s.clean[id] = button
		}
	}
	s.scroll = newPageScroll(StorageID, tokens)
	s.SetTokens(tokens)
	return s
}

// SetTokens applies a theme.
func (s *Storage) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	s.tokens = tokens
	for _, button := range s.buttons() {
		button.SetTokens(tokens)
		button.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
	s.scroll.bar.SetTokens(tokens)
	s.scroll.bar.SetSurfaceBackground(ui.ColorBg)
}

func (s *Storage) buttons() []*ui.Button {
	out := []*ui.Button{s.measure}
	for _, id := range cleanupOrder {
		out = append(out, s.clean[id])
	}
	return out
}

var cleanupOrder = []string{projectstore.StorageTemporary, projectstore.StorageHistory, projectstore.StorageWorktrees}

// SetData replaces what the tab shows.
func (s *Storage) SetData(data StorageData) {
	s.data = data
	busy := data.Loading || data.Busy != ""
	s.measure.SetDisabled(busy)
	for id, button := range s.clean {
		c := s.category(id)
		enabled := !busy && c.Bytes > 0
		if id == projectstore.StorageTemporary {
			enabled = enabled && c.Reclaimable > 0
		}
		button.SetDisabled(!enabled)
	}
}

// Data is what the tab shows now.
func (s *Storage) Data() StorageData { return s.data }

func (s *Storage) category(id string) projectstore.StorageCategory {
	for _, c := range s.data.Report.Categories {
		if c.ID == id {
			return c
		}
	}
	return projectstore.StorageCategory{ID: id}
}

// PreferredFocus is the page itself, so the keyboard can scroll it.
func (s *Storage) PreferredFocus() ui.ComponentID { return StorageID }

// FocusOrder is the page, Measure again, then each enabled cleanup.
func (s *Storage) FocusOrder() []ui.ComponentID {
	order := []ui.ComponentID{StorageID}
	for _, button := range s.buttons() {
		if !button.Bounds().Empty() {
			order = append(order, button.ID())
		}
	}
	return order
}

// Children are the buttons on screen and the scrollbar.
func (s *Storage) Children() []ui.Component {
	var children []ui.Component
	for _, button := range s.buttons() {
		if !button.Bounds().Empty() {
			children = append(children, button)
		}
	}
	if !s.scroll.bar.Bounds().Empty() {
		children = append(children, s.scroll.bar)
	}
	return children
}

// Measure fills the space it is given.
func (s *Storage) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// The heading sits directly under the tab strip. Leave one row between
// the heading, the stacked bar and the first category.
const (
	storageBarRow  = 2
	storageRowsTop = storageBarRow + 2
	storageSizeEnd = 29
)

type categoryRows struct {
	title, action int
	detail        []string
}

// Keep sizes in one column. When actions do not fit beside them, put
// each action below its detail and include that row in the scroll range.
func (s *Storage) layoutRows(width int) int {
	clear(s.rows)
	if len(s.data.Report.Categories) == 0 {
		return 1
	}
	if s.phone {
		return s.layoutPhoneRows(width)
	}
	s.labelCol = 0
	for _, info := range categories {
		icon := info.icon.ForFont(s.tokens.NerdFont())
		s.labelCol = max(s.labelCol, rendering.VisibleWidth(ui.IconText(icon, "")))
	}
	height, now := storageRowsTop, s.now()
	for _, c := range s.data.Report.Categories {
		if c.Bytes == 0 {
			continue // what takes no space has nothing to say
		}
		if height > storageRowsTop {
			height++ // each part stands apart from the next
		}
		rows := categoryRows{title: height, action: height}
		rows.detail = rendering.WordWrap(join(s.detail(c), s.dates(c, now)), max(1, width-s.labelCol))
		height += 1 + len(rows.detail)
		if label := categories[c.ID].cleanup; label != "" && width < storageSizeEnd+1+ui.ButtonWidth(label) {
			rows.action = height
			height++
		}
		s.rows[c.ID] = rows
	}
	if s.data.Notice != "" {
		height += 2
	}
	return height
}

// Layout aligns Measure again and the visible cleanup actions on the right.
func (s *Storage) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	s.SetBounds(bounds)
	s.phone = ctx.Phone()
	for _, button := range s.buttons() {
		button.Layout(ctx, ui.Rect{})
	}
	s.scroll.bar.Layout(ctx, ui.Rect{})
	if bounds.Empty() {
		return
	}
	s.scroll.layout(ctx, bounds, s.layoutRows)
	if s.phone {
		s.layoutPhoneActions(ctx)
		return
	}
	if !s.data.Loading || len(s.rows) != 0 {
		s.scroll.placeAction(ctx, s.measure, 0, rendering.VisibleWidth(rendering.FormatBytes(s.data.Report.Bytes))+1)
	}
	for _, id := range cleanupOrder {
		if rows, ok := s.rows[id]; ok {
			label := categories[id].cleanup
			if s.data.Busy == id {
				label = "Working…"
			} else if ui.ButtonWidth(label) > s.scroll.width {
				label = "Clean up…"
			}
			s.clean[id].SetLabel(label)
			s.clean[id].SetIcon(ui.ActionIcon{}, 0)
			s.scroll.placeAction(ctx, s.clean[id], rows.action, 0)
		}
	}
}

// Paint draws the heading, the stacked bar and one row per category.
func (s *Storage) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	bounds := s.Bounds()
	bg := s.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, originX, originY, bounds, cell.BlankCell(bg))
	p := s.scroll.pen(buf, s.tokens, originX+bounds.X, originY+bounds.Y)
	width, now := p.width, s.now()
	report := s.data.Report
	headingW := width
	if button := s.measure.Bounds(); !button.Empty() && button.Y == 0 {
		headingW = max(0, button.X-1)
	}
	switch {
	case s.data.Loading && len(report.Categories) == 0:
		p.text(0, 0, headingW, "Measuring the saved data of this workspace…", ui.ColorMuted, 0)
		return
	case s.data.Problem != "" && len(report.Categories) == 0:
		p.text(0, 0, headingW, s.data.Problem, ui.ColorError, 0)
		return
	}
	if s.phone {
		s.paintPhone(p, now)
		s.paintNotice(p)
		return
	}
	size := rendering.FormatBytes(report.Bytes)
	title := fitting([]string{"Crude keeps " + size + " for this workspace", size + " in use", size}, headingW)
	end := p.text(0, 0, headingW, title, ui.ColorFg, cell.AttrBold)
	if !s.data.Read.IsZero() {
		state := "measured " + ui.RelativeAge(s.data.Read, now)
		if s.data.Loading {
			state = "measuring…"
		}
		if room := headingW - end - 1; rendering.VisibleWidth("· "+state) <= room {
			p.text(end+1, 0, room, "· "+state, ui.ColorMuted, 0)
		}
	}
	s.paintShares(p, storageBarRow, false)
	shareW := min(20, max(0, width-70))
	for _, c := range report.Categories {
		rows, ok := s.rows[c.ID]
		if !ok {
			continue
		}
		row, info := rows.title, categories[c.ID]
		p.icon(0, row, info.icon, info.role, false)
		sizeX := max(s.labelCol, min(storageSizeEnd, width)-9)
		p.text(s.labelCol, row, sizeX-s.labelCol, info.label, ui.ColorFg, 0)
		p.right(sizeX, row, 9, rendering.FormatBytes(c.Bytes), ui.ColorFg, cell.AttrBold)
		if shareW > 0 && report.Bytes > 0 {
			share := float64(c.Bytes) / float64(report.Bytes)
			p.bar(31, row, shareW, share, info.role)
			p.right(31+shareW, row, 5, fmt.Sprintf("%.0f%%", share*100), ui.ColorMuted, 0)
		}
		for i, line := range rows.detail {
			p.text(s.labelCol, row+1+i, width-s.labelCol, line, ui.ColorMuted, 0)
		}
	}
	s.paintNotice(p)
}

// paintNotice says how the last cleanup went, below the list.
func (s *Storage) paintNotice(p pen) {
	if notice := s.data.Notice; notice != "" {
		row := s.scroll.model.Content() - 1
		role := s.data.NoticeRole
		if role == 0 {
			role = ui.ColorMuted
		}
		p.text(0, row, p.width, notice, role, 0)
	}
}

// detail describes what the category holds and when.
func (s *Storage) detail(c projectstore.StorageCategory) string {
	switch c.ID {
	case projectstore.StorageSessions:
		return plural(c.Items, "agent")
	case projectstore.StorageSubagents:
		return plural(c.Items, "sub-agent")
	case projectstore.StorageTemporary:
		if c.Reclaimable > 0 {
			text := rendering.FormatBytes(c.Reclaimable) + " in closed agents can be removed."
			if open := c.Bytes - c.Reclaimable; open > 0 {
				text += " Open agents keep " + rendering.FormatBytes(open) + "."
			}
			return text
		}
		if c.Bytes > 0 {
			return "Only open agents have temporary files now."
		}
		return "No temporary files."
	case projectstore.StorageHistory:
		return "Copies of your files before and after each change"
	case projectstore.StorageWorktrees:
		if c.Items == 0 {
			return "No separate checkouts."
		}
		return join(plural(c.Items, "agent checkout"), "finished ones without unsaved work can be removed")
	case projectstore.StorageIndex:
		return "Agent list, settings and notices"
	}
	return "Locks and other small files"
}

// dates is the time that the files of a kind cover, where it says something.
func (s *Storage) dates(c projectstore.StorageCategory, now time.Time) string {
	switch c.ID {
	case projectstore.StorageSessions, projectstore.StorageSubagents, projectstore.StorageHistory:
		return DateRange(c.Oldest, c.Newest, now)
	}
	return ""
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return Count(int64(n)) + " " + noun + "s"
}

func join(parts ...string) string {
	out := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if out != "" {
			out += " · "
		}
		out += part
	}
	return out
}

// Handle scrolls the page.
func (s *Storage) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if s.scroll.handle(evt) {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

// HandleAction names the category of a pressed cleanup button.
func (s *Storage) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if id, ok := strings.CutPrefix(action.ID, ActionCleanup+":"); ok {
		if button := s.clean[id]; button != nil && !button.Bounds().Empty() {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionCleanup, Payload: id}}
		}
		return ui.EventResult{Handled: true}
	}
	return ui.EventResult{Action: &action}
}

// Semantics describes the page.
func (s *Storage) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Workspace storage", Description: rendering.FormatBytes(s.data.Report.Bytes)}
}

var _ ui.Parent = (*Storage)(nil)
var _ ui.ActionHandler = (*Storage)(nil)
