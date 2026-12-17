package viewmodel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/text/textencoding"
	"crude/workspace/docsave"
	"crude/workspace/document"
)

type permissionPort struct {
	shellport.Workspace
	shellport.LiveDocuments
	local   bool
	retries int
}

func (p *permissionPort) LocalHost() bool { return p.local }
func (p *permissionPort) SaveWithPermission(context.Context, string, uint64, docsave.Reason, string, string, textencoding.Encoding, string, string) (document.Snapshot, error) {
	p.retries++
	return document.Snapshot{}, &coreprotocol.Fault{Code: "permission_refused", Message: "Administrator access was cancelled."}
}

func TestProtectedSaveNeedsLocalExplicitCurrentConsent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "report.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root)
	m := shell.app
	ed := liveTestOpen(t, m, path)
	ed.InsertRune('!')
	runAppCommand(t, m, m.drainLiveEditorCommands())
	liveTestSync(t, m)
	port := &permissionPort{Workspace: m.ws, LiveDocuments: m.ws.(shellport.LiveDocuments)}
	m.ws = port
	defer func() { m.ws = port.Workspace }()
	msg := liveEditorResult{owner: port, state: m.editor.live[ed], generation: m.workspaces.switchGen.Load(), kind: "save", ed: ed,
		requestID: "refusal", reason: docsave.Manual, saveRevision: ed.DocumentState().Revision, localRevision: ed.Revision(),
		err: &coreprotocol.Fault{Code: coreprotocol.FaultSavePermission, Message: "Access denied."}}
	m.applyLiveEditorResult(msg)
	if m.overlayHost.Window(savePermissionOverlay) != nil {
		t.Fatal("remote session prompted on the client")
	}
	port.local = true
	key := func(k rune) { _, cmd := m.Update(tea.KeyPressMsg{Code: k}); runAppCommand(t, m, cmd) }
	m.applyLiveEditorResult(msg)
	if !strings.Contains(m.View().RenderContent(), "Request access") {
		t.Fatal("missing protected save decision")
	}
	key(tea.KeyEnter)
	if port.retries != 0 || !ed.Modified() {
		t.Fatal("Enter should cancel and keep text")
	}
	m.applyLiveEditorResult(msg)
	key(tea.KeyLeft)
	key(tea.KeyEnter)
	if port.retries != 1 || !ed.Modified() {
		t.Fatal("an explicit retry must preserve changes after OS cancellation")
	}
	m.applyLiveEditorResult(msg)
	ed.InsertRune('?')
	key(tea.KeyLeft)
	key(tea.KeyEnter)
	if port.retries != 1 || !ed.Modified() {
		t.Fatal("an older confirmation authorized new text")
	}
}
