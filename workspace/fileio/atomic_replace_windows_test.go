package fileio

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSharedReplacementRejectsChangedSourceOrTarget(t *testing.T) {
	for _, changed := range []string{"stage", "target"} {
		t.Run(changed, func(t *testing.T) {
			dir := t.TempDir()
			stage, target := filepath.Join(dir, "stage"), filepath.Join(dir, "target")
			if err := os.WriteFile(stage, []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			sourceInfo, err := captureRenameIdentity(stage)
			if err != nil {
				t.Fatal(err)
			}
			targetInfo, err := captureRenameIdentity(target)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, changed)
			if err := os.Rename(path, path+".original"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("later work"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := replaceSharedFile(stage, target, sourceInfo, targetInfo, nil); err == nil {
				t.Fatal("replacement accepted a substituted file")
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "later work" {
				t.Fatalf("later work = %q, %v", data, err)
			}
			if _, err := os.Stat(stage); err != nil {
				t.Fatalf("stage disappeared after a refused replacement: %v", err)
			}
		})
	}
}

func TestSharedReplacementRejectsInPlaceChangeWithRestoredMtime(t *testing.T) {
	dir := t.TempDir()
	stage, target := filepath.Join(dir, "stage"), filepath.Join(dir, "target")
	if err := os.WriteFile(stage, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceInfo, err := captureRenameIdentity(stage)
	if err != nil {
		t.Fatal(err)
	}
	targetInfo, err := captureRenameIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("alt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(target, targetInfo.stat.ModTime(), targetInfo.stat.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := replaceSharedFile(stage, target, sourceInfo, targetInfo, nil); err == nil {
		t.Fatal("replacement overwrote an in-place change with the same size and mtime")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "alt" {
		t.Fatalf("later work = %q, %v", data, err)
	}
}

// Two different three-byte images must not compare equal even if every
// metadata field agrees. Exercise both comparisons without relying on the
// clock resolution of the Windows runner.
func TestSharedReplacementRequiresCapturedContent(t *testing.T) {
	for _, which := range []string{"stage", "target"} {
		t.Run(which, func(t *testing.T) {
			dir := t.TempDir()
			stage, target := filepath.Join(dir, "stage"), filepath.Join(dir, "target")
			if err := os.WriteFile(stage, []byte("new"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			a, err := captureRenameIdentity(stage)
			if err != nil {
				t.Fatal(err)
			}
			b, err := captureRenameIdentity(target)
			if err != nil {
				t.Fatal(err)
			}
			if which == "stage" {
				a.digest = b.digest
			} else {
				b.digest = a.digest
			}
			if err := replaceSharedFile(stage, target, a, b, nil); err == nil || WriteCommitted(err) {
				t.Fatalf("accepted a different %s image: %v", which, err)
			}
			for path, want := range map[string]string{stage: "new", target: "old"} {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("%s: %q, %v", path, got, err)
				}
			}
		})
	}
}

func TestSharedReplacementRechecksPreconditionBeforePublishing(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	checks := 0
	stale := errors.New("later work appeared")
	err = WriteAtomicChecked(target, []byte("new"), 0o600, func() error {
		checks++
		if checks == 1 {
			return nil
		}
		if err := os.WriteFile(target, []byte("later work"), 0o600); err != nil {
			return err
		}
		return stale
	})
	if !errors.Is(err, stale) || WriteCommitted(err) || checks != 2 {
		t.Fatalf("replacement result = %v, checks=%d", err, checks)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "later work" {
		t.Fatalf("later work = %q, %v", data, err)
	}
}

func TestSharedReplacementRefusesDifferentAccessMetadata(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Give the existing target a protected DACL unlike an inherited stage.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;OW)(A;;FA;;;SY)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(target, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	err = WriteAtomicChecked(target, []byte("new"), 0o600, nil)
	if err == nil || !strings.Contains(err.Error(), "file access metadata differs") || WriteCommitted(err) {
		t.Fatalf("replacement with different DACL = %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "old" {
		t.Fatalf("protected target = %q, %v", data, err)
	}
}

func TestSharedReplacementRespectsReadOnlyTarget(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o600) })
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if err := WriteAtomicChecked(target, []byte("new"), 0o600, nil); err == nil || WriteCommitted(err) {
		t.Fatalf("read-only target accepted replacement: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "old" {
		t.Fatalf("read-only target = %q, %v", data, err)
	}
}

func TestSharedReplacementWithLongUnicodePath(t *testing.T) {
	dir := t.TempDir()
	for range 5 {
		dir = filepath.Join(dir, strings.Repeat("long", 14))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "متن.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if err := WriteAtomicChecked(target, []byte("new"), 0o600, nil); err != nil {
		t.Fatal(err)
	}
	old, err := io.ReadAll(reader)
	if err != nil || string(old) != "old" {
		t.Fatalf("open reader = %q, %v", old, err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "new" {
		t.Fatalf("new target = %q, %v", data, err)
	}
	created := filepath.Join(dir, "جدید.txt")
	if err := WriteAtomicNewChecked(created, []byte("created"), 0o600, nil); err != nil {
		t.Fatalf("create at long path: %v", err)
	}
	if data, err := os.ReadFile(created); err != nil || string(data) != "created" {
		t.Fatalf("created target = %q, %v", data, err)
	}
}
