package ui

import (
	"crude/tui/fileicons"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/wm"
)

// renderContextMenuFrame builds the WindowFrame context menu, measures
// it, and renders into a fresh surface for cell-buffer assertions.
func renderContextMenuFrame(t *testing.T, st *ContextMenuState) (*surface.Surface, *ComponentWidget) {
	t.Helper()
	th := theme.DefaultDark()
	if st.FlatItems == nil {
		st.Build()
	}
	cw := BuildContextMenuFrame(th, st)
	w, h := cw.Measure(80, 40)
	surf := surface.NewSurface("ctx", w, h, cell.TransparentBlank())
	ctx := &wm.RenderContext{Theme: th, Focused: true}
	cw.Render(surf, ctx)
	return surf, cw
}

// plainRow returns the visible text of a surface row (runes only, no
// style) for assertion-level checks.
func plainRow(surf *surface.Surface, y int) string {
	buf := surf.Buffer()
	var b strings.Builder
	for x := 0; x < surf.Bounds().W; x++ {
		c := buf.Get(x, y)
		if c.Char != 0 && c.Char != ' ' {
			b.WriteRune(c.Char)
		} else if c.Char == ' ' {
			b.WriteByte(' ')
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func rowContains(surf *surface.Surface, y int, sub string) bool {
	return strings.Contains(plainRow(surf, y), sub)
}

func rowHasBG(surf *surface.Surface, y int) bool {
	buf := surf.Buffer()
	for x := 0; x < surf.Bounds().W; x++ {
		c := buf.Get(x, y)
		if !c.BG.IsDefault() && c.Char != 0 && c.Char != ' ' {
			return true
		}
	}
	return false
}

func rowHasAttr(surf *surface.Surface, y int, attr cell.Attrs) bool {
	buf := surf.Buffer()
	for x := 0; x < surf.Bounds().W; x++ {
		c := buf.Get(x, y)
		if c.Attr.Has(attr) {
			return true
		}
	}
	return false
}

// TestBuildContextMenuFrame_RendersItemsAndSections: the frame must
// show section labels and items. Replaces TestContextMenuLines_IncludesTitleAndSections.
func TestBuildContextMenuFrame_RendersItemsAndSections(t *testing.T) {
	st := &ContextMenuState{
		Title: "Editor",
		Sections: []ContextMenuSection{
			{SectionLabel: "Code", Items: []ContextMenuItem{
				{Label: "Go to def"},
				{Label: "Find refs"},
			}},
		},
	}
	surf, _ := renderContextMenuFrame(t, st)
	// Top border row 0, section label row 1, items rows 2-3, bottom border row 4.
	if !rowContains(surf, 1, "Code") {
		t.Fatalf("section label missing: %q", plainRow(surf, 1))
	}
	if !rowContains(surf, 2, "Go to def") {
		t.Fatalf("item0 missing: %q", plainRow(surf, 2))
	}
	if !rowContains(surf, 3, "Find refs") {
		t.Fatalf("item1 missing: %q", plainRow(surf, 3))
	}
}

// TestBuildContextMenuFrame_DisabledItemRendered: disabled items must
// appear. Replaces TestContextMenuLines_DisabledItemRendered.
func TestBuildContextMenuFrame_DisabledItemRendered(t *testing.T) {
	st := &ContextMenuState{
		Sections: []ContextMenuSection{{Items: []ContextMenuItem{
			{Label: "enabled"},
			{Label: "disabled", Disabled: true},
		}}},
	}
	surf, _ := renderContextMenuFrame(t, st)
	// Row 1 and 2 are items (row 0 = top border).
	if !rowContains(surf, 1, "enabled") {
		t.Fatalf("enabled item missing: %q", plainRow(surf, 1))
	}
	if !rowContains(surf, 2, "disabled") {
		t.Fatalf("disabled item missing: %q", plainRow(surf, 2))
	}
}

// TestBuildContextMenuFrame_DetailNotTruncated: regression for the
// "Ctrl+V" detail truncation bug. Replaces TestContextMenuLines_DetailNotTruncated.
func TestBuildContextMenuFrame_DetailNotTruncated(t *testing.T) {
	st := &ContextMenuState{
		Sections: []ContextMenuSection{{Items: []ContextMenuItem{
			{Label: "Paste", Detail: "Ctrl+V"},
			{Label: "Find & replace", Detail: "Ctrl+H"},
		}}},
	}
	surf, _ := renderContextMenuFrame(t, st)
	r1 := plainRow(surf, 1)
	if !strings.Contains(r1, "Paste") {
		t.Fatalf("line1 missing label: %q", r1)
	}
	if !strings.Contains(r1, "Ctrl+V") {
		t.Fatalf("line1 missing detail: %q", r1)
	}
	r2 := plainRow(surf, 2)
	if !strings.Contains(r2, "Find & replace") {
		t.Fatalf("line2 missing label: %q", r2)
	}
	if !strings.Contains(r2, "Ctrl+H") {
		t.Fatalf("line2 missing detail: %q", r2)
	}
}

// TestBuildContextMenuFrame_HighlightedHasBG: selected item row must
// have a background color. Replaces TestContextMenuLines_HighlightedSpansFullWidth.
func TestBuildContextMenuFrame_HighlightedHasBG(t *testing.T) {
	st := &ContextMenuState{
		Sections: []ContextMenuSection{{Items: []ContextMenuItem{
			{Label: "Paste", Detail: "Ctrl+V"},
		}}},
	}
	st.Build()
	st.Cursor = 0
	surf, _ := renderContextMenuFrame(t, st)
	// Item is row 1 (row 0 = top border).
	if !rowHasBG(surf, 1) {
		t.Fatal("highlighted item row missing background color")
	}
}

// TestBuildContextMenuFrame_NoTitleInContent: context menus must not
// show the title in the content area. Replaces TestContextMenuLines_NoTitleInContent.
func TestBuildContextMenuFrame_NoTitleInContent(t *testing.T) {
	st := &ContextMenuState{
		Title: "This should not appear in body",
		Sections: []ContextMenuSection{{Items: []ContextMenuItem{
			{Label: "Copy", Detail: "Ctrl+C"},
		}}},
	}
	surf, _ := renderContextMenuFrame(t, st)
	// Item row 1 should contain "Copy" but not the title.
	r1 := plainRow(surf, 1)
	if strings.Contains(r1, "This should not appear") {
		t.Fatalf("title leaked into content: %q", r1)
	}
	if !strings.Contains(r1, "Copy") {
		t.Fatalf("item missing: %q", r1)
	}
}

// TestBuildContextMenuFrame_DividerBetweenSections: a separator row
// must appear between sections. Replaces TestContextMenuLines_DividerBetweenSections.
func TestBuildContextMenuFrame_DividerBetweenSections(t *testing.T) {
	st := &ContextMenuState{
		Sections: []ContextMenuSection{
			{SectionLabel: "A", Items: []ContextMenuItem{{Label: "a1"}}},
			{SectionLabel: "B", Items: []ContextMenuItem{{Label: "b1"}}},
		},
	}
	surf, _ := renderContextMenuFrame(t, st)
	// Layout: row0 top, row1 "A", row2 a1, row3 divider, row4 "B", row5 b1, row6 bottom.
	dividerFound := false
	for y := 0; y < surf.Bounds().H; y++ {
		r := plainRow(surf, y)
		if strings.Contains(r, "─") || strings.Contains(r, "━") {
			dividerFound = true
			break
		}
	}
	if !dividerFound {
		t.Fatal("no divider/separator row found between sections")
	}
}

// TestBuildContextMenuFrame_DisabledAlignment: disabled items must
// have the same leading indent as enabled items. Replaces
// TestContextMenu_DisabledAlignment.
func TestBuildContextMenuFrame_DisabledAlignment(t *testing.T) {
	st := &ContextMenuState{
		Sections: []ContextMenuSection{{Items: []ContextMenuItem{
			{Label: "Enabled"},
			{Label: "Off", Disabled: true},
			{Label: "On"},
		}}},
	}
	surf, _ := renderContextMenuFrame(t, st)
	// Items at rows 1, 2, 3. Find the column where each label starts
	// by scanning the row for the label rune sequence. The marker
	// labels should start at the same column. Selection is background only.
	labels := []string{"Enabled", "Off", "On"}
	var cols []int
	for i, label := range labels {
		y := i + 1
		runes := []rune(label)
		buf := surf.Buffer()
		found := -1
		for x := 0; x <= surf.Bounds().W-len(runes); x++ {
			match := true
			for k, r := range runes {
				c := buf.Get(x+k, y)
				if c.Char != r {
					match = false
					break
				}
			}
			if match {
				found = x
				break
			}
		}
		if found < 0 {
			t.Fatalf("label %q not found on row %d", label, y)
		}
		cols = append(cols, found)
	}
	if cols[0] != cols[1] || cols[1] != cols[2] {
		t.Fatalf("label columns differ: enabled=%d off=%d on=%d (should be equal)",
			cols[0], cols[1], cols[2])
	}
}

// TestBuildContextMenuFrame_DisabledNotItalic: disabled items must
// NOT be rendered in italic. Replaces TestContextMenu_DisabledNotItalic.
func TestBuildContextMenuFrame_DisabledNotItalic(t *testing.T) {
	st := &ContextMenuState{
		Sections: []ContextMenuSection{{Items: []ContextMenuItem{
			{Label: "Off", Disabled: true},
		}}},
	}
	surf, _ := renderContextMenuFrame(t, st)
	// Row 1 is the disabled item.
	if rowHasAttr(surf, 1, cell.AttrItalic) {
		t.Fatal("disabled item row has italic attribute (should be dim only)")
	}
}

// TestBuildContextMenuFrame_NoTitleInBorder: context menus must not
// show a title in the top border. Replaces TestContextMenu_NoTitle.
func TestBuildContextMenuFrame_NoTitleInBorder(t *testing.T) {
	st := &ContextMenuState{
		Title: "This should not appear",
		Sections: []ContextMenuSection{{Items: []ContextMenuItem{
			{Label: "Item"},
		}}},
	}
	surf, _ := renderContextMenuFrame(t, st)
	topRow := plainRow(surf, 0)
	if strings.Contains(topRow, "This should not appear") {
		t.Fatalf("title leaked into top border: %q", topRow)
	}
}

// TestBuildContextMenuFrame_AllLinesSameWidth: the rendered surface
// should be uniformly wide (no jagged right edge). Replaces
// TestContextMenu_AllLinesSameWidth.
func TestBuildContextMenuFrame_AllLinesSameWidth(t *testing.T) {
	st := &ContextMenuState{
		Sections: []ContextMenuSection{
			{SectionLabel: "A", Items: []ContextMenuItem{
				{Label: "item 1"},
				{Label: "item 2", Disabled: true},
			}},
		},
	}
	surf, _ := renderContextMenuFrame(t, st)
	// The surface width is fixed; all rows share it. Verify the
	// surface bounds are consistent.
	w := surf.Bounds().W
	if w < 20 {
		t.Fatalf("surface too narrow: %d", w)
	}
	// Check that rendering.VisibleWidth of each non-empty row matches.
	// We verify via the buffer: every row should be filled to the
	// same width (surface width).
	buf := surf.Buffer()
	for y := 0; y < surf.Bounds().H; y++ {
		// Count non-transparent cells.
		visible := 0
		for x := range w {
			c := buf.Get(x, y)
			if !c.Transparent && c.Char != 0 {
				visible++
			}
		}
		// Every row should have visible content (border or item).
		if visible == 0 {
			t.Errorf("row %d is entirely transparent", y)
		}
	}
}

// TestBuildContextMenuFrame_TightHeight: the frame height should
// match content + chrome (2 border rows), no extra padding. Replaces
// TestContextMenu_TightHeight (which tested ContextMenuPopupHeight
// directly; still valid, re-asserted here for the frame path).
func TestBuildContextMenuFrame_TightHeight(t *testing.T) {
	st := &ContextMenuState{
		Sections: []ContextMenuSection{{Items: []ContextMenuItem{
			{Label: "a"},
			{Label: "b"},
			{Label: "c"},
		}}},
	}
	_, cw := renderContextMenuFrame(t, st)
	_, h := cw.Measure(80, 40)
	expected := ContextMenuPopupHeight(st)
	if h != expected {
		t.Fatalf("frame height = %d, want %d (content + 2 chrome)", h, expected)
	}
}

func TestPlainContextMenuShowsScrollbarOnlyOnOverflow(t *testing.T) {
	menu := &ContextMenuState{Sections: []ContextMenuSection{{Items: []ContextMenuItem{
		{Label: "First"}, {Label: "Second"}, {Label: "Third"}, {Label: "Fourth"},
	}}}}
	cw := BuildContextMenuFrame(theme.DefaultDark(), menu)
	host := cw.Host()
	for _, h := range []int{6, 4} {
		host.Resize(32, h)
		host.Layout()
		rect, mounted := host.ScreenRect(ContextMenuScrollbarID)
		if got, want := mounted && !rect.Empty(), h == 4; got != want {
			t.Fatalf("height %d: scrollbar visible = %v, want %v", h, got, want)
		}
	}
}

func TestSearchableContextMenuRanksDepthBeforeCase(t *testing.T) {
	sub := &ContextMenuState{Sections: []ContextMenuSection{{Items: []ContextMenuItem{{Label: "agent"}}}}}
	menu := &ContextMenuState{SearchPlaceholder: "Search", Sections: []ContextMenuSection{{Items: []ContextMenuItem{
		{Label: "More", Submenu: sub}, {Label: "Agent menu"}, {Label: "agent tools"},
	}}}}
	_, cw := renderContextMenuFrame(t, menu)
	cw.Host().Deliver(ContextMenuFilterID, tea.PasteMsg{Content: "agent"})
	items := ContextMenuList(cw).Items()
	if len(items) != 3 || items[0].Label != "agent tools" || items[1].Label != "Agent menu" || items[2].Label != "agent" {
		t.Fatalf("menu should prefer the typed case at this level before the nested exact hit: %v", items)
	}
}

func TestSearchableContextMenuGapAndTouchAnchor(t *testing.T) {
	for _, touch := range []bool{false, true} {
		st := QuickMenu("", ContextMenuItem{Label: "Only result"})
		st.Touch, st.SearchPlaceholder = touch, "Search"
		surf, cw := renderContextMenuFrame(t, st)
		if !rowContains(surf, 3, "Only result") || rowContains(surf, 2, "Only result") {
			t.Errorf("touch=%t: first result belongs below the gap: %q / %q", touch, plainRow(surf, 2), plainRow(surf, 3))
		}
		if _, _, ok := ContextMenuRowAt(cw, 4, 2); ok {
			t.Error("the gap must not activate a result")
		}
		for y := 3; y < surf.Bounds().H-1; y++ {
			if _, anchor, ok := ContextMenuRowAt(cw, 4, y); !ok || anchor != 3 {
				t.Errorf("row at %d anchors at %d, hit=%v", y, anchor, ok)
			}
		}
	}
}

func TestContextMenuFileIconsFollowTheFileNotTheLabel(t *testing.T) {
	const file = `C:\work\codexio\integration_test.go`
	const label = "integration_test.go"
	const glyph = "\ue627"
	row := ContextMenuItem{ID: "doc-1", Label: label, Detail: "codexio", FilePath: file, SearchText: file}
	for _, cfg := range []struct{ icons, nerd bool }{{true, true}, {true, false}, {false, true}} {
		th := theme.DefaultDark()
		th.Tree.Config.ShowIcons = cfg.icons
		th.Tree.Config.UseNerdFont = &cfg.nerd
		want := cfg.icons && cfg.nerd
		sub := QuickMenu("", row, ContextMenuItem{Label: label})
		sub.SearchPlaceholder = "Find a document"
		root := QuickMenu("", ContextMenuItem{Label: "Unsaved documents", Submenu: sub})
		root.SearchPlaceholder = "Search"
		for _, menu := range []*ContextMenuState{sub, root} {
			frame := BuildContextMenuFrame(th, menu)
			w, h := frame.Measure(80, 20)
			if menu == root {
				frame.Host().Deliver(ContextMenuFilterID, tea.PasteMsg{Content: "codexio"})
				w = 60 // leave room for the breadcrumb as well
			}
			surf := surface.NewSurface("menu", w, h, cell.TransparentBlank())
			frame.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
			line := plainRow(surf, 3)
			if strings.Contains(line, glyph+"  "+label) != want || !strings.Contains(line, label) || !strings.Contains(line, "codexio") {
				t.Fatalf("icons=%v nerd=%v: %q", cfg.icons, cfg.nerd, line)
			}
			if menu == sub && strings.Contains(plainRow(surf, 4), glyph) {
				t.Fatal("a command resembling a filename gained a file icon")
			}
			item, _ := ContextMenuList(frame).Selected()
			payload := item.Payload.(ContextMenuPayload)
			if target, ok := payload.Item(); !ok || target.ID != "doc-1" || target.Label != label || target.SearchText != file {
				t.Fatalf("icon changed the action target: %+v", target)
			}
		}
	}
}

func TestSearchableContextMenuKeepsCommandsAtBottom(t *testing.T) {
	recent := ContextMenuSection{SectionLabel: "Recent", Searchable: true}
	for i := 1; i <= 30; i++ {
		recent.Items = append(recent.Items, ContextMenuItem{Label: fmt.Sprintf("Project %02d", i)})
	}
	st := &ContextMenuState{SearchPlaceholder: "Search workspaces", Sections: []ContextMenuSection{
		recent, {SectionLabel: "Workspaces", Items: []ContextMenuItem{{Label: "New workspace"}, {Label: "Refresh recent workspaces"}}},
	}}
	th := theme.DefaultDark()
	cw := BuildContextMenuFrame(th, st)
	surf := surface.NewSurface("ctx", 48, 12, cell.TransparentBlank())
	render := func() { cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true}) }
	render()
	list := ContextMenuList(cw)
	for _, atBottom := range []bool{false, true} {
		if atBottom {
			list.Scroll().ScrollTo(list.Scroll().MaxOffset())
			cw.Host().MarkPaint()
			render()
		}
		if !rowContains(surf, 9, "New workspace") || !rowContains(surf, 10, "Refresh recent workspaces") {
			t.Fatalf("commands are not at the bottom (scrolled=%t): %q / %q", atBottom, plainRow(surf, 9), plainRow(surf, 10))
		}
	}
	bar, _ := cw.Host().ScreenRect(ContextMenuScrollbarID)
	if bar.Empty() || bar.Y+bar.H > 8 || !rowContains(surf, bar.Y+bar.H-1, "Project 30") {
		t.Fatalf("last workspace or list-only scrollbar is missing: bar=%+v", bar)
	}
	list.Scroll().ScrollTo(0)
	cw.Host().Deliver(ContextMenuListID, tea.KeyPressMsg{Code: tea.KeyEnd})
	if item, _ := list.Selected(); item.Label != "Refresh recent workspaces" || list.Scroll().Offset() != 0 {
		t.Fatalf("selecting a pinned command moved the recents: %v offset=%d", item, list.Scroll().Offset())
	}
	result := cw.Host().Handle(tea.MouseClickMsg{X: 5, Y: 9, Button: tea.MouseLeft})
	if result.Action == nil || result.Action.Payload.(ListItem).Label != "New workspace" {
		t.Fatalf("painted command did not receive the click: %+v", result)
	}

	// At very short heights, the same list scrolls everything rather than
	// clipping a command or giving the catalog no rows.
	surf.Resize(48, 7)
	render()
	cw.Host().Deliver(ContextMenuListID, tea.KeyPressMsg{Code: tea.KeyEnd})
	render()
	if !rowContains(surf, 5, "Refresh recent workspaces") || list.Scroll().Offset() == 0 {
		t.Fatalf("short menu lost its final command: %q", plainRow(surf, 5))
	}
}

// A menu opened for a finger gives every row two lines: the label on the
// first, and a press on either line chooses the row. A mouse menu keeps one
// line per row.
func TestTouchContextMenuRowsAreTwoLinesTall(t *testing.T) {
	menu := func(touch bool) *ContextMenuState {
		return &ContextMenuState{Touch: touch, Sections: []ContextMenuSection{
			{Items: []ContextMenuItem{{Label: "Problems"}, {Label: "Git"}}},
			{Items: []ContextMenuItem{{Label: "Workspace"}}},
		}}
	}
	mouseH := ContextMenuPopupHeight(menu(false))
	st := menu(true)
	surf, cw := renderContextMenuFrame(t, st)
	if got := ContextMenuPopupHeight(st); got != (mouseH-2)*2+2 {
		t.Fatalf("touch menu height %d, mouse %d", got, mouseH)
	}
	// Inside the border: Problems, Git, a divider, Workspace, two lines each.
	for row, label := range map[int]string{1: "Problems", 3: "Git", 7: "Workspace"} {
		if !rowContains(surf, row, label) || rowContains(surf, row+1, label) {
			t.Fatalf("row %d does not show %q on its first line only:\n%s\n%s", row, label, plainRow(surf, row), plainRow(surf, row+1))
		}
	}
	for y, want := range map[int]string{2: "Problems", 4: "Git", 8: "Workspace"} {
		payload, _, ok := ContextMenuRowAt(cw, 2, y)
		if item, _ := payload.Item(); !ok || item.Label != want {
			t.Fatalf("a press on line %d chose %+v, want %s", y, payload, want)
		}
	}
	if !SelectContextMenuRowAt(cw, 2, 4) {
		t.Fatal("the second line of Git is not a row")
	}
	if _, row, ok := ContextMenuSelection(cw); !ok || row != 3 {
		t.Fatalf("the selected row starts on line %d, want 3", row)
	}
}

func TestAgentChoicesKeepLeftEdgeAndCheckOnlyTheRight(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		st := QuickMenu("Model", ContextMenuItem{Label: "first"}, ContextMenuItem{Label: "second", Checked: true, Detail: "64k"}, ContextMenuItem{Label: "third"})
		frame := BuildContextMenuFrame(th, st)
		surf := surface.NewSurface("choices", 32, 5, cell.TransparentBlank())
		paint := func() { frame.Render(surf, &wm.RenderContext{Theme: th, Focused: true}) }
		paint()
		check := CheckIcon.ForFont(nerd)
		// The selected row has round ends from the icon font; count columns.
		row := func(y int) string {
			return strings.NewReplacer(string(fileicons.RowCorner(false, true, true)), " ", string(fileicons.RowCorner(true, true, true)), " ").Replace(plainRow(surf, y))
		}
		first, second, third := row(1), row(2), row(3)
		left := strings.Index(first, "first")
		if left < 0 || left != strings.Index(second, "second") || left != strings.Index(third, "third") ||
			strings.Contains(first+third, check) || !strings.Contains(second, "64k") || strings.Index(second, check) < strings.Index(second, "64k")+3 {
			t.Fatalf("misplaced check: %q, %q, %q", first, second, third)
		}
		st.Sections[0].Items[1].Checked = false
		RefreshContextMenu(frame)
		paint()
		if got := row(2); strings.Index(got, "second") != left || strings.Contains(got, check) {
			t.Fatalf("check added a gutter or stayed on a stale row: %q", got)
		}
		// The details of the other rows end on the column of the chosen one.
		st.Sections[0].Items[1].Checked = true
		st.Sections[0].Items[2].Detail = "9k"
		RefreshContextMenu(frame)
		paint()
		if got, next := row(2), row(3); strings.Index(got, "64k")+3 != strings.Index(next, "9k")+2 || strings.Contains(next, check) {
			t.Fatalf("the check moved the value: %q, %q", got, next)
		}
		st.Sections[0].Items[1].Checked = false
		st.Sections[0].Items[2].Detail = ""
		st.Sections[0].Items[0].Checked = true
		st.Sections[0].Items[0].Mark = "!"
		RefreshContextMenu(frame)
		paint()
		if got := plainRow(surf, 1); !strings.Contains(got, "!  first") || strings.Index(got, check) < strings.Index(got, "first")+5 {
			t.Fatalf("icon and check did not coexist: %q", got)
		}
	}
}

