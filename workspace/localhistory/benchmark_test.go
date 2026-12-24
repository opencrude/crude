package localhistory

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkSnapshotAfterOneSmallEdit(b *testing.B) {
	workspace := b.TempDir()
	store, err := Open(b.TempDir(), workspace)
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	for i := range 1000 {
		path := filepath.Join(workspace, fmt.Sprintf("src/%04d.txt", i))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("stable content\n"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := store.Snapshot(context.Background(), SnapshotOptions{}); err != nil {
		b.Fatal(err)
	}

	for i := 0; b.Loop(); i++ {
		path := filepath.Join(workspace, "src", "0001.txt")
		if err := os.WriteFile(path, fmt.Appendf(nil, "edit %d\n", i), 0o644); err != nil {
			b.Fatal(err)
		}
		if _, changed, err := store.SnapshotIfChanged(context.Background(), SnapshotOptions{}); err != nil || !changed {
			b.Fatalf("changed=%v err=%v", changed, err)
		}
	}
}

func BenchmarkRestorePathsPreview(b *testing.B) {
	workspace := b.TempDir()
	s, err := Open(b.TempDir(), workspace)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	if err := os.WriteFile(filepath.Join(workspace, "large"), make([]byte, 4<<20), 0o644); err != nil {
		b.Fatal(err)
	}
	base, err := s.Snapshot(b.Context(), SnapshotOptions{})
	if err != nil {
		b.Fatal(err)
	}
	if err := os.Rename(filepath.Join(workspace, "large"), filepath.Join(workspace, "moved")); err != nil {
		b.Fatal(err)
	}
	data := []byte(strings.Repeat("sample", 8192))
	for i := range 24 {
		if err := os.WriteFile(filepath.Join(workspace, fmt.Sprintf("other-%d.txt", i)), data, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.PlanRestorePaths(b.Context(), base.ID, SnapshotOptions{}, []string{"large"}); err != nil {
			b.Fatal(err)
		}
	}
}
