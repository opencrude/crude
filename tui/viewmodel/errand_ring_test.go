package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/workspace/eventbus"
)

func TestErrandRingNativeThemeAndFallback(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.AddOrchestrator("active-agent")
	sink := make(markdownSink, 64)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.resetPictures()
	app.ApplyThemePreset("dark")
	account := &usageAccount{remaining: 72}
	app.errand.usage = headerUsage{initialized: true, accounts: []*usageAccount{account}, selected: account}
	paneJourneySize(app, 132, 40)
	app.probeTerminalImages()
	id := app.terminals.images.probeID
	app.handleTerminalImageMessage(uv.PrimaryDeviceAttributesEvent{62, 4})
	if len(contentImages(app.View())) != 0 {
		t.Fatal("published a ring before measuring cell pixels")
	}
	r := app.errandGlyphRect()
	if r.W != 3 {
		t.Fatalf("unexpected action bounds %v", r)
	}
	await := func(protocol tea.ImageProtocol, w, h int, ink ui.SemanticColor) *tea.TerminalImage {
		t.Helper()
		pumpMarkdown(t, app, sink, func() bool {
			return len(contentImages(app.View())) == 1
		})
		p := contentImages(app.View())[0]
		if p.Protocol != protocol || p.Columns != 4 || p.Rows != 3 || p.CellWidth != w || p.CellHeight != h ||
			!p.Image.Supports(protocol) || app.errandGlyphRect() != r {
			t.Fatalf("wrong native geometry or moved the star: %+v", p)
		}
		for y := range p.Rows {
			for x := range p.Columns {
				c := app.mainSurf.Buffer().Get(r.X+x, r.Y-1+y)
				if c.Content != rendering.ImagePlaceholder(p.Image.ID(), y, x) || c.FG != rendering.ImagePlaceholderColor(p.Image.ID()) || c.Width != 1 {
					t.Fatalf("placement does not match painted cell %d: %+v", x, c)
				}
			}
		}
		state := &app.images.pictures
		if state.ringSpec.Ink != app.rootHost.Tokens().Color(ink) || state.ringSpec.Percent != account.remaining {
			t.Fatalf("stale color or reading: %+v", state.ringSpec)
		}
		app.forceFrame()
		if again := contentImages(app.View()); len(again) != 1 || again[0] != p {
			t.Fatal("ordinary repaint replaced the image")
		}
		return p.Image
	}
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 10, Height: 20})
	dark := await(tea.ImageSixel, 10, 20, ui.ColorAccent2)
	app.ApplyThemePreset("light")
	if placements := contentImages(app.View()); len(placements) != 0 && placements[0].Image == dark {
		t.Fatal("previous palette remained on the first light frame")
	}
	light := await(tea.ImageSixel, 10, 20, ui.ColorAccent2)
	if light == dark {
		t.Fatal("theme change kept dark pixels")
	}
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id + 1), VirtualPlacement: true}, Payload: []byte("OK")})
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	await(tea.ImageKitty, 10, 20, ui.ColorAccent2)
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 9, Height: 19})
	account.remaining = 15
	app.forceFrame()
	await(tea.ImageKitty, 9, 19, ui.ColorWarning)
	app.probeTerminalImages()
	app.forceFrame()
	if len(contentImages(app.View())) != 0 || app.mainSurf.Buffer().Get(r.X, r.Y).Char == kitty.Placeholder {
		t.Fatal("reprobe left a stale image on the rail")
	}
	account.remaining = -1
	app.forceFrame()
	if len(contentImages(app.View())) != 0 || app.mainSurf.Buffer().Get(r.X, r.Y).Char != ' ' {
		t.Fatal("unknown usage left a ring")
	}
}
