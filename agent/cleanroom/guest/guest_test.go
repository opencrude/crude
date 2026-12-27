package guest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"crude/agent/cleanroom"
)

func testLayout(t *testing.T) Layout {
	t.Helper()
	root := t.TempDir()
	layout := Layout{
		Source:    filepath.Join(root, "source"),
		Workspace: filepath.Join(root, "workspace"),
		State:     filepath.Join(root, "state"),
		Config:    filepath.Join(root, "config"),
	}
	for _, dir := range []string{layout.Source, layout.Config} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return layout
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func byPath(set cleanroom.ChangeSet) map[string]cleanroom.Change {
	out := map[string]cleanroom.Change{}
	for _, change := range set.Changes {
		out[change.Path] = change
	}
	return out
}

func TestChangesReportsAddedModifiedAndRemovedFiles(t *testing.T) {
	layout := testLayout(t)
	write(t, layout.Source, "main.go", "package main\n")
	write(t, layout.Source, "doc/old.md", "old\n")
	write(t, layout.Source, "keep.txt", "same\n")
	write(t, layout.Source, ".gitignore", "build/\n*.log\n")
	write(t, layout.Source, ".git/config", "[core]\n")
	write(t, layout.Source, "debug.log", "copied but ignored\n")
	if err := prepareWorkspace(layout); err != nil {
		t.Fatal(err)
	}
	// A second start keeps the workspace as it is.
	write(t, layout.Workspace, "main.go", "package main\n\nfunc main() {}\n")
	if err := prepareWorkspace(layout); err != nil {
		t.Fatal(err)
	}
	write(t, layout.Workspace, "new/file.txt", "new\n")
	write(t, layout.Workspace, "build/out.bin", "ignored output")
	write(t, layout.Workspace, "trace.log", "ignored log")
	write(t, layout.Workspace, ".git/HEAD", "ref: refs/heads/evil\n")
	if err := os.Remove(filepath.Join(layout.Workspace, "doc/old.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(layout.Workspace, "debug.log")); err != nil {
		t.Fatal(err)
	}
	set, err := Changes(layout)
	if err != nil {
		t.Fatal(err)
	}
	changes := byPath(set)
	if len(changes) != 3 {
		t.Fatalf("changes = %+v", set.Changes)
	}
	if c := changes["main.go"]; c.Kind != cleanroom.ChangeModify || !strings.Contains(string(c.Data), "func main") || len(c.Base) != 64 {
		t.Fatalf("main.go = %+v", c)
	}
	if c := changes["new/file.txt"]; c.Kind != cleanroom.ChangeAdd || string(c.Data) != "new\n" || c.Base != "" {
		t.Fatalf("new/file.txt = %+v", c)
	}
	if c := changes["doc/old.md"]; c.Kind != cleanroom.ChangeDelete || len(c.Data) != 0 {
		t.Fatalf("doc/old.md = %+v", c)
	}
	if err := set.Validate(); err != nil {
		t.Fatalf("the guest's own change set is not valid: %v", err)
	}
}

func TestChangesSkipsLinksAndLargeFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launcher runs in the Linux virtual machine")
	}
	layout := testLayout(t)
	write(t, layout.Source, "a.txt", "a\n")
	if err := prepareWorkspace(layout); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(layout.Workspace, "passwd")); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("x"), cleanroom.MaxChangeFileBytes+1)
	if err := os.WriteFile(filepath.Join(layout.Workspace, "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	set, err := Changes(layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Changes) != 0 || len(set.Skipped) != 2 {
		t.Fatalf("set = %+v", set)
	}
}

func TestChangesReportsExecutableBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launcher runs in the Linux virtual machine")
	}
	layout := testLayout(t)
	write(t, layout.Source, "run.sh", "#!/bin/sh\n")
	if err := prepareWorkspace(layout); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(layout.Workspace, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	set, err := Changes(layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Changes) != 1 || !set.Changes[0].Executable || set.Changes[0].Kind != cleanroom.ChangeModify {
		t.Fatalf("set = %+v", set)
	}
}

func TestWriteChangesNeedsACopy(t *testing.T) {
	layout := testLayout(t)
	var out bytes.Buffer
	if err := WriteChanges(layout, &out); err == nil {
		t.Fatal("a clean room without a copy reported changes")
	}
}

func TestReadRoomRefusesOtherVersions(t *testing.T) {
	layout := testLayout(t)
	data, _ := json.Marshal(cleanroom.RoomFile{Version: cleanroom.RoomVersion + 1, RelayPort: 1, VsockPort: 1})
	if err := os.WriteFile(filepath.Join(layout.Config, cleanroom.RoomFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := layout.readRoom(); err == nil {
		t.Fatal("a room description of another version was accepted")
	}
}

func TestGuestEnvHoldsNothingOfTheHost(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-should-not-pass")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "should-not-pass")
	for _, entry := range guestEnv(testLayout(t)) {
		if strings.Contains(entry, "should-not-pass") {
			t.Fatalf("the clean room environment holds %s", entry)
		}
	}
}
