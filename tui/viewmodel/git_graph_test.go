package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/tui/screens/gitpanel"
	"crude/workspace/eventbus"
)

func TestGitHistoryGraphNativeAndCellFallback(t *testing.T) {
	root := divergedClone(t, true)
	app := gitSyncApp(t, root)
	sink := make(markdownSink, 64)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.resetPictures()
	paneJourneySize(app, 150, 38)
	page := openTestGitLog(t, app)().(gitLogResultMsg)
	if page.err != nil {
		t.Fatal(page.err)
	}
	app.applyGitLogResult(page)
	app.probeTerminalImages()
	id := app.terminals.images.probeID
	app.handleTerminalImageMessage(uv.PrimaryDeviceAttributesEvent{62, 4})
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 10, Height: 20})
	await := func(protocol tea.ImageProtocol) {
		t.Helper()
		pumpMarkdown(t, app, sink, func() bool {
			v := app.View()
			count := 0
			for _, p := range contentImages(v) {
				if p.Rows == 1 && p.Protocol == protocol && p.Image.Supports(protocol) {
					count++
				}
			}
			return count >= 3
		})
		if !strings.Contains(bufferPlain(app.mainSurf.Buffer()), "Incoming") {
			t.Fatal("graph replaced the commit label")
		}
	}
	await(tea.ImageSixel)
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id + 1), VirtualPlacement: true}, Payload: []byte("OK")})
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	await(tea.ImageKitty)
	app.probeTerminalImages()
	app.forceFrame()
	app.View()
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "○") || !strings.Contains(text, "Local") {
		t.Fatalf("missing fallback: %s", text)
	}
	app.git.panel.SetMode(gitpanel.ModeBranches)
	app.forceFrame()
	if len(app.git.panel.AppendImagePlacements(nil)) != 0 {
		t.Fatal("hidden graph still has placements")
	}
}
