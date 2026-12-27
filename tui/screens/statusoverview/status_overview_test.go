package statusoverview

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

func testProjection() []Item {
	return []Item{
		{ID: "group", Label: "Notices", Header: true},
		{ID: "agent:one", Label: "One", Summary: "Waiting", Context: "Ollama / glm", Lines: []DetailLine{{Label: "Context", Value: "71.5k / 1.05M · 6.8%", Role: ui.ColorFg}}, PrimaryAction: "agent:one", PrimaryLabel: "Inspect agent", PrimaryEnabled: true},
		{ID: "agent:two", Label: "Two", Summary: "Idle", PrimaryAction: "agent:two", PrimaryLabel: "Inspect agent", PrimaryEnabled: true},
	}
}

func TestNoticesUseFullWidthWithoutInnerStrip(t *testing.T) {
	screen := NewDocked(theme.DefaultDark(), testProjection())
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(100, 28)
	host.Layout()
	if screen.search.Bounds() != (ui.Rect{W: 100, H: 1}) || screen.list.Bounds() != (ui.Rect{Y: 2, W: 100, H: 26}) {
		t.Fatalf("search=%v list=%v", screen.search.Bounds(), screen.list.Bounds())
	}
}

func TestOverviewClickTogglesInlineDetails(t *testing.T) {
	screen := NewStats(theme.DefaultDark(), testProjection())
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(100, 28)
	host.Layout()
	buf := surface.NewCellBuffer(100, 28)
	host.Paint(buf)
	if screen.IsExpanded("agent:one") {
		t.Fatal("first item starts expanded")
	}
	rowY := screen.list.Bounds().Y + 1
	result := host.Handle(tea.MouseClickMsg{X: screen.list.Bounds().X + 4, Y: rowY, Button: tea.MouseLeft})
	if !result.Handled || !screen.IsExpanded("agent:one") {
		t.Fatalf("click did not expand first item: result=%#v", result)
	}
	host.MarkLayout()
	host.Layout()
	buf = surface.NewCellBuffer(100, 28)
	host.Paint(buf)
	painted := bufferText(buf, 100, 28)
	if !strings.Contains(painted, "Context") || !strings.Contains(painted, "71.5k / 1.05M") || !strings.Contains(painted, "Ollama / glm") {
		t.Fatalf("expanded details missing:\n%s", painted)
	}
	result = host.Handle(tea.MouseClickMsg{X: screen.list.Bounds().X + 4, Y: rowY, Button: tea.MouseLeft})
	if !result.Handled || screen.IsExpanded("agent:one") {
		t.Fatalf("second click did not collapse first item: result=%#v", result)
	}
}

func TestOverviewKeyboardExpandsWithoutNavigating(t *testing.T) {
	screen := NewStats(theme.DefaultDark(), testProjection())
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(100, 28)
	host.Layout()
	host.Focus(ListID)
	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !result.Handled || !screen.IsExpanded("agent:one") {
		t.Fatalf("Enter did not expand selected row: %#v", result)
	}
	if result.Cmd != nil {
		if _, ok := result.Cmd().(NavigateMsg); ok {
			t.Fatal("row expansion unexpectedly navigated")
		}
	}
	result = host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if !result.Handled || screen.IsExpanded("agent:one") {
		t.Fatalf("Left did not collapse selected row: %#v", result)
	}
}

func TestOverviewSearchMatchesAdditionalDetails(t *testing.T) {
	screen := NewStats(theme.DefaultDark(), testProjection())
	screen.query = "1.05m"
	screen.syncItems(false)
	if len(screen.list.list.Items()) != 1 || screen.list.list.Items()[0].ID != "agent:one" {
		t.Fatalf("detail search rows=%#v", screen.list.list.Items())
	}
}

func TestOverviewExpandedUnreadNoticeMarksRead(t *testing.T) {
	screen := NewDocked(theme.DefaultDark(), []Item{{ID: "notice:n", Label: "Failed", NotificationID: "n", NotificationUnread: true}})
	if screen.DisplayedUnreadID() != "" {
		t.Fatal("collapsed unread notice counts as displayed")
	}
	result := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "status.item.toggle"})
	if result.Cmd == nil {
		t.Fatal("expanding unread notice produced no read command")
	}
	read, ok := result.Cmd().(MarkReadMsg)
	if !ok || read.ID != "n" {
		t.Fatalf("read command=%#v", result.Cmd())
	}
}

