// Package corepath has the path rules of the shell that runs in a browser. The
// browser has no paths of its own: every absolute path names a file on the
// computer that runs the core, and that computer can run Windows. Go gives a
// WebAssembly program the Unix rules only, for which C:\work\main.go is one
// long relative name.
//
// The package has the functions of path/filepath. webbuild gives it to every
// file of the shell that imports path/filepath, for the browser build only. A
// path that starts with a drive or with \\ follows the Windows rules; all others
// follow the rules of Go. A relative path that Rel returns has slashes.
package corepath

import (
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
)

// The names that need no other rules.
const (
	Separator     = filepath.Separator
	ListSeparator = filepath.ListSeparator
)

// The errors that end a walk.
var (
	SkipDir = filepath.SkipDir
	SkipAll = filepath.SkipAll
)

// Abs is filepath.Abs.
func Abs(name string) (string, error) {
	if IsAbs(name) {
		return Clean(name), nil
	}
	return filepath.Abs(name)
}

// EvalSymlinks is filepath.EvalSymlinks.
func EvalSymlinks(name string) (string, error) { return filepath.EvalSymlinks(name) }

// FromSlash is filepath.FromSlash.
func FromSlash(name string) string { return filepath.FromSlash(name) }

// Glob is filepath.Glob.
func Glob(pattern string) ([]string, error) { return filepath.Glob(pattern) }

// IsLocal is filepath.IsLocal.
func IsLocal(name string) bool {
	_, _, ok := windowsPath(name)
	return !ok && filepath.IsLocal(name)
}

// Localize is filepath.Localize.
func Localize(name string) (string, error) { return filepath.Localize(name) }

// Match is filepath.Match.
func Match(pattern, name string) (bool, error) { return filepath.Match(pattern, name) }

// SplitList is filepath.SplitList.
func SplitList(list string) []string { return filepath.SplitList(list) }

// Walk is filepath.Walk.
func Walk(root string, visit filepath.WalkFunc) error { return filepath.Walk(root, visit) }

// WalkDir is filepath.WalkDir.
func WalkDir(root string, visit fs.WalkDirFunc) error { return filepath.WalkDir(root, visit) }

// windowsPath cuts an absolute Windows path after its volume.
func windowsPath(name string) (volume, rest string, ok bool) {
	if len(name) >= 2 && name[1] == ':' && ('a' <= name[0]|0x20 && name[0]|0x20 <= 'z') {
		if len(name) == 2 || windowsSeparator(name[2]) {
			return name[:2], name[2:], true
		}
		return "", "", false
	}
	if !strings.HasPrefix(name, `\\`) {
		return "", "", false
	}
	// \\host\share is the volume of a network path.
	end := 2
	for part := 0; end < len(name); end++ {
		if windowsSeparator(name[end]) {
			if part++; part == 2 {
				break
			}
		}
	}
	return name[:end], name[end:], true
}

func windowsSeparator(c byte) bool { return c == '\\' || c == '/' }

func slashes(name string) string { return strings.ReplaceAll(name, `\`, "/") }

func backslashes(name string) string { return strings.ReplaceAll(name, "/", `\`) }

// Clean is filepath.Clean.
func Clean(name string) string {
	volume, rest, ok := windowsPath(name)
	if !ok {
		return filepath.Clean(name)
	}
	if rest == "" && !strings.HasPrefix(volume, `\\`) {
		return volume + "."
	}
	if rest == "" {
		return backslashes(volume)
	}
	return backslashes(volume + path.Clean(slashes(rest)))
}

// ToSlash is filepath.ToSlash.
func ToSlash(name string) string {
	if _, _, ok := windowsPath(name); ok {
		return slashes(name)
	}
	return filepath.ToSlash(name)
}

// Split is filepath.Split.
func Split(name string) (dir, file string) {
	volume, rest, ok := windowsPath(name)
	if !ok {
		return filepath.Split(name)
	}
	at := strings.LastIndexAny(rest, `\/`) + 1
	return volume + rest[:at], rest[at:]
}

// Join is filepath.Join. The first name decides the rules.
func Join(names ...string) string {
	for i, name := range names {
		if name == "" {
			continue
		}
		if _, _, ok := windowsPath(name); ok {
			return Clean(strings.Join(names[i:], `\`))
		}
		break
	}
	return filepath.Join(names...)
}

// Ext is filepath.Ext.
func Ext(name string) string {
	if _, _, ok := windowsPath(name); ok {
		return path.Ext(slashes(name))
	}
	return filepath.Ext(name)
}

// IsAbs is filepath.IsAbs.
func IsAbs(name string) bool {
	volume, rest, ok := windowsPath(name)
	if !ok {
		return filepath.IsAbs(name)
	}
	return rest != "" || strings.HasPrefix(volume, `\\`)
}

// Base is filepath.Base.
func Base(name string) string {
	_, rest, ok := windowsPath(name)
	if !ok {
		return filepath.Base(name)
	}
	if rest == "" {
		return "."
	}
	return backslashes(path.Base(slashes(rest)))
}

// Dir is filepath.Dir.
func Dir(name string) string {
	volume, rest, ok := windowsPath(name)
	if !ok {
		return filepath.Dir(name)
	}
	at := strings.LastIndexAny(rest, `\/`) + 1
	return Clean(volume + rest[:at])
}

// VolumeName is filepath.VolumeName.
func VolumeName(name string) string {
	if volume, _, ok := windowsPath(name); ok {
		return backslashes(volume)
	}
	return filepath.VolumeName(name)
}

// Rel is filepath.Rel. Windows ignores the case of names.
func Rel(base, target string) (string, error) {
	_, _, windowsBase := windowsPath(base)
	_, _, windowsTarget := windowsPath(target)
	if !windowsBase && !windowsTarget {
		return filepath.Rel(base, target)
	}
	from, to := strings.Split(slashes(Clean(base)), "/"), strings.Split(slashes(Clean(target)), "/")
	from, to = dropEmptyEnd(from), dropEmptyEnd(to)
	same := 0
	for same < len(from) && same < len(to) && strings.EqualFold(from[same], to[same]) {
		same++
	}
	if !windowsBase || !windowsTarget || !strings.EqualFold(VolumeName(base), VolumeName(target)) {
		return "", errors.New("Rel: can't make " + target + " relative to " + base)
	}
	names := make([]string, 0, len(from)-same+len(to)-same)
	for range len(from) - same {
		names = append(names, "..")
	}
	if names = append(names, to[same:]...); len(names) == 0 {
		return ".", nil
	}
	return strings.Join(names, "/"), nil
}

// dropEmptyEnd leaves out the empty name after the separator of C:\.
func dropEmptyEnd(names []string) []string {
	if n := len(names); names[n-1] == "" {
		return names[:n-1]
	}
	return names
}
