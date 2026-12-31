//go:build !js

package remote

import (
	"testing"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace/eventbus"
)

func TestPinAndChosenNameReachBothShells(t *testing.T) {
	ctx := t.Context()
	first := historyShell(t)
	second, err := Attach(ctx, Options{Dial: first.dial, Root: first.RootPath()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close() })
	connect := func(w *Workspace) chan any {
		messages := make(chan any, 128)
		bus := eventbus.New()
		bus.SetSink(pushSink{messages})
		w.SetEventBus(bus)
		w.StartReplica()
		pushUntil(t, w, messages, func() bool { return w.initialized })
		return messages
	}
	one, two := connect(first), connect(second)
	created := first.NewAgentSession()
	if created.Error != "" || created.SessionID == "" {
		t.Fatal(created)
	}
	id := created.SessionID
	wait := func(w *Workspace, ch chan any, chosen, pinned bool) string {
		t.Helper()
		var name string
		pushUntil(t, w, ch, func() bool {
			for _, row := range w.ListSessions() {
				if row.ID == id && row.NameChosen == chosen && row.Pinned == pinned && row.AgentName.String != "" && w.SessionsByID()[id] != nil {
					name = row.AgentName.String
					return true
				}
			}
			return false
		})
		return name
	}
	old := wait(second, two, false, false)
	var writer shellport.SessionPinner = first
	if err := writer.PinSession(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	wait(first, one, false, true)
	wait(second, two, false, true)
	name := "Jeff"
	if name == old {
		name = "Tom"
	}
	if err := second.RenameAgent(ctx, coreprotocol.AgentRenameRequest{SessionID: id, Previous: old, Name: name}); err != nil {
		t.Fatal(err)
	}
	if wait(first, one, true, true) != name || wait(second, two, true, true) != name {
		t.Fatal("wrong name")
	}
	if err := first.SetIncognito(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	pushUntil(t, second, two, func() bool { return len(second.ListSessions()) == 0 })
	if err := second.PinSession(ctx, id, true); err == nil {
		t.Fatal("pinned private session")
	}
	if err := first.SetIncognito(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	wait(second, two, true, false)
}
