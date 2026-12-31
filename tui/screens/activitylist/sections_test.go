package activitylist

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	accordionW = 34
	accordionH = 16
)

func currentRows(n int) []ui.ListItem {
	items := []ui.ListItem{{ID: "agent.new", Label: "New Agent", Icon: "+", Command: true}}
	for i := range n {
		items = append(items, ui.ListItem{ID: fmt.Sprintf("agent:a%d", i), Label: fmt.Sprintf("Agent%d", i), Icon: "◆"})
	}
	return items
}

func previousRows(n int) []ui.ListItem {
	items := make([]ui.ListItem, 0, n)
	for i := range n {
		items = append(items, ui.ListItem{ID: fmt.Sprintf("session:s%02d", i), Label: fmt.Sprintf("Old%02d", i), Icon: "○", Detail: "3d",
			Subtitle: fmt.Sprintf("fix the flaky build number %02d and keep the tests quiet", i), Prose: true, SearchText: fmt.Sprintf("prompt%02d", i)})
	}
	return items
}

func agentSections(current, previous []ui.ListItem, currentOpen, previousOpen bool) []Section {
	return []Section{
		{ID: "commands", Items: current[:1]},
		{ID: "current", Title: "Current agents", Items: current[1:], Expanded: currentOpen},
		{ID: "previous", Title: "Previous agents", Items: previous, Expanded: previousOpen, Empty: "No previous agents"},
	}
}

func newAccordion(t *testing.T, sections []Section) (*Screen, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	s := New(th)
	s.SetSections(sections)
	host := ui.NewHost(th, s)
	host.Resize(accordionW, accordionH)
	host.Layout()
	return s, host
}

func paintedRows(buf *surface.CellBuffer) []string {
	rows := make([]string, buf.Height())
	for y := range rows {
		rows[y] = rowText(buf, y)
	}
	return rows
}

func findRow(t *testing.T, rows []string, text string) int {
	t.Helper()
	for y, row := range rows {
		if strings.Contains(row, text) {
			return y
		}
	}
	t.Fatalf("no painted row contains %q:\n%s", text, strings.Join(rows, "\n"))
	return -1
}

func TestEmptyCurrentAgentsCannotReserveRowsOrHideTheFirstAgent(t *testing.T) {
	s, host := newAccordion(t, agentSections(currentRows(0), previousRows(5), true, true))
	host.Resize(30, 9)
	checkClosed := func() int {
		t.Helper()
		rows := paintedRows(paintFrame(host, 30, 9))
		y := findRow(t, rows, "Current agents")
		if !strings.Contains(rows[y], "▾") || findRow(t, rows, "Previous agents") != y+1 || findRow(t, rows, "Old00") != y+2 {
			t.Fatalf("empty section took space from saved agents:\n%s", strings.Join(rows, "\n"))
		}
		return y
	}
	y := checkClosed()
	result := host.Handle(tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 5, Y: y, Button: tea.MouseLeft})
	if result.Action != nil {
		t.Fatalf("empty header changed the user's disclosure choice: %+v", result.Action)
	}
	host.Focus(FilterID)
	host.Handle(tea.KeyPressMsg{Code: 'o', Text: "o"})
	checkClosed()
	host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
	s.SetSections(agentSections(currentRows(1), previousRows(5), true, true))
	rows := paintedRows(paintFrame(host, 30, 9))
	if findRow(t, rows, "Agent0") != findRow(t, rows, "Current agents")+1 {
		t.Fatalf("first agent hidden:\n%s", strings.Join(rows, "\n"))
	}
	s.SetSections(agentSections(currentRows(0), previousRows(5), true, true))
	checkClosed()
}

