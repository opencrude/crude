package settingspages

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

func paintSettings(t *testing.T, root *WorkspaceSettingsSurface, width, height int) string {
	t.Helper()
	host := ui.NewHost(theme.DefaultDark(), root)
	root.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(width, height)
	host.Layout()
	buffer := surface.NewCellBuffer(width, height)
	host.Paint(buffer)
	return bufferPlain(buffer)
}

type scheduledSave struct {
	target *Model
	change uint64
	delay  time.Duration
}

func recordSaves(root *WorkspaceSettingsSurface) *[]scheduledSave {
	var saves []scheduledSave
	root.SetSaveScheduler(func(target *Model, change uint64, delay time.Duration) {
		saves = append(saves, scheduledSave{target, change, delay})
	})
	return &saves
}

// A page has no Save: a choice saves at once, the page never shows unsaved
// state, and a save never rebuilds the page.
func TestPagesSaveChoicesAtOnceWithoutSaveOrUnsavedState(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{}, nil)
	model.SelectCategory(catEditor)
	root := NewSurface(theme.DefaultDark(), model)
	saves := recordSaves(root)
	plain := paintSettings(t, root, 140, 40)
	for _, gone := range []string{"Save", "Unsaved", "[ Close ]", "[ Cancel ]", "Application  Workspace"} {
		if strings.Contains(plain, gone) {
			t.Fatalf("page paints %q:\n%s", gone, plain)
		}
	}
	model.categories[catEditor].Form.SetValue("word-wrap", ui.StringValue("on"))
	if len(*saves) != 1 || (*saves)[0].target != model || (*saves)[0].delay != 0 || (*saves)[0].change != model.ChangeSequence() {
		t.Fatalf("a choice did not ask for an immediate save: %+v", *saves)
	}
	for _, item := range model.CategoryItems() {
		if item.Label == "Editor" && item.Detail != "" {
			t.Fatalf("the sidebar marks an edited page: %q", item.Detail)
		}
	}
	if plain = paintSettings(t, root, 140, 40); strings.Contains(plain, "Unsaved") || strings.Contains(plain, "Word wrap •") {
		t.Fatalf("the page shows unsaved state:\n%s", plain)
	}
	form := root.form
	request, ok := model.PrepareSave()
	if !ok || request.Target != model || len(request.Edits) != 1 || !model.Saving() {
		t.Fatalf("the save does not carry the edit: %+v", request)
	}
	// An edit while the save runs is queued for one more save.
	model.categories[catEditor].Form.SetValue("line-numbers", ui.StringValue("on"))
	if _, again := model.PrepareSave(); again {
		t.Fatal("a second save started while one ran")
	}
	again, settled := root.SettleSave(model, nil)
	if !settled || !again || root.form != form || model.Saving() {
		t.Fatal("the save did not settle in place or forgot the queued edit")
	}
	request, ok = model.PrepareSave()
	if !ok || len(request.Edits) != 1 || request.Edits[0].Path[len(request.Edits[0].Path)-1] != "line_numbers" {
		t.Fatalf("the queued save carries %+v", request.Edits)
	}
	if again, _ := root.SettleSave(model, nil); again || len(model.Edits()) != 0 {
		t.Fatal("a settled page still has edits to save")
	}
}

