// Package damagedsession names the sessions whose saved data the startup check
// found damaged. Every reader and writer of a session file asks it first, so the
// files stay unchanged and the other sessions work.
package damagedsession

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"crude/types/usertext"
)

// Err refuses a whole session family without treating it as missing.
const Err = usertext.InputError("Crude cannot open this session. Its saved data is damaged. Keep the original files and restore a backup in a separate profile.")

// Set records the families that the startup survey could not safely open.
// A child cannot run independently of its parent's recovery and work records.
type Set struct{ roots map[string]struct{} }

func familyPath(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	if dir := filepath.Dir(path); filepath.Base(dir) == "subagents" {
		return filepath.Dir(dir) + ".db"
	}
	return path
}

// Add records a damaged parent or child database from the profile survey.
func (d *Set) Add(path string) {
	if d.roots == nil {
		d.roots = make(map[string]struct{})
	}
	d.roots[familyPath(path)] = struct{}{}
}

// Contains reports whether this family must stay out of an update.
func (d Set) Contains(path string) bool {
	if len(d.roots) == 0 {
		return false
	}
	_, found := d.roots[familyPath(path)]
	return found
}

// A core owns one profile from its pre-admission survey through shutdown. Key
// by absolute path so another profile's session with the same ID is independent.
var isolated sync.Map // family path -> *Set

// Protect installs the survey before any session service starts. The core
// releases it after closing its last workspace. No marker is written to disk.
func (d Set) Protect() func() {
	for path := range d.roots {
		isolated.Store(path, &d)
	}
	return func() {
		isolated.Range(func(key, owner any) bool {
			if owner == &d {
				isolated.CompareAndDelete(key, owner)
			}
			return true
		})
	}
}

// Move follows an entire workspace into or out of recovery storage.
// The caller holds the workspace storage lock through the directory move.
func Move(from, to string) {
	oldDir := familyPath(filepath.Join(from, "sessions"))
	newDir := familyPath(filepath.Join(to, "sessions"))
	isolated.Range(func(key, owner any) bool {
		path := key.(string)
		if filepath.Dir(path) == oldDir {
			isolated.Store(filepath.Join(newDir, filepath.Base(path)), owner)
			isolated.CompareAndDelete(key, owner)
		}
		return true
	})
}

// Check applies the startup decision before opening or changing a
// session file. It does not stat the file or attempt a repair on the UI thread.
func Check(path string) error {
	if _, found := isolated.Load(familyPath(path)); found {
		return Err
	}
	return nil
}
