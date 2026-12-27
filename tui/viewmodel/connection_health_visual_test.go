package viewmodel

import (
	"os"
	"testing"

	"crude/tui/ui"
)

// The capture driver can wait for the actual first dialog instead of sending
// Escape while a cold Windows test process is still starting.
func markCaptureReady(t *testing.T, app *App, ready *bool) {
	path := os.Getenv("CRUDE_CAPTURE_EVIDENCE")
	if path == "" || *ready || !app.overlayHost.IsOpen(ui.OverlayWorkspaceTrust) {
		return
	}
	*ready = true
	if err := os.WriteFile(path, []byte("ready\n"), 0o600); err != nil {
		t.Error(err)
	}
}
