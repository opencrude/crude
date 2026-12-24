package settingspages

import (
	"image"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

type catalogPictures struct {
	calls []string
	ready bool
}

func (p *catalogPictures) Picture(img rendering.MarkdownImage, cols int) (*ui.Picture, bool) {
	p.calls = append(p.calls, img.Destination)
	if !p.ready {
		return nil, true
	}
	pixels := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			pixels.Set(x, y, color.RGBA{R: 245, G: 129, A: 255})
		}
	}
	return ui.NewPicture(min(cols, 4), 2, pixels, nil), false
}

func openPublicResult(t *testing.T, model *Model, c *capabilityCatalog, entry captypes.Entry) CapabilityRequestMsg {
	t.Helper()
	model.capabilities.Sources[entry.Source] = captypes.DefaultSources()[entry.Source]
	capabilityAction(c, "show-browse")
	c.setQuery("guide")
	search := capabilityRequest(t, capabilityAction(c, "search"))
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: search.Sequence, Entries: []captypes.Entry{entry}})
	c.consumeResult()
	request := capabilityRequest(t, capabilityAction(c, "inspect"))
	if request.Action.Operation != "details" || request.Action.ID != entry.ID {
		t.Fatalf("opening a public card sent %+v", request.Action)
	}
	return request
}

func TestCatalogRichOverviewAndInstallAtBothSizes(t *testing.T) {
	for _, phone := range []bool{false, true} {
		for _, kind := range []captypes.Kind{captypes.KindSkill, captypes.KindMCP} {
			model, root, host := capabilityFixture(t, kind)
			c := root.capCatalog
			w, h := 120, 32
			if phone {
				host.SetCoarsePointer(true)
				w, h = 40, 24
			}
			pics := &catalogPictures{}
			root.SetCatalogPictures(pics)
			paintCapabilityStore(host, w, h)
			entry := captypes.Entry{ID: "new:guide", Name: "Guide kit", Kind: kind, Repository: "https://github.com/vendor/guide", Publisher: "vendor/guide", Source: captypes.SkillsDirectorySourceID, Popularity: 1291}
			if kind == captypes.KindMCP {
				entry.Source, entry.Popularity, entry.Updated = captypes.OfficialMCPRegistrySourceID, 0, "2026-03-04"
			}
			request := openPublicResult(t, model, c, entry)
			storeTextPoint(t, paintCapabilityStore(host, w, h), "Reading details")
			entry.Stars, entry.Picture = 47, "data:image/png;base64,AAAA"
			entry.Description = "Check **every result** with [a guide](https://example.test/guide)."
			entry.Document = "## Usage\n\n![chart](data:image/png;base64,BBBB)\n\n[Private](file:///etc/hosts)\n\n![secret](../secret.png)\n\n" + strings.Repeat("- Run `tests`.\n", 42) + "\nLast step."
			model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: request.Sequence, Entries: []captypes.Entry{entry}})
			c.consumeResult()
			paintCapabilityStore(host, w, h)
			if !root.CatalogPicturesReady() || len(pics.calls) != 2 {
				t.Fatalf("missing image requests, or looked up a local path: %q", pics.calls)
			}
			pics.ready = true
			buf := paintCapabilityStore(host, w, h)
			plain := bufferPlain(buf)
			if !strings.Contains(plain, "47 GitHub stars") || strings.Contains(plain, "**") || !strings.Contains(plain, "every result") || strings.Contains(plain, " installs") != (kind == captypes.KindSkill) {
				t.Fatalf("unexpected metadata or unrendered Markdown on phone=%v:\n%s", phone, plain)
			}
			if root.CatalogPicturesReady() || c.document.pending {
				t.Fatal("a completed gallery asks for another picture pass")
			}
			x, y := storeTextPoint(t, buf, "every result")
			if buf.Get(x, y).Attr&cell.AttrBold == 0 {
				t.Fatal("lost bold text")
			}
			var link, chart bool
			for _, line := range c.document.row.Native {
				if line.Media() != nil {
					chart = true
				}
				for _, span := range line.Spans {
					if span.Link.File() {
						t.Fatalf("untrusted file link: %s", span.Link.Target())
					}
					if span.Link.Target() == "https://example.test/guide" && span.Action != nil && span.Action.ID == ui.WebLinkActionID {
						link = true
					}
				}
			}
			picture, _, _ := c.document.row.Native[0].Picture()
			if !link || !chart || picture == nil {
				t.Fatalf("links=%t, chart=%t, avatar=%t", link, chart, picture != nil)
			}
			generation := c.document.row.Version
			host.Focus(c.document.ID())
			host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
			buf = paintCapabilityStore(host, w, h)
			storeTextPoint(t, buf, "Last step.")
			if generation != c.document.row.Version {
				t.Fatal("scroll rebuilt the document")
			}
			x, y = storeTextPoint(t, buf, "Install")
			review := capabilityRequest(t, host.Handle(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft}))
			if review.Action.Operation != "preview-install" || review.Action.ID != entry.ID || review.Action.Preview != nil {
				t.Fatalf("a document took the place of the install review: %+v", review.Action)
			}
		}
	}
}

