package setting

import (
	"encoding/json"
	"testing"
)

func TestHistoryOverridesDoNotOwnHostPaths(t *testing.T) {
	app := App{History: History{Enabled: new(false), HiddenSources: []string{"hidden"}, Folders: []HistoryFolder{{Source: "one", Path: "host"}}}}
	working := CloneApp(app)
	*working.History.Enabled = true
	working.History.HiddenSources[0] = "other"
	working.History.Folders[0].Path = "changed"
	overrides := OverridesFromDiff(app, working)
	if string(overrides.History) != `{"enabled":true}` || !overrides.CategoryOverridden("history") {
		t.Fatal(string(overrides.History))
	}
	overrides.History = json.RawMessage(`{"enabled":true,"hidden_sources":[],"folders":[{"source":"one","path":"other"}]}`)
	got := MergeAppWorkspace(app, overrides).History
	if !got.EnabledValue() || got.HiddenSources[0] != "hidden" || got.Folders[0].Path != "host" {
		t.Fatal(got)
	}
	overrides.LocalHistory = json.RawMessage(`{"enabled":"off"}`)
	overrides.ClearCategory("history")
	if overrides.CategoryOverridden("history") || !overrides.CategoryOverridden("local_history") || MergeAppWorkspace(app, overrides).History.EnabledValue() {
		t.Fatal(overrides)
	}
}
