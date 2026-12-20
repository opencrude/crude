package cleanroom

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSensitiveReason(t *testing.T) {
	for name, sensitive := range map[string]bool{
		".envrc": true, ".env": true, ".env.local": true, "app/.env.production": true,
		".vscode/tasks.json": true, "web/.vscode/settings.json": true, ".github/workflows/ci.yml": true,
		".github/CODEOWNERS": false, "src/env.go": false, "environment.md": false, "README.md": false,
	} {
		if got := sensitiveReason(name) != ""; got != sensitive {
			t.Errorf("%s: sensitive %t, want %t", name, got, sensitive)
		}
	}
}

func TestReviewChangesFindsConflicts(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("same.txt", "base\n")
	write("moved-on.txt", "edited on the host\n")
	write("taken.txt", "host file\n")
	set := ChangeSet{Version: RoomVersion, Changes: []Change{
		{Path: "same.txt", Kind: ChangeModify, Base: digest([]byte("base\n")), Data: []byte("new\n")},
		{Path: "moved-on.txt", Kind: ChangeModify, Base: digest([]byte("base\n")), Data: []byte("new\n")},
		{Path: "taken.txt", Kind: ChangeAdd, Data: []byte("guest file\n")},
		{Path: "gone.txt", Kind: ChangeDelete, Base: digest([]byte("x"))},
		{Path: "image.png", Kind: ChangeAdd, Data: []byte{0x89, 'P', 'N', 'G', 0, 1}},
	}}
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
			t.Fatal(err)
		}
		set.Changes = append(set.Changes, Change{Path: "linked/escape.txt", Kind: ChangeAdd, Data: []byte("x")})
	}
	review, err := ReviewChanges(root, set)
	if err != nil {
		t.Fatal(err)
	}
	conflict := map[string]bool{}
	for _, item := range review.Items {
		conflict[item.Change.Path] = item.Conflict != ""
		if item.Change.Path == "image.png" && (!item.Binary || item.Diff != "") {
			t.Errorf("image.png: binary %t diff %q", item.Binary, item.Diff)
		}
		if item.Change.Path == "same.txt" && (item.Added != 1 || item.Removed != 1) {
			t.Errorf("same.txt: +%d -%d", item.Added, item.Removed)
		}
	}
	want := map[string]bool{"same.txt": false, "moved-on.txt": true, "taken.txt": true, "gone.txt": true, "image.png": false}
	if runtime.GOOS != "windows" {
		want["linked/escape.txt"] = true
	}
	for path, expected := range want {
		if conflict[path] != expected {
			t.Errorf("%s: conflict %t, want %t", path, conflict[path], expected)
		}
	}
	if len(review.Ready()) != 2 {
		t.Errorf("ready = %d", len(review.Ready()))
	}
}

func TestChangeSetValidateRefusesUnsafePaths(t *testing.T) {
	base := digest([]byte("x"))
	for _, change := range []Change{
		{Path: "../outside.txt", Kind: ChangeAdd},
		{Path: "/etc/passwd", Kind: ChangeAdd},
		{Path: "a/../../b", Kind: ChangeAdd},
		{Path: ".git/hooks/pre-commit", Kind: ChangeAdd},
		{Path: "sub/.GIT/config", Kind: ChangeAdd},
		{Path: `C:\Windows\x`, Kind: ChangeAdd},
		{Path: "c:/x", Kind: ChangeAdd},
		{Path: "a\x00b", Kind: ChangeAdd},
		{Path: "ok.txt", Kind: "chmod"},
		{Path: "ok.txt", Kind: ChangeModify, Base: "not-a-digest"},
		{Path: "ok.txt", Kind: ChangeDelete, Base: base, Data: []byte("x")},
		{Path: "ok.txt", Kind: ChangeAdd, Base: base},
	} {
		set := ChangeSet{Version: RoomVersion, Changes: []Change{change}}
		if err := set.Validate(); err == nil {
			t.Errorf("%+v was accepted", change)
		}
	}
	twice := ChangeSet{Version: RoomVersion, Changes: []Change{{Path: "A.txt", Kind: ChangeAdd}, {Path: "a.txt", Kind: ChangeAdd}}}
	if err := twice.Validate(); err == nil {
		t.Error("a path listed two times was accepted")
	}
	if err := (ChangeSet{Version: RoomVersion + 1}).Validate(); err == nil {
		t.Error("another version was accepted")
	}
}
