package kernelruntime

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func writeSpec(t *testing.T, root, name, body string) string {
	t.Helper()
	dir := filepath.Join(root, "kernels", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kernel.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestJupyterRootsOrder(t *testing.T) {
	base := t.TempDir()
	venv := filepath.Join(base, "venv")
	platform, executable := "linux", "python3"
	if runtime.GOOS == "windows" {
		platform, executable = "windows", "python3.exe"
	}
	bin := filepath.Join(venv, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, executable), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := newEnvironment([]string{
		"JUPYTER_PATH=" + filepath.Join(base, "jp1") + string(filepath.ListSeparator) + filepath.Join(base, "jp2"),
		"HOME=" + filepath.Join(base, "home"),
		"APPDATA=" + filepath.Join(base, "roaming"),
		"PROGRAMDATA=" + filepath.Join(base, "system"),
		"VIRTUAL_ENV=" + filepath.Join(base, "active"),
		"CONDA_PREFIX=" + filepath.Join(base, "conda"),
		"PATH=" + bin,
	}, platform)
	got := jupyterRoots(platform, env, []string{filepath.Join(base, "extra")})
	want := []string{
		filepath.Join(base, "extra"),
		filepath.Join(base, "jp1"),
		filepath.Join(base, "jp2"),
		filepath.Join(base, "home", ".local", "share", "jupyter"),
		filepath.Join(base, "active", "share", "jupyter"),
		filepath.Join(base, "conda", "share", "jupyter"),
		filepath.Join(venv, "share", "jupyter"),
	}
	if platform == "windows" {
		want[3] = filepath.Join(base, "roaming", "jupyter")
		want = append(want, filepath.Join(base, "system", "jupyter"))
	} else {
		want = append(want, "/usr/local/share/jupyter", "/usr/share/jupyter")
	}
	if !slices.Equal(got, want) {
		t.Fatalf("roots:\n got %q\nwant %q", got, want)
	}

	xdg := userDataDir("linux", newEnvironment([]string{"XDG_DATA_HOME=/x", "HOME=/h"}, "linux"))
	if xdg != filepath.Join("/x", "jupyter") {
		t.Fatalf("XDG_DATA_HOME ignored: %q", xdg)
	}
	data := userDataDir("linux", newEnvironment([]string{"JUPYTER_DATA_DIR=/d", "HOME=/h"}, "linux"))
	if data != "/d" {
		t.Fatalf("JUPYTER_DATA_DIR ignored: %q", data)
	}
	mac := userDataDir("darwin", newEnvironment([]string{"HOME=/h"}, "darwin"))
	if mac != filepath.Join("/h", "Library", "Jupyter") {
		t.Fatalf("macOS user dir: %q", mac)
	}
}

func TestJupyterRootsWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths are only absolute on Windows")
	}
	env := newEnvironment([]string{`appdata=C:\Users\u\AppData\Roaming`, `ProgramData=C:\ProgramData`}, "windows")
	got := jupyterRoots("windows", env, nil)
	want := []string{`C:\Users\u\AppData\Roaming\jupyter`, `C:\ProgramData\jupyter`}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestSpecsDiscovery(t *testing.T) {
	jp := t.TempDir()
	venv := t.TempDir()
	extra := t.TempDir()
	home := t.TempDir()
	writeSpec(t, jp, "mylang", `{"argv":["mylang","-f","{connection_file}"],"display_name":"My Lang","language":"mylang","interrupt_mode":"message","env":{"A":"1"},"kernel_protocol_version":"5.4"}`)
	writeSpec(t, venv+"/share/jupyter", "MyLang", `{"argv":["shadowed"],"display_name":"Shadowed","language":"x"}`)
	writeSpec(t, venv+"/share/jupyter", "venvonly", `{"argv":["v"],"language":"v"}`)
	writeSpec(t, extra, "first", `{"argv":["first"],"display_name":"First","language":"f"}`)
	writeSpec(t, jp, "first", `{"argv":["late"],"display_name":"Late","language":"f"}`)
	writeSpec(t, jp, "broken", `{"argv":[],"display_name":"Broken"}`)
	writeSpec(t, jp, "notjson", `{`)
	writeSpec(t, jp, "bad name!", `{"argv":["x"]}`)
	big := writeSpec(t, jp, "huge", "")
	if err := os.WriteFile(filepath.Join(big, "kernel.json"), []byte(`{"argv":["x"],"display_name":"`+strings.Repeat("a", maxSpecFile)+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var logged []string
	s := New(Options{
		SearchPaths: []string{extra},
		Environ:     []string{"JUPYTER_PATH=" + jp, "VIRTUAL_ENV=" + venv, "HOME=" + home, "PATH="},
		Logf:        func(f string, a ...any) { logged = append(logged, f) },
	})
	defer s.Close()
	specs, err := s.Specs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Spec{}
	for _, spec := range specs {
		byName[spec.Name] = spec
	}
	if _, ok := byName["broken"]; ok {
		t.Fatal("a spec without argv was listed")
	}
	if _, ok := byName["huge"]; ok {
		t.Fatal("an oversized kernel.json was read")
	}
	if len(logged) < 3 {
		t.Fatalf("invalid specs were not reported: %q", logged)
	}
	my := byName["mylang"]
	if my.DisplayName != "My Lang" || my.InterruptMode != "message" || my.ProtocolVersion != "5.4" || my.Env["A"] != "1" || my.ResourceDir != filepath.Join(jp, "kernels", "mylang") {
		t.Fatalf("mylang = %+v", my)
	}
	if byName["first"].DisplayName != "First" {
		t.Fatalf("search paths must come first: %+v", byName["first"])
	}
	if v := byName["venvonly"]; v.InterruptMode != "signal" || v.DisplayName != "venvonly" {
		t.Fatalf("defaults: %+v", v)
	}
	if !slices.IsSortedFunc(specs, func(a, b Spec) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatal("specs are not sorted")
	}
	if _, err := s.lookupSpec(context.Background(), "MYLANG"); err != nil {
		t.Fatalf("lookup is case-insensitive: %v", err)
	}
	if _, err := s.lookupSpec(context.Background(), "missing"); err == nil {
		t.Fatal("missing spec found")
	}
}

func TestSubstituteArgv(t *testing.T) {
	got := substituteArgv(
		[]string{"python", "-f", "{connection_file}", "--res={resource_dir}/x", "{unknown}", "{", "{connection_file}{connection_file}"},
		map[string]string{"connection_file": "/run/k.json", "resource_dir": "/spec"},
	)
	want := []string{"python", "-f", "/run/k.json", "--res=/spec/x", "{unknown}", "{", "/run/k.json/run/k.json"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestEnvironmentMerge(t *testing.T) {
	env := newEnvironment([]string{"PATH=/bin", "HOME=/h", "KEEP=1"}, "linux")
	got := env.merge(map[string]string{
		"PATH":  "/venv/bin:${PATH}",
		"HOME":  "$HOME/sub",
		"PRICE": "$$5 $MISSING ${ALSO_MISSING}",
	})
	want := []string{"KEEP=1", "HOME=/h/sub", "PATH=/venv/bin:/bin", "PRICE=$5 $MISSING ${ALSO_MISSING}"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	win := newEnvironment([]string{"Path=C:\\bin"}, "windows")
	if got := win.merge(map[string]string{"PATH": "X;${path}"}); !slices.Equal(got, []string{"PATH=X;C:\\bin"}) {
		t.Fatalf("windows merge %q", got)
	}
}

func TestLookPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable bits are a Unix concept")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "tool")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plain"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := lookPath("linux", "tool", "relative:"+dir, ""); got != exe {
		t.Fatalf("got %q", got)
	}
	if got := lookPath("linux", "plain", dir, ""); got != "" {
		t.Fatalf("a non-executable file was found: %q", got)
	}
	if got := lookPath("linux", exe, "", ""); got != exe {
		t.Fatalf("absolute path: %q", got)
	}
}
