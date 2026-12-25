// Package testhome isolates a test binary from the developer's user profile.
package testhome

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Run points every profile root Crude resolves at one fresh directory, runs the
// package tests and removes it. Data paths come from os.UserHomeDir (USERPROFILE
// on Windows, HOME elsewhere) and the platform data dirs, so a test that only
// overrides HOME still wrote workspaces, sessions and history into the real
// Windows profile. Tests may still t.Setenv narrower homes of their own.
//
// Go toolchain state that defaults beneath those roots stays pinned to the
// developer's real locations: tests that run `go` in fixture modules must not
// pay a cold build cache or reconfigure the toolchain per package.
func Run(m *testing.M) int {
	if err := isolate(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "testhome:", err)
		return 1
	}
	home := os.Getenv("HOME")
	code := m.Run()
	remove(home)
	return code
}

// remove deletes the test home. A process the tests started can hold a file
// in it for a moment after the tests end, and on Windows a single removal then
// leaves the directory behind, so the removal is retried for a short time.
func remove(home string) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := os.RemoveAll(home)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			_, _ = fmt.Fprintln(os.Stderr, "testhome: the test home was not removed:", err)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

const (
	homePrefix = "crude-test-home-"
	// outerHome names the home of the test binary that started this one. A
	// helper process often ends with os.Exit and cannot remove its own home, so
	// its home is inside the outer one, which goes with the tests.
	outerHome = "CRUDE_TEST_OUTER_HOME"
)

func newHome() (string, error) {
	if outer := os.Getenv(outerHome); outer != "" {
		if info, err := os.Stat(outer); err == nil && info.IsDir() {
			return os.MkdirTemp(outer, "h")
		}
	}
	removeAbandoned(os.TempDir())
	home, err := os.MkdirTemp("", homePrefix)
	if err != nil {
		return "", err
	}
	return home, os.Setenv(outerHome, home)
}

// removeAbandoned deletes the homes of test binaries that were killed. No test
// run takes two days.
func removeAbandoned(dir string) {
	homes, _ := filepath.Glob(filepath.Join(dir, homePrefix+"*"))
	for _, home := range homes {
		if info, err := os.Lstat(home); err == nil && info.IsDir() && time.Since(info.ModTime()) > 48*time.Hour {
			_ = os.RemoveAll(home)
		}
	}
}

func isolate() error {
	if err := normalizeTempDir(); err != nil {
		return err
	}
	pinned := map[string]string{}
	if realHome, err := os.UserHomeDir(); err == nil {
		pinned["GOPATH"] = filepath.Join(realHome, "go")
	}
	if cache, err := os.UserCacheDir(); err == nil {
		pinned["GOCACHE"] = filepath.Join(cache, "go-build")
	}
	if config, err := os.UserConfigDir(); err == nil {
		pinned["GOENV"] = filepath.Join(config, "go", "env")
	}
	for key, value := range pinned {
		if os.Getenv(key) != "" {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	home, err := newHome()
	if err != nil {
		return err
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_DATA_HOME"} {
		if err := os.Setenv(key, home); err != nil {
			return err
		}
	}
	// Git fixtures must behave the same on every developer machine: Git for
	// Windows' system config sets core.autocrlf=true, which changes checkout
	// bytes. Tests that exercise line-ending policy set it per repository.
	for key, value := range map[string]string{"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.DevNull} {
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	// A core that a test starts refreshes the public model catalogs. Tests
	// must not depend on, or reach, the internet: point each source at a
	// closed loopback port unless the run already chose an endpoint.
	for _, key := range []string{"OPENROUTER_MODELS_URL", "MODELS_DEV_URL", "LITELLM_MODELS_URL"} {
		if os.Getenv(key) != "" {
			continue
		}
		if err := os.Setenv(key, "http://127.0.0.1:9/model-catalog-unreachable"); err != nil {
			return err
		}
	}
	// A developer's dev profile must not leak in, and per-test HOME overrides
	// must keep deciding where crude data lives.
	return os.Unsetenv("CRUDE_HOME")
}
