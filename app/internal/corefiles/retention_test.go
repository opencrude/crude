package corefiles

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func writeAged(t *testing.T, path, text string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestPruneImagesKeepsRecentAndUnrelatedFiles(t *testing.T) {
	home := t.TempDir()
	images := ImageDir(home)
	writeAged(t, filepath.Join(images, imagePrefix+"old"), "old", 48*time.Hour)
	writeAged(t, filepath.Join(images, imagePrefix+"recent"), "recent", time.Hour)
	writeAged(t, filepath.Join(images, "unrelated.txt"), "keep", 48*time.Hour)
	count, _ := PruneImages(home)
	_, oldErr := os.Stat(filepath.Join(images, imagePrefix+"old"))
	_, recentErr := os.Stat(filepath.Join(images, imagePrefix+"recent"))
	_, otherErr := os.Stat(filepath.Join(images, "unrelated.txt"))
	if recentErr != nil || otherErr != nil {
		t.Fatal("a recent image or another file was removed")
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		if count != 1 || oldErr == nil {
			t.Fatalf("an unused old image stayed: removed %d", count)
		}
	}
}

// Updating last-use metadata must not look like an image mutation to another
// concurrent starter's digest verification. No extra marker files are needed.
func TestCoreImageReuseDoesNotChangeItsModificationGeneration(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "source.exe")
	content := []byte("verified immutable image")
	if err := os.WriteFile(path, content, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	image, err := StageImage(home, path, digest)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := StageImage(home, path, digest); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("last-use tracking changed the immutable image generation")
	}
	if err := VerifyImage(image, digest); err != nil {
		t.Fatal(err)
	}
}
