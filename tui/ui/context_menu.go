package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"crude/tui/rendering"
)

// ContextMenuItem is one entry in a context menu. Disabled items
// appear in the list (dim italic) but cannot be activated; the
// user can still navigate to them to see the label.
type ContextMenuItem struct {
	ID         string // stable identity when labels can repeat or change
	SearchText string // unabridged text, such as a path
	FilePath   string // known file for the optional type icon, never inferred from Label
	Trailing   RowBadges
	Label      string
	Detail     string // optional right-aligned hint (e.g. "Ctrl+F")
	Disabled   bool
	Active     bool // currently open destination, independent of cursor or checks
	// Checked marks the current choice independently of the browsing cursor. The
	// check stands after the detail, and other rows keep that room.
	Checked bool
	// Mark is a leading action glyph or plain label. It replaces a leading
	// check, but can coexist with a trailing check.
	Mark string
	// MarkTone colors an unchecked Mark, for example the state of an agent.
	// The zero value keeps the muted mark.
	MarkTone SemanticColor
	// Danger marks a command that deletes or ends something for good. It is
	// red, and Build puts it last, in a section of its own.
	Danger bool
	// KeepOpen lets a selection toggle update this menu before a separate confirmation.
	KeepOpen bool
	// AnyQuery keeps the row for every search. It takes the words elsewhere.
	AnyQuery bool
	Action   func()
	// Submenu is the next level. Activating the row opens it beside the row.
	// Detail can name the current choice inside. A row that also has an
	// Action runs it instead, for the thing people do most with a resource,
	// and Right, the pointer or its chevron open the level with the rest.
	Submenu *ContextMenuState
	model   *modelChoice
}

// ContextMenuSection groups related items separated by a thin
// divider. An empty SectionLabel suppresses the label row but still
// emits the divider.
type ContextMenuSection struct {
	SectionLabel string
	Searchable   bool // filter only resource rows; leave commands available
	// SearchOnly rows show for a search, not in the resting menu: what the
	// person can also mean with the words, such as an open tab.
	SearchOnly bool
	Items      []ContextMenuItem
}

// ContextMenuState tracks the popup's current selection and the
// flattened list of selectable items. The App owns this and feeds
// it to the renderer on each frame. One state is one level of a
// cascading menu; an item's Submenu is the state of the next level.
type ContextMenuState struct {
	Title             string                  // popup window title (e.g. "Editor")
	SearchPlaceholder string                  // empty when the level has no search field
	Prepare           func(*ContextMenuState) // materialize a large level on first use
	Lazy              bool                    // Prepare asks a service, so a search in the menu above leaves this level out
	OnClose           func()                  // optional lifetime of work owned by this menu
	OneValue          bool                    // every row sets the same value, so the menu opens on the checked one
	Sections          []ContextMenuSection
	Cursor            int    // index into FlatItems
	Query             string // what the search field has now
	FlatItems         []flatItem
	// Touch gives each row two lines for a finger (List.SetRowStride).
	// The shell sets it when it opens the menu on a touch screen.
	Touch bool
	// Sheet gives each row one touch target's height, for a menu the shell
	// shows as a phone bottom sheet.
	Sheet bool
}

// SelectChecked puts the cursor on the choice in use, or on the first row.
func (s *ContextMenuState) SelectChecked() {
	s.Cursor = 0
	for i := range s.FlatItems {
		if section, index, _ := s.FlatItemAt(i); s.Sections[section].Items[index].Checked {
			s.Cursor = i
			return
		}
	}
}

// MenuGroup puts related secondary actions behind one row. Empty groups may
// be omitted by their owner rather than displaying a dead end.
func MenuGroup(label string, items ...ContextMenuItem) ContextMenuItem {
	return ContextMenuItem{Label: label, Submenu: &ContextMenuState{
		Title: label, Sections: []ContextMenuSection{{Items: items}},
	}}
}

func (s *ContextMenuState) prepare() {
	if load := s.Prepare; load != nil {
		s.Prepare = nil
		load(s)
	}
}

