package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/types/conversation"
	"crude/workspace/document"
	"crude/workspace/livedoc"
)

func TestIdleDocumentLeaseRefusesViewsAndRestoresOpen(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "retained.txt")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	s := livedoc.New(root, nil, nil)
	defer s.Close()
	owner := document.Owner{ClientID: "shell", Epoch: 1}
	d, err := s.Open(owner, path)
	if err != nil {
		t.Fatal(err)
	}
	// The directory watcher can briefly own the document lock. As in the
	// real stop path, wait only on the typed transient refusal.
	reserve := func() (func(), error) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for {
			release, err := s.BeginIdleLease()
			if !errors.Is(err, conversation.ErrIdleSettling) {
				return release, err
			}
			if time.Now().After(deadline) {
				t.Fatal("document operations did not settle:", err)
			}
			time.Sleep(time.Millisecond)
		}
	}
	if u, err := reserve(); err == nil {
		u()
		t.Fatal("open document accepted")
	} else if !strings.Contains(err.Error(), path) {
		t.Fatal(err)
	}
	if err := s.CloseView(owner, d.ID); err != nil {
		t.Fatal(err)
	}
	u, err := reserve()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(owner, path); err == nil {
		t.Fatal("document acquired during stop")
	}
	u()
	if _, err := s.Open(owner, path); err != nil {
		t.Fatal("refused stop broke open", err)
	}
}
