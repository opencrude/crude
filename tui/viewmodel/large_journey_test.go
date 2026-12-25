package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/text/fileindex"
	"crude/tui/filetree"
	"crude/tui/largetext"
)

// Run the same journey on real gigabyte files with CRUDE_LARGE_GIB=1.
// A count of successful requests is not evidence that the landing painted.
func TestLargeRenderedFileJourney(t *testing.T) {
	for _, tc := range []struct {
		ext, line string
		syntax    fileindex.Syntax
	}{
		{"md", "## Atlas\n\nMaps and **bold** text.\n\n", largetext.Markdown},
		{"typ", "= Atlas\n\nMaps and *bold* text.\n\n", largetext.Typst},
		{"go", "func sample() { println(\"Atlas\") }\n", largetext.Plain},
		{"txt", "Atlas: a complete line of the survey.\n", largetext.Plain},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "survey."+tc.ext)
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			chunk := []byte(strings.Repeat(tc.line, (1<<20)/len(tc.line)))
			count := 21
			if os.Getenv("CRUDE_LARGE_GIB") == "1" {
				count = 1026
			}
			for range count {
				if _, err = f.Write(chunk); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.WriteString("\nFinal destination\n"); err != nil {
				t.Fatal(err)
			}
			if err = f.Close(); err != nil {
				t.Fatal(err)
			}
			shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root)
			m := shell.app
			paneJourneySize(m, 110, 30)
			started := time.Now()
			largeKey(t, m, filetree.FileSelectedMsg{Path: path})
			runAppCommand(t, m, m.drainLiveEditorCommands())
			s := m.activeLargeView()
			if s == nil || s.Doc().Syntax() != tc.syntax {
				t.Fatalf("missing %s viewer", tc.ext)
			}
			if got := largeText(m, s); !strings.Contains(got, "Atlas") || strings.Contains(got, "*bold*") {
				t.Fatalf("first view not rendered: %.220s", got)
			}
			opened := time.Since(started)
			started = time.Now()
			largeKey(t, m, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
			remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 15*time.Second, func() bool { return strings.Contains(largeText(m, s), "Final destination") })
			jumped := time.Since(started)
			paneJourneySize(m, 48, 14)
			if !strings.Contains(largeText(m, s), "Final destination") {
				t.Fatal("resize lost EOF")
			}
			s.GoToPercent(50)
			remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 15*time.Second, func() bool {
				_ = m.View()
				_, at := s.Doc().Caret()
				return !s.Doc().Loading() && at == s.Doc().Len()/2
			})
			before := s.Live().WindowTop()
			body, ok := m.screenRectOf(s.Live().ID())
			if !ok {
				t.Fatal("large view was not mounted")
			}
			started = time.Now()
			for range 40 {
				largeKey(t, m, tea.MouseWheelMsg{X: body.X + body.W/2, Y: body.Y + body.H/2, Button: tea.MouseWheelDown})
				_ = m.View()
			}
			scroll := time.Since(started)
			if s.Live().WindowTop() <= before || s.Dirty() {
				t.Fatal("wheel did not advance through clean text")
			}
			t.Logf("%d bytes: tree to first frame %v, Ctrl+End to final frame %v, 40 wheel+view updates %v", s.Doc().Len(), opened, jumped, scroll)
		})
	}
}

func TestGrowingLogPreservesPositionAndDirtyText(t *testing.T) {
	root := t.TempDir()
	t.Run("external", func(t *testing.T) {
		growingLogJourney(t, root, filepath.Join(t.TempDir(), "events.log"))
	})
	t.Run("ignored", func(t *testing.T) {
		syncGit(t, root, "init", "-b", "main")
		if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("logs/\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "logs"), 0700); err != nil {
			t.Fatal(err)
		}
		syncGit(t, root, "check-ignore", "logs/events.log")
		growingLogJourney(t, root, filepath.Join(root, "logs", "events.log"))
	})
}