// ContextMenuLevelID is the overlay of one level of a cascading menu. The
// root keeps OverlayContextMenu; level n opens beside a row of level n-1.
func ContextMenuLevelID(depth int) OverlayID {
	if depth <= 0 {
		return OverlayContextMenu
	}
	return OverlayID(string(OverlayContextMenu) + "/" + strconv.Itoa(depth))
}

// ContextMenuDepth reports the level of a context menu window ID.
func ContextMenuDepth(id string) (int, bool) {
	if id == string(OverlayContextMenu) {
		return 0, true
	}
	rest, ok := strings.CutPrefix(id, string(OverlayContextMenu)+"/")
	if !ok {
		return 0, false
	}
	depth, err := strconv.Atoi(rest)
	return depth, err == nil && depth > 0
}

type flatItem struct {
	sectionIdx int
	itemIdx    int
}

// HasRows reports whether the menu has content, even if no action is available.
func (s *ContextMenuState) HasRows() bool {
	for _, section := range s.Sections {
		if len(section.Items) != 0 {
			return true
		}
	}
	return false
}

// HasSubmenus reports whether a row of this level opens another level.
func (s *ContextMenuState) HasSubmenus() bool {
	for _, section := range s.Sections {
		for _, item := range section.Items {
			if item.Submenu != nil {
				return true
			}
		}
	}
	return false
}

// Searchable reports whether this level explicitly offers search.
func (s *ContextMenuState) Searchable() bool { return s.SearchPlaceholder != "" }

func (s *ContextMenuState) hasSearchableSection() bool {
	for _, section := range s.Sections {
		if section.Searchable {
			return true
		}
	}
	return false
}

// separateDanger moves the Danger items to a last section of their own, away
// from what a finger or a hurried click aims at.
func (s *ContextMenuState) separateDanger() {
	danger := func(item ContextMenuItem) bool { return item.Danger }
	var last []ContextMenuItem
	sections := make([]ContextMenuSection, 0, len(s.Sections)+1)
	for _, section := range s.Sections {
		if slices.ContainsFunc(section.Items, danger) {
			safe := make([]ContextMenuItem, 0, len(section.Items))
			for _, item := range section.Items {
				if item.Danger {
					last = append(last, item)
				} else {
					safe = append(safe, item)
				}
			}
			if len(safe) == 0 {
				continue
			}
			section.Items = safe
		}
		sections = append(sections, section)
	}
	if len(last) > 0 {
		s.Sections = append(sections, ContextMenuSection{Items: last})
	}
}

// Build flattens the sections into a single list of selectable
// items, skipping dividers and disabled items for navigation
// purposes.
func (s *ContextMenuState) Build() {
	s.prepare()
	s.separateDanger()
	first := s.FlatItems == nil && s.Cursor == 0 && s.hasOneChoice()
	s.FlatItems = nil
	for si, sec := range s.Sections {
		for ii, it := range sec.Items {
			if it.Disabled {
				continue
			}
			if first && it.Checked {
				s.Cursor, first = len(s.FlatItems), false // a list of choices opens on the current one
			}
			s.FlatItems = append(s.FlatItems, flatItem{sectionIdx: si, itemIdx: ii})
		}
	}
	if s.Cursor >= len(s.FlatItems) {
		s.Cursor = len(s.FlatItems) - 1
	}
	if s.Cursor < 0 && len(s.FlatItems) > 0 {
		s.Cursor = 0
	}
}

// hasOneChoice reports a menu with one checked row that is the current one of
// some choices, not one of the switches of a command menu: the menu says so
// (OneValue), or the row stands in the first section.
func (s *ContextMenuState) hasOneChoice() bool {
	checked := 0
	for si, section := range s.Sections {
		for _, item := range section.Items {
			if item.Checked && si > 0 && !s.OneValue {
				return false
			}
			if item.Checked {
				checked++
			}
		}
	}
	return checked == 1
}

// Activate runs the action for the currently-selected item, if any. A row
// that opens a submenu has no action of its own.
func (s *ContextMenuState) Activate() bool {
	if s.Cursor < 0 || s.Cursor >= len(s.FlatItems) {
		return false
	}
	flat := s.FlatItems[s.Cursor]
	item := s.Sections[flat.sectionIdx].Items[flat.itemIdx]
	if item.Disabled || item.Action == nil {
		return false
	}
	item.Action()
	return true
}

