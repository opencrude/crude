package viewmodel

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"crude/tui/screens/termdock"
)

// Driven only through the capture scripts in a dedicated terminal. A folder
// of three disposable repositories opens Git Changes for all of them. F9
// quits; nothing outside the temporary folders changes.
func TestGitAllChangesVisual(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_GIT_ALL_CHANGES") != "1" {
		t.Skip("dedicated terminal capture")
	}
	t.Setenv("HOME", t.TempDir())
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"api", "web", "docs"} {
		repo := gitGroupFixtureRepo(t, base, name)
		syncGit(t, repo, "config", "user.name", "Fixture")
		syncGit(t, repo, "config", "user.email", "fixture@example.test")
		write(filepath.Join(repo, "README.md"), "# "+name+"\n")
		write(filepath.Join(repo, "src", "main.go"), "package main\n")
		syncGit(t, repo, "add", "--", "README.md", "src/main.go")
		syncGit(t, repo, "commit", "-qm", "files")
		write(filepath.Join(repo, "README.md"), "# "+name+"\n\nChanged.\n")
		write(filepath.Join(repo, "src", "main.go"), "package main\n\nfunc main() {}\n")
		write(filepath.Join(repo, "notes.txt"), "new\n")
	}
	syncGit(t, filepath.Join(base, "web"), "add", "--", "README.md")
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), base)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: w, Height: h})
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.setTermDockHeight(max(12, h*3/5))
	runAppCommand(t, app, app.refreshSourceControl())
	program := tea.NewProgram(&quitOnF9{captureShell: captureShell{App: app}}, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}
