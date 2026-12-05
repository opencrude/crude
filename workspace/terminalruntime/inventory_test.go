package terminalruntime

import "testing"

func TestTryAliveCountIsNonblockingAndExcludesExitedSessions(t *testing.T) {
	m := &Manager{items: map[string]*terminalSession{
		"open":   {alive: true},
		"exited": {alive: false},
	}}
	if count, observed := m.TryAliveCount(); !observed || count != 1 {
		t.Fatalf("want one live PTY, got count=%d observed=%v", count, observed)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if count, observed := m.TryAliveCount(); observed || count != 0 {
		t.Fatalf("a busy manager must not report a measurement, got count=%d observed=%v", count, observed)
	}
}
