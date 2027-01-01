package launcher

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/workspace/projectstore"
)

func manyWorkspaces(n int) []projectstore.Info {
	out := make([]projectstore.Info, n)
	for i := range out {
		out[i] = projectstore.Info{ProjectName: fmt.Sprintf("ws-%02d", i), ProjectDir: fmt.Sprintf("/projects/ws-%02d", i)}
	}
	return out
}

func typeText(h *ui.Host, text string) {
	for _, r := range text {
		h.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// The page is about one field: what a person types goes there from every
// control, and Enter starts a session with it.
func TestWhatAPersonTypesStartsASession(t *testing.T) {
	s, h, buf := testScreen(t, 140, 38, manyWorkspaces(3))
	s.SetPlace(Place{Branch: "main", Changes: "3", Lead: "Crafter", Model: "gpt-main"})
	if h.Focused() != NewSessionID {
		t.Fatalf("the prompt does not have the keyboard: %s", h.Focused())
	}
	typeText(h, "Fix ")
	h.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if h.Focused() == NewSessionID {
		t.Fatal("Tab does not leave the prompt")
	}
	typeText(h, "it")
	if h.Focused() != NewSessionID || s.Prompt() != "Fix it" {
		t.Fatalf("typed words went to %s; the prompt is %q", h.Focused(), s.Prompt())
	}
	if text := repaint(h, buf); !strings.Contains(text, "Fix it") || !strings.Contains(text, "Crafter · gpt-main") || !strings.Contains(text, "main") {
		t.Fatalf("the prompt hides its text, agent or branch:\n%s", text)
	}
	msg := activation(t, press(h, tea.KeyEnter))
	if msg.Kind != ItemNewSession || msg.Prompt != "Fix it" {
		t.Fatalf("Enter started %+v", msg)
	}
	s.SetSessionStarting(true)
	if result := press(h, tea.KeyEnter); result.Cmd != nil {
		t.Fatal("Enter asked for the session a second time")
	}
	if text := repaint(h, buf); !strings.Contains(text, "Starting the session") {
		t.Fatal("the page looks idle while the session opens")
	}
}

// Esc empties the prompt, and then it leaves nothing behind it to close.
func TestEscReturnsToAnEmptyPrompt(t *testing.T) {
	s, h, _ := testScreen(t, 140, 38, manyWorkspaces(3))
	h.Focus(WorkspaceListID)
	s.focused = WorkspaceListID
	press(h, tea.KeyEsc)
	if h.Focused() != NewSessionID {
		t.Fatalf("Esc went to %s", h.Focused())
	}
	typeText(h, "words")
	press(h, tea.KeyEsc)
	if s.Prompt() != "" {
		t.Fatalf("Esc kept %q", s.Prompt())
	}
	if result := press(h, tea.KeyEsc); result.Handled {
		t.Fatal("Esc on an empty prompt does not reach the shell")
	}
}

// A suggestion is a start: it goes into the prompt, where the person can change
// it. A chat opens at once, and it takes the place of the suggestions.
func TestSuggestionsAndChats(t *testing.T) {
	s, h, buf := testScreen(t, 140, 38, nil)
	s.SetPlace(Place{Changes: "2"})
	if text := repaint(h, buf); !strings.Contains(text, "Review my changes") {
		t.Fatalf("no suggestion for the changes:\n%s", text)
	}
	r, _ := h.ScreenRect(ChatListID)
	if result := click(h, r.X+6, r.Y); result.Cmd != nil {
		t.Fatal("a suggestion started a session by itself")
	}
	if s.Prompt() != "Review my changes" || h.Focused() != NewSessionID {
		t.Fatalf("prompt %q, focus %s", s.Prompt(), h.Focused())
	}
	s.SetChats([]ui.ListItem{{ID: "session:1", Label: "Yusuf", LabelSuffix: "Wire the handlers", Detail: "5 min ago"}})
	text := repaint(h, buf)
	if strings.Contains(text, "Review my changes") && !strings.Contains(text, "Yusuf") || !strings.Contains(text, "Continue") || !strings.Contains(text, "Wire the handlers") {
		t.Fatalf("the chats do not show:\n%s", text)
	}
	r, _ = h.ScreenRect(ChatListID)
	if msg := activation(t, click(h, r.X+6, r.Y)); msg.Kind != ItemContinue || msg.Chat.ID != "session:1" {
		t.Fatalf("the chat opened %+v", msg)
	}
}

func TestChipsAndCapabilitiesOpenTheirPlace(t *testing.T) {
	s, h, buf := testScreen(t, 140, 38, manyWorkspaces(2))
	s.SetCapabilities(captypes.Snapshot{})
	repaint(h, buf)
	for id, action := range map[ui.ComponentID]string{LeadID: LeadAction, TerminalID: TerminalAction, GitID: GitAction, SkillsID: "skills.manage", MCPID: "mcp.manage"} {
		r, ok := h.ScreenRect(id)
		if !ok || r.Empty() {
			t.Fatalf("%s is not on the page", id)
		}
		result := click(h, r.X+1, r.Y)
		if result.Cmd == nil {
			t.Fatalf("%s does nothing", id)
		}
		if msg, ok := result.Cmd().(CommandMsg); !ok || msg.Action != action || msg.Screen != s {
			t.Fatalf("%s sent %+v", id, msg)
		}
	}
	r, _ := h.ScreenRect(NewWorkspaceID)
	if msg := activation(t, click(h, r.X+1, r.Y)); msg.Kind != ItemOpenFolder {
		t.Fatalf("New workspace sent %+v", msg)
	}
}

func TestCapabilitiesSayWhatNeedsThePerson(t *testing.T) {
	s, h, buf := testScreen(t, 140, 38, nil)
	s.SetCapabilities(captypes.Snapshot{
		Entries: []captypes.Entry{
			{ID: "review", Kind: captypes.KindSkill, State: "available"},
			{ID: "tests", Kind: captypes.KindSkill, State: "available"},
			{ID: "off", Kind: captypes.KindSkill, State: "disabled"},
			{ID: "git", Kind: captypes.KindMCP, State: "not started"},
		},
		Connections: []captypes.ConnectionState{{ID: "git", State: "connected"}},
	})
	if text := repaint(h, buf); !strings.Contains(text, "2 skills") || !strings.Contains(text, "1 MCP server") {
		t.Fatalf("wrong counts:\n%s", text)
	}
	// A server that is wrongly set up needs the person, although its transport
	// has not started.
	s.SetCapabilities(captypes.Snapshot{
		Entries:     []captypes.Entry{{ID: "broken", Kind: captypes.KindMCP, State: "unavailable"}},
		Connections: []captypes.ConnectionState{{ID: "broken", State: "not started"}},
	})
	if text := repaint(h, buf); !strings.Contains(text, "1 MCP server needs you") {
		t.Fatalf("the broken server is hidden:\n%s", text)
	}
}

// Every control is one Tab away from the next one, the arrows go to the nearest
// one, and the way back is the same.
func TestKeyboardReachesEveryControl(t *testing.T) {
	s, h, buf := testScreen(t, 140, 38, manyWorkspaces(9))
	s.SetCapabilities(captypes.Snapshot{})
	repaint(h, buf)
	want := []ui.ComponentID{NewSessionID, LeadID, NewWorkspaceID, TerminalID, GitID, ChatListID, SearchID, WorkspaceListID, SkillsID, MCPID}
	var got []ui.ComponentID
	for range want {
		got = append(got, h.Focused())
		press(h, tea.KeyTab)
	}
	if !slices.Equal(got, want) || h.Focused() != NewSessionID {
		t.Fatalf("Tab visits %v, then %s", got, h.Focused())
	}
	press(h, tea.KeyTab, tea.ModShift)
	if h.Focused() != MCPID {
		t.Fatalf("Shift+Tab went to %s", h.Focused())
	}
	press(h, tea.KeyHome)
	for range 4 {
		press(h, tea.KeyDown)
	}
	if h.Focused() != ChatListID {
		t.Fatalf("Down from the prompt reached %s", h.Focused())
	}
	press(h, tea.KeyRight)
	if h.Focused() != WorkspaceListID {
		t.Fatalf("Right of the chats is %s", h.Focused())
	}
}

func TestSearchFindsAndKeepsItsPlace(t *testing.T) {
	s, h, buf := testScreen(t, 140, 38, manyWorkspaces(40))
	typeText(h, "/ws-1")
	if h.Focused() != SearchID || s.Query() != "ws-1" || len(s.filtered) < 10 || len(s.filtered) == 40 {
		t.Fatalf("focus %s, query %q, %d rows", h.Focused(), s.Query(), len(s.filtered))
	}
	for range 6 {
		press(h, tea.KeyDown)
	}
	path, focus := s.SelectedWorkspacePath(), h.Focused()
	s.BeginLoad(s.cwd)
	if text := repaint(h, buf); !strings.Contains(text, path[len("/projects/"):]) {
		t.Fatal("a refresh blanked the rows")
	}
	data := manyWorkspaces(40)
	data[0], data[1] = data[1], data[0]
	s.FinishLoad(s.cwd, data, nil)
	repaint(h, buf)
	if s.Query() != "ws-1" || s.SelectedWorkspacePath() != path || h.Focused() != focus {
		t.Fatalf("a refresh moved the person: %q %q %s", s.Query(), s.SelectedWorkspacePath(), h.Focused())
	}
	if msg := activation(t, press(h, tea.KeyEnter)); msg.WorkspacePath != path {
		t.Fatalf("Enter opened %+v, not %s", msg, path)
	}
	typeText(h, "zzz")
	if result := press(h, tea.KeyEnter); result.Cmd != nil {
		t.Fatal("Enter opened a hidden workspace")
	}
	press(h, tea.KeyEsc)
	if s.Query() != "" || len(s.filtered) != 40 {
		t.Fatal("Esc did not show every workspace again")
	}
	s.BeginLoad("/projects/other")
	if len(s.infos) != 0 || h.Focused() == "" || s.Prompt() != "" {
		t.Fatal("another folder inherited the page of this one")
	}
}

func TestSearchPrefersTheTypedCase(t *testing.T) {
	entries := manyWorkspaces(2)
	entries[0].ProjectDir, entries[1].ProjectDir = "/work/Agent", "/work/agent"
	entries[0].ProjectName, entries[1].ProjectName = "Agent", "agent"
	if got := rankWorkspaces(entries, "agent", true); !slices.Equal(got, []int{1, 0}) {
		t.Fatalf("order %v", got)
	}
}

func TestLoadingFailureAndEmptyAreDistinct(t *testing.T) {
	s, h, buf := testScreen(t, 140, 38, nil)
	s.BeginLoad(s.cwd)
	if text := repaint(h, buf); !strings.Contains(text, "Loading workspaces") || strings.Contains(text, "No other workspaces") {
		t.Fatalf("a load looks empty:\n%s", text)
	}
	if !s.SetAnimation(2400, 0) {
		t.Fatal("the load does not move")
	}
	if msg := activation(t, press(h, tea.KeyEnter)); msg.Kind != ItemNewSession {
		t.Fatal("a load stops the prompt")
	}
	s.FinishLoad(s.cwd, nil, fmt.Errorf("read the workspaces: %w", fs.ErrPermission))
	if text := repaint(h, buf); !strings.Contains(text, "Couldn’t load workspaces") || !strings.Contains(text, "permission") || strings.Contains(text, "read the workspaces") {
		t.Fatalf("the failure is hidden:\n%s", text)
	}
	r, _ := h.ScreenRect(RetryID)
	if result := click(h, r.X+1, r.Y); result.Cmd == nil || result.Cmd().(CommandMsg).Action != retryAction {
		t.Fatal("Try again does nothing")
	}
	s.FinishLoad(s.cwd, nil, nil)
	if text := repaint(h, buf); !strings.Contains(text, "No other workspaces") || strings.Contains(text, "Try again") {
		t.Fatalf("wrong empty state:\n%s", text)
	}
	s.FinishLoad(s.cwd, nil, fmt.Errorf("list: %w", context.DeadlineExceeded))
	if s.loadError != "Loading took too long. Try again." {
		t.Fatalf("a slow read says %q", s.loadError)
	}
}

// The idle page repaints only when its picture changes.
func TestIdlePageIsStill(t *testing.T) {
	s, _, _ := testScreen(t, 100, 24, nil)
	s.SetAnimation(0, 0)
	if s.SetAnimation(16, 0) || s.SetAnimation(9999, 0) || !s.SetAnimation(10000, 0) || s.SetAnimation(10016, 0) {
		t.Fatal("the page asks for a repaint without a change")
	}
}

func TestPointerDoesNotMoveTheKeyboard(t *testing.T) {
	s, h, buf := testScreen(t, 140, 38, manyWorkspaces(30))
	h.Focus(WorkspaceListID)
	s.focused = WorkspaceListID
	press(h, tea.KeyDown)
	selected := s.SelectedWorkspacePath()
	r := s.list.Bounds()
	h.Handle(tea.MouseMotionMsg{X: r.X + 3, Y: r.Y + 5})
	if s.SelectedWorkspacePath() != selected || h.Focused() != WorkspaceListID {
		t.Fatal("the pointer took the keyboard")
	}
	s.SetListScroll(4)
	repaint(h, buf)
	for y := range r.H {
		entry := s.WorkspaceItemAt(0, y)
		if entry == nil {
			t.Fatalf("row %d is no workspace", y)
		}
		if msg := activation(t, click(h, r.X+8, r.Y+y)); msg.WorkspacePath != entry.Path {
			t.Fatalf("row %d opened %s, not %s", y, msg.WorkspacePath, entry.Path)
		}
	}
	if s.WorkspaceItemAt(0, r.H) != nil || s.WorkspaceItemAt(0, -1) != nil {
		t.Fatal("a point outside the list is a workspace")
	}
}

func TestMarkedWorkspacesDoNotOpen(t *testing.T) {
	entries := manyWorkspaces(3)
	s, h, _ := testScreen(t, 140, 38, entries)
	r := s.list.Bounds()
	for y := range 2 {
		if result := h.Handle(tea.MouseClickMsg{X: r.X + 9, Y: r.Y + y, Button: tea.MouseLeft, Mod: tea.ModCtrl}); result.Cmd != nil {
			t.Fatal("a mark opened a workspace")
		}
		h.Handle(tea.MouseReleaseMsg{X: r.X + 9, Y: r.Y + y, Button: tea.MouseLeft})
	}
	for _, touch := range []bool{false, true, false} {
		h.SetCoarsePointer(touch)
		h.Layout()
		if rows, _ := s.ActionRows(entries[0].ProjectDir); len(rows) != 2 || rows[1].Path != entries[1].ProjectDir {
			t.Fatalf("touch %v: marked %+v", touch, rows)
		}
		if rows, _ := s.ActionRows(entries[2].ProjectDir); len(rows) != 1 {
			t.Fatal("a row without a mark joined the others")
		}
	}
}

// Nothing leaves the page or covers something else, at any size. The prompt is
// the last thing that a small window gives up.
func TestPageFitsEverySize(t *testing.T) {
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight(), theme.DefaultHighContrast()} {
		for _, size := range []ui.Size{{W: 1, H: 1}, {W: 20, H: 3}, {W: 40, H: 12}, {W: 48, H: 26}, {W: 60, H: 20}, {W: 90, H: 28}, {W: 110, H: 40}, {W: 200, H: 50}} {
			t.Run(fmt.Sprintf("%s-%dx%d", theme.PresetName(th), size.W, size.H), func(t *testing.T) {
				s := New(th)
				s.SetData("/projects/日本語-👨‍👩‍👧", append(manyWorkspaces(12), projectstore.Info{ProjectName: "日本語-👨‍👩‍👧-long-worktree", ProjectDir: "/projects/日本語-long-worktree", SessionCount: 3}))
				s.SetCapabilities(captypes.Snapshot{})
				page := ui.Rect{X: 3, Y: 2, W: size.W, H: size.H}
				s.Layout(ui.LayoutContext{Theme: th}, page)
				buf := surface.NewCellBuffer(size.W+6, size.H+4)
				mark := cell.Cell{Char: '!', Width: 1}
				buf.Fill(mark)
				ui.PaintTree(s, buf, 0, 0, ui.PaintContext{Theme: th})
				for y := range buf.Height() {
					for x := range buf.Width() {
						if !page.Contains(x, y) && buf.Get(x, y) != mark {
							t.Fatalf("paint left the page at %d,%d", x, y)
						}
					}
				}
				if size.H >= 3 && s.home.prompt.Bounds().Empty() {
					t.Fatal("no prompt")
				}
				stops := s.stops()
				for i, a := range stops {
					for _, b := range stops[i+1:] {
						if a.id == NewSessionID && b.id == LeadID {
							continue // the agent stands inside the prompt
						}
						if a.rect.X < b.rect.X+b.rect.W && b.rect.X < a.rect.X+a.rect.W && a.rect.Y < b.rect.Y+b.rect.H && b.rect.Y < a.rect.Y+a.rect.H {
							t.Fatalf("%s %+v covers %s %+v", a.id, a.rect, b.id, b.rect)
						}
					}
				}
			})
		}
	}
}

// Icons need the icon font. Without it the page has words, and no emoji besides
// the sparkle of the prompt.
func TestPageWithoutTheIconFont(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		s := New(th)
		s.SetData("/projects/current", manyWorkspaces(2))
		s.SetPlace(Place{Branch: "main"})
		h := ui.NewHost(th, s)
		h.Resize(140, 38)
		buf := surface.NewCellBuffer(140, 38)
		h.Layout()
		h.Paint(buf)
		text := bufferText(buf)
		if strings.Contains(text, "\U000f018d") != nerd || strings.Contains(text, "Enter") == nerd {
			t.Fatalf("icon font %v:\n%s", nerd, text)
		}
	}
}

