package launcher

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/projectstore"
)

func phoneScreen(t *testing.T, width, height int, workspaces []projectstore.Info) (*Screen, *ui.Host, *surface.CellBuffer) {
	t.Helper()
	s, h, buf := testScreen(t, width, height, workspaces)
	h.SetCoarsePointer(true)
	h.SetPhoneScreen(true)
	repaint(h, buf)
	s.SyncFocus()
	return s, h, buf
}

// A phone puts the cards on its side margins, then the other workspaces with
// a search bar and touch rows, and New workspace on the bottom margin. A
// search takes the whole page.
func TestLauncherPhoneTouchUsesThePhoneGrid(t *testing.T) {
	s, h, _ := phoneScreen(t, 44, 46, manyWorkspaces(30))
	s.SetChats([]ui.ListItem{{ID: "session:1", Label: "Yusuf", LabelSuffix: "Wire the handlers"}})
	rect := func(id ui.ComponentID) ui.Rect {
		r, _ := h.ScreenRect(id)
		return r
	}
	h.MarkLayout()
	h.Layout()
	first, second, header, search, list, more := rect(NewSessionID), rect(ContinueID), rect(s.phonePage.placeTitle.ID()), rect(SearchID), rect(WorkspaceListID), rect(NewWorkspaceID)
	for _, r := range []ui.Rect{first, second, search, more} {
		if r.X != ui.PhoneMargin || r.W != 44-2*ui.PhoneMargin || r.H < ui.PhoneTargetRows {
			t.Fatalf("a control is not a touch target on the phone margins: %+v", r)
		}
	}
	if second.Y != first.Y+first.H+1 || header.Y <= second.Y+second.H || search.Y <= header.Y || list.Y <= search.Y+search.H {
		t.Fatalf("the parts are out of order: %+v %+v header %+v search %+v list %+v", first, second, header, search, list)
	}
	for _, id := range []ui.ComponentID{SkillsID, MCPID, HintsID, WorkspacesHeaderID} {
		if !rect(id).Empty() {
			t.Fatalf("a phone shows %s of the desktop page", id)
		}
	}
	if more.Y+more.H != 45 || list.Y+list.H > more.Y || list.X != ui.PhoneMargin-1 {
		t.Fatalf("New workspace is not on the bottom margin below the rows: list %+v button %+v", list, more)
	}
	click(h, search.X+8, search.Y+1)
	h.MarkLayout()
	h.Layout()
	if search, list = rect(SearchID), rect(WorkspaceListID); search.Y != 1 || list.Y+list.H != 46 || !rect(NewSessionID).Empty() || !rect(NewWorkspaceID).Empty() {
		t.Fatalf("the search does not take the page: search %+v list %+v", search, list)
	}
	press(h, tea.KeyEsc)
	h.MarkLayout()
	h.Layout()
	if rect(NewSessionID).Empty() || s.FilterActive() {
		t.Fatal("Esc did not bring the page back")
	}
	// On its side a phone puts the workspaces beside the cards.
	_, h, _ = phoneScreen(t, 96, 18, manyWorkspaces(30))
	if first, list = rect(NewSessionID), rect(WorkspaceListID); list.X <= first.X+first.W || list.H < 2*(ui.PhoneTargetRows+1) || rect(NewWorkspaceID).X != first.X {
		t.Fatalf("a phone on its side wastes its width: card %+v list %+v", first, list)
	}
}

func TestPhoneCardsOpenTheNextStep(t *testing.T) {
	s, h, buf := phoneScreen(t, 44, 46, nil)
	page := s.phonePage
	if !page.resume.Bounds().Empty() {
		t.Fatal("a card for a chat that is not there")
	}
	s.SetChats([]ui.ListItem{{ID: "session:1", Label: "Yusuf", LabelSuffix: "Wire the handlers", Detail: "2h"}})
	text := repaint(h, buf)
	for _, want := range []string{"New session", "Continue Yusuf", "Wire the handlers", "2h", "New workspace"} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q:\n%s", want, text)
		}
	}
	for _, c := range []struct {
		card ui.Component
		kind ItemKind
	}{{page.newSession, ItemNewSession}, {page.resume, ItemContinue}, {page.openWorkspace, ItemOpenFolder}} {
		if msg := activation(t, click(h, c.card.Bounds().X+2, c.card.Bounds().Y+1)); msg.Kind != c.kind || c.kind == ItemContinue && msg.Chat.ID != "session:1" {
			t.Fatalf("%s opened %+v", c.card.ID(), msg)
		}
	}
}

