package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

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
