package viewmodel

// logAction records in the log of this window what the user asked for and from
// where: "key", "palette", "menu", "start-page" or "view". Read with the requests that the
// core refused, it shows where an action ended. It names the command only,
// never a prompt, a path or other content of the user.
func (m *App) logAction(from, id string) {
	if m.ws == nil || id == "" {
		return
	}
	if log := m.ws.Logger(); log != nil {
		log.Info("ACTION", from, "id", id)
	}
}
