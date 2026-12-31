package startup

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/filepicker"
)

func TestStartupFolderAncestors(t *testing.T) {
	m := fixture(t, &fakeStartup{}, false)
	click(t, m, openID)
	m.picker.SetDirectory(fixturePath("/first/"+strings.Repeat("long-folder/", 16)+"current"), nil)
	m.layout()
	m.View()
	r, _ := m.host.ScreenRect(filepicker.BreadcrumbID)
	for x := r.X; x < r.X+r.W; x++ {
		if m.surf.Buffer().Get(x, r.Y).Char != '…' {
			continue
		}
		send(t, m, tea.MouseClickMsg{X: x, Y: r.Y, Button: tea.MouseLeft})
		send(t, m, tea.MouseReleaseMsg{X: x, Y: r.Y, Button: tea.MouseLeft})
		if m.menu == nil {
			t.Fatal("ellipsis navigated without offering hidden folders")
		}
		m.View()
		send(t, m, tea.PasteMsg{Content: "first"})
		send(t, m, key(tea.KeyEnter))
		if m.menu != nil || m.picker.Current() != fixturePath("/first") {
			t.Fatalf("first hidden folder was not opened: %q", m.picker.Current())
		}
		return
	}
	t.Fatalf("no ellipsis at %+v: %s", r, paintText(m))
}
