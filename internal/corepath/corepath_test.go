package corepath

import (
	"path/filepath"
	"runtime"
	"testing"
)

var windowsNames = []string{
	`C:\work\main.go`, `C:\work\`, `C:\`, `c:/work/a/../b.tar.gz`, `C:\work\.\src\\new.txt`, `C:\..\x`,
	`\\host\share\folder\file`, `\\host\share\`, `C:\work dir\no-extension`, `C:`,
}

// The rules must be the ones of the computer that has the file.
func TestWindowsRulesMatchGo(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("compares with Go's own Windows rules")
	}
	for _, name := range windowsNames {
		dir, file := Split(name)
		wantDir, wantFile := filepath.Split(name)
		for _, c := range [][3]string{
			{"Clean", Clean(name), filepath.Clean(name)}, {"Base", Base(name), filepath.Base(name)}, {"Dir", Dir(name), filepath.Dir(name)},
			{"Ext", Ext(name), filepath.Ext(name)}, {"ToSlash", ToSlash(name), filepath.ToSlash(name)}, {"Join", Join(name, "a/b"), filepath.Join(name, "a/b")},
			{"VolumeName", VolumeName(name), filepath.VolumeName(name)}, {"Split", dir + "|" + file, wantDir + "|" + wantFile},
		} {
			if name == `C:` && (c[0] == "Join" || c[0] == "Base") {
				continue // a drive without a folder names no file
			}
			if c[1] != c[2] {
				t.Errorf("%s(%q) = %q, want %q", c[0], name, c[1], c[2])
			}
		}
		if IsAbs(name) != filepath.IsAbs(name) {
			t.Errorf("IsAbs(%q) = %v", name, IsAbs(name))
		}
	}
}

func TestPathsOfAWindowsCore(t *testing.T) {
	const root = `C:\Users\me\demo`
	if got := Base(root + `\src\new.txt`); got != "new.txt" {
		t.Fatalf("Base = %q", got)
	}
	if got := Dir(root + `\main.go`); got != root {
		t.Fatalf("Dir = %q", got)
	}
	if got := Join(root, "assets/notes.md"); got != root+`\assets\notes.md` {
		t.Fatalf("Join = %q", got)
	}
	for _, c := range [][3]string{
		{root, root + `\src\new.txt`, "src/new.txt"}, {root, `c:\users\ME\demo\main.go`, "main.go"}, {root, root, "."},
		{root, `C:\Users\guest`, "../../guest"}, {`C:\`, `C:\a`, "a"},
	} {
		if got, err := Rel(c[0], c[1]); err != nil || got != c[2] {
			t.Errorf("Rel(%q, %q) = %q, %v; want %q", c[0], c[1], got, err, c[2])
		}
	}
	for _, other := range []string{`D:\demo`, "src/new.txt"} {
		if got, err := Rel(root, other); err == nil {
			t.Errorf("Rel(%q, %q) = %q", root, other, got)
		}
	}
}

// A core on Linux keeps the Unix rules, and so do relative names.
func TestUnixPathsStay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a browser has the Unix rules of Go")
	}
	if got := Join("/home/me", "a", "../b.go"); got != "/home/me/b.go" {
		t.Fatalf("Join = %q", got)
	}
	if got := Base(`/home/me/odd\name`); got != `odd\name` {
		t.Fatalf("Base = %q", got)
	}
	if got := Clean("src/../main.go"); got != "main.go" || IsAbs("main.go") || !IsAbs("/home") || IsAbs("c:relative") {
		t.Fatalf("Clean = %q", got)
	}
}
