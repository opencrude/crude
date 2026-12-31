package settingspages

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

func paintCapabilityStore(host *ui.Host, width, height int) *surface.CellBuffer {
	host.Resize(width, height)
	host.MarkLayout()
	host.Layout()
	buffer := surface.NewCellBuffer(width, height)
	host.Paint(buffer)
	return buffer
}

func storeTextPoint(t *testing.T, buffer *surface.CellBuffer, text string) (int, int) {
	t.Helper()
	for row := 0; row < buffer.Height(); row++ {
		var line strings.Builder
		for col := 0; col < buffer.Width(); col++ {
			char := buffer.Get(col, row).Char
			if char == 0 {
				char = ' '
			}
			line.WriteRune(char)
		}
		if index := strings.Index(line.String(), text); index >= 0 {
			return len([]rune(line.String()[:index])), row
		}
	}
	t.Fatalf("%q missing from painted store:\n%s", text, bufferPlain(buffer))
	return 0, 0
}

func TestCapabilityStoreInstallsExactlyTheReviewedCard(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindSkill)
	model.capabilities.Sources["community"] = captypes.SourceConfig{ID: "community", Name: "Community", Kind: "skill-registry", Trusted: true, Scope: captypes.ScopeApplication}
	catalog := root.capCatalog
	x, y := storeTextPoint(t, paintCapabilityStore(host, 130, 36), "Browse")
	if result := host.Handle(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft}); result.Cmd != nil || !catalog.browsing() {
		t.Fatal("Browse without a search made a request or did not open")
	}
	host.Handle(tea.MouseReleaseMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	if text := bufferPlain(paintCapabilityStore(host, 130, 36)); !strings.Contains(text, "Find a skill") || !strings.Contains(text, "[ testing ]") {
		t.Fatalf("an empty store does not say how to start:\n%s", text)
	}
	x, y = storeTextPoint(t, paintCapabilityStore(host, 130, 36), "[ testing ]")
	idea := capabilityRequest(t, host.Handle(tea.MouseClickMsg{X: x + 2, Y: y, Button: tea.MouseLeft}))
	host.Handle(tea.MouseReleaseMsg{X: x + 2, Y: y, Button: tea.MouseLeft})
	if idea.Action.Operation != "discover" || idea.Action.Query != "testing" || catalog.filter.Value() != "testing" {
		t.Fatalf("a suggested search did not start: %+v", idea.Action)
	}
	catalog.setQuery("guide")
	request := capabilityRequest(t, capabilityAction(catalog, "search"))
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: request.Sequence, Entries: []captypes.Entry{
		{ID: "vendor:guide", Kind: captypes.KindSkill, Name: "Guide", Source: "vendor"},
		{ID: "community:new", Kind: captypes.KindSkill, Name: "New guide", Publisher: "maintainer/repository", Description: "Review and improve a working application", Source: "community"},
	}})
	catalog.consumeResult()
	buffer := paintCapabilityStore(host, 130, 36)
	if len(catalog.store.Items()) != 2 || !catalog.tabs.Bounds().Empty() {
		t.Fatal("the store does not have one card for each skill")
	}
	storeTextPoint(t, buffer, "Review and improve a working application")
	storeTextPoint(t, buffer, "2 results")
	x, y = storeTextPoint(t, buffer, "[ Install ]")
	for i, item := range catalog.store.Items() {
		if item.ID == "community:new" {
			catalog.store.SelectIndex(i)
		}
	}
	host.Focus(catalog.store.ID())
	host.Handle(tea.MouseMotionMsg{X: x + 2, Y: y})
	hovered := paintCapabilityStore(host, 130, 36)
	if hovered.Get(x, y).BG != catalog.tokens.Color(ui.ColorHover) ||
		hovered.Get(x-1, y).BG == catalog.tokens.Color(ui.ColorHover) {
		t.Fatal("the selected card did not highlight only its Install button")
	}
	host.Handle(tea.MouseMotionMsg{X: x - 1, Y: y})
	if paintCapabilityStore(host, 130, 36).Get(x, y).BG == catalog.tokens.Color(ui.ColorHover) {
		t.Fatal("the card text retained the Install button's hover state")
	}
	catalog.store.SelectIndex(0)
	result := host.Handle(tea.MouseClickMsg{X: x + 2, Y: y, Button: tea.MouseLeft})
	request = capabilityRequest(t, result)
	if request.Action.ID != "community:new" || request.Action.Operation != "preview-install" {
		t.Fatalf("inline button acted on the selected neighbor: %+v", request.Action)
	}
	preview := captypes.AcquisitionPreview{ID: "community:new", Kind: captypes.KindSkill, Scope: captypes.ScopeApplication, Operation: "install", Candidate: captypes.Entry{ID: "community:new", Name: "New guide", Version: "exact-revision"}, Token: "reviewed-preimage"}
	encoded, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	completeCapability(model, catalog, request, string(encoded))
	if text := bufferPlain(paintCapabilityStore(host, 130, 36)); catalog.detailPage != pageReview || !strings.Contains(text, "Install New guide") || !strings.Contains(text, "exact-revision") {
		t.Fatalf("inline install bypassed its immutable preview:\n%s", text)
	}
	request = capabilityRequest(t, capabilityAction(catalog, "confirm-acquisition"))
	if request.Action.Preview == nil || request.Action.Preview.Token != "reviewed-preimage" {
		t.Fatal("confirmation lost exact preview")
	}
	snapshot := model.capabilitySnapshot
	snapshot.Generation++
	snapshot.Settings = captypes.Clone(snapshot.Settings)
	snapshot.Settings.Skills["community:new"] = captypes.SkillConfig{ID: "community:new", Name: "New guide", Source: "community", Scope: captypes.ScopeApplication}
	snapshot.Entries = append(snapshot.Entries, captypes.Entry{ID: "community:new", Kind: captypes.KindSkill, Name: "New guide", Description: "Review and improve a working application", Source: "community", Installed: true, Origin: captypes.ScopeApplication})
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: request.Sequence, Snapshot: snapshot})
	catalog.consumeResult()
	// The new skill opens with its switch and says that it works.
	if text := bufferPlain(paintCapabilityStore(host, 130, 36)); catalog.detailPage != pageOverview || !strings.Contains(text, "Installed. Agents can use it now.") || !strings.Contains(text, "When asked") {
		t.Fatalf("an installed skill does not open:\n%s", text)
	}
	catalog.back()
	buffer = paintCapabilityStore(host, 130, 36)
	if !catalog.browsing() || catalog.filter.Value() != "guide" || strings.Contains(bufferPlain(buffer), "[ Install ]") {
		t.Fatal("Back did not return to the search with both skills installed")
	}
	x, y = storeTextPoint(t, buffer, "Installed")
	result = host.Handle(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	if result.Cmd != nil || model.capabilityPending != nil || catalog.browsing() || len(catalog.table.Rows()) != 2 {
		t.Fatal("Installed made a request or lost the search")
	}
	if capabilityAction(catalog, "search").Cmd != nil {
		t.Fatal("installed search made a network request")
	}
}