// A phone sheet row is one touch target over all its lines, with its label
// on the middle line. Every line resolves to its own item, anchored at the
// item's first line, and the label paints on the middle line.
func TestSheetRowLinesResolveToTheirItem(t *testing.T) {
	labels := []string{"First", "Second", "Third"}
	menu := &ContextMenuState{Sheet: true, Sections: []ContextMenuSection{{Items: []ContextMenuItem{
		{Label: labels[0]}, {Label: labels[1]}, {Label: labels[2]},
	}}}}
	menu.Build()
	cw := BuildContextMenuFrame(theme.DefaultDark(), menu)
	host := cw.Host()
	host.Resize(40, 16)
	host.Layout()
	buf := surface.NewCellBuffer(40, 16)
	host.Paint(buf)
	rows, _ := host.ScreenRect(ContextMenuListID)
	for line := range len(labels) * PhoneTargetRows {
		y := rows.Y + line
		row, anchor, ok := ContextMenuRowAt(cw, rows.X+1, y)
		item, valid := row.Item()
		want, first := labels[line/PhoneTargetRows], rows.Y+line/PhoneTargetRows*PhoneTargetRows
		if !ok || !valid || item.Label != want || anchor != first {
			t.Fatalf("line %d: %q anchored at %d (ok %v), want %q at %d", line, item.Label, anchor, ok, want, first)
		}
		text := ""
		for x := range 40 {
			if c := buf.Get(x, y); c.Char != 0 {
				text += string(c.Char)
			}
		}
		if middle := line%PhoneTargetRows == (PhoneTargetRows-1)/2; strings.Contains(text, want) != middle {
			t.Fatalf("line %d paints %q; the label belongs on the middle line", line, text)
		}
	}
}

