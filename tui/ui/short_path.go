package ui

import (
	"os"
	"path/filepath"
	"strings"
)

// ShortPath is a path for a person to read: the home folder of the person is
// "~". A path that is not absolute, and an address, stay as they are.
func ShortPath(path string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	path = filepath.Clean(path)
	home, err := os.UserHomeDir() //nolint:forbidigo // a path for a person to read, not a Crude path
	if err != nil || strings.TrimSpace(home) == "" {
		return path
	}
	rel, err := filepath.Rel(filepath.Clean(home), path)
	switch {
	case err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)):
		return path
	case rel == ".":
		return "~"
	}
	return "~" + string(filepath.Separator) + rel
}
