package terminalruntime

// Sink receives terminal events synchronously from the owning terminal.
type Sink interface{ Send(any) }

// TryAliveCount samples open PTYs without waiting on the manager.
func (m *Manager) TryAliveCount() (count int, observed bool) {
	return m.VisitAlive(nil)
}

// VisitAlive samples live terminals without waiting for the manager. The
// callback runs under the lock and must not call back into the manager.
func (m *Manager) VisitAlive(visit func(Info)) (count int, observed bool) {
	if m == nil {
		return 0, true // terminal service has not been created
	}
	if !m.mu.TryLock() {
		return 0, false // never wait for terminal operations on the actor
	}
	defer m.mu.Unlock()
	for _, terminal := range m.items {
		// This is an open-PTY count, not a process or running-job count.
		if terminal.alive {
			count++
			if visit != nil {
				visit(terminal.info())
			}
		}
	}
	return count, true
}
