package tools

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/logger"
	"crude/workspace/fileio"
	"golang.org/x/sys/windows"
)

type patchSharingFixture struct {
	root, target, operand        string
	editor                       *fileio.Editor
	log                          *logger.Logger
	prepared, committed, aborted int
}

func newPatchSharingFixture(t *testing.T, outside bool) *patchSharingFixture {
	t.Helper()
	root := t.TempDir()
	dir, operand := root, "inside.txt"
	if outside {
		dir = t.TempDir()
		operand = filepath.ToSlash(filepath.Join(dir, "outside.txt"))
	}
	target := filepath.Join(dir, filepath.Base(operand))
	if err := os.WriteFile(target, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	log, err := logger.New(logger.Options{HomeDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return &patchSharingFixture{root: root, target: target, operand: operand, editor: fileio.NewEditor("patch-sharing", log), log: log}
}

func (f *patchSharingFixture) options() *ToolOptions {
	return &ToolOptions{WorkDir: f.root, PrepareMutation: func(r fileio.MutationReceipt) (fileio.MutationComplete, error) {
		if r.OperationName != "apply_patch" {
			return nil, os.ErrInvalid
		}
		f.prepared++
		return func(_ string, committed bool) error {
			if committed {
				f.committed++
			} else {
				f.aborted++
			}
			return nil
		}, nil
	}}
}

func (f *patchSharingFixture) patch(t *testing.T) ToolResult {
	t.Helper()
	input := "*** Begin Patch\n*** Update File: " + f.operand + "\n@@\n-old\n+new\n*** End Patch"
	return ExecuteWithJSONOptions("apply_patch", map[string]any{"input": input}, nil, f.editor, false, f.log, t.Context(), f.options())
}

func (f *patchSharingFixture) content(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(f.target)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func forPatchScopes(t *testing.T, run func(*testing.T, *patchSharingFixture)) {
	t.Helper()
	for _, tc := range []struct {
		name    string
		outside bool
	}{{"workspace", false}, {"outside", true}} {
		t.Run(tc.name, func(t *testing.T) { run(t, newPatchSharingFixture(t, tc.outside)) })
	}
}

// The real read_file tool returns only after its file handle is closed, both
// for a workspace file and for an otherwise authorized external file.
func TestReadFileReleasesHandleBeforePatch(t *testing.T) {
	forPatchScopes(t, func(t *testing.T, f *patchSharingFixture) {
		result := ExecuteWithJSONOptions("read_file", map[string]any{"path": f.target}, nil, f.editor, false, f.log, t.Context(), f.options())
		if strings.HasPrefix(result.Content, "Error:") || !strings.Contains(result.Content, "old") {
			t.Fatalf("read: %s", result.Content)
		}
		name, err := windows.UTF16PtrFromString(f.target)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatalf("read_file retained a handle: %v", err)
		}
		_ = windows.CloseHandle(h)
		result = f.patch(t)
		if strings.HasPrefix(result.Content, "Error:") || f.content(t) != "new\n" || f.prepared != 1 || f.committed != 1 || f.aborted != 0 {
			t.Fatalf("patch after read: %s, prepared=%d committed=%d aborted=%d", result.Content, f.prepared, f.committed, f.aborted)
		}
	})
}

// Crude's own share-delete reader can overlap an authorized patch. The old
// reader keeps its original bytes; a new open sees the complete replacement.
func TestPatchSucceedsWhileCrudeSharedReaderIsOpen(t *testing.T) {
	forPatchScopes(t, func(t *testing.T, f *patchSharingFixture) {
		reader, err := fileio.OpenReadSharedDelete(f.target)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = reader.Close() }()
		result := f.patch(t)
		if strings.HasPrefix(result.Content, "Error:") {
			t.Fatalf("patch with Crude reader: %s", result.Content)
		}
		old, err := io.ReadAll(reader)
		if err != nil || string(old) != "old\n" || f.content(t) != "new\n" || f.prepared != 1 || f.committed != 1 || f.aborted != 0 {
			t.Fatalf("reader=%q err=%v new=%q prepared=%d committed=%d aborted=%d", old, err, f.content(t), f.prepared, f.committed, f.aborted)
		}
	})
}

// A reader that denies deletion is different from Crude's shared reader: do
// not bypass it with an in-place write, lose bytes, or mark a failed edit done.
func TestPatchRefusesAnExternalNonSharingReaderWithoutLosingData(t *testing.T) {
	forPatchScopes(t, func(t *testing.T, f *patchSharingFixture) {
		reader, err := os.Open(f.target)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = reader.Close() }()
		result := f.patch(t)
		if !strings.HasPrefix(result.Content, "Error:") || f.content(t) != "old\n" || f.prepared != 1 || f.committed != 0 || f.aborted != 1 {
			t.Fatalf("locked patch: %s, prepared=%d committed=%d aborted=%d", result.Content, f.prepared, f.committed, f.aborted)
		}
		if err := reader.Close(); err != nil {
			t.Fatal(err)
		}
		result = f.patch(t)
		if strings.HasPrefix(result.Content, "Error:") || f.content(t) != "new\n" || f.prepared != 2 || f.committed != 1 || f.aborted != 1 {
			t.Fatalf("patch after release: %s, prepared=%d committed=%d aborted=%d", result.Content, f.prepared, f.committed, f.aborted)
		}
	})
}
