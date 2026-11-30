package viewmodel

// shellLog writes one line to this shell's log. level is INFO, WARN or
// ERROR. A workspace without a log, as in tests, writes nothing.
func (m *App) shellLog(level, tag, msg string, pairs ...any) {
	if m.ws == nil {
		return
	}
	log := m.ws.Logger()
	if log == nil {
		return
	}
	switch level {
	case "INFO":
		log.Info(tag, msg, pairs...)
	case "ERROR":
		log.Error(tag, msg, pairs...)
	default:
		log.Warn(tag, msg, pairs...)
	}
}
