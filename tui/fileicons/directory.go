package fileicons

import "strings"

// Directory uses Crude's filled folder and action glyphs for host shortcuts and matching tree rows.
// A caller that has a configured place uses its role instead of its basename.
func Directory(name string, expanded bool) string {
	switch strings.ToLower(name) {
	case "home":
		return "\uf015"
	case "desktop":
		return "\uf108"
	case "documents", "docs":
		return "\uf15c"
	case "downloads":
		return "\uf019"
	case "pictures", "images":
		return "\uf03e"
	case "music", "audio":
		return "\uf001"
	case "videos", "movies":
		return "\uf03d"
	case "public", "shared":
		return "\uf0c0"
	case "templates":
		return "\uf0c5"
	case ".git", ".github":
		return "\uf418"
	case "src", "source", "projects", "code", "dev":
		return "\uf121"
	case "tests", "test":
		return "\uf0c3"
	case "assets", "packages", "node_modules", "vendor":
		return "\uf1b2"
	case "etc", "config", ".config", "settings":
		return SettingsGear
	case "bin", "scripts":
		return "\U000f018d"
	case "build", "dist", "out", "target":
		return "\uf085"
	case "trash", "$recycle.bin", ".trash":
		return "\uf1f8"
	}
	if expanded {
		return OpenFolder
	}
	return Folder
}
