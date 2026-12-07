package catalog

import "testing"

func TestClosedGoChecksRespectTargetOS(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	server, ok := c.Server("gopls")
	if !ok {
		t.Fatal("gopls not in the catalog")
	}
	for _, tc := range []struct {
		name, host, env, configured, path string
		want                              bool
	}{
		{"reported Windows file", "linux", "", "", "internal/conpty/conpty_windows.go", false},
		{"ordinary file", "linux", "", "", "windows/folder/console.go", true},
		{"not a target suffix", "linux", "", "", "thing_windows_helper.go", true},
		{"compound test suffix", "linux", "", "", "console_windows_arm64_test.go", false},
		{"Windows host", "windows", "", "", "console_windows.go", true},
		{"process override", "linux", "windows", "", "console_windows.go", true},
		{"server settings override", "linux", "linux", "windows", "console_windows.go", true},
		{"android accepts linux", "linux", "android", "", "control_linux.go", true},
		{"linux does not accept android", "linux", "", "", "control_android.go", false},
		{"ios accepts darwin", "ios", "", "", "control_darwin.go", true},
		{"illumos accepts solaris", "illumos", "", "", "control_solaris.go", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := func(key string) string {
				if key != "GOOS" {
					t.Fatalf("unknown target environment variable: %s", key)
				}
				return tc.env
			}
			settings := map[string]any{"gopls": map[string]any{"env": map[string]any{"GOOS": tc.configured}}}
			if got := server.DiskPullFiles(tc.host, env, settings)(tc.path); got != tc.want {
				t.Fatalf("closed-file eligibility for %s = %t, want %t", tc.path, got, tc.want)
			}
		})
	}
}
