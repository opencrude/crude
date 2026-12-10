package input

import (
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/attachment"
	captypes "crude/types/capability"
)

const mentionPageSize = 5

// ActionMention selects a retained capability from the mounted composer list.
const ActionMention = "input.capability-mention"

// MentionSelection fences a selection to its exact draft revision and token.
// Creating the backing reference must not edit a newer draft.
type MentionSelection struct {
	Entry    captypes.Entry
	Revision uint64
	ticket   uint64
	from, to int
}

func (MentionSelection) event() {}

type mentionState struct {
	list     *ui.List
	entries  []captypes.Entry
	disabled []string
	ready    bool
	active   bool
	ticket   uint64
	start    int
	query    string
	pending  bool
}

// SetMentionCatalog projects the retained catalog and receiving session gate.
// It makes no capability calls.
func (m *Model) SetMentionCatalog(entries []captypes.Entry, disabled []string, ready bool) {
	m.mention.entries, m.mention.disabled, m.mention.ready = entries, disabled, ready
	if m.mention.active && !m.mention.pending {
		m.filterMentions(true)
	}
}

// MentionActive reports whether the composer has an open mention search.
func (m Model) MentionActive() bool { return m.mention.active }

// DismissMentions closes the list and invalidates a late attachment result.
func (m *Model) DismissMentions() bool {
	if !m.mention.active {
		return false
	}
	m.mention.active, m.mention.pending = false, false
	m.mention.ticket++
	m.mention.list.Layout(ui.LayoutContext{}, ui.Rect{})
	return true
}

func (m *Model) startMention() {
	pos := m.input.CursorFlat()
	text := []rune(m.input.Value())
	if m.answer || pos < 1 || pos > len(text) || text[pos-1] != '@' ||
		pos > 1 && !mentionBoundary(text[pos-2]) {
		return
	}
	m.DismissMentions()
	m.mention.active, m.mention.start, m.mention.query = true, pos-1, ""
	m.slashActive = false
	m.filterMentions(false)
}

func mentionBoundary(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("([{<'\";,", r)
}

func (m *Model) syncMention() {
	if !m.mention.active {
		return
	}
	start, end := m.mention.start, m.input.CursorFlat()
	text := []rune(m.input.Value())
	if m.mention.pending || m.input.HasActiveSelection() || start < 0 ||
		end <= start || end > len(text) || text[start] != '@' ||
		start > 0 && !mentionBoundary(text[start-1]) {
		m.DismissMentions()
		return
	}
	for _, r := range text[start+1 : end] {
		if unicode.IsSpace(r) || strings.ContainsRune("@[](){}<>,;\"'", r) {
			m.DismissMentions()
			return
		}
	}
	query := strings.ToLower(string(text[start+1 : end]))
	if query != m.mention.query {
		m.mention.query = query
		m.filterMentions(false)
	}
}

func (m *Model) filterMentions(stable bool) {
	var prefix, matches []ui.ListItem
	total := 0
	for _, entry := range m.mention.entries {
		target := entry.MentionTarget()
		if !entry.Installed || !target.Valid() {
			continue
		}
		total++
		name := oneLineMentionText(entry.Name)
		if name == "" {
			name = entry.ID
		}
		label, key := target.Kind, strings.ToLower(name)
		q := m.mention.query
		search := key + " " + strings.ToLower(entry.ID+" "+entry.Description+" "+string(entry.Origin))
		if !strings.Contains(search, q) {
			continue
		}
		kind := "MCP"
		if label == captypes.KindSkill {
			kind = "Skill"
		}
		detail := oneLineMentionText(entry.Description)
		off := false
		switch {
		case entry.State == "disabled" || slices.Contains(m.mention.disabled, entry.ID):
			off, detail = true, "Turned off"
		case entry.State == "setup required" || entry.State == "needs sign-in":
			off, detail = true, "Needs setup"
		case entry.State == "unavailable":
			off, detail = true, "Not available"
		}
		item := ui.ListItem{ID: string(label) + ":" + entry.ID, Label: name, Detail: detail,
			Trailing: ui.RowBadges{kind}, Disabled: off, Payload: entry}
		if strings.HasPrefix(key, q) {
			prefix = append(prefix, item)
		} else {
			matches = append(matches, item)
		}
	}
	items := append(prefix, matches...)
	if len(items) == 0 {
		text := "No matches"
		if !m.mention.ready {
			text = "Loading skills and MCP servers"
		} else if total == 0 {
			text = "No skills or MCP servers. Open Settings to add one."
		}
		items = []ui.ListItem{{Label: text, Disabled: true}}
	}
	if stable {
		m.mention.list.SetItemsStable(items)
	} else {
		m.mention.list.SetItems(items)
	}
}

