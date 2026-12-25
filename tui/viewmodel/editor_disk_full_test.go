package viewmodel

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/workspace/docsave"
)

func TestEditorDiskFullNoticeKeepsDraftForRetry(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "report.txt")
	writeFile(t, path, "original")
	app := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), root).app
	ed := liveTestOpen(t, app, path)
	ed.InsertRune('!')
	settleLive(t, app)
	draft := ed.Value()
	const detail = "write to temporary file failed"
	app.applyLiveEditorResult(liveEditorResult{
		owner: app.ws, generation: app.workspaces.switchGen.Load(), ed: ed, state: app.editor.live[ed],
		kind: "save", reason: docsave.Manual, err: &coreprotocol.Fault{Code: coreprotocol.FaultDiskFull, Message: detail},
	})
	found := false
	for _, notice := range app.ws.Status().Notifications(true) {
		if notice.Detail == detail {
			found = true
			if notice.Summary != "Could not save the file. The disk is full. Free some space." {
				t.Errorf("save notice: %q", notice.Summary)
			}
		}
	}
	if !found {
		t.Error("missing save failure details")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" || !ed.Modified() || ed.Value() != draft {
		t.Fatalf("save failure lost work: disk=%q editor=%q err=%v", data, ed.Value(), err)
	}
	pressKeys(t, app, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	settleLive(t, app)
	if data, err := os.ReadFile(path); err != nil || string(data) != draft || ed.Modified() {
		t.Fatalf("save retry failed: %q %v", data, err)
	}
}
