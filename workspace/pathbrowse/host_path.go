package pathbrowse

import (
	"path"
	"path/filepath"
	"strings"
)

// WindowsVolume splits a slash-normalized host path at its drive or share.
// Keep .. inside that volume, also for extended-length drive and UNC paths.
func WindowsVolume(s string) string {
	if len(s) >= 3 && s[1:3] == ":/" {
		return s[:2]
	}
	if !strings.HasPrefix(s, "//") {
		return ""
	}
	start := 2
	if len(s) >= 8 && strings.EqualFold(s[:8], "//?/UNC/") {
		start = 8
	}
	server, rest, ok := strings.Cut(s[start:], "/")
	if !ok || server == "" {
		return ""
	}
	share, _, _ := strings.Cut(rest, "/")
	if share == "" {
		return ""
	}
	return s[:start+len(server)+1+len(share)]
}

// LiteralPath recognizes either host syntax without ever consulting the shell's cwd.
func LiteralPath(value string) string {
	if strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	if strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//") {
		return value
	}
	if len(value) >= 3 && value[1] == ':' && (value[2] == '/' || value[2] == '\\') && ('A' <= value[0] && value[0] <= 'Z' || 'a' <= value[0] && value[0] <= 'z') {
		return value
	}
	if (strings.HasPrefix(value, `\\`) || strings.HasPrefix(value, "//")) && WindowsVolume(strings.ReplaceAll(value, `\`, "/")) != "" {
		return value
	}
	return ""
}

// HostPath keeps a POSIX root and literal backslashes even on a Windows client.
// A Windows path always uses its host separator, including on a Unix client.
func HostPath(value string) string {
	if strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//") {
		return path.Clean(value)
	}
	if filepath.Separator == '/' && LiteralPath(value) != "" {
		slashes := strings.ReplaceAll(value, `\`, "/")
		if v := WindowsVolume(slashes); v != "" {
			return strings.ReplaceAll(v+path.Clean("/"+slashes[len(v):]), "/", `\`)
		}
	}
	return filepath.Clean(value)
}

// SplitHostPath returns a clean absolute parent and leaf. At a volume root
// it returns the root itself and an empty leaf.
func SplitHostPath(value string) (string, string) {
	value = HostPath(value)
	if strings.HasPrefix(value, "/") {
		if value == "/" {
			return value, ""
		}
		return path.Dir(value), path.Base(value)
	}
	if filepath.Separator == '/' && LiteralPath(value) != "" {
		slash := strings.ReplaceAll(value, `\`, "/")
		vol := WindowsVolume(slash)
		if len(slash) <= len(vol)+1 {
			return value, ""
		}
		return strings.ReplaceAll(vol+path.Dir(slash[len(vol):]), "/", `\`), path.Base(slash)
	}
	dir := filepath.Dir(value)
	if dir == value {
		return dir, ""
	}
	return dir, filepath.Base(value)
}

// Descendant returns a slash-separated child path for picker ranking. It
// is not an authorization check; the host checks disk identity itself.
func Descendant(root, candidate string) (string, bool) {
	root, candidate = HostPath(root), HostPath(candidate)
	win := !strings.HasPrefix(root, "/")
	if win {
		root = strings.ReplaceAll(root, `\`, "/")
		candidate = strings.ReplaceAll(candidate, `\`, "/")
	}
	prefix := strings.TrimSuffix(root, "/") + "/"
	if len(candidate) <= len(prefix) {
		return "", false
	}
	if strings.HasPrefix(candidate, prefix) || win && strings.EqualFold(candidate[:len(prefix)], prefix) {
		return candidate[len(prefix):], true
	}
	return "", false
}
