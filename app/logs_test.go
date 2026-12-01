package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"crude/internal/logger"
)

func TestSecondCoreDoesNotRotateTheRunningCoresLog(t *testing.T) {
	home := coreTestHome(t)
	owner, err := lockCoreLifetime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Close() }()
	path := CoreLogPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	before := bytes.Repeat([]byte("active core evidence\n"), logger.ProcessLogRotateAbove/20+1)
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	if err := RunCore(CoreOptions{Home: home}); !errors.Is(err, errCoreOwned) {
		t.Fatalf("second core returned %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, before) {
		t.Fatal("a refused core changed the active log", err)
	}
	if _, err := os.Stat(path + ".1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused core rotated the active log")
	}
}
