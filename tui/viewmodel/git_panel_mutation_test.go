package viewmodel

import (
	"context"
	"errors"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

func TestSourceControlMutationHasDeadline(t *testing.T) {
	app := newFullTestApp(t)
	app.sourceControlTimeout = 20 * time.Millisecond

	started := time.Now()
	cmd := app.sourceControlMutation(
		"unreachable",
		nil,
		func(ctx context.Context, _ shellport.GitService) error {
			<-ctx.Done()
			return ctx.Err()
		},
	)
	if cmd == nil {
		t.Fatal("source-control mutation returned no command")
	}
	msg, ok := cmd().(sourceControlResultMsg)
	if !ok {
		t.Fatalf("completion type = %T, want sourceControlResultMsg", msg)
	}
	if !errors.Is(msg.err, context.DeadlineExceeded) {
		t.Fatalf("mutation error = %v, want deadline exceeded", msg.err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("deadline took %v, want a prompt cancellation", elapsed)
	}
}

func TestDiscardGitChangeUsesSafeConfirmation(t *testing.T) {
	app := newFullTestApp(t)
	change := gitrepo.Change{
		Path: "main.go", AbsolutePath: app.ws.RootPath() + "/main.go",
		Area: gitrepo.AreaWorking, Code: "M", Description: "Modified",
	}
	app.startDiscardGitChange(change)
	if !app.overlayHost.IsOpen(ui.OverlayTreeDelete) {
		t.Fatal("discard confirmation did not open")
	}
	if app.git.discardPending == nil || app.git.discardPending.Path != change.Path {
		t.Fatalf("pending=%#v", app.git.discardPending)
	}
	if app.tree.deleteChoice != 1 {
		t.Fatalf("default choice=%d want Cancel", app.tree.deleteChoice)
	}

	// Enter on the safe default cancels; no Git mutation command is started.
	app.handleTreeDeleteConfirmKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.overlayHost.IsOpen(ui.OverlayTreeDelete) || app.git.discardPending != nil {
		t.Fatal("cancel did not close and clear discard confirmation")
	}
}
