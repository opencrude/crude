// Package folderkind identifies home, personal and volume folders on this host.
package folderkind

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	KindRoot     = "root"
	KindHome     = "home"
	KindPersonal = "personal"
)

// Location is an existing directory. An empty Kind admits a project, including
// an empty or non-Git directory. A nonempty Kind identifies a top-level folder.
type Location struct {
	Path string
	Kind string
	// Warning reports incomplete optional personal-folder metadata. It does not
	// invalidate Path or relax canonical directory and volume-root validation.
	Warning string
}

// Inspect resolves links and preserves filesystem case. Classification uses
// directory identity, not names: children of personal folders remain projects.
func Inspect(path string) (Location, error) {
	path, info, err := Directory(path)
	if err != nil {
		return Location{}, err
	}
	root, err := volumeRoot(path, info)
	if err != nil {
		return Location{}, fmt.Errorf("inspect volume root: %w", err)
	}
	if root {
		return Location{Path: path, Kind: KindRoot}, nil
	}
	// This is personal-folder detection, not a Crude data path.
	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		homeErr = fmt.Errorf("locate personal home: %w", homeErr)
	}
	if home != "" && sameDirectory(info, home) {
		return Location{Path: path, Kind: KindHome}, nil
	}
	personal, err := personalDirectories(home)
	location := Location{Path: path}
	if warning := errors.Join(homeErr, err); warning != nil {
		location.Warning = warning.Error()
	}
	for _, candidate := range personal {
		if sameDirectory(info, candidate.Path) {
			location.Kind = KindPersonal
			break
		}
	}
	return location, nil
}

// Directory returns the resolved path and identity of an existing folder.
func Directory(path string) (string, os.FileInfo, error) {
	if path == "" {
		return "", nil, fmt.Errorf("directory path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", nil, err
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("%q is not a directory", path)
	}
	return resolved, info, nil
}

func sameDirectory(info os.FileInfo, path string) bool {
	// Personal folders may be disabled, absent or inaccessible. They are optional
	// candidates, never a reason to deny an unrelated project.
	other, err := os.Stat(path)
	return err == nil && other.IsDir() && os.SameFile(info, other)
}

// Place is an optional shortcut reported by the host that owns the files.
type Place struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Places returns configured personal folders in display order. Optional
// directories never get created as a side effect of opening a picker.
func Places() []Place {
	home, _ := os.UserHomeDir()
	dirs, _ := personalDirectories(home)
	if runtime.GOOS != "windows" {
		dirs = append([]Place{{Name: "Home", Path: home}}, dirs...)
	}
	seen := make(map[string]bool)
	out := dirs[:0]
	for _, dir := range dirs {
		// The trust classifier needs every personal directory. The picker
		// only needs frequent destinations for project files and assets.
		switch dir.Name {
		case "Home", "Desktop", "Documents", "Downloads", "Pictures":
		default:
			continue
		}
		if !filepath.IsAbs(dir.Path) {
			continue
		}
		path, err := filepath.EvalSymlinks(dir.Path)
		if err != nil {
			continue
		}
		key := path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			continue
		}
		seen[key] = true
		dir.Path = path
		out = append(out, dir)
	}
	return out
}