func TestDockedNoticeDisclosesClippedHeadlineAndWrapsProse(t *testing.T) {
	const headline = "Local History and language servers are off."
	const explanation = "This is your home folder. Checking this folder can read many files."
	const action = "Open Workspace Settings"
	notice := Item{
		ID: "notice:home", NotificationID: "home", Icon: "i", Label: headline, Summary: "● 12h",
		Lines:   []DetailLine{{Value: explanation}},
		Actions: []statuscenter.Action{{ID: "settings:workspace", Label: action, Enabled: true}},
	}
	screen := NewDocked(theme.DefaultDark(), []Item{notice})
	host := ui.NewHost(theme.DefaultDark(), screen)
	paint := func(width int) string {
		host.Resize(width, 12)
		host.Layout()
		buf := surface.NewCellBuffer(width, 12)
		host.Paint(buf)
		return bufferText(buf, width, 12)
	}
	collapsed := paint(40)
	if !strings.Contains(collapsed, "…") || strings.Contains(collapsed, "servers are off.") || strings.Contains(collapsed, "home folder") {
		t.Fatalf("collapsed notice should be one clipped headline:\n%s", collapsed)
	}
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	// At 54 columns the headline fits the list, but not beside its icon and age.
	// Widening and narrowing an open notice must update its disclosure in place.
	for _, width := range []int{40, 54, 120, 40} {
		painted := paint(width)
		words := strings.Join(strings.Fields(painted), " ")
		if !strings.Contains(words, headline) || !strings.Contains(words, explanation) || !strings.Contains(painted, "[ "+action+" ]") {
			t.Errorf("width %d: the complete notice and action must be readable:\n%s", width, painted)
		}
		if width == 120 && strings.Count(painted, headline) != 1 {
			t.Errorf("the wide notice must show the full headline only once:\n%s", painted)
		}
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Cmd == nil {
		t.Fatal("the disclosed settings action is not reachable")
	}
	if msg, ok := result.Cmd().(NavigateMsg); !ok || msg.Item.ID != notice.ID || msg.Action != "settings:workspace" {
		t.Fatalf("wrong action: %#v", msg)
	}
}

func TestDockedNoticePreservesDetailLinesAndLongIdentifiers(t *testing.T) {
	const id = "capture_0123456789_abcdefghijklmnopqrstuvwxyz"
	projection := []Item{{ID: "notice:n", Label: "Failed", NotificationID: "n"}}
	projection[0].Lines = []DetailLine{{Value: "First line.\n\nLast line.\n" + id}}
	screen := NewDocked(theme.DefaultDark(), projection)
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(32, 12)
	host.Layout()
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Layout()
	buf := surface.NewCellBuffer(32, 12)
	host.Paint(buf)
	rows := strings.Split(bufferText(buf, 32, 12), "\n")
	for i := range rows {
		rows[i] = strings.TrimSpace(rows[i])
	}
	got := strings.Join(rows, "\n")
	_, tail, ok := strings.Cut(got, "\nFirst line.\n\nLast line.\n")
	if !ok || strings.ReplaceAll(tail, "\n", "") != id {
		t.Fatalf("explicit lines or long identifier lost:\n%s", got)
	}
}

func PlainRow(buf *surface.CellBuffer, y, width int) string {
	var out strings.Builder
	for x := range width {
		out.WriteRune(buf.Get(x, y).Char)
	}
	return out.String()
}

func bufferText(buf *surface.CellBuffer, width, height int) string {
	var out strings.Builder
	for y := range height {
		out.WriteString(PlainRow(buf, y, width))
		out.WriteByte('\n')
	}
	return out.String()
}

func TestNoticesBrowseBeforeSelecting(t *testing.T) {
	th := theme.DefaultDark()
	screen := NewDocked(th, []Item{{ID: "first", Label: "One", NotificationID: "one"}, {ID: "second", Label: "Two", NotificationID: "two"}})
	host := ui.NewHost(th, screen)
	host.Resize(70, 10)
	host.Layout()
	host.Focus(ListID)
	paint := func() string {
		host.Layout()
		buf := surface.NewCellBuffer(70, 10)
		host.Paint(buf)
		return bufferText(buf, 70, 10)
	}
	if text := paint(); strings.Contains(text, "[ ]") || strings.Contains(text, "[x]") || strings.Count(text, "…") > 1 || !strings.Contains(text, "Two") {
		t.Fatalf("notices look like a checklist:\n%s", text)
	}
	_, actions := screen.ActionItems("second")
	for _, a := range actions {
		if a.Label == "Select" {
			a.Action()
		}
	}
	host.MarkLayout()
	if text := paint(); !strings.Contains(text, "[x]") || !strings.Contains(text, "[ ]") || !strings.Contains(text, "1 selected") || !strings.Contains(text, "Dismiss") || !screen.list.list.Marks().Has("second") {
		t.Fatalf("touch selection did not mark the addressed notice:\n%s", text)
	}
	buf := surface.NewCellBuffer(70, 10)
	host.Paint(buf)
	r := screen.list.Bounds()
	if got := buf.Get(r.X, r.Y+1).BG; !got.Equal(screen.tokens.Color(ui.ColorSelection)) {
		t.Fatalf("selection has no highlight: %v", got)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if text := paint(); screen.list.list.Marks().Count() != 0 || strings.Contains(text, "[ ]") || strings.Contains(text, "[x]") {
		t.Fatalf("escape did not restore browsing:\n%s", text)
	}
}

func TestDockedGroupActionsFollowMarksNotCursor(t *testing.T) {
	s := NewDocked(theme.DefaultDark(), testProjection())
	h := ui.NewHost(theme.DefaultDark(), s)
	h.Resize(116, 12)
	h.Layout()
	h.Focus(ListID)
	paint := func() string {
		h.Layout()
		b := surface.NewCellBuffer(116, 12)
		h.Paint(b)
		return bufferText(b, 116, 12)
	}
	h.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	h.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	text := paint()
	if strings.Count(text, "[x]") != 2 || !strings.Contains(text, "[+] 2 selected") || !strings.Contains(text, "[ Dismiss 2 ]") || !strings.Contains(text, "[ Clear ]") {
		t.Fatalf("group counted headings, commands or details, or has no actions:\n%s", text)
	}
	r := s.ListBounds()
	h.Handle(tea.MouseClickMsg{X: r.X + 1, Y: r.Y + 1, Button: tea.MouseLeft})
	h.Handle(tea.MouseReleaseMsg{X: r.X + 1, Y: r.Y + 1, Button: tea.MouseLeft})
	if text = paint(); !strings.Contains(text, "1 selected") || !strings.Contains(text, "[ ] One") || !strings.Contains(text, "Waiting ▴") || !strings.Contains(text, "[x] Two") || !strings.Contains(text, "Idle ▾") {
		t.Fatalf("unchecking the first row changed disclosure or lost the second mark:\n%s", text)
	}
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if text = paint(); strings.Contains(text, "[x]") || strings.Contains(text, "[ ]") || s.search.Bounds().W != 116 {
		t.Fatalf("did not return to full-width browsing:\n%s", text)
	}
}

func TestSelectionFollowsFilterAndRefresh(t *testing.T) {
	s := NewDocked(theme.DefaultDark(), testProjection())
	h := ui.NewHost(theme.DefaultDark(), s)
	h.Resize(116, 10)
	h.Layout()
	h.Focus(ListID)
	h.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	h.Layout()
	h.Focus(SearchID)
	for _, r := range "two" {
		h.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
		h.Layout()
	}
	if rows := s.MarkedItems(); len(rows) != 1 || rows[0].ID != "agent:two" {
		t.Fatalf("filter left hidden targets: %v", rows)
	}
	s.SetItems(nil)
	h.MarkLayout()
	h.Layout()
	if len(s.MarkedItems()) != 0 || !s.utilityActions.Bounds().Empty() || s.search.Bounds().W != 116 {
		t.Fatal("empty refresh retained stale selection controls")
	}
}
