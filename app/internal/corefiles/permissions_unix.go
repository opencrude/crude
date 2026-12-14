//go:build !windows

package corefiles

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// ValidatePath checks the expected file type and native owner protection.
func ValidatePath(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if ok && stat.Uid != uint32(os.Geteuid()) {
		return &foreignOwnerError{path: path, root: stat.Uid == 0}
	}
	if !ok || info.Mode().Perm()&0o077 != 0 || (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return errors.New("core owner path is not private to the current user: " + path)
	}
	return nil
}

// A normal process cannot recover an item left by a root start itself.
type foreignOwnerError struct {
	path string
	root bool
}

func (e *foreignOwnerError) Error() string {
	if e.root {
		return fmt.Sprintf("Root owns %s. Ask your administrator to return this item to your account.", e.path)
	}
	return fmt.Sprintf("Another account owns %s. Use your own Crude profile.", e.path)
}

func (e *foreignOwnerError) Unwrap() error { return os.ErrPermission }

// SecurePath ensures a new core artifact is private to the current user.
func SecurePath(path string, directory bool) error {
	return ValidatePath(path, directory)
}