// Registries name servers by a domain written backwards. A card shows the name
// and the publisher as people write them.
func TestCapabilityCardNamesThePublisher(t *testing.T) {
	for publisher, want := range map[string]string{
		"com.example.docs/search": "docs.example.com",
		"io.github.octocat/tools": "octocat.github.io",
		"vendor/plain":            "vendor/plain",
	} {
		if got := captypes.PublisherName(captypes.Entry{Kind: captypes.KindMCP, Publisher: publisher}); got != want {
			t.Errorf("%s is shown as %s, want %s", publisher, got, want)
		}
	}
	if got := captypes.PublisherName(captypes.Entry{Kind: captypes.KindSkill, Publisher: "my.team/skills"}); got != "my.team/skills" {
		t.Errorf("a skill repository is shown as %s", got)
	}
}

func TestCapabilityStoreKeepsFuzzyResultsAndExposesPartialSourceFailure(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindMCP)
	catalog := root.capCatalog
	capabilityAction(catalog, "show-browse")
	catalog.setQuery("git")
	request := capabilityRequest(t, capabilityAction(catalog, "search"))
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: request.Sequence, Entries: []captypes.Entry{
		{ID: "registry:fuzzy", Kind: captypes.KindMCP, Name: "Repository service", Source: "vendor", Description: "Inspect repository history"},
		{ID: "registry:unsupported", Kind: captypes.KindMCP, Name: "Old endpoint", Source: "vendor", State: "unsupported", Reason: "SSE transport is not supported"},
	}, Err: errors.New("Source community is unavailable")})
	catalog.consumeResult()
	buffer := paintCapabilityStore(host, 130, 36)
	storeTextPoint(t, buffer, "Repository service")
	storeTextPoint(t, buffer, "Source community is unavailable")
	storeTextPoint(t, buffer, "[ Open ]")
	for index, item := range catalog.store.Items() {
		if item.ID == "registry:unsupported" {
			catalog.store.SelectIndex(index)
		}
	}
	if capabilityAction(catalog, "install").Cmd != nil {
		t.Fatal("unsupported entry was installed")
	}
	// Editing the query invalidates old remote results even if their text would
	// otherwise pass a local substring test; late results cannot restore them.
	host.Focus(catalog.filter.ID())
	host.Handle(tea.KeyPressMsg{Code: 'x', Text: "x"})
	buffer = paintCapabilityStore(host, 130, 36)
	if strings.Contains(bufferPlain(buffer), "Repository service") {
		t.Fatal("old external result attached to a newer query")
	}
}

