package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/window"
	"crude/workspace/eventbus"
	"crude/workspace/gitrepo"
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

func TestGitChangeBandsFollowVisibleReview(t *testing.T) {
	app := newFullTestApp(t)
	sink := make(markdownSink, 64)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.resetPictures()
	paneJourneySize(app, 150, 38)
	review := app.openGitReviewTab(window.Resource{Kind: window.ResourceGitReview, ID: "bands"}, "review.txt")
	before := "first\nold title\nshared\nlast\n"
	after := "first\nnew title\nshared\n" + strings.Repeat("inserted\n", 15) + "last\n"
	files := gitdiff.PrepareComparisons([]gitrepo.Comparison{{Path: "review.txt", Before: []byte(before), After: []byte(after), BeforePresent: true, AfterPresent: true}})
	review.screen.ShowCommitFile(gitrepo.CommitSummary{Hash: "abc"}, files)
	app.activateGitReviewTab(review)
	app.probeTerminalImages()
	id := app.terminals.images.probeID
	app.handleTerminalImageMessage(uv.PrimaryDeviceAttributesEvent{62, 4})
	app.handleTerminalImageMessage(uv.CellSizeEvent{Width: 10, Height: 20})
	await := func(protocol tea.ImageProtocol) {
		t.Helper()
		pumpMarkdown(t, app, sink, func() bool {
			frame := app.View()
			placements := review.screen.Document().AppendImagePlacements(nil)
			if len(placements) != 1 {
				return false
			}
			for _, p := range contentImages(frame) {
				if p.Image == placements[0].Image && p.Protocol == protocol && p.Image.Supports(protocol) && p.Rows > 1 && p.Columns > 1 {
					return true
				}
			}
			return false
		})
		if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "old title") || !strings.Contains(text, "new title") {
			t.Fatal("a change band covered the source")
		}
	}
	await(tea.ImageSixel)
	paneJourneySize(app, 48, 20)
	app.View()
	if len(review.screen.Document().AppendImagePlacements(nil)) != 0 {
		t.Fatal("narrow comparison retained a native divider")
	}
	paneJourneySize(app, 135, 35)
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id + 1), VirtualPlacement: true}, Payload: []byte("OK")})
	app.handleTerminalImageMessage(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(id)}, Payload: []byte("OK")})
	await(tea.ImageKitty)
	app.probeTerminalImages()
	app.forceFrame()
	app.View()
	if len(review.screen.Document().AppendImagePlacements(nil)) != 0 {
		t.Fatal("native divider outlived its graphics capability")
	}
}
