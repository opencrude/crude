package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
)

// TestGitChangesVisualAcceptance opens Changes on a real repository with
// hundreds of changed files through the real core, Git and native input. The
// selected file's diff must be ready before the rest of the list has loaded,
// and every file must load without blocking the panel.
func TestGitChangesVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_GIT_CHANGES_VISUAL") != "load" {
		t.Skip("drive with the dedicated tuishot terminal")
	}
	const files = 600
	root := t.TempDir()
	runGitFixture(t, root, "init")
	runGitFixture(t, root, "checkout", "-B", "work")
	source := func(i int, edit string) string {
		var text strings.Builder
		fmt.Fprintf(&text, "package fixture\n\n// File%03d is generated for the Changes capture.\n", i)
		for line := range 160 {
			fmt.Fprintf(&text, "func f%03d_%03d() string { return %q }\n", i, line, fmt.Sprintf("line %d %s", line, edit))
		}
		return text.String()
	}
	for i := range files {
		path := filepath.Join(root, "pkg", fmt.Sprintf("m%02d", i/50), fmt.Sprintf("file%03d.go", i))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source(i, "base")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGitFixture(t, root, "add", "--all")
	runGitFixture(t, root, "commit", "-m", "base")
	for i := range files {
		path := filepath.Join(root, "pkg", fmt.Sprintf("m%02d", i/50), fmt.Sprintf("file%03d.go", i))
		if err := os.WriteFile(path, []byte(source(i, fmt.Sprintf("edit %d", i%7))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return len(app.git.panel.Snapshot().Changes) == files
	})
	// The program runs the panel's commands, as in the product: a test pump
	// would load every file before the first frame.
	model := &gitChangesLoadVisual{captureShell: captureShell{app}, evidence: os.Getenv("CRUDE_CAPTURE_EVIDENCE"), open: app.openGitPanel(gitpanel.ModeChanges)}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	app.SetProgram(nil)
	app.StopAsyncIO()
	if model.err != nil {
		t.Fatal(model.err)
	}
	if model.selectedAt == 0 || model.allAt == 0 || model.selectedAt >= model.allAt {
		t.Fatalf("selected %v, all files %v: the selected file must be ready before the list finishes", model.selectedAt, model.allAt)
	}
	if model.selectedAt > 2*time.Second {
		t.Fatalf("the selected file took %v", model.selectedAt)
	}
}

type gitChangesLoadVisual struct {
	captureShell
	evidence          string
	written           strings.Builder
	open              tea.Cmd
	opened            time.Time
	selectedAt, allAt time.Duration
	err               error
}

func (m *gitChangesLoadVisual) Init() tea.Cmd {
	m.opened = time.Now()
	return m.open
}

func (m *gitChangesLoadVisual) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok && key.Code == tea.KeyF12 {
		return m, tea.Quit
	}
	_, cmd := m.App.Update(message)
	panel := m.App.git.panel
	if change, ok := panel.SelectedChange(); ok && m.selectedAt == 0 {
		if file, ok := panel.PreparedFile(gitdiff.ChangeKey(change)); ok && !file.Pending() {
			m.selectedAt = time.Since(m.opened)
			m.write(fmt.Sprintf("preview-ready\n%d ms\n", m.selectedAt.Milliseconds()))
		}
	}
	if m.allAt == 0 && len(panel.PreparedList()) > 0 && !anyPendingFile(panel.PreparedList()) {
		m.allAt = time.Since(m.opened)
		m.write(fmt.Sprintf("all-ready\n%d ms\n", m.allAt.Milliseconds()))
	}
	return m, cmd
}

// write appends a line pair to the evidence file, keeping earlier lines for
// later await steps.
func (m *gitChangesLoadVisual) write(text string) {
	m.written.WriteString(text)
	if m.evidence != "" && m.err == nil {
		m.err = os.WriteFile(m.evidence, []byte(m.written.String()), 0o600)
	}
}

func anyPendingFile(files []gitdiff.File) bool {
	for i := range files {
		if files[i].Pending() {
			return true
		}
	}
	return false
}
