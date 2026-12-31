package viewmodel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/workspace"
)

func TestGitLFSTrackConfirmationAndEffectiveAttributes(t *testing.T) {
	if out, err := exec.Command("git", "lfs", "version").CombinedOutput(); err != nil {
		t.Skipf("native Git LFS is required: %v %s", err, out)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	syncGit(t, root, "init")
	attrs := filepath.Join(root, ".gitattributes")
	rule := "*.bin filter=lfs diff=lfs merge=lfs -text\n"
	if err := os.WriteFile(attrs, []byte(rule), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"model.bin", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	settingsOwner := &onboardingJourneyOwner{}
	rt := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(ws *workspace.Workspace) {
		settingsOwner.settings = ws.AppDefaults()
		ws.OnAppPreferencesCommit = settingsOwner.preferences
	})
	shell := newRemoteJourneyShell(t, rt, root)
	app := shell.app
	runAppCommand(t, app, app.refreshSourceControl())
	track := func(name string) func() {
		t.Helper()
		path := filepath.Join(root, name)
		section, ok := app.explorerGitSection(path, false)
		if !ok {
			t.Fatal("missing Git section")
		}
		menu := &ui.ContextMenuState{Sections: []ui.ContextMenuSection{section}}
		app.openContextMenuState(tea.Mouse{}, menu)
		msg := app.readLFSMenu(menu, path)().(gitLFSMenuMsg)
		if msg.err != nil {
			t.Fatal(msg.err)
		}
		app.Update(msg)
		defer app.closeContextMenu()
		// The row arrives after the menu opened. On a phone the menu stays a sheet.
		if w, _ := app.overlayHost.Window(ui.OverlayContextMenu).Size(); app.phoneChrome() && w != app.width {
			t.Fatalf("the sheet is %d of %d columns wide", w, app.width)
		}
		for _, item := range menu.Sections[0].Items {
			if item.Label == "Track file with Git LFS" {
				return item.Action
			}
		}
		return nil
	}
	if track("model.bin") != nil {
		t.Fatal("offered Track for a wildcard-tracked file")
	}
	wide := tea.WindowSizeMsg{Width: app.width, Height: app.height}
	app.Update(tea.WindowSizeMsg{Width: 45, Height: 47})
	useFinger(t, app, true)
	if !app.phoneChrome() || track("notes.txt") == nil {
		t.Fatal("no Track action on a phone")
	}
	useFinger(t, app, false)
	app.Update(wide)
	offer := track("notes.txt")
	if offer == nil {
		t.Fatal("no Track action for an eligible file")
	}
	offer()
	if app.settings.preferencePrompt == nil || !strings.Contains(app.View().RenderContent(), "Do not ask again") {
		t.Fatalf("no warning before tracking: prompt=%v open=%v frame=%s", app.settings.preferencePrompt != nil, app.overlayHost.All(), app.View().RenderContent())
	}
	press := func(code rune) tea.Cmd { _, cmd := app.Update(tea.KeyPressMsg{Code: code}); return cmd }
	press(tea.KeyTab)
	press(tea.KeySpace)
	press(tea.KeyEsc)
	if got, _ := os.ReadFile(attrs); string(got) != rule || app.ws.AppDefaults().UI.SkipLFSTrackConfirmation {
		t.Fatal("cancel changed tracking or the saved preference")
	}
	offer()
	press(tea.KeyTab)
	press(tea.KeySpace)
	press(tea.KeyTab)
	save := press(tea.KeyEnter)
	if save == nil {
		t.Fatal("checked approval did not save")
	}
	runAppCommand(t, app, save)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { got, _ := os.ReadFile(attrs); return strings.Contains(string(got), "notes.txt") })
	saved, _ := settingsOwner.ReadStartupSettings(t.Context())
	if !saved.UI.SkipLFSTrackConfirmation || saved.UI.SkipWorkspaceSwitchConfirmation {
		t.Fatal("the saved preference changed the wrong confirmation")
	}
	if track("notes.txt") != nil {
		t.Fatal("offered tracking after successful approval")
	}
	if app.requestLFSTrack(app.workspaces.switchGen.Load(), root, "other.txt") == nil || app.settings.preferencePrompt != nil {
		t.Fatal("saved preference did not skip the next warning")
	}
}