func oneLineMentionText(text string) string {
	return strings.Join(strings.Fields(rendering.SanitizeForTerminal(text)), " ")
}

func (m *Model) selectMention(item ui.ListItem) (MentionSelection, bool) {
	entry, ok := item.Payload.(captypes.Entry)
	if !ok || !item.Selectable() || !m.mention.active || m.mention.pending {
		return MentionSelection{}, false
	}
	m.mention.ticket++
	m.mention.pending = true
	return MentionSelection{Entry: entry, Revision: m.draftRevision, ticket: m.mention.ticket,
		from: m.mention.start, to: m.input.CursorFlat()}, true
}

func (m *Model) updateMention(key tea.KeyPressMsg) (Event, bool) {
	if !m.mention.active {
		return nil, false
	}
	switch key.Code {
	case tea.KeyEsc:
		return nil, m.DismissMentions()
	case tea.KeyUp, tea.KeyDown:
		if !m.mention.pending {
			m.mention.list.Handle(ui.EventContext{}, ui.KeyEvent(key))
		}
		return nil, true
	case tea.KeyEnter, tea.KeyTab:
		if item, ok := m.mention.list.Selected(); ok && !m.mention.list.Bounds().Empty() {
			if event, selected := m.selectMention(item); selected {
				return event, true
			}
		}
		return nil, true // No match must not submit through the list.
	}
	return nil, false
}

// CompleteMention replaces only the selected token with one undoable edit.
// A stale completion must release the uninserted reference at its owner.
func (m *Model) CompleteMention(selection MentionSelection, ref sessiondb.Reference) bool {
	if !m.mention.pending || selection.ticket != m.mention.ticket || selection.Revision != m.draftRevision {
		return false
	}
	m.DismissMentions()
	if !ref.Active() {
		return false
	}
	label, suffix := ref.DisplayName(), ""
	if selection.to == len([]rune(m.input.Value())) {
		suffix = " "
	}
	m.input.SetSelection(selection.from, selection.to)
	m.insertReferenceText(label+suffix, []attachment.Target{{ReferenceID: ref.ID, Label: label, End: len([]rune(label))}})
	return true
}

func (m *Model) layoutMentions(x, width, height int) int {
	rows := 0
	if m.mention.active {
		rows = min(mentionPageSize, max(0, height-m.separatorRows()-1))
		if len(m.activePromptRefs()) != 0 && rows > 0 {
			rows--
		}
	}
	m.mention.list.Layout(ui.LayoutContext{}, ui.Rect{X: x, W: width, H: rows})
	return rows
}

func (m Model) mentionOffset() int {
	if !m.mention.active || m.mention.list == nil {
		return 0
	}
	return m.mention.list.Bounds().H
}

func paintMentionRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	fg, bg := tokens.ListRowColors(state)
	if state == ui.StateDefault || state == ui.StateDisabled {
		bg = tokens.Color(ui.ColorBg)
	}
	fg, muted := tokens.MenuInk(state, fg)
	attr := cell.Attrs(0)
	if state == ui.StateSelected || state == ui.StateFocused {
		attr = cell.AttrBold
	}
	const kindWidth = len("Skill")
	badge, bw := item.Trailing.Fit(min(kindWidth, width-6))
	if bw > 0 {
		buf.WriteString(x+width-bw, y, badge, muted, bg, 0)
		width -= kindWidth + 2
	}
	nameW := min(28, max(12, width/3))
	if bw > 0 && width > nameW+3 && rendering.VisibleWidth(item.Label) <= nameW && item.Detail != "" {
		buf.WriteString(x+nameW+2, y, rendering.TruncateVisual(item.Detail, width-nameW-2, "…"), muted, bg, 0)
		width = nameW
	}
	buf.WriteString(x, y, rendering.TruncateVisual(item.Label, max(0, width), "…"), fg, bg, attr)
}