// Typed values wait for a pause, so a save does not run for every key. A
// failed save keeps the value, says why under the title and tries again with
// the next edit.
func TestTypedValuesWaitAndFailedSavesKeepValues(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{Editor: setting.Editor{TabSize: 4}}, nil)
	model.SelectCategory(catEditor)
	root := NewSurface(theme.DefaultDark(), model)
	saves := recordSaves(root)
	model.categories[catEditor].Form.SetValue("tab-size", ui.StringValue("2"))
	if len(*saves) != 1 || (*saves)[0].delay != TypingPause {
		t.Fatalf("a typed value did not wait for the typing pause: %+v", *saves)
	}
	if _, ok := model.PrepareSave(); !ok {
		t.Fatal("the typed value did not save")
	}
	if again, _ := root.SettleSave(model, errors.New("disk full")); again {
		t.Fatal("a failed save repeated without a new edit")
	}
	plain := paintSettings(t, root, 140, 40)
	if model.AppSettings().Editor.TabSize != 2 || !strings.Contains(plain, "Could not save the settings") {
		t.Fatalf("a failed save lost the value or its reason:\n%s", plain)
	}
	if _, ok := model.PrepareSave(); !ok {
		t.Fatal("the kept value did not save again")
	}
	root.SettleSave(model, nil)
	if plain = paintSettings(t, root, 140, 40); strings.Contains(plain, "Could not save") {
		t.Fatalf("a successful save kept the failure:\n%s", plain)
	}
}

// A value that cannot be saved stays on the page with the reason; the page
// saves it as soon as it is corrected.
func TestInvalidValuesWaitForCorrection(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{Editor: setting.Editor{TabSize: 4}}, nil)
	model.SelectCategory(catEditor)
	root := NewSurface(theme.DefaultDark(), model)
	model.categories[catEditor].Form.SetValue("tab-size", ui.StringValue("99"))
	if _, ok := model.PrepareSave(); ok || model.Saving() {
		t.Fatal("an invalid value was saved")
	}
	if plain := paintSettings(t, root, 140, 40); !strings.Contains(plain, "Not saved. Correct Tab size.") {
		t.Fatalf("the page does not say what to correct:\n%s", plain)
	}
	model.categories[catEditor].Form.SetValue("tab-size", ui.StringValue("8"))
	if request, ok := model.PrepareSave(); !ok || len(request.Edits) != 1 || model.SaveError() != "" {
		t.Fatal("the corrected value did not save")
	}
}

// Native edits schedule a save and never paint Save or unsaved state, at
// every width.
func TestNativeEditsScheduleSavesWithoutFooter(t *testing.T) {
	for _, width := range []int{140, 80, 72, 66} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			model := New(theme.DefaultDark(), setting.App{}, nil)
			model.SelectCategory(catEditor)
			root := NewSurface(theme.DefaultDark(), model)
			saves := recordSaves(root)
			host := ui.NewHost(theme.DefaultDark(), root)
			root.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
			host.Resize(width, 24)
			host.Layout()
			root.FocusForm()
			if !root.form.FocusField("word-wrap") {
				t.Fatal("word wrap cannot receive native input")
			}
			host.MarkLayout()
			for press := 1; press <= 3; press++ {
				host.Handle(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
				host.Layout()
				buf := surface.NewCellBuffer(width, 24)
				host.Paint(buf)
				plain := bufferPlain(buf)
				if strings.Contains(plain, "Save") || strings.Contains(plain, "Unsaved") || strings.Contains(plain, "●") {
					t.Fatalf("native input painted save state:\n%s", plain)
				}
				if len(*saves) != press || (*saves)[press-1].delay != 0 {
					t.Fatalf("press %d scheduled %+v", press, *saves)
				}
			}
		})
	}
}

func TestFormPagesKeepFieldHelpOutOfTheBody(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{}, nil)
	model.SelectCategory(catHistory)
	root := NewSurface(theme.DefaultDark(), model)
	root.form.FocusField(fieldHistoryExternal)
	plain := paintSettings(t, root, 140, 40)
	description := model.categories[catHistory].Form.Field(fieldHistoryExternal).Description
	if strings.Contains(plain, model.categories[catHistory].Description) || root.FieldHint(root.reset.ID()) != model.categories[catHistory].Description || root.FieldHint(root.form.ID()) != description {
		t.Fatalf("page and field guidance must use the footer:\n%s", plain)
	}
	if strings.Contains(plain, description) || !root.statusRect.Empty() {
		t.Fatalf("ordinary form has a separate hint row:\n%s", plain)
	}
	if strings.Contains(plain, "(MB)") || strings.Contains(plain, "(seconds)") {
		t.Fatalf("units must sit beside values, not in labels:\n%s", plain)
	}
}

