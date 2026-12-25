package viewmodel

import (
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/damagedsession"
)

func TestDamagedSessionVisibleAmongPreviousAgents(t *testing.T) {
	app := newAgentsViewApp(t, "Saved Alpha", "Saved Beta")
	var damage damagedsession.Set
	damage.Add(filepath.Join(wsOf(app).WorkspaceDB.Dir, "sessions", "saved-a.db"))
	release := damage.Protect()
	defer release()
	app.workspaces.sessions.stale = true
	rows := agentsPanel(t, app)
	alpha, beta := panelRow(rows, "Saved Alpha"), panelRow(rows, "Saved Beta")
	if alpha < 0 || beta < 0 || !strings.Contains(rows[alpha], "Cannot open") || strings.Contains(rows[beta], "Cannot open") {
		t.Fatalf("damaged session presentation: %s", strings.Join(rows, "\n"))
	}
}