func TestNewAgentAboveCollapsedSections(t *testing.T) {
	for _, touch := range []bool{false, true} {
		s, host := newAccordion(t, agentSections(currentRows(2), previousRows(5), false, false))
		host.SetViewportWidth(accordionW)
		host.SetCoarsePointer(touch)
		host.Focus(FilterID)
		buf := paintFrame(host, accordionW, accordionH)
		rows := paintedRows(buf)
		if touch {
			// A phone floats New Agent at the bottom right, over the list,
			// where the thumb reaches it; the sections start at the top.
			top := s.listTopRow(s.Bounds())
			fab := findRow(t, rows, "New Agent")
			current, previous := findRow(t, rows, "Current agents"), findRow(t, rows, "Previous agents")
			if fab < accordionH-1-ui.PhoneTargetRows || current < top || current > top+2 || previous <= current || previous >= fab {
				t.Fatalf("touch: floating command and headers:\n%s", strings.Join(rows, "\n"))
			}
			res := host.Handle(tea.MouseClickMsg{X: accordionW - ui.PhoneMargin - 3, Y: fab, Button: tea.MouseLeft})
			if res.Action == nil || res.Action.ID != ActionActivate || res.Action.Payload.(ui.ListItem).ID != "agent.new" {
				t.Fatalf("touch: press on New Agent: %+v", res.Action)
			}
			continue
		}
		commandHeight := 1
		if strings.TrimSpace(strings.TrimSuffix(rows[listTop], "│")) != "+ New Agent" ||
			findRow(t, rows, "Current agents") != listTop+commandHeight ||
			findRow(t, rows, "Previous agents") != listTop+commandHeight+1 {
			t.Fatalf("command and headers:\n%s", strings.Join(rows, "\n"))
		}
		if buf.Get(3, listTop).FG != s.tokens.Color(ui.ColorFg) || buf.Get(3, listTop).BG != s.tokens.Color(ui.ColorSubPaneBg) {
			t.Fatal("New Agent must use ordinary sidebar command colors")
		}
		res := host.Handle(tea.MouseClickMsg{X: 4, Y: listTop + commandHeight - 1, Button: tea.MouseLeft})
		if res.Action == nil || res.Action.ID != ActionActivate || res.Action.Payload.(ui.ListItem).ID != "agent.new" {
			t.Fatalf("click while collapsed: %+v", res.Action)
		}
	}
}

func TestCollapsedSectionHeaderSitsAtThePanelBottom(t *testing.T) {
	_, host := newAccordion(t, agentSections(currentRows(2), previousRows(30), true, false))
	rows := paintedRows(paintFrame(host, accordionW, accordionH))
	if y := findRow(t, rows, "Current agents"); y != listTop+1 || !strings.Contains(rows[y], "▴") || !strings.Contains(rows[y], "─ 2") {
		t.Fatalf("current header row %d = %q, want an open header with the agent count at the top", y, rows[y])
	}
	if y := findRow(t, rows, "Previous agents"); y != accordionH-1 || !strings.Contains(rows[y], "▾") || !strings.Contains(rows[y], "─ 30") {
		t.Fatalf("collapsed previous header row %d = %q, want the bottom row with its count", y, rows[y])
	}
	if strings.Contains(strings.Join(rows, "\n"), "Old00") {
		t.Fatal("a collapsed section painted its rows")
	}
}