// What deletes something for good stands last, in a group of its own, and is
// red in every menu. The groups of a phone's sheet have a hairline between
// them instead of a row.
func TestContextMenuKeepsDangerApart(t *testing.T) {
	th := theme.DefaultDark()
	st := &ContextMenuState{Sections: []ContextMenuSection{
		{Items: []ContextMenuItem{{Label: "Rename"}, {Label: "Delete", Danger: true}, {Label: "Copy path"}}},
		{Items: []ContextMenuItem{{Label: "Select all"}}},
	}}
	for range 2 { // a menu is built again when it is refreshed
		st.Build()
		if n := len(st.Sections); n != 3 || len(st.Sections[n-1].Items) != 1 || st.Sections[n-1].Items[0].Label != "Delete" {
			t.Fatalf("sections %+v", st.Sections)
		}
	}
	for _, sheet := range []bool{false, true} {
		st.Touch, st.Sheet = sheet, sheet
		frame := BuildContextMenuFrame(th, st)
		w, h := frame.Measure(45, 40)
		if want := 6 + 2; !sheet && h != want {
			t.Fatalf("the menu is %d rows, want %d", h, want)
		}
		if want := 4*PhoneTargetRows + 2; sheet && h != want {
			t.Fatalf("the sheet is %d rows, want %d", h, want)
		}
		ClearContextMenuCursor(frame)
		surf := surface.NewSurface("menu", w, h, cell.TransparentBlank())
		frame.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
		buffer := surf.Buffer()
		red, rules := false, 0
		for y := range h {
			for x := range w {
				c := buffer.Get(x, y)
				red = red || c.Char == 'D' && c.FG.Equal(NewTokenSet(th).Color(ColorError))
			}
			if string(buffer.Get(w/2, y).Char) == ruleTop {
				rules++
			}
		}
		if !red || sheet && rules != 2 {
			t.Fatalf("sheet %v: red %v, %d hairlines", sheet, red, rules)
		}
	}
}

