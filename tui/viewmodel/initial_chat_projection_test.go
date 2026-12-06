package viewmodel

import (
	"fmt"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/types/conversation"
	"crude/workspace/eventbus"
	"crude/workspace/transcript"
)

func TestDenseChatOpenProjectsOffUpdate(t *testing.T) {
	m := newTestApp(t)
	m.eventBus = eventbus.New()
	node := m.ws.RegisterAgentRoot("root")
	source := node.State.Messages
	for i := range 1200 {
		source.AppendMessage(conversation.Message{
			InternalID: fmt.Sprintf("saved-%d", i), Role: conversation.RoleAssistant, Content: fmt.Sprintf("Saved row %d", i),
		})
	}
	m.ensureAgentProjection("root")
	p := m.subPaneProjections.Existing("root")
	scroll := p.scroll
	ready := make(chan tea.Msg, 2)
	defer installDetachedMessageSinkForTest(m, func(msg tea.Msg) { ready <- msg })()
	wait := func() initialChatProjectionReadyMsg {
		t.Helper()
		select {
		case msg := <-ready:
			return msg.(initialChatProjectionReadyMsg)
		case <-time.After(5 * time.Second):
			t.Fatal("dense projection did not finish")
			return initialChatProjectionReadyMsg{}
		}
	}

	m.syncAgentMessages("root", false)
	if len(p.renderer.Messages()) != 0 || p.initial == nil {
		t.Fatal("opening the tab projected the dense transcript on Update")
	}
	source.AppendMessage(conversation.Message{InternalID: "live", Role: conversation.RoleUser, Content: "Sent during open"})
	m.syncAgentMessages("root", true)
	m.installInitialChatProjection(wait())
	if len(p.renderer.Messages()) != 1201 || p.renderer.MessageByID("live") == nil || p.scroll != scroll {
		t.Fatal("initial adoption lost a live row, history, or scroll ownership")
	}
	for _, id := range []string{"saved-0", "saved-1199"} {
		if p.renderer.MessageByID(id) == nil {
			t.Fatalf("the dense projection omitted %s", id)
		}
	}

	m.subPaneProjections.Remove("root")
	m.ensureAgentProjection("root")
	m.syncAgentMessages("root", false)
	stale := wait()
	if err := source.InstallDelta(transcript.Delta{
		Revision: source.Version() + 1, Reset: true, Order: []string{"saved-0"},
		Upserts: []conversation.Message{{InternalID: "saved-0", Role: conversation.RoleAssistant, Content: "From replacement source"}},
	}); err != nil {
		t.Fatal(err)
	}
	m.installInitialChatProjection(stale)
	current := m.subPaneProjections.Existing("root").renderer
	if got := current.MessageByID("saved-0"); got == nil || got.Content != "From replacement source" || len(current.Messages()) != 1 {
		t.Fatal("a completed build resurrected a replaced conversation")
	}
}
