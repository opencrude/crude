package viewstate

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"crude/internal/clientstate"
)

func TestRetiredCapabilityViewsKeepSurvivingLayout(t *testing.T) {
	for _, retired := range []string{"skills", "mcp"} {
		t.Run(retired, func(t *testing.T) {
			ctx := t.Context()
			client, err := clientstate.Open(filepath.Join(t.TempDir(), "client.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			owner, err := client.Acquire(ctx, "capture", clientstate.AcquireOptions{})
			if err != nil {
				t.Fatal(err)
			}
			const workspaceID = "test-workspace"
			before := Memory{
				Version: Format, Activity: retired, SidebarHidden: true,
				Layout: ToolLayout{
					Rail: []string{"agents", "skills", "files", "mcp"},
					Views: map[string]ToolViewState{
						"files": {Width: 31}, "agents": {Width: 42, Filter: "favorites"}, retired: {Width: 20},
					},
					PanelHeights: map[string]int{"notices": 17},
				},
			}
			raw, err := json.Marshal(before)
			if err != nil {
				t.Fatal(err)
			}
			if err := client.SaveViewMemory(ctx, owner, workspaceID, raw); err != nil {
				t.Fatal(err)
			}
			memory, err := NewStore(client, owner, workspaceID, nil).Load()
			if err != nil || memory.Activity != "files" || !memory.SidebarHidden ||
				!reflect.DeepEqual(memory.Layout.Rail, []string{"agents", "files"}) ||
				memory.Layout.Views["agents"].Width != 42 || memory.Layout.Views["agents"].Filter != "favorites" ||
				memory.Layout.Views["files"].Width != 31 || memory.Layout.PanelHeights["notices"] != 17 {
				t.Fatalf("the old layout did not retain the surviving views: %+v (%v)", memory, err)
			}
			raw, err = client.LoadViewMemory(ctx, owner, workspaceID)
			if err != nil || strings.Contains(string(raw), `"skills"`) || strings.Contains(string(raw), `"mcp"`) {
				t.Fatalf("the stored layout still names a retired destination: %s (%v)", raw, err)
			}
		})
	}
}