func BenchmarkLauncherDenseFrame(b *testing.B) {
	s := New(theme.DefaultDark())
	s.SetData("/projects/current", manyWorkspaces(1000))
	h := ui.NewHost(theme.DefaultDark(), s)
	h.Resize(160, 40)
	buf := surface.NewCellBuffer(160, 40)
	h.Paint(buf)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		s.SetAnimation(i*400, 0)
		h.MarkLayout()
		h.Paint(buf)
	}
}

// A narrow prompt names the agent alone. It never cuts the account in the middle.
func TestNarrowPromptNamesTheAgentAlone(t *testing.T) {
	for width, want := range map[int]string{140: "Researcher · Proxy · gpt-main", 44: "Researcher "} {
		s, h, buf := testScreen(t, width, 30, manyWorkspaces(2))
		s.SetPlace(Place{Lead: "Researcher", Model: "Proxy · gpt-main"})
		text := repaint(h, buf)
		if !strings.Contains(text, want) || width < 100 && (strings.Contains(text, "Researcher ·") || strings.Contains(text, "·…")) {
			t.Errorf("%d columns show no %q:\n%s", width, want, text)
		}
	}
}

// Many workspaces do not fill a tall page: the list is as tall as the one of
// the chats, and the rest scrolls.
func TestManyWorkspacesKeepABoundedList(t *testing.T) {
	s, h, buf := testScreen(t, 150, 60, manyWorkspaces(14))
	repaint(h, buf)
	r, _ := h.ScreenRect(WorkspaceListID)
	if r.H != mostRows || s.scrollbar.Bounds().Empty() {
		t.Fatalf("the list is %v, its scrollbar %v", r, s.scrollbar.Bounds())
	}
	h.Handle(tea.MouseWheelMsg{X: r.X + 3, Y: r.Y + 1, Button: tea.MouseWheelDown})
	if s.ListScrollOffset() == 0 {
		t.Fatal("the other workspaces cannot be reached")
	}
}

