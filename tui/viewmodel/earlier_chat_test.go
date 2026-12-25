package viewmodel

import (
	"context"
	"errors"
	"testing"

	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/workspace"
	"crude/workspace/transcript"
)

type archiveChatPort struct {
	shellport.Workspace
	owner *workspace.Session
	pages map[sessiondb.TranscriptCursor]coreprotocol.ChatHistoryPage
}

func (p archiveChatPort) SessionForAgent(id string) *workspace.Session {
	if id == p.owner.AgentID {
		return p.owner
	}
	return nil
}

func (p archiveChatPort) ReadEarlierChat(_ context.Context, req coreprotocol.ChatHistoryRequest) (coreprotocol.ChatHistoryPage, error) {
	if req.AgentID != p.owner.AgentID || req.Before == nil || req.Limit != 128 {
		return coreprotocol.ChatHistoryPage{}, errors.New("wrong archive request")
	}
	page, ok := p.pages[*req.Before]
	if !ok {
		return page, errors.New("unexpected archive cursor")
	}
	return page, nil
}

func TestArchiveFindProjectionRetainsLiveRowsAndDisclosure(t *testing.T) {
	app := newTestApp(t)
	node := app.ws.RegisterAgentRoot("root")
	source := node.State.Messages
	source.AppendMessage(conversation.Message{InternalID: "latest", Role: conversation.RoleTool,
		ToolName: "read_file", ToolStatus: conversation.ToolStatusSuccess, Content: "Latest tool evidence"})
	app.ensureAgentProjection(node.ID)
	app.syncAgentMessages(node.ID, false)
	p := app.subPaneProjections.Existing(node.ID)
	oldRenderer, scroll := p.renderer, p.scroll
	cursors := []sessiondb.TranscriptCursor{{Sequence: 300, RowID: 300}, {Sequence: 172, RowID: 172}}
	owner := &workspace.Session{AgentID: node.ID, HistoryBefore: &cursors[0]}
	app.ws = archiveChatPort{Workspace: app.ws, owner: owner, pages: map[sessiondb.TranscriptCursor]coreprotocol.ChatHistoryPage{
		cursors[0]: {Before: &cursors[1], Messages: []conversation.Message{
			{InternalID: "older", Role: conversation.RoleAssistant, Content: "An earlier answer"},
		}},
		cursors[1]: {Messages: []conversation.Message{
			{InternalID: "first", Role: conversation.RoleUser, Content: "Find this original phrase"},
		}},
	}}
	app.chat.screen.SetAgentID(node.ID)
	load := app.readEarlierChat(app.chat.screen, true)
	if load == nil {
		t.Fatal("find did not request the archived pages")
	}
	ready, ok := load().(earlierChatPageMsg)
	if !ok || ready.err != nil || ready.prepared == nil || len(oldRenderer.Messages()) != 1 {
		t.Fatal("find did not build a detached projection")
	}

	// A choice and a new row arrived after the worker's seed was captured.
	oldRenderer.ToggleDisclosure("latest")
	source.AppendMessage(conversation.Message{InternalID: "live", Role: conversation.RoleAssistant, Content: "Arrived while searching"})
	app.syncAgentMessages(node.ID, false)
	app.installEarlierChat(ready)
	rows := p.renderer.Messages()
	if len(rows) != 4 || rows[0].InternalID != "first" || rows[1].InternalID != "older" || rows[3].InternalID != "live" {
		t.Fatal("find lost an older page or a live row or changed their order")
	}
	if expanded, chosen := p.renderer.DisclosureChoice("latest"); !expanded || !chosen || p.scroll != scroll {
		t.Fatal("find replaced the user's disclosure or scroll model")
	}
	if source.Len() != 2 || p.history.before != nil {
		t.Fatal("find mutated the live source or left unread pages")
	}

	if err := source.InstallDelta(transcript.Delta{
		Revision: source.Version() + 1, Reset: true, Order: []string{"replacement"},
		Upserts: []conversation.Message{{InternalID: "replacement", Role: conversation.RoleUser, Content: "Different conversation"}},
	}); err != nil {
		t.Fatal(err)
	}
	app.syncAgentMessages(node.ID, false)
	app.installEarlierChat(ready)
	if rows := p.renderer.Messages(); len(rows) != 1 || rows[0].InternalID != "replacement" {
		t.Fatal("a late history result restored an old conversation")
	}
}

// On a phone, earlier messages come before a finger asks for them: a page of
// them can fold into a few lines. A page that cannot be read is not asked for
// again until the person scrolls.
func TestPhoneReadsEarlierMessagesAhead(t *testing.T) {
	app := newTestApp(t)
	node := app.ws.RegisterAgentRoot("root")
	node.State.Messages.AppendMessage(conversation.Message{InternalID: "latest", Role: conversation.RoleAssistant, Content: "The latest answer"})
	app.ensureAgentProjection(node.ID)
	app.syncAgentMessages(node.ID, false)
	cursors := []sessiondb.TranscriptCursor{{Sequence: 300, RowID: 300}, {Sequence: 172, RowID: 172}}
	owner := &workspace.Session{AgentID: node.ID, HistoryBefore: &cursors[0]}
	app.ws = archiveChatPort{Workspace: app.ws, owner: owner, pages: map[sessiondb.TranscriptCursor]coreprotocol.ChatHistoryPage{
		cursors[0]: {Before: &cursors[1], Messages: []conversation.Message{{InternalID: "older", Role: conversation.RoleAssistant, Content: "An earlier answer"}}},
	}}
	app.chat.screen.SetAgentID(node.ID)
	app.chat.rect = ui.Rect{W: 40, H: 20}
	if app.readChatAhead() != nil {
		t.Fatal("a shell with a mouse read earlier messages by itself")
	}
	app.viewer.touch = true
	first := app.readChatAhead()
	if first == nil || app.readChatAhead() != nil {
		t.Fatal("want one read at a time")
	}
	second := app.installEarlierChat(first().(earlierChatPageMsg))
	if got := len(app.subPaneProjections.Existing(node.ID).renderer.Messages()); got != 2 {
		t.Fatalf("the chat has %d messages, not 2", got)
	}
	if second == nil {
		t.Fatal("the chat still does not fill the view, but no more messages were read")
	}
	app.installEarlierChat(second().(earlierChatPageMsg)) // this page cannot be read
	if app.readChatAhead() != nil {
		t.Fatal("a read that failed goes on by itself")
	}
	if app.readEarlierChat(app.chat.screen, false) == nil {
		t.Fatal("a scroll does not try again")
	}
}
