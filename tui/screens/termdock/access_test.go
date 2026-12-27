package termdock

import (
	"strings"
	"testing"

	"crude/tui/screens/shellterm"
	"crude/tui/theme"
	"crude/workspace/terminalruntime"
)

// The tab of an administrator terminal shows its name whole. The rights are an
// icon, or a short word where the font has no icons.
func TestTabShowsRightsWithoutHidingTheName(t *testing.T) {
	for _, tc := range []struct {
		nerd bool
		info terminalruntime.Info
		want string
	}{
		{true, terminalruntime.Info{ID: "a", Number: 2, Access: true, HostWindows: true}, "Terminal 2"},
		{false, terminalruntime.Info{ID: "a", Number: 2, Access: true, HostWindows: true}, "Admin: Terminal 2"},
		{false, terminalruntime.Info{ID: "a", Number: 12, Access: true}, "Root: Terminal 12"},
		{true, terminalruntime.Info{ID: "a", Name: "Backup", Number: 3, Access: true, Account: "yusuf"}, "Backup"},
		{true, terminalruntime.Info{ID: "a", Number: 1}, "Terminal 1"},
	} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &tc.nerd
		dock := New(th)
		screen := shellterm.New(th, tc.info.ID, "")
		screen.SetInfo(tc.info)
		dock.Mount(tc.info.ID, screen)
		item := dock.tabItems()[0]
		if item.Label != tc.want || strings.Contains(item.Label, "…") || (item.Icon != "") != (tc.nerd && tc.info.Access) {
			t.Errorf("nerd=%v %+v: label %q icon %q", tc.nerd, tc.info, item.Label, item.Icon)
		}
		if name := screen.EditableName(); strings.Contains(name, "Admin") || strings.Contains(name, "Root") {
			t.Errorf("a rename would start with the rights: %q", name)
		}
	}
}
