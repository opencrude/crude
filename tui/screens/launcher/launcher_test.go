package launcher

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/uitest"
	"crude/workspace/projectstore"
)

func testScreen(t *testing.T, width, height int, workspaces []projectstore.Info) (*Screen, *ui.Host, *surface.CellBuffer) {
	t.Helper()
	// Goldens must not depend on the terminal detected on the test host.
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	s := New(th)
	current := "/projects/current"
	if runtime.GOOS == "windows" {
		current = `C:\projects\current`
	}
	s.SetData(current, workspaces)
	h := ui.NewHost(th, s)
	s.SetFocusHost(h)
	h.Resize(width, height)
	h.Layout()
	s.SyncFocus()
	buf := surface.NewCellBuffer(width, height)
	h.Paint(buf)
	return s, h, buf
}

func bufferText(buf *surface.CellBuffer) string {
	rows := make([]string, buf.Height())
	for y := 0; y < buf.Height(); y++ {
		var b strings.Builder
		for x := 0; x < buf.Width(); x++ {
			ch := buf.Get(x, y).Char
			if ch == 0 {
				ch = ' '
			}
			b.WriteRune(ch)
		}
		rows[y] = b.String()
	}
	return strings.Join(rows, "\n")
}

func TestPaintGoldenCellBufferContract(t *testing.T) {
	_, h, buf := testScreen(t, 110, 16, []projectstore.Info{{ID: "alpha", ProjectName: "alpha", ProjectDir: "/projects/alpha", SessionCount: 2}})
	h.Paint(buf)
	text := bufferText(buf)
	for _, label := range []string{"New Session", "New workspace", "Recent workspaces", "alpha", "Skills", "MCP"} {
		if !strings.Contains(text, label) {
			t.Fatalf("missing %q:\n%s", label, text)
		}
	}
	t.Logf("launcher cell projection:\n%s", text)
	uitest.CheckGolden(t, "launcher_dark_110x16", buf)
}
func TestLauncherCompositionKeepsOriginalActionsAndRightPane(t *testing.T) {
	s, _, buf := testScreen(t, 120, 32, manyWorkspaces(6))
	if s.newSession.Bounds() != (ui.Rect{W: 118, H: 4}) || s.openWorkspace.Bounds() != (ui.Rect{Y: 5, W: 40, H: 4}) {
		t.Fatal("wide action layout lost full-width New Session or left-column New workspace")
	}
	text := bufferText(buf)
	for _, absent := range []string{"WORKSPACE", "Start a fresh conversation", "Settings", "Command Palette", "Help", "SHORTCUTS", "0 sessions"} {
		if strings.Contains(text, absent) {
			t.Fatalf("redundant content %q:\n%s", absent, text)
		}
	}
	r := s.list.Bounds()
	line := strings.Split(text, "\n")[r.Y]
	if r.X <= s.skills.Bounds().X+s.skills.Bounds().W || !strings.Contains(line, "ws-00") || strings.Contains(line, "ws-01") {
		t.Fatalf("recent entries must stay in the right pane: %s", line)
	}
	for _, width := range []int{40, 60} {
		screen, _, _ := testScreen(t, width, 24, manyWorkspaces(3))
		if screen.list.Bounds().W < width-5 {
			t.Fatalf("narrow collection squeezed: %+v", screen.list.Bounds())
		}
	}
}

func TestWorkspaceActivityCountsKeepGlyphsAfterDigits(t *testing.T) {
	s, host, buf := testScreen(t, 120, 32, []projectstore.Info{{ID: "peer", ProjectName: "Peer", ProjectDir: "/projects/peer"}})
	s.SetWorkspaceActivity(map[string]projectstore.Activity{
		"peer": {
			Agents:    projectstore.ActivityCount{Observed: true, Value: 12},
			Terminals: projectstore.ActivityCount{Observed: true, Value: 3},
			Unsaved:   projectstore.ActivityCount{Observed: true, Value: 112},
		},
	})
	for _, step := range []struct {
		nerd bool
		want string
	}{{true, "12\U000f06a9 3\uea85 99+\uf040"}, {false, "12A 3T 99+U"}} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &step.nerd
		host.SetTheme(th)
		host.Layout()
		host.Paint(buf)
		if !strings.Contains(bufferText(buf), step.want) {
			t.Fatalf("missing compact workspace counts %q:\n%s", step.want, bufferText(buf))
		}
	}
}

func TestSetDataExcludesCurrentWorkspaceFromRecent(t *testing.T) {
	// Goldens must not depend on the terminal detected on the test host.
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	s := New(th)
	current := filepath.FromSlash("/projects/current")
	s.SetData(current, []projectstore.Info{{ID: projectstore.ID(current), ProjectDir: current}, {ID: "other", ProjectDir: "/projects/other"}})
	if got, _ := s.ActionRows("/projects/other"); s.TotalItems() != 3 || len(got) != 1 || got[0].Name != "other" {
		t.Fatalf("recent=%+v, items=%d", got, s.TotalItems())
	}
}
func TestWorkspaceNamesNeverShowOpaqueHashes(t *testing.T) {
	_, _, buf := testScreen(t, 120, 30, []projectstore.Info{{ID: "84db4726b4a4528b", ProjectDir: "/projects/readable-name"}})
	if text := bufferText(buf); !strings.Contains(text, "readable-name") || strings.Contains(text, "84db4726b4a4528b") {
		t.Fatal(text)
	}
}
