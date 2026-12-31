package viewmodel

import (
	"time"

	"crude/tui/ui"
)

// homeRows is the most chats that workspace home offers.
const homeRows = 5

// homeChats are the chats to go on with: what needs the person or works first,
// then the ones used last. The phone page of workspace home has a card for the
// first one. There is room here for the time of the last use.
func (m *App) homeChats() []ui.ListItem {
	m.chatRows(&m.agents.home, false)
	now := time.Now()
	var chats []ui.ListItem
	for _, chat := range sortedChats(&m.agents.home) {
		if len(chats) == homeRows {
			break
		}
		item := chat.rows[0]
		item.Active, item.Foldable, item.Folded, item.Trailing = false, false, false, ui.RowBadges{}
		if item.Detail == "" {
			item.Detail = ui.RelativeAge(chat.used, now)
		}
		chats = append(chats, item)
	}
	return chats
}
