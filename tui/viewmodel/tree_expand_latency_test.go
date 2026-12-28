package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// Expanding a folder through the real core link is instant: the directory
// read, the reply and the install together stay far under one frame budget
// of human perception. The user saw 800 ms; the ceiling is 100 ms.
func TestConnectedTreeFolderExpandIsInstant(t *testing.T) {
	root := t.TempDir()
	for i := range 6 {
		dir := filepath.Join(root, fmt.Sprintf("pkg%d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for j := range 40 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.go", j)), []byte("package p\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	shells := []remoteJourneyShell{shell}
	runAppCommand(t, shell.app, shell.app.beginClientFileTreeLoad())
	model := shell.app.Tree.Model
	remoteJourneyUntil(t, shells, func() bool { return model.NodeByPath(filepath.Join(root, "pkg0")) != nil })
	// Time what the person waits for. A background read that the shell only
	// schedules for later, such as after a file change, is not part of it.
	results := make(chan tea.Msg, 256)
	run := func(cmd tea.Cmd) {
		if cmd != nil {
			go func() { results <- cmd() }()
		}
	}
	deadline := time.After(30 * time.Second)
	var worst time.Duration
	for i := range 6 {
		dir := filepath.Join(root, fmt.Sprintf("pkg%d", i))
		start := time.Now()
		run(model.ToggleExpand(dir))
		for node := model.NodeByPath(dir); node == nil || node.Children == nil || node.Loading; node = model.NodeByPath(dir) {
			var msg tea.Msg
			select {
			case msg = <-results:
			case msg = <-shell.fifo:
			case <-deadline:
				t.Fatal("the folder did not open")
			}
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, cmd := range batch {
					run(cmd)
				}
			} else if msg != nil {
				_, next := shell.app.Update(msg)
				run(next)
			}
		}
		worst = max(worst, time.Since(start))
	}
	t.Logf("worst folder expand: %s", worst)
	if worst > 100*time.Millisecond {
		t.Fatalf("expanding a folder took %s, want under 100ms", worst)
	}
}