// The search ranks the typed letters first, then a name, then a folder. It
// never opens a row that it does not show, and a refresh keeps it.
func TestPhoneSearch(t *testing.T) {
	entries := manyWorkspaces(12)
	entries[0].ProjectName, entries[1].ProjectName = "Agent", "agent"
	entries[2].ProjectDir = "/work/agent/tool"
	s, h, buf := phoneScreen(t, 44, 46, entries)
	page := s.phonePage
	press(h, '/')
	h.Handle(tea.PasteMsg{Content: "agent"})
	if h.Focused() != SearchID || len(page.filtered) != 3 || page.filtered[0] != 1 || page.filtered[1] != 0 || page.filtered[2] != 2 {
		t.Fatalf("search order %v at %q", page.filtered, h.Focused())
	}
	press(h, tea.KeyDown)
	path := s.SelectedWorkspacePath()
	s.BeginLoad(s.cwd)
	s.FinishLoad(s.cwd, entries, nil)
	repaint(h, buf)
	if s.Query() != "agent" || path == "" || s.SelectedWorkspacePath() != path || h.Focused() != SearchID {
		t.Fatalf("a refresh disturbed the search: %q, %q became %q", s.Query(), path, s.SelectedWorkspacePath())
	}
	h.Handle(tea.PasteMsg{Content: "-none"})
	if result := press(h, tea.KeyEnter); result.Cmd != nil {
		t.Fatal("Enter opened a workspace that the search hides")
	}
	for range len("agent-none") + 1 {
		press(h, tea.KeyBackspace)
	}
	if s.FilterActive() || len(page.filtered) != 12 {
		t.Fatalf("an empty search stays: %v, %d rows", s.FilterActive(), len(page.filtered))
	}
}

// The desktop ranks exact case across all fields. Touch prioritizes names.
// Changing the layout must keep Enter on the same path, not the same index.
func TestLauncherSearchAcrossPointerChanges(t *testing.T) {
	entries := []projectstore.Info{
		{ID: "a", ProjectName: "Agent", ProjectDir: "/work/Agent"},
		{ID: "b", ProjectName: "tool", ProjectDir: "/work/agent/tool"},
		{ID: "c", ProjectName: "agent", ProjectDir: "/other/agent"},
	}
	s, h, buf := testScreen(t, 96, 32, entries)
	press(h, '/')
	h.Handle(tea.PasteMsg{Content: "agent"})
	check := func(first, selected string) {
		t.Helper()
		repaint(h, buf)
		s.SyncFocus()
		if s.Query() != "agent" || h.Focused() != SearchID || s.SelectedWorkspacePath() != selected {
			t.Fatalf("touch=%v: query %q, focus %q, selected %q, want %q", s.phone, s.Query(), h.Focused(), s.SelectedWorkspacePath(), selected)
		}
		if row := s.WorkspaceItemAt(1, 0); row == nil || row.Path != first {
			t.Fatalf("touch=%v: first row %+v, want %q", s.phone, row, first)
		}
		if msg := activation(t, press(h, tea.KeyEnter)); msg.Kind != ItemWorkspace || msg.WorkspacePath != selected {
			t.Fatalf("touch=%v: Enter opened %+v, want %q", s.phone, msg, selected)
		}
	}
	check("/work/agent/tool", "/work/agent/tool")
	h.SetCoarsePointer(true)
	h.SetPhoneScreen(true)
	check("/other/agent", "/work/agent/tool")
	press(h, tea.KeyUp)
	h.SetCoarsePointer(false)
	h.SetPhoneScreen(false)
	check("/work/agent/tool", "/work/Agent")
	press(h, tea.KeyUp)
	s.RemoveWorkspace("b")
	check("/other/agent", "/other/agent")
}