func TestOpenSectionsShareTheHeightAndScrollAlone(t *testing.T) {
	s, host := newAccordion(t, agentSections(currentRows(2), previousRows(30), true, true))
	rows := paintedRows(paintFrame(host, accordionW, accordionH))
	agent := findRow(t, rows, "Agent1")
	previous := findRow(t, rows, "Previous agents")
	if previous != agent+1 {
		t.Fatalf("previous header at %d, want right below the last current agent at %d:\n%s", previous, agent, strings.Join(rows, "\n"))
	}
	first := findRow(t, rows, "Old00")
	if first != previous+1 || !strings.Contains(rows[first+1], "fix the flaky build") {
		t.Fatalf("previous rows do not start below their header with the prompt under the name:\n%s", strings.Join(rows, "\n"))
	}
	// The prompt reads from its start under the label and loses its end.
	if !strings.HasPrefix(strings.TrimSpace(rows[first+1]), "fix the flaky") || !strings.Contains(rows[first+1], "…") || strings.Contains(rows[first+1], "quiet") {
		t.Fatalf("prose subtitle = %q, want the start of the sentence, clipped at its end", rows[first+1])
	}
	labelX := utf8.RuneCountInString(rows[first][:strings.Index(rows[first], "Old00")])
	if subtitleX := utf8.RuneCountInString(rows[first+1][:strings.Index(rows[first+1], "fix")]); subtitleX != labelX {
		t.Fatalf("subtitle starts at %d, want under the label at %d", subtitleX, labelX)
	}
	wheelY := first + 2
	host.Handle(tea.MouseWheelMsg{X: 4, Y: wheelY, Button: tea.MouseWheelDown})
	if s.list.sections[2].list.Scroll().Offset() == 0 || s.list.sections[1].list.Scroll().Offset() != 0 {
		t.Fatal("the wheel over previous agents must scroll only that section")
	}
	rows = paintedRows(paintFrame(host, accordionW, accordionH))
	if findRow(t, rows, "Previous agents") != previous || findRow(t, rows, "Agent1") != agent {
		t.Fatal("scrolling one section moved the other section or its header")
	}
}

func TestAgentSelectionStartsAboveTheRowChecks(t *testing.T) {
	for _, width := range []int{38, 28} {
		s, host := newAccordion(t, agentSections(currentRows(2), previousRows(19), true, true))
		s.EnableRowActions(true)
		host.Resize(width, accordionH)
		draw := func() []string { return paintedRows(paintFrame(host, width, accordionH)) }
		click := func(x, y int, mod tea.KeyMod) ui.EventResult {
			result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: mod})
			host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: mod})
			return result
		}
		idle := draw()
		current, previous := findRow(t, idle, "Current agents"), findRow(t, idle, "Previous agents")
		if !strings.HasPrefix(idle[current], " Current agents ") || !strings.HasPrefix(idle[previous], " Previous agents ") ||
			!strings.Contains(idle[current], " 2 ▴") || !strings.Contains(idle[previous], " 19 ▴") ||
			strings.Contains(strings.Join(idle, "\n"), "selected") {
			t.Fatalf("idle headings at %d:\n%s", width, strings.Join(idle, "\n"))
		}
		click(6, previous+1, tea.ModCtrl)
		rows := draw()
		if rows[current] != idle[current] || !strings.Contains(rows[previous], "Previous agents") || !strings.HasPrefix(rows[previous], " [-] 1") || !strings.HasPrefix(rows[previous+1], " [x]") {
			t.Fatalf("selection does not line up with the checks:\n%s", strings.Join(rows, "\n"))
		}
		if action := click(strings.Index(rows[previous], "Previous agents"), previous, 0).Action; action == nil || action.ID != ActionToggleSection || action.Payload != "previous" {
			t.Fatal("clicking the title must still fold the section")
		}
		for _, step := range []struct {
			mark string
			want int
		}{{"[-]", 19}, {"[+]", 0}} {
			line := draw()[previous]
			if !strings.HasPrefix(line, " "+step.mark) {
				t.Fatalf("missing %s in %q", step.mark, line)
			}
			click(2, previous, 0)
			if n := len(s.MarkedItems()); n != step.want {
				t.Fatalf("selected %d, want %d", n, step.want)
			}
		}
		if got := draw()[previous]; got != idle[previous] {
			t.Fatalf("cleared header %q, want %q", got, idle[previous])
		}
	}
}

