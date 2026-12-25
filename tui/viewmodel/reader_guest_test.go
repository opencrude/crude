package viewmodel

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/core/shellport"
	"crude/internal/providersim"
	"crude/tui/filetree"
	"crude/tui/screens/shellfooter"
)

// The user asks in the chat that covers a PDF. The page opens beside the chat
// and shows where the agent works, one time for each question; if the user
// covers it again, the footer says so and opens it. The note ends with the
// answer, and the keyboard never leaves the chat.
func TestAgentPageOpensBesideItsChatAndNamesTheAgent(t *testing.T) {
	provider.SetModelCap("test-model", true, true)
	var calls atomic.Int32
	hold := []chan struct{}{make(chan struct{}), make(chan struct{})}
	server := providersim.New(t)
	write := func(page int, extra string) providersim.Turn {
		raw, _ := json.Marshal(map[string]any{"edits": []map[string]any{{"action": "add", "kind": "text_box", "page": page, "x": 80, "y": 300, "text": "Answer"}}})
		return simulatedCalls(providersim.ToolCall{ID: fmt.Sprintf("write-%d", page), Name: "crude_control",
			Arguments: fmt.Sprintf(`{"command":"reader.annotate","arguments":%s%s}`, raw, extra)})
	}
	fences := regexp.MustCompile(`revision\\*":(\d+),\\*"open_epoch\\*":(\d+)`)
	fence := func(request providersim.Request) string {
		found := fences.FindAllSubmatch(request.Raw, -1) // a result with a picture is in a user message
		last := found[len(found)-1]
		return fmt.Sprintf(`,"preconditions":{"revision":%s,"open_epoch":%s}`, last[1], last[2])
	}
	server.Respond(func(request providersim.Request) providersim.Turn {
		switch calls.Add(1) {
		case 1:
			return simulatedCalls(providersim.ToolCall{ID: "see", Name: "crude_control", Arguments: `{"command":"reader.inspect","arguments":{}}`})
		case 2:
			return write(2, fence(request))
		case 3:
			<-hold[0]
			return write(3, fence(request))
		case 4:
			<-hold[1]
		}
		return simulatedAnswer("Done.")
	})
	released := 0
	release := func() { close(hold[released]); released++ }
	t.Cleanup(func() {
		for released < len(hold) {
			release()
		}
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	path := writePDFFixture(t, root, "book.pdf", 6)
	shell := newRemoteJourneyShell(t, runtime, root)
	app, shells := shell.app, []remoteJourneyShell{shell}
	app.Update(tea.WindowSizeMsg{Width: 170, Height: 46})
	id := remoteJourneyCreate(t, shell)
	app.ws.SetYoloForAgent(id, true)
	remoteJourneyUntil(t, shells, func() bool { return app.ws.YoloForAgent(id) })
	app.ws.(shellport.ShellControl).StartShellControl()
	chat := app.Win.ActiveTab().ID
	_, command := app.Update(filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, command)
	remoteJourneyUntilWithin(t, shells, time.Minute, func() bool {
		app.View()
		view := app.activePDFView()
		return view != nil && view.State().State == "ready"
	})
	view, book := app.activePDFView(), app.Win.ActiveTab().ID
	group := app.Win.GroupOf(book)
	cover := func() {
		app.Win.MoveTabToGroup(book, group, 0)
		app.focusMainGroup(group)
		app.Win.SelectGroupTab(group, chat)
		app.handleTabSwitch()
		app.rootHost.MarkLayout()
		app.View()
	}
	screen := func() string { return ansi.Strip(app.View().RenderContent()) }
	name := app.agentLabel(app.ws.AgentMgr().Node(id))
	cover()

	runAppCommand(t, app, app.submitInput(id, "Answer on page 2.", nil))
	remoteJourneyUntilWithin(t, shells, 90*time.Second, func() bool {
		app.View()
		notes, _ := view.ListNotes(2, 0, 9)
		return calls.Load() >= 3 && len(notes) == 1
	})
	beside := app.Win.GroupOf(book)
	if beside == group || app.Win.GroupActiveTab(beside).ID != book || app.activeAgentTabID() != id {
		t.Fatalf("the page is not beside the chat: group %d, chat group %d, active agent %q", beside, group, app.activeAgentTabID())
	}
	if note := name + " writes on page 2"; !strings.Contains(screen(), note) || !view.Sees(2, app.panes.guests[book].area) {
		t.Fatalf("the page does not say %q or show the place %v:\n%s", note, app.panes.guests[book], screen())
	}

	cover()
	release()
	remoteJourneyUntilWithin(t, shells, 30*time.Second, func() bool {
		app.View()
		notes, _ := view.ListNotes(3, 0, 9)
		return calls.Load() >= 4 && len(notes) == 1
	})
	if app.Win.GroupOf(book) != group {
		t.Fatal("the page opened again after the user covered it")
	}
	if note, ok := app.guestFooter(); !ok || note.Text != "● "+name+" writes on page 3" || !strings.Contains(screen(), note.Text) {
		t.Fatalf("footer note %+v:\n%s", note, screen())
	}
	app.Update(shellfooter.ActionMsg{Action: readerGuestAction})
	app.View()
	if app.Win.GroupActiveTab(app.Win.GroupOf(book)).ID != book || view.State().Page != 3 {
		t.Fatalf("the footer note did not show page 3: %+v", view.State())
	}

	release()
	remoteJourneyUntilWithin(t, shells, 30*time.Second, func() bool { return !app.ws.AgentTurnActive(id) })
	app.View()
	if text := screen(); strings.Contains(text, "writes on") || len(app.panes.guests) != 0 {
		t.Fatalf("the note stayed after the answer:\n%s", text)
	}
}
