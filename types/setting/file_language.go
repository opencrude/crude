package setting

import (
	"path"
	"strings"
)

// PlainTextLanguage is the Editor.FileLanguages value that shows a file
// without highlighting. Every other value is a code-intelligence catalog
// language ID.
const PlainTextLanguage = "plaintext"

// FileLanguageKey identifies a file in Editor.FileLanguages. Windows paths
// are case-insensitive, so a drive or UNC path is lowercased; every key uses
// forward slashes.
func FileLanguageKey(name string) string {
	if name == "" {
		return ""
	}
	if len(name) > 2 && name[1] == ':' && (name[2] == '/' || name[2] == '\\') || strings.HasPrefix(name, `\\`) {
		name = strings.ToLower(strings.ReplaceAll(name, `\`, "/"))
	}
	return path.Clean(name)
}