func TestHeaderClickAsksTheOwnerAndNeverActivatesARow(t *testing.T) {
	_, host := newAccordion(t, agentSections(currentRows(2), previousRows(5), true, false))
	rows := paintedRows(paintFrame(host, accordionW, accordionH))
	y := findRow(t, rows, "Previous agents")
	result := host.Handle(tea.MouseClickMsg{X: 6, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 6, Y: y, Button: tea.MouseLeft})
	if result.Action == nil || result.Action.ID != ActionToggleSection || result.Action.Payload != "previous" {
		t.Fatalf("header click = %+v, want a toggle of previous", result.Action)
	}
}

func TestKeyboardWalksHeadersAndRowsAcrossSections(t *testing.T) {
	s, host := newAccordion(t, agentSections(currentRows(1), previousRows(3), true, true))
	paintFrame(host, accordionW, accordionH)
	host.Focus(ListID)
	key := func(code rune) ui.EventResult { return host.Handle(tea.KeyPressMsg{Code: code}) }
	selected := func() string {
		item, ok := s.SelectedItem()
		if !ok {
			return "header:" + s.list.active().id
		}
		return item.ID
	}
	steps := []struct {
		key  rune
		want string
	}{
		{tea.KeyDown, "header:current"},
		{tea.KeyDown, "agent:a0"},
		{tea.KeyDown, "header:previous"},
		{tea.KeyDown, "session:s00"},
		{tea.KeyEnd, "session:s02"},
		{tea.KeyHome, "agent.new"},
		{tea.KeyUp, "agent.new"},
		{tea.KeyDown, "header:current"},
		{tea.KeyUp, "agent.new"},
		{tea.KeyDown, "header:current"},
	}
	for index, step := range steps {
		key(step.key)
		if got := selected(); got != step.want {
			t.Fatalf("step %d: cursor on %q, want %q", index, got, step.want)
		}
	}
	key(tea.KeyDown)
	key(tea.KeyDown)
	if got := selected(); got != "header:previous" {
		t.Fatalf("cursor on %q, want the previous header", got)
	}
	if result := key(tea.KeyEnter); result.Action == nil || result.Action.ID != ActionToggleSection || result.Action.Payload != "previous" {
		t.Fatalf("Enter on a header = %+v, want a toggle", result.Action)
	}
	if result := key(tea.KeyLeft); result.Action == nil || result.Action.Payload != "previous" {
		t.Fatalf("Left on an open header = %+v, want a toggle", result.Action)
	}
	key(tea.KeyUp)
	if got := selected(); got != "agent:a0" {
		t.Fatalf("Up from the previous header reached %q, want the last current agent", got)
	}
	if result := key(tea.KeyEnter); result.Action == nil || result.Action.ID != ActionActivate {
		t.Fatalf("Enter on a row = %+v, want activation", result.Action)
	}
	rows := paintedRows(paintFrame(host, accordionW, accordionH))
	if y := findRow(t, rows, "Agent0"); host.Focused() != ListID || y < 0 {
		t.Fatal("focus left the list")
	}
}

func TestCollapsedHeaderKeysExpandWithoutEnteringHiddenRows(t *testing.T) {
	s, host := newAccordion(t, agentSections(currentRows(1), previousRows(3), true, false))
	paintFrame(host, accordionW, accordionH)
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	if !s.list.onHeader || s.list.active().id != "previous" {
		t.Fatal("End must stop on a collapsed section's header")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if !s.list.onHeader || s.list.active().id != "previous" {
		t.Fatal("Down must not enter the rows of a collapsed section")
	}
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyRight}); result.Action == nil || result.Action.Payload != "previous" {
		t.Fatalf("Right on a collapsed header = %+v, want a toggle", result.Action)
	}
	// The owner opens it; Right then enters the first row.
	s.SetSections(agentSections(currentRows(1), previousRows(3), true, true))
	paintFrame(host, accordionW, accordionH)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	if item, ok := s.SelectedItem(); !ok || item.ID != "session:s00" {
		t.Fatalf("Right on an open header selected %+v, want the first previous agent", item)
	}
}