func TestCapabilityStoreFiltersOfferChoicesAndSearchExactSelectedSource(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindSkill)
	model.capabilities.Sources["community"] = captypes.SourceConfig{ID: "community", Name: "Community", Kind: "skill-registry"}
	model.capabilities.Sources["disabled"] = captypes.SourceConfig{ID: "disabled", Name: "Disabled source", Kind: "skill-registry", Disabled: true}
	model.capabilityRevision++
	catalog := root.capCatalog
	capabilityAction(catalog, "show-browse")
	menu, ok := capabilityAction(catalog, "filter-source").Cmd().(ListMenuMsg)
	if !ok || menu.Page != root || menu.Title != "Source" {
		t.Fatalf("the source filter opened %+v", menu)
	}
	var labels []string
	for _, choice := range menu.Choices {
		labels = append(labels, choice.Label)
		if choice.Label == "Community" {
			root.HandleAction(ui.EventContext{}, ui.Action{ID: choice.Action})
		}
	}
	if slices.Contains(labels, "Disabled source") || !menu.Choices[0].On || menu.Choices[0].Label != "All sources" {
		t.Fatalf("the source choices are %q", labels)
	}
	if catalog.views[catalog.viewKey()].source != "community" {
		t.Fatal("source picker did not apply the clicked exact source")
	}
	if text := bufferPlain(paintCapabilityStore(host, 130, 36)); !strings.Contains(text, "Community") {
		t.Fatalf("the filter does not say its source:\n%s", text)
	}
	catalog.setQuery("workflow")
	request := capabilityRequest(t, capabilityAction(catalog, "search"))
	if request.Action.Arguments["source_id"] != "community" {
		t.Fatal("source filter only filtered the first page instead of querying its source")
	}
}

func TestCapabilityStoreChromeIsBoundedAndAbsentOnOtherSettingsPages(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindSkill)
	for _, width := range []int{72, 80, 100, 130, 160} {
		for _, category := range []int{catSkills, catMCP, catSources, catAccounts, catAgents, catAppearance} {
			model.SelectCategory(category)
			buffer := paintCapabilityStore(host, width, 24)
			plain := bufferPlain(buffer)
			if category != catSkills && category != catMCP && category != catSources && (strings.Contains(plain, "Browse") || strings.Contains(plain, "All sources") || strings.Contains(plain, "Most relevant")) {
				t.Fatalf("hidden catalog chrome paints over category %d at %d columns", category, width)
			}
			if !root.capabilitiesOpen() {
				continue
			}
			bounds := root.capCatalog.Bounds()
			for _, child := range root.capCatalog.Children() {
				r := child.Bounds()
				if !r.Empty() && (r.X < 0 || r.Y < 0 || r.X+r.W > bounds.W || r.Y+r.H > bounds.H) {
					t.Fatalf("%d columns: %s escapes catalog: %+v in %+v", width, child.ID(), r, bounds)
				}
			}
		}
	}
}

