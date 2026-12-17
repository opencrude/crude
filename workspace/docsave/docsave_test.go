package docsave

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/workspace/fileio"
)

func TestRecreateRejectsEvenAnExpectedExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exists.txt")
	if err := os.WriteFile(path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New()
	defer s.Close()
	for _, exists := range []bool{false, true} {
		result := s.Save(t.Context(), Request{Path: path, Reason: Recreate, Data: []byte("draft"), ExpectedExist: exists, ExpectedHash: sha256.Sum256([]byte("other"))})
		if !errors.Is(result.Err, ErrConflict) || result.Committed {
			t.Fatalf("recreate accepted an existing file: %+v", result)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "other" {
		t.Fatalf("existing file changed: %q %v", data, err)
	}
}

func TestDocumentSaveServiceCommitsExpectedSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")
	before := []byte("before\n")
	if err := os.WriteFile(path, before, 0o640); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	service := New()
	result := service.Save(context.Background(), Request{
		BufferID: "buffer", Path: path, Data: []byte("after\n"), Revision: 7,
		ExpectedHash: sha256.Sum256(before), ExpectedExist: true,
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "after\n" || result.DiskHash != sha256.Sum256(got) {
		t.Fatalf("disk=%q hash=%x", got, result.DiskHash)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != beforeInfo.Mode().Perm() {
		t.Fatalf("mode=%#o want %#o", info.Mode().Perm(), beforeInfo.Mode().Perm())
	}
}

func TestDocumentAutosaveDeadlineCannotSurviveCancelOrReplacement(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	s.Schedule("buffer", "file", 1, time.Hour)
	first := s.deadlines["buffer"].due
	s.Schedule("buffer", "file", 2, time.Hour)
	if s.AcceptDue(first) {
		t.Fatal("accepted replaced deadline")
	}
	second := s.deadlines["buffer"].due
	s.Cancel("buffer")
	if s.AcceptDue(second) {
		t.Fatal("accepted cancelled deadline")
	}
}

func TestClosedDocumentServiceCannotWrite(t *testing.T) {
	s := New()
	s.Close()
	path := filepath.Join(t.TempDir(), "file")
	result := s.Save(context.Background(), Request{Path: path, Data: []byte("late"), Reason: Manual})
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("error=%v", result.Err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("closed service wrote a file")
	}
}

func TestDocumentSaveCancelsWhileAnotherCrudeMutationOwnsLease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	before := []byte("before")
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	unlock := fileio.LockTreeMutation()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := New().Save(ctx, Request{
		Path: path, Data: []byte("after"), ExpectedExist: true, ExpectedHash: sha256.Sum256(before), Reason: Manual,
	})
	unlock()
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("error=%v", result.Err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "before" {
		t.Fatalf("cancelled save wrote %q", data)
	}
}

func TestDocumentSaveServiceRejectsExternalChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")
	before := []byte("before\n")
	if err := os.WriteFile(path, []byte("external\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := New().Save(context.Background(), Request{
		BufferID: "buffer", Path: path, Data: []byte("ours\n"), Revision: 2,
		ExpectedHash: sha256.Sum256(before), ExpectedExist: true,
	})
	if !errors.Is(result.Err, ErrConflict) {
		t.Fatalf("error=%v want conflict", result.Err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "external\n" {
		t.Fatalf("conflict overwrote disk with %q", got)
	}
}