func growingLogJourney(t *testing.T, root, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Repeat("sample line\r\nfrom device: one two three\r\n", 500000)+"last marker\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root)
	m := shell.app
	// Tick drives both the disk probe and first-run prompts. This fixture
	// stays in restricted mode and has already dismissed the trust prompt.
	m.onboarding.trust.askedOwner, m.onboarding.trust.askedGen = m.ws, m.workspaces.switchGen.Load()
	largeKey(t, m, filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, m, m.drainLiveEditorCommands())
	s := m.activeLargeView()
	if s == nil {
		t.Fatal("no log tab")
	}
	wait := func(ready func() bool) {
		var last time.Time
		remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 12*time.Second, func() bool {
			if time.Since(last) > 250*time.Millisecond {
				last = time.Now()
				_, _ = m.Update(TickMsg(last))
			}
			return ready()
		})
	}
	writer, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	appendLine := func(text string) {
		if _, err := writer.WriteString(text + "\r\n"); err != nil {
			t.Fatal(err)
		}
		if err := writer.Sync(); err != nil {
			t.Fatal(err)
		}
		_, _ = m.Update(TickMsg(time.Now()))
	}
	s.GoToPercent(50)
	wait(func() bool { _ = m.View(); return !s.Doc().Loading() && s.Place().Top > s.Doc().Len()/3 })
	original := s.Place()
	appendLine("new event")
	wait(func() bool {
		_ = m.View()
		return s.Doc().Len() > original.Length && !s.Doc().Loading() && s.Place().Top == original.Top
	})
	largeKey(t, m, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	wait(func() bool { return strings.Contains(largeText(m, s), "new event") })
	appendLine("latest event")
	wait(func() bool { return strings.Contains(largeText(m, s), "latest event") })
	largeKey(t, m, tea.PasteMsg{Content: "local draft"})
	if !s.Dirty() {
		t.Fatal("not dirty")
	}
	appendLine("external event")
	wait(func() bool { return strings.Contains(ansi.Strip(m.View().RenderContent()), "File changed on disk") })
	if !s.Dirty() || !strings.Contains(largeText(m, s), "local draft") {
		t.Fatal("reload lost draft")
	}
	largeKey(t, m, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl | tea.ModShift})
	diff := m.activeLocalDiff()
	if diff == nil {
		t.Fatal("no section comparison")
	}
	wait(func() bool { return !diff.screen.Loading() })
	comp := diff.screen.Comparison()
	if !strings.Contains(comp.Before, "external event") || !strings.Contains(comp.After, "local draft") || diff.screen.Resolvable() || !s.Dirty() {
		t.Fatal("section comparison did not preserve both versions")
	}
}

func TestMixedLengthRangeFind(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "mixed.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	line := "sensor A\r\nrow 2 with detail and variable lengths: 29\r\n会話 🌱\n"
	chunk := []byte(strings.Repeat(line, (1<<20)/len(line)))
	count := 35
	if os.Getenv("CRUDE_LARGE_GIB") == "1" {
		count = 2050
	}
	for range count {
		if _, err = f.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	const marker = "ExactTailMarker"
	if _, err = f.WriteString(marker + "\r\n"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	m := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root)
	largeKey(t, m.app, filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, m.app, m.app.drainLiveEditorCommands())
	s := m.app.activeLargeView()
	if s == nil {
		t.Fatal("missing file")
	}
	_ = m.app.View()
	largeKey(t, m.app, tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	largeKey(t, m.app, tea.PasteMsg{Content: marker})
	start := time.Now()
	largeKey(t, m.app, tea.KeyPressMsg{Code: tea.KeyEnter})
	remoteJourneyUntilWithin(t, []remoteJourneyShell{m}, 45*time.Second, func() bool {
		a, c := s.Doc().Caret()
		return c-a == int64(len(marker)) && a == int64(len(chunk)*count) && strings.Contains(largeText(m.app, s), marker)
	})
	t.Logf("connected Find to last match, %d bytes: %v", s.Doc().Len(), time.Since(start))
}

func TestHalfGiBSingleLineExplore(t *testing.T) {
	if os.Getenv("CRUDE_LARGE_GIB") != "1" {
		t.Skip("set CRUDE_LARGE_GIB=1 for the half-GiB disk workload")
	}
	root := t.TempDir()
	path := filepath.Join(root, "one-line.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	block := []byte(strings.Repeat("0123456789abcdef", 1<<16))
	for range 512 {
		if _, err = f.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.WriteString("TAIL"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://unused.invalid"), root)
	m := shell.app
	paneJourneySize(m, 90, 25)
	largeKey(t, m, filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, m, m.drainLiveEditorCommands())
	s := m.activeLargeView()
	if s == nil {
		t.Fatal("did not open minified text")
	}
	_ = m.View()
	s.GoToPercent(50)
	wait := func(ready func() bool) {
		remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 15*time.Second, ready)
	}
	wait(func() bool { _ = m.View(); return !s.Doc().Loading() && s.Place().Top > 250<<20 })
	body, ok := m.screenRectOf(s.Live().ID())
	if !ok {
		t.Fatal("missing viewer")
	}
	top := s.Place().Top
	begin := time.Now()
	for range 160 {
		largeKey(t, m, tea.MouseWheelMsg{X: body.X + 5, Y: body.Y + 3, Button: tea.MouseWheelDown})
		_ = m.View()
		if s.Doc().Loading() {
			wait(func() bool { _ = m.View(); return !s.Doc().Loading() })
		}
	}
	if s.Place().Top <= top+16384 {
		t.Fatalf("wheel stopped at edge: %d → %d", top, s.Place().Top)
	}
	t.Logf("160 wheel/paint updates: %v", time.Since(begin))
	largeKey(t, m, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	wait(func() bool { return strings.Contains(largeText(m, s), "TAIL") })
}
