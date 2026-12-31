package viewmodel

import "testing"

// A person pins a chat from its menu. It moves to the top with its own title,
// stays there when it has no tab, and Unpin gives it back to its day.
func TestPinnedChatStaysAtTheTop(t *testing.T) {
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), t.TempDir())
	app := shell.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	paneJourneySize(app, 160, 40)
	id := remoteJourneyCreate(t, shell)
	_ = remoteJourneyCreate(t, shell)
	app.setActivity(activityAgents, true)
	session := app.ws.SessionsByAgent()[id].SessionID
	groupOf := func() string {
		app.paintShellFrame()
		group := ""
		for _, row := range app.chatRows(&app.agents.chats, false) {
			if row.Header {
				group = row.Label
			}
			if row.ID == "agent:"+id {
				return group
			}
		}
		return ""
	}
	menu := func(label string) {
		t.Helper()
		for _, row := range app.chatRows(&app.agents.chats, false) {
			if row.ID != "agent:"+id {
				continue
			}
			for _, section := range app.agentItemMenu(row, true).Sections {
				for _, item := range section.Items {
					if item.Label == label {
						item.Action()
						return
					}
				}
			}
		}
		t.Fatalf("the menu has no %q", label)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { app.refreshWorkspaceSessions(false); return app.canPinChat(session) })
	if group := groupOf(); group == "" || group == "Pinned" {
		t.Fatalf("the new chat is in %q", group)
	}
	menu("Pin chat")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return groupOf() == "Pinned" })
	rows := app.chatRows(&app.agents.chats, false)
	if rows[0].Label != "Pinned" || rows[1].ID != "agent:"+id {
		t.Fatalf("the pinned chat is not at the top: %+v", rows[:2])
	}
	menu("Unpin chat")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return groupOf() == "Today" })
}
