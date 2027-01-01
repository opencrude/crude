package viewmodel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/internal/termstream"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/transcript"
)

// workMessages are turns of an agent as they are in long chats: questions,
// rounds of tools that share one line, and answers of several rows.
func workMessages(first, count int) []conversation.Message {
	out := make([]conversation.Message, count)
	for i := range out {
		n := first + i
		msg := conversation.Message{InternalID: fmt.Sprintf("m%05d", n), Time: time.Unix(int64(n), 0)}
		switch k := n % 16; k {
		case 0:
			msg.Role, msg.Content = conversation.RoleUser, fmt.Sprintf("Question %d", n)
		case 7, 15:
			msg.Role, msg.Content = conversation.RoleAssistant, fmt.Sprintf("Answer %d.\n\n- %s\n- the end of %d", n, strings.Repeat("some words ", n%23), n)
		default:
			msg.Role, msg.ToolName, msg.ToolID, msg.ToolStatus = conversation.RoleTool, "read_file", fmt.Sprint("t", n), conversation.ToolStatusSuccess
			msg.Content = "text"
		}
		out[i] = msg
	}
	return out
}

// Earlier messages come in above the text that a person reads. That text stays
// where it is on every frame, no row of it goes blank, and a finger that is
// still on its way up goes on from there, however late its reports arrive.
func TestEarlierMessagesMoveNothingUnderAFinger(t *testing.T) {
	// The view is at the first message when the page before it arrives. That
	// page ends inside a round of tools, at an answer, or at a question.
	for _, prepared := range []bool{false, true} {
		for _, first := range []int{640, 645, 647, 648} {
			for _, down := range []int{0, 1, 4, 30} {
				t.Run(fmt.Sprintf("prepared %v from %d at %d", prepared, first, down), func(t *testing.T) {
					testEarlierMessages(t, first, down, prepared)
				})
			}
		}
	}
}

func testEarlierMessages(t *testing.T, first, down int, prepared bool) {
	app, screen := findChatApp(t)
	app.registerOverlayHandlers()
	node := app.ws.AgentMgr().Node(app.AgentView.ActiveID())
	source := node.State.Messages
	recent := transcript.Delta{Revision: source.Version() + 1, Reset: true, Upserts: workMessages(first, 160)}
	for _, msg := range recent.Upserts {
		recent.Order = append(recent.Order, msg.InternalID)
	}
	if err := source.InstallDelta(recent); err != nil {
		t.Fatal(err)
	}
	app.syncAgentMessages(node.ID, false)
	app.chat.view = setting.ChatViewCompact
	finger := onPhone(t, app)
	list := app.activeMessageList()
	list.MaterializeBudget, list.MaterializeClock = 0, nil
	page := newSlidingPage(t, app)
	page.frames(40)
	finger.gesture(termstream.Gesture{Name: termstream.GestureScroll, X: page.now.X + 3, Y: page.now.Y + 3, Row: float64(down), Serial: 1, Origin: page.now.Origin})
	page.frames(20)
	if page.now.Offset != down {
		t.Fatalf("the view is at row %d", page.now.Offset)
	}
	// The page shows this text. It keeps its place by what the shell says of
	// the rows that moved.
	shown := page.now.Offset
	text := map[int]string{}
	for y := range page.now.H {
		text[y] = page.rows[shown+y]
	}
	late := termstream.Gesture{Name: termstream.GestureScroll, X: page.now.X + 3, Y: page.now.Y + 3, Row: float64(shown), Serial: 2, Origin: page.now.Origin}
	take := app.viewer.hosted.Ahead
	app.viewer.hosted.Ahead = func(state termstream.Ahead) {
		if state.Reset {
			t.Fatal("the page lost all of its rows")
		}
		take(state)
		shown += state.Moved
	}
	check := func(when string) {
		t.Helper()
		// The first item can join what came before it. The rest stays.
		same := 0
		for y, was := range text {
			if got := page.rows[shown+y]; got == was {
				same++
			} else if y > 3 {
				t.Fatalf("%s: row %d of the view was %q and is %q", when, y, was, got)
			}
		}
		if same == 0 {
			t.Fatalf("%s: nothing is where it was", when)
		}
		if page.now.Offset != shown {
			t.Fatalf("%s: the shell shows row %d and the page row %d", when, page.now.Offset, shown)
		}
		page.matches(when)
	}

	before := sessiondb.TranscriptCursor{Sequence: 300, RowID: 300}
	owner := &workspace.Session{AgentID: node.ID, HistoryBefore: &before}
	app.ws = &archiveChatPort{Workspace: app.ws, owner: owner, pages: map[sessiondb.TranscriptCursor]coreprotocol.ChatHistoryPage{
		before: {Messages: workMessages(first-128, 128)},
	}}
	load := app.readEarlierChat(screen, prepared)
	if load == nil {
		t.Fatal("no earlier messages were asked for")
	}
	app.installEarlierChat(load().(earlierChatPageMsg))
	content := page.now.Content
	for i := range 30 {
		page.frames(1)
		check(fmt.Sprint("frame ", i))
		if i == 0 {
			// A finger asked for this row before it heard of the new ones.
			finger.gesture(late)
		}
	}
	if page.now.Content <= content || page.now.Origin == 0 {
		t.Fatalf("no messages came in: %d rows, then %d", content, page.now.Content)
	}
}