// Next moves the cursor down by one selectable item (wraps).
func (s *ContextMenuState) Next() {
	if len(s.FlatItems) == 0 {
		return
	}
	s.Cursor = (s.Cursor + 1) % len(s.FlatItems)
}

// Prev moves the cursor up by one selectable item (wraps).
func (s *ContextMenuState) Prev() {
	if len(s.FlatItems) == 0 {
		return
	}
	s.Cursor--
	if s.Cursor < 0 {
		s.Cursor = len(s.FlatItems) - 1
	}
}

// contextMenuColumns are the fixed columns of every row of one level: the
// choice mark before the label and the submenu chevron after the detail.
type contextMenuColumns struct {
	markWidth int
	icons     bool // the first section starts with icons, so titles do too
	chevrons  bool
	// checks keeps the room of the check on every row, because the details
	// of a chosen row and of its neighbours end on one column.
	checks bool
}

func (s *ContextMenuState) columns() contextMenuColumns {
	columns := contextMenuColumns{chevrons: s.HasSubmenus()}
	if len(s.Sections) > 0 {
		first := s.Sections[0].Items
		columns.icons = len(first) > 0 && first[0].Mark != ""
	}
	details, chosen := 0, false
	for _, section := range s.Sections {
		for _, item := range section.Items {
			if item.Detail != "" {
				details++
				chosen = chosen || item.Checked
			}
			if item.Mark != "" && s.Sheet {
				// A sheet row is a phone row: a large icon, then its label
				// at PhoneLabelCol.
				columns.markWidth = max(columns.markWidth, PhoneLabelCol-PhoneMargin)
			} else if item.Mark != "" {
				columns.markWidth = max(columns.markWidth, rendering.VisibleWidth(item.Mark)+contextMenuMarkGap)
			}
		}
	}
	columns.checks = chosen && details > 1
	return columns
}

const (
	// contextMenuMarkGap keeps a wide glyph off the label.
	contextMenuMarkGap  = 2
	contextMenuChevron  = "›"
	contextMenuChevronW = 2
	// ContextMenuMaxWidth limits command menus, including their frames.
	ContextMenuMaxWidth = 72
)

// contentWidth returns the exact inner content-area width (the
// chrome wrapper adds border + padding). Computed from the longest
// label and the longest detail in the menu, with minimum 18.
func (s *ContextMenuState) contentWidth(tokens *TokenSet) (maxLabel, maxDetail, contentW int) {
	var checkedWidth int
	for _, sec := range s.Sections {
		if sec.SearchOnly {
			continue
		}
		for _, item := range sec.Items {
			label := rendering.VisibleWidth(item.Label) + tokens.FileIconWidth(item.FilePath)
			detail := rendering.VisibleWidth(item.Detail)
			maxLabel, maxDetail = max(maxLabel, label), max(maxDetail, detail)
			if item.Checked {
				checkedWidth = max(checkedWidth, label+detail+2+rendering.VisibleWidth(CheckIcon.ForFont(tokens.NerdFont())))
			}
		}
	}
	// Layout: label + 2 gap + detail.
	if maxLabel < 12 {
		maxLabel = 12
	}
	contentW = max(maxLabel+maxDetail, checkedWidth) + 2
	columns := s.columns()
	contentW += columns.markWidth
	if columns.checks {
		contentW = max(contentW, maxLabel+maxDetail+4+rendering.VisibleWidth(CheckIcon.ForFont(tokens.NerdFont()))+columns.markWidth)
	}
	if columns.chevrons {
		contentW += contextMenuChevronW
	}
	for _, sec := range s.Sections {
		if sec.SectionLabel != "" {
			contentW = max(contentW, rendering.VisibleWidth(sec.SectionLabel)+columns.markWidth)
		}
	}
	return
}

