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
	_, h, buf := testScreen(t, 120, 36, []projectstore.Info{{ID: "alpha", ProjectName: "alpha", ProjectDir: "/projects/alpha", SessionCount: 2}})
	h.Paint(buf)
	text := bufferText(buf)
	t.Logf("launcher cell projection:\n%s", text)
	for _, label := range []string{"What do you want to do in current?", "Main Agent", "New workspace", "Terminal", "Git", "Try", "Workspaces", "alpha", "2 sessions"} {
		if !strings.Contains(text, label) {
			t.Fatalf("missing %q", label)
		}
	}
	uitest.CheckGolden(t, "launcher_dark_120x36", buf)
}

func TestSetDataExcludesCurrentWorkspaceFromRecent(t *testing.T) {
	// Goldens must not depend on the terminal detected on the test host.
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	s := New(th)
	current := filepath.FromSlash("/projects/current")
	s.SetData(current, []projectstore.Info{{ID: projectstore.ID(current), ProjectDir: current}, {ID: "other", ProjectDir: "/projects/other"}})
	if got, _ := s.ActionRows("/projects/other"); len(s.infos) != 1 || len(got) != 1 || got[0].Name != "other" {
		t.Fatalf("workspaces %+v of %d", got, len(s.infos))
	}
}
func TestWorkspaceNamesNeverShowOpaqueHashes(t *testing.T) {
	_, _, buf := testScreen(t, 120, 30, []projectstore.Info{{ID: "84db4726b4a4528b", ProjectDir: "/projects/readable-name"}})
	if text := bufferText(buf); !strings.Contains(text, "readable-name") || strings.Contains(text, "84db4726b4a4528b") {
		t.Fatal(text)
	}
}