// Every row of both lists shows itself under the pointer, the first one too,
// and only one row at a time does.
func TestRowsAnswerThePointer(t *testing.T) {
	s, h, buf := testScreen(t, 150, 50, manyWorkspaces(3))
	s.SetChats([]ui.ListItem{{ID: "session:1", Label: "Fix the login", Tooltip: "Fix the login of the shop"}, {ID: "session:2", Label: "Port", Tooltip: "Port the scripts"}})
	repaint(h, buf)
	fill := func(id ui.ComponentID, row int) cell.Color {
		r, _ := h.ScreenRect(id)
		return buf.Get(r.X+r.W-3, r.Y+row).BG
	}
	rest := fill(ChatListID, 1)
	for _, at := range []struct {
		id   ui.ComponentID
		row  int
		want string
	}{{ChatListID, 0, "Fix the login of the shop"}, {ChatListID, 1, "Port the scripts"}, {WorkspaceListID, 0, "/projects/ws-00"}, {WorkspaceListID, 1, "/projects/ws-01"}} {
		r, _ := h.ScreenRect(at.id)
		h.Handle(tea.MouseMotionMsg{X: r.X + 4, Y: r.Y + at.row})
		text, anchor, ok := h.Component(at.id).(ui.TooltipSource).Tooltip()
		if !ok || text != at.want || anchor.Y != at.row {
			t.Errorf("%s row %d: tooltip %q at %v (%v)", at.id, at.row, text, anchor, ok)
		}
		repaint(h, buf)
		marked := 0
		for _, id := range []ui.ComponentID{ChatListID, WorkspaceListID} {
			for row := range 2 {
				if fill(id, row) != rest {
					marked++
				}
			}
		}
		if marked != 1 || fill(at.id, at.row) == rest {
			t.Errorf("%s row %d: %d marked rows", at.id, at.row, marked)
		}
	}
}