// A finger scrolls the list, and the next frames leave it there.
func TestPhoneListKeepsItsScroll(t *testing.T) {
	s, h, buf := phoneScreen(t, 44, 46, manyWorkspaces(30))
	r := s.phonePage.list.Bounds()
	for range 8 {
		h.Handle(tea.MouseWheelMsg{X: r.X + 2, Y: r.Y + 1, Button: tea.MouseWheelDown})
	}
	offset := s.ListScrollOffset()
	repaint(h, buf)
	if offset == 0 || s.ListScrollOffset() != offset {
		t.Fatalf("the list went from %d to %d", offset, s.ListScrollOffset())
	}
	for y := range r.H {
		entry := s.WorkspaceItemAt(2, y)
		if entry == nil {
			continue
		}
		if msg := activation(t, click(h, r.X+4, r.Y+y)); msg.WorkspacePath != entry.Path {
			t.Fatalf("row %d shows %q and opens %q", y, entry.Path, msg.WorkspacePath)
		}
	}
	if s.WorkspaceItemAt(r.W, 0) != nil || s.WorkspaceItemAt(0, -1) != nil || s.WorkspaceItemAt(0, r.H) != nil {
		t.Fatal("a point outside the list has a workspace")
	}
}

// A row has the name and the time first, and the folder below them.
func TestPhoneRowsSayWhereAndWhen(t *testing.T) {
	_, _, buf := phoneScreen(t, 60, 40, []projectstore.Info{{ProjectName: "api", ProjectDir: "/work/api", LastAccessed: time.Now().Add(-90 * time.Minute).UnixNano(), SessionCount: 3}})
	text := bufferText(buf)
	for _, want := range []string{"Other workspaces", "api", "1 h ago", "3 sessions · /work"} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q:\n%s", want, text)
		}
	}
}

// A quiet workspace says its sessions, and a busy one what runs there, in
// words: a finger has no tooltip to explain an icon.
func TestPhoneRowsSayWhatRuns(t *testing.T) {
	s, h, buf := phoneScreen(t, 60, 40, []projectstore.Info{{ID: "peer", ProjectName: "Peer", ProjectDir: "/projects/peer", SessionCount: 4}})
	if text := repaint(h, buf); !strings.Contains(text, "4 sessions") {
		t.Fatalf("a quiet workspace does not say its sessions:\n%s", text)
	}
	running := map[string]projectstore.Activity{"peer": {
		Agents:    projectstore.ActivityCount{Observed: true, Value: 2},
		Terminals: projectstore.ActivityCount{Observed: true, Value: 1},
	}}
	if !s.SetWorkspaceActivity(running) || s.SetWorkspaceActivity(running) {
		t.Fatal("activity did not change the page exactly once")
	}
	if text := repaint(h, buf); !strings.Contains(text, "2 agents · 1 terminal") || strings.Contains(text, "4 sessions") {
		t.Fatalf("a busy workspace does not say what runs:\n%s", text)
	}
}

func repaint(h *ui.Host, buf *surface.CellBuffer) string {
	h.MarkLayout()
	buf.Clear()
	h.Paint(buf)
	return bufferText(buf)
}

func press(h *ui.Host, code rune, mod ...tea.KeyMod) ui.EventResult {
	key := tea.KeyPressMsg{Code: code}
	if code >= ' ' && code < tea.KeyExtended {
		key.Text = string(code)
	}
	for _, m := range mod {
		key.Mod |= m
	}
	return h.Handle(key)
}

func activation(t *testing.T, result ui.EventResult) ActivateMsg {
	t.Helper()
	if result.Cmd == nil {
		t.Fatal("nothing opened")
	}
	msg, ok := result.Cmd().(ActivateMsg)
	if !ok {
		t.Fatalf("got %#v, not an activation", result.Cmd())
	}
	return msg
}

func click(h *ui.Host, x, y int) ui.EventResult {
	result := h.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if up := h.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}); result.Cmd == nil {
		return up
	}
	return result
}

func TestLastOpenedSaysItAsPeopleDo(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	for _, c := range []struct {
		ago  time.Duration
		want string
	}{{20 * time.Second, "just now"}, {7 * time.Minute, "7 min ago"}, {5 * time.Hour, "5 h ago"}, {30 * time.Hour, "yesterday"},
		{80 * time.Hour, "3 days ago"}, {20 * 24 * time.Hour, "3 Dec"}, {400 * 24 * time.Hour, "Nov 2025"}} {
		if got := lastOpened(now, now.Add(-c.ago).UnixNano()); got != c.want {
			t.Errorf("%v ago reads %q, want %q", c.ago, got, c.want)
		}
	}
	if got := lastOpened(now, 0); got != "" {
		t.Errorf("an unknown time reads %q", got)
	}
}
