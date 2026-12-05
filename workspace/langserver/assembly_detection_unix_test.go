//go:build unix

package langserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"crude/types/setting"
)

func TestAssemblyDiscoveryIgnoreFIFODoesNotWaitForWriter(t *testing.T) {
	root := t.TempDir()
	writeTree(t, filepath.Join(root, "main.go"), "package main")
	if err := unix.Mkfifo(filepath.Join(root, ".gitignore"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan *assemblyDiscovery, 1)
	go func() { done <- discoverProjectLanguages(ctx, root, setting.DefaultLSP()) }()
	select {
	case found := <-done:
		if found.err != nil || found.languages["go"] == nil {
			t.Fatalf("special ignore input changed source evidence: %+v", found)
		}
	case <-ctx.Done():
		t.Fatal("discovery waited for a FIFO writer")
	}
}

func TestAssemblyDiscoveryUnreadableSubtreeIsNotComplete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	root := t.TempDir()
	subtree := filepath.Join(root, "private")
	writeTree(t, filepath.Join(subtree, "only.php"), "<?php")
	if err := os.Chmod(subtree, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(subtree, 0700); err != nil {
			t.Error(err)
		}
	})
	found := discoverProjectLanguages(context.Background(), root, setting.DefaultLSP())
	if found.err == nil {
		t.Fatalf("unreadable subtree claimed complete discovery: %+v", found)
	}
}
