package fileio

import (
	"path/filepath"
	"strings"
)

// SkipDependencyDir prevents an accidental picker or project search from descending
// into dependency, build, repository-metadata, and Crude state trees. Users
// can still navigate to an explicit path through the breadcrumb/path field.
func SkipDependencyDir(_ string, name string) bool {
	switch strings.ToLower(filepath.Base(name)) {
	case ".git", ".crude", "node_modules", "vendor", "target", "dist", "build", "out", "coverage":
		return true
	default:
		return false
	}
}
