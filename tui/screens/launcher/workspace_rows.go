package launcher

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"crude/text/textsearch"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/projectstore"
)

// SearchFrom is the number of workspaces that are too many to find one at a
// glance: a list this long has a search field.
const SearchFrom = 7

var folderIcon = ui.ActionIcon{Text: "", Nerd: "\uf07b"}

// WorkspaceRows is the list of workspaces of the start page and of the phone
// page of workspace home. A mouse and keys get one line for each: the name,
// its folder in one column, then what is there and when it was open. A finger
// gets the touch rows of every list.
type WorkspaceRows struct {
	*ui.List
	// phoneWidth is the width that the text of phone rows is cut to; 0 for
	// other rows.
	phoneWidth int
	// cursor keeps the row of the keys marked while a search field has the
	// focus.
	cursor bool
	query  string // of the rows it shows
	cols   columns
}

// NewWorkspaceRows creates the list. A click on a row sends action with the
// row's item, whose ID is the folder.
func NewWorkspaceRows(id ui.ComponentID, tokens *ui.TokenSet, action string) *WorkspaceRows {
	rows := &WorkspaceRows{List: ui.NewList(id, tokens), cols: columns{inset: RowInset}}
	rows.SetActivateAction(action)
	rows.SetActivateOnClick(true)
	rows.SetDefaultRowBackground(ui.ColorBg)
	rows.SetMarkStyle(ui.RowChecksOnSelection)
	rows.SetRowPainter(rows.paint)
	return rows
}

// SetPhoneWidth sets the width of a phone's rows, or 0 for other rows. It
// reports a change; the owner then shows the workspaces again.
func (rows *WorkspaceRows) SetPhoneWidth(width int) bool {
	changed := rows.phoneWidth != width
	rows.phoneWidth = width
	return changed
}

// rankWorkspaces returns the indexes of the workspaces that query finds, or of
// all of them. Desktop home ranks typed case across the whole row. Startup
// and touch home group name hits before path hits, then prefer typed case.
func rankWorkspaces(infos []projectstore.Info, query string, namesFirst bool) []int {
	search := textsearch.CompileListQuery(query)
	if search.Empty() {
		indexes := make([]int, len(infos))
		for i := range indexes {
			indexes[i] = i
		}
		return indexes
	}
	type match struct{ index, rank int }
	found := make([]match, 0, len(infos))
	for i, info := range infos {
		name := projectstore.DisplayName(info)
		switch {
		case namesFirst && search.Match(name):
			found = append(found, match{i, search.CasePenalty(name)})
		case search.Match(name, info.ProjectDir, info.ShortPath()):
			found = append(found, match{i, 2 + search.CasePenalty(name, info.ProjectDir, info.ShortPath())})
		}
	}
	slices.SortStableFunc(found, func(a, b match) int { return cmp.Compare(a.rank, b.rank) })
	indexes := make([]int, len(found))
	for i, hit := range found {
		indexes[i] = hit.index
	}
	return indexes
}

// Show fills the list with the workspaces that query finds, or with all of
// them, in the order of rankWorkspaces, and returns their indexes.
func (rows *WorkspaceRows) Show(infos []projectstore.Info, query string, nerd bool) []int {
	indexes := rankWorkspaces(infos, query, true)
	rows.showRanked(infos, indexes, query, nerd)
	return indexes
}

func (rows *WorkspaceRows) showRanked(infos []projectstore.Info, indexes []int, query string, nerd bool) {
	now := time.Now()
	items := make([]ui.ListItem, 0, len(indexes))
	for _, index := range indexes {
		item := WorkspaceItem(infos[index], now, nerd)
		item.Payload = index
		if rows.phoneWidth > 0 {
			item = rows.phoneItem(item)
		}
		items = append(items, item)
	}
	if len(items) == 0 && !textsearch.CompileListQuery(query).Empty() {
		items = append(items, ui.ListItem{ID: string(rows.ID()) + "/no-match", Label: "No workspace matches.", Disabled: true})
	}
	rows.cols.measure(items)
	if query == rows.query {
		rows.SetItemsStable(items)
	} else {
		rows.query = query
		rows.SetItems(items)
	}
}

// phoneItem puts the time at the end of the row and the rest below the name.
// A long path keeps both ends: its start is often the same.
func (rows *WorkspaceRows) phoneItem(item ui.ListItem) ui.ListItem {
	activity := ""
	if item.Trailing[0] != "" {
		activity, item.Trailing[0] = item.Trailing[0]+" · ", ""
	}
	room := rows.phoneWidth - (ui.PhoneLabelCol - ui.PhoneMargin) - rendering.VisibleWidth(activity)
	item.Detail = activity + rendering.TruncateMiddleVisual(item.Detail, max(1, room), "…")
	return item
}

// RowInset is the space before and after the text of a workspace row, and of
// the search above the rows.
const RowInset = 2

// paint paints a row for a mouse and keys.
func (rows *WorkspaceRows) paint(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	if state == ui.StateSelected && !rows.Marks().Has(item.ID) {
		// Without the focus, the row the keys left is a row like the others.
		state = ui.StateDefault
		if rows.cursor {
			state = ui.StateFocused
		}
	}
	rows.cols.paint(buf, x, y, width, item, state, tokens)
}

// WorkspaceItem is a workspace as a person knows it: its name, the folder
// around it, what is there and when it was open.
func WorkspaceItem(info projectstore.Info, now time.Time, nerd bool) ui.ListItem {
	name := projectstore.DisplayName(info)
	there := WorkspaceActivityWords(info.Activity)[0]
	if there == "" && info.SessionCount > 0 {
		there = fmt.Sprintf("%d sessions", info.SessionCount)
		if info.SessionCount == 1 {
			there = "1 session"
		}
	}
	return ui.ListItem{
		ID: info.ProjectDir, Label: name, Detail: around(name, info.ShortPath()), Icon: folderIcon.ForFont(nerd),
		Trailing: ui.RowBadges{there, lastOpened(now, info.LastAccessed)},
	}
}

// around says where a workspace is. Most are named after their folder, and
// then the folder around it says all that the name does not.
func around(name, path string) string {
	if cut := strings.LastIndexAny(path, `/\`); cut > 0 && path[cut+1:] == name {
		return path[:cut]
	}
	return path
}

// lastOpened says when a workspace was open, as people say it.
func lastOpened(now time.Time, nanos int64) string {
	if nanos <= 0 {
		return ""
	}
	at := time.Unix(0, nanos)
	switch d := now.Sub(at); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	case d < 48*time.Hour:
		return "yesterday"
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	case at.Year() == now.Year():
		return at.Format("2 Jan")
	}
	return at.Format("Jan 2006")
}
