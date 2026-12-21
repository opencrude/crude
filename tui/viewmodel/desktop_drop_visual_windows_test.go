package viewmodel

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// TestDesktopFileDropVisual receives three real OLE file offers from
// scripts/tuishot.ps1. The test itself never synthesizes terminal input.
func TestDesktopFileDropVisual(t *testing.T) {
	if os.Getenv("CRUDE_DESKTOP_DROP_CAPTURE") != "1" {
		t.Skip("requires a dedicated Windows Terminal capture")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "reports"), 0700); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:9"), root)
	remoteJourneyCreate(t, shell)
	app := shell.app
	app.composer.input.SetInput("Please read this report.")
	runAppCommand(t, app, app.beginClientFileTreeLoad())
	app.setActivity(activityFiles, true)
	m := &desktopDropCapture{App: app, t: t}
	program := tea.NewProgram(m, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case msg := <-shell.fifo:
				program.Send(msg)
			case <-done:
				return
			}
		}
	}()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.hints, []dropAction{dropCopy, dropAttach, dropOpen}) || len(m.sources) != 3 {
		t.Fatalf("wrong release targets: %v", m.hints)
	}
	copied := filepath.Join(root, "reports", filepath.Base(m.sources[0]))
	for i, path := range []string{copied, m.attachment, m.sources[2]} {
		want, err := os.ReadFile(m.sources[i])
		if err != nil || !bytes.HasPrefix(want, []byte("Crude file drop ")) {
			t.Fatal("missing source", err)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("drop %d: different file bytes: %v", i, err)
		}
		if i == 2 && (app.EditorState.Editor == nil || app.EditorState.Editor.FilePath() != path || app.EditorState.Editor.Value() != string(want)) {
			t.Fatal("last drop did not open the original in the editor")
		}
	}
}

type desktopDropCapture struct {
	captureShell
	t          *testing.T
	ready      bool
	hints      []dropAction
	sources    []string
	attachment string
}

func (m *desktopDropCapture) Init() tea.Cmd {
	m.App.viewer.configureDrops()
	return tickCmd()
}

func (m *desktopDropCapture) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && k.Code == tea.KeyF9 {
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	markCaptureReady(m.t, m.App, &m.ready)
	switch result := msg.(type) {
	case desktopPointMsg:
		m.hints = append(m.hints, result.drop.hint)
		m.sources = append(m.sources, result.drop.paths...)
	case desktopFileResult:
		if result.ref.ID != "" && slices.Contains(m.App.composer.input.ReferencedIDs(), result.ref.ID) {
			m.attachment = result.ref.FilePath
		}
	}
	return m, cmd
}
