package settingspages

import (
	"strings"
	"testing"

	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

func TestCapabilityActionsFitTheirOwnPaintAndHitRows(test *testing.T) {
	for kind, actions := range map[captypes.Kind][]string{
		captypes.KindSkill: {"create-skill", "add-local", "snapshot"},
		captypes.KindMCP:   {"add", "import", "snapshot"},
	} {
		_, root, host := capabilityFixture(test, kind)
		for _, width := range []int{72, 80, 100, 130} {
			paintCapabilityStore(host, width, 24)
			bar := root.capCatalog.bar
			for _, action := range actions {
				rect, exists := bar.ButtonBounds("settings.capability." + action)
				if !exists || rect.Empty() || rect.X+rect.W > bar.Bounds().W {
					test.Fatalf("%d columns: %s is not in its row: %+v in %+v", width, action, rect, bar.Bounds())
				}
			}
		}
	}
}

// A table never cuts the text about an item: the whole text of the selected
// row is below it, and it follows the selection.
func TestCapabilityTablesShowTheWholeTextOfTheSelectedRow(test *testing.T) {
	const long = "Golang concurrency patterns. Use when writing or reviewing concurrent Go code involving goroutines, channels, select, locks, sync primitives, errgroup, or worker pools."
	model, root, host := capabilityFixture(test, captypes.KindSkill)
	model.capabilitySnapshot.Entries = append(model.capabilitySnapshot.Entries,
		captypes.Entry{ID: "local:go", Kind: captypes.KindSkill, Name: "a-go-skill", Description: long, Installed: true, State: "available", Origin: captypes.ScopeApplication})
	model.capabilityRevision++
	plain := func() string {
		return strings.Join(strings.Fields(bufferPlain(paintCapabilityStore(host, 100, 30))), " ")
	}
	paintCapabilityStore(host, 100, 30)
	table := root.capCatalog.table
	table.SelectIndex(0)
	got := plain()
	if strings.Contains(got, "…") || !strings.Contains(got, "worker pools.") {
		test.Fatalf("the page cuts the text of the selected skill:\n%s", bufferPlain(paintCapabilityStore(host, 100, 30)))
	}
	before := table.Bounds()
	table.SelectIndex(1)
	if got := plain(); !strings.Contains(got, "Verified workflow") || strings.Contains(got, "worker pools.") {
		test.Fatal("the text does not follow the selection")
	}
	if table.Bounds() != before {
		test.Fatal("the table moves with the selection")
	}
}

// A narrow page leaves out whole columns and never cuts the cells of all rows.
func TestCapabilityTableLeavesOutColumnsThatDoNotFit(test *testing.T) {
	model, root, host := capabilityFixture(test, captypes.KindMCP)
	model.SetScope(setting.ScopeWorkspace)
	model.capabilitySnapshot.Entries[1].State = "approval required"
	model.capabilityRevision++
	for width, want := range map[int]string{
		150: "Server,Status,Tools,Runs on,Set in",
		60:  "Server,Status,Tools,Set in",
		40:  "Server,Status",
	} {
		plain := bufferPlain(paintCapabilityStore(host, width, 30))
		var labels []string
		for _, column := range root.capCatalog.table.Columns() {
			labels = append(labels, column.Label)
		}
		if got := strings.Join(labels, ","); got != want || !strings.Contains(plain, "Needs approval") || !strings.Contains(plain, "Documentation") {
			test.Errorf("%d columns show %q, want %q:\n%s", width, got, want, plain)
		}
	}
}

func TestSkillsAndMCPShareOnePageAnatomy(test *testing.T) {
	var places []map[string]ui.Rect
	for _, kind := range []captypes.Kind{captypes.KindSkill, captypes.KindMCP} {
		_, root, host := capabilityFixture(test, kind)
		paintCapabilityStore(host, 130, 36)
		c := root.capCatalog
		at := func(r ui.Rect) ui.Rect { return ui.Rect{X: r.X, Y: r.Y} }
		places = append(places, map[string]ui.Rect{
			"search": c.filter.Bounds(), "installed": c.installed.Bounds(), "browse": c.browse.Bounds(), "rows": at(c.table.Bounds()), "commands": at(c.bar.Bounds())})
	}
	for part, place := range places[0] {
		if places[1][part] != place {
			test.Errorf("%s is at %+v for skills and at %+v for servers", part, place, places[1][part])
		}
	}
}

// A phone shows the same pages with touch rows: a title and its facts, one
// button for the next step, and every other command in the app bar's menu.
func TestCapabilityPagesOnAPhone(test *testing.T) {
	model, root, host := capabilityFixture(test, captypes.KindMCP)
	model.capabilities.Sources["vendor"] = captypes.SourceConfig{ID: "vendor", Name: "Vendor", Kind: "registry", Trusted: true, Scope: captypes.ScopeApplication}
	host.SetCoarsePointer(true)
	catalog := root.capCatalog
	page := func(want ...string) {
		test.Helper()
		plain := bufferPlain(paintCapabilityStore(host, 45, 56))
		for _, text := range want {
			if !strings.Contains(plain, text) {
				test.Fatalf("the phone page does not show %q:\n%s", text, plain)
			}
		}
		if strings.Contains(strings.ReplaceAll(plain, "Reading SKILL.md…", ""), "…") {
			test.Fatalf("the phone page cuts a text off:\n%s", plain)
		}
	}
	menu := func(want ...string) {
		test.Helper()
		var labels []string
		for _, button := range root.phoneMenu {
			labels = append(labels, button.Label)
		}
		if strings.Join(labels, ",") != strings.Join(want, ",") {
			test.Fatalf("the menu has %q, want %q", labels, want)
		}
	}
	page("Documentation", "Connected · 2 tools · Online", "Add server")
	menu("Import", "Refresh")
	capabilityAction(catalog, "show-browse")
	page("Find a server", "browser", "database", "design")
	if ideas := catalog.ideas.Bounds(); ideas.H < 2*ui.PhoneTargetRows {
		test.Fatalf("the searches to start with are too small for a finger: %+v", ideas)
	}
	capabilityAction(catalog, "show-installed")
	capabilityAction(catalog, "inspect")
	page("Use this server", "It has 2 tools.", "https://example.test/mcp")
	menu("Disconnect", "Sign out", "Remove")
	openCapabilityTab(catalog, pageTools)
	page("lookup", "write", "Change")
	model.SelectCategory(catSkills)
	paintCapabilityStore(host, 45, 56)
	catalog.files["vendor:guide"] = []string{"SKILL.md", "notes.md"}
	capabilityAction(catalog, "inspect")
	openCapabilityTab(catalog, pageFiles)
	page("SKILL.md", "notes.md", "Make a copy to edit")
	if catalog.tree.Pitch() != ui.PhoneTargetRows {
		test.Fatal("the files are too small for a finger")
	}
}
