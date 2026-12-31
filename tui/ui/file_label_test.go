package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

func TestFileLabelIconFollowsLiveSettings(t *testing.T) {
	const goIcon = '\ue627'
	const path = `C:\work\src\server.go`
	th := theme.DefaultDark()
	list := NewList("files", NewTokenSet(th))
	list.SetItems([]ListItem{{ID: path, Label: "server.go", FilePath: path, Payload: path}})
	list.SetActivateAction("open-file")
	host := NewHost(th, list)
	host.Resize(24, 2)
	buf := surface.NewCellBuffer(24, 2)
	for _, cfg := range []struct{ icons, nerd bool }{
		{true, true}, {false, true}, {true, false}, {false, false}, {true, true},
	} {
		th := theme.DefaultDark()
		th.Tree.Config.ShowIcons = cfg.icons
		th.Tree.Config.UseNerdFont = &cfg.nerd
		host.SetTheme(th)
		host.Paint(buf)
		var line strings.Builder
		for x := range 24 {
			line.WriteRune(buf.Get(x, 0).Char)
		}
		if text := line.String(); !strings.Contains(text, "server.go") || strings.ContainsRune(text, goIcon) != (cfg.icons && cfg.nerd) {
			t.Fatalf("icons %v, Nerd Font %v: wrong file label %q", cfg.icons, cfg.nerd, text)
		}
	}
	host.Focus(list.ID())
	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Action == nil || result.Action.ID != "open-file" {
		t.Fatalf("file decoration changed activation identity: %+v", result.Action)
	}
	if item, ok := result.Action.Payload.(ListItem); !ok || item.ID != path || item.Payload != path {
		t.Fatalf("file decoration changed activation identity: %+v", result.Action.Payload)
	}
}

func TestFileIconLookupDoesNotAllocateAfterWarmup(t *testing.T) {
	th := theme.DefaultDark()
	nerd := true
	th.Tree.Config.UseNerdFont = &nerd
	tokens := NewTokenSet(th)
	const file = `C:\work\src\Config.JSON`
	if glyph, _ := tokens.FileIcon(file); glyph != "\ue60b" {
		t.Fatalf("file type resolution got %q; want the JSON glyph", glyph)
	}
	if allocs := testing.AllocsPerRun(100, func() { tokens.FileIcon(file) }); allocs != 0 {
		t.Fatalf("warm file icon lookup allocated %f times", allocs)
	}
}

func TestFileLinkLabelsRespectHostPathsAndEscapedReferences(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	labels := FileLabels{Paths: rendering.NewProjectPaths("/repo one"), Tokens: NewTokenSet(th)}
	for _, tc := range []struct{ target, want string }{
		{"/repo%20one/src/main.go#L8C2", "src/main.go#L8C2"},
		{"/repo one/src/main.go:8:2", "src/main.go:8:2"},
		{"/repo one/%2e%2e/main.go", "/repo one/%2e%2e/main.go"},
		{"/repo one-extra/main.go", "/repo one-extra/main.go"},
	} {
		prefix, label := labels.LinkLabel(tc.target)
		if label != tc.want || prefix != "\ue627"+fileIconGap("\ue627") {
			t.Fatalf("%q displayed %q %q", tc.target, prefix, label)
		}
	}
	const site = "https://example.test/repo/main.go"
	if prefix, label := labels.LinkLabel(site); prefix != "" || label != site {
		t.Fatal(prefix, label)
	}
}

// A file icon stands as far from its name as every other icon of a list.
func TestFileIconHasTheGapOfOtherIcons(t *testing.T) {
	nerd := true
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = &nerd
	list := NewList("rows", NewTokenSet(th))
	list.SetItems([]ListItem{{ID: "a", Label: "name.go", FilePath: "name.go"}, {ID: "b", Label: "name.go", Icon: "\uf418"}})
	host := NewHost(th, list)
	host.Resize(24, 2)
	buf := surface.NewCellBuffer(24, 2)
	host.Paint(buf)
	column := func(y int) int {
		for x := range 24 {
			if buf.Get(x, y).Char == 'n' {
				return x
			}
		}
		return -1
	}
	if file, other := column(0), column(1); file != other || file < 0 {
		t.Fatalf("the name of a file starts at column %d, beside another icon at %d", file, other)
	}
}