func TestSearchFindsAgentsInCollapsedSections(t *testing.T) {
	s, host := newAccordion(t, agentSections(currentRows(2), previousRows(12), true, false))
	paintFrame(host, accordionW, accordionH)
	host.Focus(FilterID)
	for _, r := range "prompt07" {
		host.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	rows := paintedRows(paintFrame(host, accordionW, accordionH))
	header := findRow(t, rows, "Previous agents")
	if !strings.Contains(rows[header], "▴") || !strings.Contains(rows[header], "─ 1") {
		t.Fatalf("search must open previous agents with its match count: %q", rows[header])
	}
	findRow(t, rows, "Old07")
	if y := findRow(t, rows, "Current agents"); y != listTop || !strings.Contains(rows[y+1], "No matches") {
		t.Fatalf("a section without matches must say so: %q", rows[y+1])
	}
	if item, ok := s.SelectedItem(); !ok || item.ID != "session:s07" {
		t.Fatalf("search cursor = %+v, want the only match so Enter opens it", item)
	}
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Action == nil || result.Action.ID != ActionActivate {
		t.Fatalf("Enter in search = %+v, want the match activated", result.Action)
	}
	// Collapsing during a search stays with the search and never reaches the owner.
	result := host.Handle(tea.MouseClickMsg{X: 6, Y: header, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 6, Y: header, Button: tea.MouseLeft})
	if result.Action != nil {
		t.Fatalf("header click during search reported %+v", result.Action)
	}
	rows = paintedRows(paintFrame(host, accordionW, accordionH))
	if strings.Contains(strings.Join(rows, "\n"), "Old07") {
		t.Fatal("header click during search did not collapse the section")
	}
	host.Focus(FilterID)
	for range "prompt07" {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	rows = paintedRows(paintFrame(host, accordionW, accordionH))
	if y := findRow(t, rows, "Previous agents"); y != accordionH-1 || !strings.Contains(rows[y], "▾") {
		t.Fatalf("clearing the search must restore the owner's collapsed section at the bottom: %d %q", y, rows[y])
	}
}

// A prompt matches by its words, in any order; its scattered letters do not
// match. Names still match letter by letter.
func TestSearchMatchesPromptsByWordsAndNamesByLetters(t *testing.T) {
	_, host := newAccordion(t, agentSections(currentRows(2), previousRows(3), true, true))
	search := func(query string) string {
		host.Focus(FilterID)
		for range 32 {
			host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
		}
		for _, r := range query {
			host.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
		return strings.Join(paintedRows(paintFrame(host, accordionW, accordionH)), "\n")
	}
	if rows := search("quiet flaky 01"); !strings.Contains(rows, "Old01") || strings.Contains(rows, "Old00") || strings.Contains(rows, "Old02") {
		t.Fatalf("every word of a search must appear in the prompt:\n%s", rows)
	}
	if rows := search("fbnk"); strings.Contains(rows, "Old0") {
		t.Fatalf("scattered letters matched a prompt:\n%s", rows)
	}
	if rows := search("agt1"); !strings.Contains(rows, "Agent1") || strings.Contains(rows, "Agent0") {
		t.Fatalf("a name must still match letter by letter:\n%s", rows)
	}
}

func TestEmptySectionSaysWhy(t *testing.T) {
	_, host := newAccordion(t, agentSections(currentRows(1), nil, true, true))
	rows := paintedRows(paintFrame(host, accordionW, accordionH))
	y := findRow(t, rows, "Previous agents")
	if !strings.Contains(rows[y+1], "No previous agents") || strings.Contains(rows[y], " 0") {
		t.Fatalf("empty section rows = %q / %q, want its text and no zero count", rows[y], rows[y+1])
	}
}

func TestRowsActivateAndResolveInTheirOwnSection(t *testing.T) {
	s, host := newAccordion(t, agentSections(currentRows(1), previousRows(4), true, true))
	rows := paintedRows(paintFrame(host, accordionW, accordionH))
	y := findRow(t, rows, "Old01")
	click := func(y int) ui.EventResult {
		result := host.Handle(tea.MouseClickMsg{X: 6, Y: y, Button: tea.MouseLeft})
		host.Handle(tea.MouseReleaseMsg{X: 6, Y: y, Button: tea.MouseLeft})
		return result
	}
	if first := click(y + 1); first.Action != nil {
		t.Fatalf("a single click on the prompt line activated %+v", first.Action)
	}
	second := click(y)
	item, ok := second.Action.Payload.(ui.ListItem)
	if second.Action == nil || second.Action.ID != ActionActivate || !ok || item.ID != "session:s01" {
		t.Fatalf("double click = %+v, want the previous agent's row", second.Action)
	}
	if item, ok := s.ItemAtLocalY(y + 1); !ok || item.ID != "session:s01" {
		t.Fatalf("ItemAtLocalY(prompt line) = %+v", item)
	}
	header := findRow(t, rows, "Previous agents")
	if _, ok := s.ItemAtLocalY(header); ok {
		t.Fatal("a section header is not an item")
	}
	if id, ok := s.SectionAtLocalY(header); !ok || id != "previous" {
		t.Fatalf("SectionAtLocalY(header) = %q %v", id, ok)
	}
}

func TestRepublishingSectionsKeepsCursorAndSwitchingViewsKeepsNoHeaders(t *testing.T) {
	previous := previousRows(20)
	s, host := newAccordion(t, agentSections(currentRows(2), previous, true, true))
	paintFrame(host, accordionW, accordionH)
	if !s.RevealSection("previous") {
		t.Fatal("RevealSection failed")
	}
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	for range 3 {
		s.SetSections(agentSections(currentRows(2), previous, true, true))
		paintFrame(host, accordionW, accordionH)
	}
	if item, ok := s.SelectedItem(); !ok || item.ID != "session:s01" {
		t.Fatalf("per-frame republication moved the cursor to %+v", item)
	}
	state := s.ViewState()
	s.SetItems(gitItems(3))
	rows := paintedRows(paintFrame(host, accordionW, accordionH))
	if text := strings.Join(rows, "\n"); strings.Contains(text, "Current agents") || strings.Contains(text, "Previous agents") || !strings.Contains(rows[listTop], "file00.go") {
		t.Fatalf("a plain view must not keep accordion headers:\n%s", text)
	}
	s.SetSections(agentSections(currentRows(2), previous, true, true))
	s.RestoreViewState(state)
	if item, ok := s.SelectedItem(); !ok || item.ID != "session:s01" {
		t.Fatalf("restored selection = %+v, want the previous agent", item)
	}
}

func TestPointerCollapseDoesNotLeaveAHighlightedHeading(t *testing.T) {
	s, host := newAccordion(t, agentSections(currentRows(1), previousRows(1), false, true))
	y := listTop + 2
	host.Handle(tea.MouseMotionMsg{X: 5, Y: y})
	res := host.Handle(tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 5, Y: y, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.Payload != "previous" {
		t.Fatal("wrong header")
	}
	s.SetSections(agentSections(currentRows(1), previousRows(1), false, false))
	host.Handle(tea.MouseMotionMsg{X: 1, Y: 0})
	buf := paintFrame(host, accordionW, accordionH)
	if mark := strings.IndexRune(rowText(buf, y), '▾'); buf.Get(1, y).FG != s.tokens.Color(ui.ColorFg) || mark < 0 || buf.Get(utf8.RuneCountInString(rowText(buf, y)[:mark]), y).FG != s.tokens.Color(ui.ColorMuted) {
		t.Fatal("collapsed heading kept the pointer accent")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
	if paintFrame(host, accordionW, accordionH).Get(3, y-1).FG != s.tokens.Color(ui.ColorAccent) {
		t.Fatal("keyboard cursor is not visible")
	}
}