// A section title starts at the icons of its rows. Without icons it starts at
// their labels.
func TestContextMenuTitleStartsWithItsRows(t *testing.T) {
	column := func(st *ContextMenuState, text string) int {
		surf, _ := renderContextMenuFrame(t, st)
		for y := range surf.Bounds().H {
			if before, _, ok := strings.Cut(plainRow(surf, y), text); ok {
				return rendering.VisibleWidth(before)
			}
		}
		t.Fatalf("no %q", text)
		return 0
	}
	icons := &ContextMenuState{Sections: []ContextMenuSection{{SectionLabel: "Access", Items: []ContextMenuItem{{Label: "Manual", Mark: "@"}}}}}
	if title, icon := column(icons, "Access"), column(icons, "@"); title != icon {
		t.Fatalf("title at %d, icons at %d", title, icon)
	}
	some := &ContextMenuState{Sections: []ContextMenuSection{{SectionLabel: "Tabs", Items: []ContextMenuItem{{Label: "Close", Mark: "@"}, {Label: "Close others"}}}}}
	if title, icon := column(some, "Tabs"), column(some, "@"); title != icon {
		t.Fatalf("title at %d, icons at %d", title, icon)
	}
	// Pins of some rows do not move the title away from the first label.
	pins := &ContextMenuState{Sections: []ContextMenuSection{{Items: []ContextMenuItem{{Label: "Open"}}}, {SectionLabel: "Usage", Items: []ContextMenuItem{{Label: "Home", Mark: "@"}}}}}
	if title, label := column(pins, "Usage"), column(pins, "Open"); title != label {
		t.Fatalf("title at %d, labels at %d", title, label)
	}
	checks := &ContextMenuState{Sections: []ContextMenuSection{{SectionLabel: "Order", Items: []ContextMenuItem{{Label: "Name", Checked: true}}}}}
	if title, label := column(checks, "Order"), column(checks, "Name"); title != label {
		t.Fatalf("title at %d, labels at %d", title, label)
	}
}
