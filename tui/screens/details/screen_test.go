package details

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestDetailsColumn(t *testing.T) {
	for _, width := range []int{28, 36} {
		for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultHighContrast()} {
			for _, font := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d/font=%v", width, font), func(t *testing.T) {
					th.Tree.Config.UseNerdFont = new(font)
					tokens := ui.NewTokenSet(th)
					s := New(tokens)
					data := Data{
						Title: "تقارير المشروع وتقارير العمل المرتبطة به", Icon: ui.WorkspaceIcon.ForFont(font), Subtitle: "Workspace",
						Groups: []Group{
							{Rows: []Row{
								{ID: "folder", Label: "Folder", Value: "~/personal-projects/a-long-folder/work", Path: true, Action: true},
								{ID: "branch", Label: "Branch", Value: "release candidate for a stable build", Action: true},
							}},
							{Rows: []Row{{ID: "settings", Label: "Workspace settings", Icon: ui.SettingsIcon.ForFont(font), Action: true}}},
						},
					}
					s.SetData(data)
					h := ui.NewHost(th, s)
					h.Resize(width, 18)
					h.Layout()
					h.Focus(ListID)
					paint := func(height int) []string {
						b := surface.NewCellBuffer(width, height)
						h.Paint(b)
						var lines []string
						for y := range height {
							var row strings.Builder
							for x := range width {
								c := b.Get(x, y)
								if c.Width > 0 {
									row.WriteRune(c.Char)
								}
							}
							lines = append(lines, row.String())
						}
						return lines
					}
					lines := paint(18)
					body := strings.Join(lines, "\n")
					for _, want := range []string{"Workspace settings", "~/", "work", "…", "Branch", "candidate", "stable"} {
						if !strings.Contains(body, want) {
							t.Fatalf("missing %q in %s", want, body)
						}
					}
					if len(s.title) < 2 || len(s.title) > 3 {
						t.Fatal(body)
					}
					if !font && !strings.Contains(lines[0], "×") {
						t.Fatal(lines[0])
					}
					if !strings.Contains(data.Text(), "Folder: ~/personal-projects/a-long-folder/work") || strings.Contains(data.Text(), "settings") {
						t.Fatal(data.Text())
					}
					for y, line := range lines {
						if strings.Contains(line, "Branch") {
							res := h.Handle(tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
							if res.Action == nil || res.Action.ID != ActionOpen || res.Action.Payload.(ui.VirtItem).ID != "branch" {
								t.Fatal(res.Action)
							}
							h.Handle(tea.MouseReleaseMsg{X: 5, Y: y, Button: tea.MouseLeft})
						}
					}
					h.Resize(width, 6)
					h.Layout()
					h.Focus(ListID)
					h.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
					short := paint(6)
					if s.list.Scroll().Offset() == 0 || !strings.Contains(strings.Join(short, "\n"), "Workspace settings") || strings.TrimSpace(short[0]) == "" {
						t.Fatal(short)
					}
					if res := h.Handle(tea.KeyPressMsg{Code: tea.KeySpace}); res.Action == nil || res.Action.Payload.(ui.VirtItem).ID != "settings" {
						t.Fatal(res.Action)
					}
					h.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
					if row, ok := s.list.Selected(); !ok || row.ID != "folder" {
						t.Fatal(row)
					}
				})
			}
		}
	}
}

func TestPlainValueCanBeSelectedAndCopied(t *testing.T) {
	th := theme.DefaultDark()
	screen := New(ui.NewTokenSet(th))
	screen.SetData(Data{Title: "Project", Groups: []Group{{Rows: []Row{{ID: "value", Label: "Name", Value: "alpha"}}}}})
	h := ui.NewHost(th, screen)
	h.SetPointerTextSelection(true)
	var copied string
	h.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	h.Resize(28, 6)
	h.Layout()
	h.Paint(surface.NewCellBuffer(28, 6))
	for _, msg := range []tea.Msg{
		tea.MouseClickMsg{X: 8, Y: 1, Button: tea.MouseLeft},
		tea.MouseMotionMsg{X: 12, Y: 1, Button: tea.MouseLeft},
		tea.MouseReleaseMsg{X: 12, Y: 1, Button: tea.MouseLeft},
	} {
		if result := h.Handle(msg); result.Action != nil {
			t.Fatalf("drag activated %s", result.Action.ID)
		}
	}
	if result := h.HandlePointerTextSelectionKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); !result.Handled || copied != "alpha" {
		t.Fatalf("copied %q", copied)
	}
}
