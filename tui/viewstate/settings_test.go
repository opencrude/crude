package viewstate

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"crude/internal/clientstate"
)

func TestSettingsPlacementsRoundTripWithTheClientView(t *testing.T) {
	client, err := clientstate.Open(filepath.Join(t.TempDir(), "client.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	owner, err := client.Acquire(t.Context(), "capture", clientstate.AcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(client, owner, "workspace")
	before := Memory{Version: Format, Activity: "settings", Layout: DefaultToolLayout(), Panes: []Pane{{Files: []string{"example.txt"}}}, PaneLayout: &PaneNode{}, Settings: []SettingsPage{
		{Scope: "workspace", Category: "editor", Placement: "tab", Working: true, Selected: true, Last: true},
		{Scope: "application", Category: "mcp", Placement: "window", Record: "local:review"},
		{Scope: "application", Category: "appearance", Placement: "deck"},
	}}
	before.Layout.Views["settings"] = ToolViewState{Width: 24, Filter: "Editor"}
	raw, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(1, raw); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || !reflect.DeepEqual(got.Settings, before.Settings) || !reflect.DeepEqual(got.Panes, before.Panes) || got.Activity != "settings" || got.Layout.Views["settings"].Width != 24 {
		t.Fatalf("view memory did not restore the page addresses and placements: %+v (%v)", got, err)
	}
	// An invalid placement cannot discard the user's ordinary editor layout.
	before.Settings[0].Pane = 9
	raw, err = json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SaveViewMemory(t.Context(), owner, "workspace", raw); err != nil {
		t.Fatal(err)
	}
	got, err = store.Load()
	if err != nil || len(got.Settings) != 0 || !reflect.DeepEqual(got.Panes, before.Panes) {
		t.Fatalf("bad Settings memory retargeted a pane or dropped other layout: %+v (%v)", got, err)
	}
}
