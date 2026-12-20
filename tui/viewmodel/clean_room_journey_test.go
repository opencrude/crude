package viewmodel

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/cleanroom"
	"crude/agent/cleanroom/cleanroomtest"
	"crude/agent/cleanroom/guest"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/internal/providersim"
	"crude/tui/ui"
)

// runCleanRoomSlash types /cleanroom and waits for its first answer.
func runCleanRoomSlash(t *testing.T, shell remoteJourneyShell, until func() bool) {
	t.Helper()
	shell.app.composer.input.SetInput("/cleanroom")
	shell.app.setFocusInput()
	_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, shell.app, cmd)
	if shell.app.composer.input.Value() != "" {
		// The first Enter completed the command name; the second runs it.
		_, cmd = shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, shell.app, cmd)
	}

	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("last notice: %q", testStatusText(shell.app))
		}
	})
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, until)
}

// pickCleanRoom selects an entry of the open /cleanroom picker.
func pickCleanRoom(t *testing.T, app *App, id string) {
	t.Helper()
	if app.palette.model == nil {
		t.Fatal("the picker is not open")
	}
	runAppCommand(t, app, app.palette.model.callback(id), func(msg tea.Msg) {
		if m, ok := msg.(cleanRoomEnteredMsg); ok && m.err != nil {
			t.Errorf("enter: %v", m.err)
		}
	})
}

// The person moves a running session into a clean room, brings its changes
// back after review, and leaves the clean room, all with /cleanroom.
func TestCleanRoomJourney(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the clean room launcher runs on Linux")
	}
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn { return simulatedAnswer("done") })
	machines := &cleanroomtest.Runtime{Dir: t.TempDir()}
	cleanroom.SetDefault(&cleanroom.Host{Dir: t.TempDir(), Runtime: machines})
	t.Cleanup(func() { cleanroom.SetDefault(nil) })
	// This core keeps no accounts on disk, so the clean room account that
	// /cleanroom would save is already there; /cleanroom finds and uses it.
	rt := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(cfg *session.Config) {
		cfg.Accounts["room"] = cleanRoomAccountFor("room", cfg.Accounts["test"], provider.CleanRoomNetworkOff)
	})
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, rt, root)
	id := remoteJourneyCreate(t, shell)
	app := shell.app
	shells := []remoteJourneyShell{shell}

	// Enter: choose the network, Crude saves the clean room account and
	// selects it for this session.
	runCleanRoomSlash(t, shell, func() bool { return app.overlayHost.IsOpen(ui.OverlayCommandPalette) })
	pickCleanRoom(t, app, provider.CleanRoomNetworkOff)
	remoteJourneyUntil(t, shells, func() bool {
		owner := app.ws.SessionForAgent(id)
		_, ok := cleanRoomAccount(app.ws.AllAccounts(), owner.Settings.Effective.AccountID)
		return ok
	})
	owner := app.ws.SessionForAgent(id)
	if model := owner.Settings.Effective.Model; model != "test::test-model" {
		t.Fatalf("clean room model = %q", model)
	}
	if owner.Settings.Effective.AccountID != "room" {
		t.Fatalf("account = %q", owner.Settings.Effective.AccountID)
	}
	room, _ := cleanRoomAccount(app.ws.AllAccounts(), owner.Settings.Effective.AccountID)
	if len(room.Accounts) != 1 || room.Accounts[0] != "test" || room.NetworkPolicy() != provider.CleanRoomNetworkOff {
		t.Fatalf("clean room = %+v", room)
	}
	if badge := app.cleanRoomFooter(id); !strings.Contains(badge, "Clean room · no network") {
		t.Fatalf("badge = %q", badge)
	}
	if label := app.agentLabel(app.ws.AgentMgr().Node(id)); !strings.Contains(label, "Clean room") {
		t.Fatalf("tab label = %q", label)
	}

	// The clean room works in its own copy of the folder.
	name := cleanroom.MachineName(cleanroom.RoomID(app.ws.RootPath()))
	if err := machines.Create(context.Background(), cleanroom.MachineSpec{Name: name, Mounts: []cleanroom.Mount{{Host: app.ws.RootPath(), Guest: cleanroom.GuestSource}}}, nil); err != nil {
		t.Fatal(err)
	}
	layout, err := machines.Layout(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := guest.PrepareWorkspace(layout); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(layout.Workspace, "app.txt"), []byte("better\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Review and bring back.
	runCleanRoomSlash(t, shell, func() bool { return app.overlayHost.IsOpen(ui.OverlayCommandPalette) })
	pickCleanRoom(t, app, "review")
	remoteJourneyUntil(t, shells, func() bool { return app.overlayHost.IsOpen(cleanRoomOverlay) })
	decide := app.oneShotConfirms[cleanRoomOverlay]
	if decide == nil {
		t.Fatal("the review has no decision")
	}
	runAppCommand(t, app, decide(2))
	remoteJourneyUntil(t, shells, func() bool {
		data, _ := os.ReadFile(filepath.Join(root, "app.txt"))
		return string(data) == "better\n"
	})

	// Leave: the session runs on this computer again, with the same model.
	runCleanRoomSlash(t, shell, func() bool { return app.overlayHost.IsOpen(ui.OverlayCommandPalette) })
	pickCleanRoom(t, app, "leave")
	remoteJourneyUntil(t, shells, func() bool {
		owner := app.ws.SessionForAgent(id)
		return owner.Settings.Effective.AccountID == "test"
	})
	if model := app.ws.SessionForAgent(id).Settings.Effective.Model; model != "test-model" {
		t.Fatalf("model after leaving = %q", model)
	}
	if badge := app.cleanRoomFooter(id); badge != "" {
		t.Fatalf("badge after leaving = %q", badge)
	}
}

func TestCleanRoomReviewText(t *testing.T) {
	review := coreprotocol.CleanRoomReviewResult{
		Changes: []coreprotocol.CleanRoomChangeView{
			{Path: "a.go", Kind: "modify", Added: 2, Removed: 1, Diff: "--- a/a.go\n+++ b/a.go\n"},
			{Path: ".envrc", Kind: "add", Sensitive: "direnv runs this file"},
			{Path: "b.go", Kind: "modify", Conflict: "the file changed on this computer"},
			{Path: "big.bin", Kind: "add", Binary: true, DiffOmitted: true},
		},
		Skipped: []coreprotocol.CleanRoomSkippedView{{Path: "link", Reason: "a symbolic link is not brought back"}},
	}
	ready, sensitive, blocked := cleanRoomReviewCounts(review)
	if ready != 2 || sensitive != 1 || blocked != 1 {
		t.Fatalf("counts = %d %d %d", ready, sensitive, blocked)
	}
	summary := cleanRoomReviewSummary(review, 2)
	lines := strings.Split(summary, "\n")
	if !strings.HasPrefix(lines[0], "changed  b.go") || !strings.Contains(lines[1], ".envrc") || !strings.Contains(lines[2], "2 more") {
		t.Fatalf("summary = %q", summary)
	}
	text := cleanRoomReviewText(review)
	for _, want := range []string{"+2 -1", "needs a second look", "cannot come back", "(binary)", "too long to show", "a symbolic link", "--- a/a.go"} {
		if !strings.Contains(text, want) {
			t.Errorf("review text lacks %q:\n%s", want, text)
		}
	}
}
