package viewmodel

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/filepicker"
	"crude/tui/surface"
	"crude/tui/ui"
)

func TestFileWindowHiddenAncestors(t *testing.T) {
	app, ws := newRealShellApp(t)
	app.AddOrchestrator("root")
	app.FilePicker = filepicker.New(app.Theme)
	app.FilePicker.Open(filepath.Join(ws.RootPath, strings.Repeat("long-folder/", 15), "current"), filepicker.ModeFolder, nil)
	app.setMode(ModeFilePicker)
	app.paintShellFrame()
	fw := app.overlayHost.Window(ui.OverlayFilePicker)
	h := windowContentHost(fw)
	w, height := fw.Size()
	b := surface.NewCellBuffer(w, height)
	h.Paint(b)
	ox, oy := fw.Position()
	r, _ := h.ScreenRect(filepicker.BreadcrumbID)
	for x := r.X; x < r.X+r.W; x++ {
		if b.Get(x, r.Y).Char != '…' {
			continue
		}
		_, cmd := app.Update(tea.MouseClickMsg{X: ox + x, Y: oy + r.Y, Button: tea.MouseLeft})
		runAppCommand(t, app, cmd)
		if menu := app.LastContextMenu; menu == nil || menu.SearchPlaceholder != "Find a folder" || menu.Title != "" {
			t.Fatal("file window did not mount the hidden folder menu")
		}
		return
	}
	t.Fatalf("no ellipsis at %+v", r)
}