// contextMenuPopupWidth includes exactly the glyphs this frame can show.
func contextMenuPopupWidth(st *ContextMenuState, tokens *TokenSet) int {
	for _, section := range st.Sections {
		for _, item := range section.Items {
			if item.model != nil {
				// This is a table, not a command menu. The frame clamps
				// its measured columns to the available shell width.
				frame := 2 + 2*WindowInset + st.modelCheckWidth(tokens)
				return max(26, item.model.columns.preferredWidth(tokens.NerdFont())+frame)
			}
		}
	}
	_, _, cw := st.contentWidth(tokens)
	return min(max(cw+2+2*WindowInset, 26), ContextMenuMaxWidth)
}

// ContextMenuPopupHeight returns the floating window total height.
// Just the chrome (2 rows) plus the content rows. Context menus
// are tight, with no extra padding at the bottom.
func ContextMenuPopupHeight(st *ContextMenuState) int {
	h := 0
	for i, sec := range st.Sections {
		if sec.SearchOnly {
			continue
		}
		if i > 0 && !st.Sheet {
			h++ // divider
		}
		if st.sectionLabel(i) != "" {
			h++ // section label
		}
		h += len(sec.Items)
	}
	return max(1, h*st.rowStride()) + 2 + st.searchHeight()
}

// sectionLabel is the label above section i. The title of a sheet already says
// it when both are the same.
func (s *ContextMenuState) sectionLabel(i int) string {
	if label := s.Sections[i].SectionLabel; !s.Sheet || label != s.Title {
		return label
	}
	return ""
}

// searchHeight is the rows above the list for the search field: the field and
// the line below it, then the captions of model columns.
func (s *ContextMenuState) searchHeight() int {
	switch {
	case s == nil || !s.Searchable():
		return 0
	case s.Sheet:
		return PhoneTargetRows + 1
	case s.hasModels():
		return 3
	}
	return 2
}

func (s *ContextMenuState) hasModels() bool {
	return slices.ContainsFunc(s.Sections, func(section ContextMenuSection) bool {
		return slices.ContainsFunc(section.Items, func(item ContextMenuItem) bool { return item.model != nil })
	})
}

// rowStride is how many lines each menu row takes.
func (s *ContextMenuState) rowStride() int {
	switch {
	case s != nil && s.Sheet:
		return PhoneTargetRows
	case s != nil && s.Touch:
		return touchRowStride
	}
	return 1
}

// ContextMenuFirstRowY is the preferred window-local row of the first list
// row. Measurement, placement and the body reserve the same search band.
func ContextMenuFirstRowY(st *ContextMenuState) int {
	return 1 + st.searchHeight()
}

// QuickMenu builds a non-sectioned menu. Useful for simple yes/no
// prompts or when a full sectioned menu is overkill.
func QuickMenu(title string, items ...ContextMenuItem) *ContextMenuState {
	st := &ContextMenuState{Title: title}
	if len(items) > 0 {
		st.Sections = []ContextMenuSection{{Items: items}}
	}
	st.Build()
	return st
}

// FormatKeyHint is a no-op currently. Reserved for future platform
// normalization (e.g. "⌘F" on macOS vs "Ctrl+F" elsewhere).
func FormatKeyHint(s string) string { return s }

// FlatItemAt returns the (sectionIdx, itemIdx) for the i-th
// selectable (non-disabled) item. Returns false if i is out of
// range.
func (s *ContextMenuState) FlatItemAt(i int) (sectionIdx, itemIdx int, ok bool) {
	if i < 0 || i >= len(s.FlatItems) {
		return 0, 0, false
	}
	flat := s.FlatItems[i]
	return flat.sectionIdx, flat.itemIdx, true
}

// String returns a printable summary of the menu for debugging.
func (s *ContextMenuState) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "ContextMenu{title=%q, items=%d, cursor=%d}\n", s.Title, len(s.FlatItems), s.Cursor)
	for i, sec := range s.Sections {
		fmt.Fprintf(&b, "  [%d] %s\n", i, sec.SectionLabel)
		for _, it := range sec.Items {
			fmt.Fprintf(&b, "    - %s\n", it.Label)
		}
	}
	return b.String()
}
