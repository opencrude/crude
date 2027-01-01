package fileicons

import (
	"os"
	"path/filepath"
	"testing"
)

// The room of the scrollbar is at the right side only. A person who hides the
// scrollbar has the same edge at both sides, unless the padding differs.
func TestTerminalGutterFollowsTheSettings(t *testing.T) {
	const id = "{61c54bbd-c2c6-5271-96e7-009a87ff44bf}"
	for name, c := range map[string]struct {
		profile, defaults string
		want              int
	}{
		"a new installation":            {``, ``, 1},
		"hidden in the defaults":        {``, `"scrollbarState": "hidden", "padding": "0,5,0,-5"`, 0},
		"shown again in the profile":    {`"scrollbarState": "visible"`, `"scrollbarState": "hidden"`, 1},
		"always":                        {`"scrollbarState": "always"`, ``, 1},
		"hidden with a wide right side": {`"padding": "2, 2, 14, 2"`, `"scrollbarState": "hidden"`, 1},
		"hidden with one padding":       {`"padding": 12`, `"scrollbarState": "hidden"`, 0},
		"hidden with two paddings":      {`"padding": "12, 4"`, `"scrollbarState": "hidden"`, 0},
		"a padding that is no number":   {`"padding": "wide"`, `"scrollbarState": "hidden"`, 0},
	} {
		profile := `"guid": "` + id + `"`
		if c.profile != "" {
			profile += ", " + c.profile
		}
		path := filepath.Join(t.TempDir(), "settings.json")
		text := `{ "profiles": { "defaults": {` + c.defaults + `}, "list": [ {` + profile + `} ] } }`
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := windowsTerminalGutter(id, []string{path}, nil); got != c.want {
			t.Errorf("%s: %d columns, want %d", name, got, c.want)
		}
	}
	if got := windowsTerminalGutter(id, []string{filepath.Join(t.TempDir(), "none.json")}, nil); got != 1 {
		t.Errorf("without settings: %d columns, want 1", got)
	}
}