// Typing in the Skills store searches enabled sources after a pause; only the
// newest query may start that search.
func TestStoreSearchesLiveAfterTypingPause(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindSkill)
	catalog := root.capCatalog
	capabilityAction(catalog, "show-browse")
	host.Focus(catalog.filter.ID())
	result := host.Handle(tea.KeyPressMsg{Code: 'r', Text: "r"})
	if result.Cmd == nil || catalog.searchGeneration != 1 {
		t.Fatalf("typing did not arm a live search (generation %d)", catalog.searchGeneration)
	}
	host.Handle(tea.KeyPressMsg{Code: 'e', Text: "e"})
	if root.CapabilitySearchTick(CapabilitySearchTickMsg{Target: model, Generation: 1}) != nil {
		t.Fatal("a superseded keystroke started a search")
	}
	command := root.CapabilitySearchTick(CapabilitySearchTickMsg{Target: model, Generation: catalog.searchGeneration})
	if command == nil {
		t.Fatal("the quiet period did not start a search")
	}
	request, ok := command().(CapabilityRequestMsg)
	if !ok || request.Action.Operation != "discover" || request.Action.Query != "re" {
		t.Fatalf("live search request = %+v", request)
	}
	if !catalog.searching() || !root.NeedsFrame() {
		t.Fatal("a running live search must animate the progress rule")
	}
	if root.CapabilitySearchTick(CapabilitySearchTickMsg{Target: New(theme.DefaultDark(), setting.App{}, nil), Generation: catalog.searchGeneration}) != nil {
		t.Fatal("a tick for another settings model started a search")
	}
}

// A newer live search replaces the one in flight; the stale result can no
// longer overwrite the newer query's results.
func TestNewerLiveSearchSupersedesInFlightSearch(t *testing.T) {
	model, root, _ := capabilityFixture(t, captypes.KindSkill)
	catalog := root.capCatalog
	capabilityAction(catalog, "show-browse")
	first, command := model.requestCapability(captypes.Action{Operation: "discover", Kind: captypes.KindSkill, Query: "re"})
	if command == nil {
		t.Fatal("first search refused")
	}
	second, command := model.requestCapability(captypes.Action{Operation: "discover", Kind: captypes.KindSkill, Query: "react"})
	if command == nil {
		t.Fatal("newer live search queued behind the old one")
	}
	if request := command().(CapabilityRequestMsg); request.Supersedes != first {
		t.Fatalf("supersedes %d, want %d", request.Supersedes, first)
	}
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: first, Entries: []captypes.Entry{{ID: "stale", Kind: captypes.KindSkill, Name: "Stale"}}})
	if model.capabilityDiscoveryQuery[captypes.KindSkill].Query == "re" || model.capabilityPending == nil {
		t.Fatal("the superseded result replaced the newer search")
	}
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: second, Entries: []captypes.Entry{{ID: "fresh", Kind: captypes.KindSkill, Name: "Fresh"}}})
	if model.capabilityDiscoveryQuery[captypes.KindSkill].Query != "react" || model.capabilityPending != nil || catalog.searching() {
		t.Fatal("the newest search did not settle")
	}
}

func TestCommandRulesRoundTripAsTable(t *testing.T) {
	rules := []setting.CommandSeverityRule{{Pattern: "scripts/*.sh", Risk: "safe"}, {Pattern: "docker:run*", Risk: "destructive"}}
	text := formatCommandRules(rules)
	if got := parseCommandRules(text); len(got) != 2 || got[1].Pattern != "docker:run*" || got[1].Risk != "destructive" {
		t.Fatalf("rules = %+v from %q", got, text)
	}
	if errs := commandRulesValidator(ui.StringValue("deploy*: explosive")); len(errs) == 0 {
		t.Fatal("unknown severity accepted")
	}
}
