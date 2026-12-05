// Package configfile owns the application configuration file's native lifetime:
// process locking, checked replacement and joined change observation.
package configfile

import (
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
)

// Rewrite reads and replaces one config under its stable sidecar lock. The
// caller owns decoding and whether a missing or invalid document can be
// replaced. Same-directory staging preserves the prior file on write failure.
func Rewrite(path string, mutate func([]byte, error) ([]byte, error)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	lock := flock.New(path + ".lock")
	if err := lock.Lock(); err != nil {
		return err
	}
	defer func() { _ = lock.Unlock() }()

	before, readErr := os.ReadFile(path)
	data, err := mutate(before, readErr)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(0600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return nil
}