func TestCatalogKeepsAvailableFactsWhenInstructionsAreMissing(t *testing.T) {
	model, root, _ := capabilityFixture(t, captypes.KindSkill)
	c := root.capCatalog
	entry := captypes.Entry{ID: "skill:guide", Kind: captypes.KindSkill, Source: captypes.SkillsDirectorySourceID, Name: "Guide kit", Repository: "https://github.com/example/guide", Popularity: 131}
	request := openPublicResult(t, model, c, entry)
	entry.Stars, entry.Picture = 17, "data:image/png;base64,AAAA"
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: request.Sequence, Entries: []captypes.Entry{entry}})
	c.consumeResult()
	got := c.entry()
	message, _ := c.notice()
	if got.Picture != entry.Picture || got.Stars != 17 || got.Popularity != 131 || !strings.Contains(message, "Open the repository") {
		t.Fatalf("partial facts or recovery action missing: stars=%d installs=%d notice=%q", got.Stars, got.Popularity, message)
	}
}

func TestCatalogDetailsCannotDelayOrReplaceInstall(t *testing.T) {
	model, root, _ := capabilityFixture(t, captypes.KindSkill)
	c := root.capCatalog
	entry := captypes.Entry{ID: "skill:guide", Kind: captypes.KindSkill, Source: captypes.SkillsDirectorySourceID, Name: "Guide kit", Repository: "https://github.com/example/guide"}
	details := openPublicResult(t, model, c, entry)
	review := capabilityRequest(t, capabilityAction(c, "install"))
	if review.Supersedes != details.Sequence || review.Action.Operation != "preview-install" {
		t.Fatal("Install waited for optional information")
	}
	entry.Description = "late info"
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: details.Sequence, Entries: []captypes.Entry{entry}})
	c.consumeResult()
	if strings.Contains(c.document.text, "late info") || model.capabilityPending == nil || model.capabilityPending.Operation != "preview-install" {
		t.Fatal("stale details replaced the current request")
	}
}

func TestCatalogBackCancelsDetailsEvenBeforeDispatch(t *testing.T) {
	model, root, _ := capabilityFixture(t, captypes.KindSkill)
	c := root.capCatalog
	entry := captypes.Entry{ID: "directory:guide", Kind: c.kind, Source: captypes.SkillsDirectorySourceID, Name: "Guide", Repository: "https://github.com/example/guide"}
	read := openPublicResult(t, model, c, entry)
	if !read.CurrentDetails() {
		t.Fatal("lost the active detail request")
	}
	cancel := capabilityRequest(t, c.back())
	if cancel.Supersedes != read.Sequence || cancel.Sequence != 0 || read.CurrentDetails() || model.capabilityPending != nil || !c.browsing() {
		t.Fatal("Back did not release this exact detail read")
	}
}

func TestCatalogLargeDocumentCoalescesReplacementsAndPictureCompletion(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindSkill)
	c, d := root.capCatalog, root.capCatalog.document
	pics := &catalogPictures{}
	root.SetCatalogPictures(pics)
	var work []func() *CatalogLayout
	root.SetCatalogScheduler(func(run func() *CatalogLayout) { work = append(work, run) })
	capabilityAction(c, "inspect")
	request := capabilityRequest(t, openCapabilityTab(c, pageInstructions))
	large := strings.Repeat("- This is an instruction.\n", 800)
	completeCapability(model, c, request, "# First document\n\n"+large)
	paintCapabilityStore(host, 100, 24)
	for _, w := range []int{120, 104, 90, 110} {
		paintCapabilityStore(host, w, 24)
	}
	if len(work) != 1 || !strings.Contains(d.TextValue(), "Reading") {
		t.Fatal("resizing queued overlapping work or blocked on the document")
	}
	// Deliver an old width after the most recent resize.
	if !root.ApplyCatalogLayout(work[0]()) {
		t.Fatal("the latest width lost its turn")
	}
	paintCapabilityStore(host, 110, 24)
	if len(work) != 2 || strings.Contains(d.TextValue(), "First document") {
		t.Fatal("the stale width was published")
	}
	// Replace the text and theme before the second command runs.
	c.preview[c.fileKey("SKILL.md")] = capabilityPreview{action: request.Action, content: "# Second document\n\n![chart](data:image/png;base64,AAAA)\n\n" + large}
	c.syncReader()
	root.SetTokens(ui.NewTokenSet(ui.LightTheme()))
	paintCapabilityStore(host, 110, 24)
	old := work[1]()
	if !old.cancelled.Load() || !root.ApplyCatalogLayout(old) {
		t.Fatal("accepted obsolete reader work")
	}
	paintCapabilityStore(host, 110, 24)
	if len(work) != 3 {
		t.Fatalf("latest request count %d", len(work))
	}
	// The picture can finish after the worker reads it but before the
	// result reaches Update. No second event will wake this document.
	firstPass := work[2]()
	if !firstPass.pending {
		t.Fatal("missing initial picture request")
	}
	pics.ready = true
	root.CatalogPicturesReady()
	root.ApplyCatalogLayout(firstPass)
	paintCapabilityStore(host, 110, 24)
	if len(work) != 4 {
		t.Fatal("lost early picture completion")
	}
	root.ApplyCatalogLayout(work[3]())
	screen := bufferPlain(paintCapabilityStore(host, 110, 24))
	if !strings.Contains(screen, "Second document") || strings.Contains(screen, "First document") || d.pending || len(work) != 4 {
		t.Fatalf("the latest document did not settle:\n%s", screen)
	}
	if root.ApplyCatalogLayout(firstPass) {
		t.Fatal("accepted a duplicate result")
	}
}