func TestCapabilityStoreWheelAndThumbMovePaintedCardsWithoutSnapback(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindSkill)
	catalog := root.capCatalog
	capabilityAction(catalog, "show-browse")
	catalog.setQuery("card")
	request := capabilityRequest(t, capabilityAction(catalog, "search"))
	var entries []captypes.Entry
	for index := range 40 {
		entries = append(entries, captypes.Entry{ID: fmt.Sprint(index), Name: fmt.Sprintf("Skill card %02d", index), Kind: captypes.KindSkill})
	}
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: request.Sequence, Entries: entries})
	catalog.consumeResult()
	buffer := paintCapabilityStore(host, 130, 36)
	before := bufferPlain(buffer)
	rect, _ := host.ScreenRect(catalog.store.ID())
	host.Handle(tea.MouseWheelMsg{X: rect.X + 2, Y: rect.Y + 2, Button: tea.MouseWheelDown})
	host.Handle(tea.MouseWheelMsg{X: rect.X + 2, Y: rect.Y + 2, Button: tea.MouseWheelDown})
	offset := catalog.store.Scroll().Offset()
	buffer = paintCapabilityStore(host, 130, 36)
	if offset == 0 || catalog.store.Scroll().Offset() != offset || before == bufferPlain(buffer) {
		t.Fatal("wheel changed no painted content or layout snapped back to selection")
	}
	// Theme re-projection preserves query, offset and the direct row action.
	host.SetTheme(theme.DefaultLight())
	buffer = paintCapabilityStore(host, 130, 36)
	if catalog.store.Scroll().Offset() != offset || !strings.Contains(bufferPlain(buffer), "[ Install ]") {
		t.Fatal("theme change lost retained store state")
	}
}

func TestCatalogCheckedCardsCopyTheExactGroup(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindMCP)
	c := root.capCatalog
	capabilityAction(c, "show-browse")
	c.setQuery("guide")
	request := capabilityRequest(t, capabilityAction(c, "search"))
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: request.Sequence, Entries: []captypes.Entry{
		{ID: "vendor:a", Kind: captypes.KindMCP, Name: "Guide A", Source: "vendor"},
		{ID: "vendor:b", Kind: captypes.KindMCP, Name: "Guide B", Source: "vendor"},
	}})
	c.consumeResult()
	paintCapabilityStore(host, 130, 36)
	host.Focus(c.store.ID())
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	buf := paintCapabilityStore(host, 130, 36)
	if root.selectionCount() != 2 || !strings.Contains(bufferPlain(buf), "Actions for 2") {
		t.Fatalf("Ctrl+A did not expose both results: %d checked", root.selectionCount())
	}
	open := host.Handle(tea.KeyPressMsg{Code: tea.KeyF10, Mod: tea.ModShift})
	if open.Cmd == nil {
		t.Fatal("Shift+F10 on a checked result must open the group menu")
	}
	msg, ok := open.Cmd().(RowMenuMsg)
	if !ok || !root.current(msg) {
		t.Fatal("menu targeted another collection")
	}
	var copied string
	menu := root.RowMenu(msg, func(ui.EventResult) {}, func(text string) tea.Cmd { copied = text; return nil })
	if menu == nil {
		t.Fatal("checked cards have no menu")
	}
	var copyIDs func()
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == "Install…" {
				t.Fatal("one review cannot install a group")
			}
			if strings.HasPrefix(item.Label, "Copy") && strings.HasSuffix(item.Label, "IDs") {
				copyIDs = item.Action
			}
		}
	}
	if copyIDs == nil {
		t.Fatal("no group ID copy")
	}
	copyIDs()
	if copied != "vendor:a\nvendor:b" {
		t.Fatalf("copied %q", copied)
	}
	copied = ""
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	copyIDs()
	if copied != "" || root.selectionCount() != 0 || !c.browsing() {
		t.Fatal("a stale menu survived clearing the group or Esc left Browse")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeySpace})
	buf = paintCapabilityStore(host, 130, 36)
	x, y := storeTextPoint(t, buf, "Guide B")
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if c.detail || root.selectionCount() != 2 {
		t.Fatal("a click on a neighbor opened it while a result was checked")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !c.detail || c.id != "vendor:b" || !c.store.Marks().Has("vendor:a") {
		t.Fatal("opening a neighbor lost the checked result or used the wrong card")
	}
}
