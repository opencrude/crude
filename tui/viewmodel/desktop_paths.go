package viewmodel

import (
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/internal/fileuri"
)

const (
	maxDropList  = 128 << 10
	maxDropFiles = 128
)

// A bracketed paste carries no source or coordinates. Recognize only a whole
// selection, never a path embedded in prose. These are terminal quoting rules,
// not a shell: no evaluation, glob, variable or home-directory expansion.
func desktopPaths(text string, windows bool) []string {
	if len(text) == 0 || len(text) > maxDropList || !utf8.ValidString(text) {
		return nil
	}
	text = strings.Trim(text, " \r\n\t")
	if text == "" {
		return nil
	}
	var paths []string
	uriList := strings.HasPrefix(text, "file:") || strings.HasPrefix(text, "#") || strings.HasPrefix(text, "copy\n") || strings.HasPrefix(text, "cut\n")
	if uriList {
		text = strings.TrimPrefix(strings.TrimPrefix(text, "copy\n"), "cut\n")
	}
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || uriList && strings.HasPrefix(line, "#") {
			continue
		}
		for line != "" {
			var word string
			if uriList {
				word, line, _ = strings.Cut(line, " ")
				if !strings.HasPrefix(word, "file:") {
					return nil
				}
			} else {
				word, line = dropWord(line, windows)
			}
			if strings.HasPrefix(word, "file:") {
				decoded, err := fileuri.LocalPath(word)
				if err != nil {
					return nil
				}
				word = decoded
				if windows {
					word = strings.TrimPrefix(word, "/")
				}
			}
			if !validDropPath(word, windows) || len(paths) >= maxDropFiles {
				return nil
			}
			if windows {
				word = strings.ReplaceAll(word, "/", `\`)
			}
			paths = append(paths, word)
			line = strings.TrimLeft(line, " \t")
		}
	}
	return paths
}

func validDropPath(name string, windows bool) bool {
	if !utf8.ValidString(name) || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) >= 0 {
		return false
	}
	if windows {
		name = strings.ReplaceAll(name, `\`, "/")
		drive := len(name) >= 4 && name[1:3] == ":/" && ((name[0] >= 'A' && name[0] <= 'Z') || (name[0] >= 'a' && name[0] <= 'z'))
		if !drive || strings.ContainsAny(name[3:], `<>:"|?*`) {
			return false
		}
		if runtime.GOOS == "windows" && !filepath.IsLocal(name[3:]) {
			return false
		}
		name = name[2:]
	} else if len(name) < 2 || name[0] != '/' || strings.Contains(name, `\`) {
		return false
	}
	if strings.Contains(name, "//") || strings.Contains(name, "/../") || strings.HasSuffix(name, "/..") || strings.Contains(name, "/./") || strings.HasSuffix(name, "/.") {
		return false
	}
	return true
}

// Windows Terminal quotes paths containing spaces but preserves separators
// and apostrophes. POSIX terminals use single quotes (including '\”), double
// quotes or backslash escapes. Quoting must balance within a single path.
func dropWord(s string, windows bool) (string, string) {
	if windows {
		if s[0] == '"' || s[0] == '\'' {
			name, tail, ok := strings.Cut(s[1:], s[:1])
			if !ok || tail != "" && tail[0] != ' ' && tail[0] != '\t' {
				return "", ""
			}
			return name, tail
		}
		if i := strings.IndexAny(s, " \t"); i >= 0 {
			return s[:i], s[i:]
		}
		return s, ""
	}
	var word strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote == 0 && (c == ' ' || c == '\t'):
			return word.String(), s[i:]
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
		case quote != 0 && c == quote:
			quote = 0
		case quote != '\'' && c == '\\':
			i++
			if i >= len(s) {
				return "", ""
			}
			if quote == '"' && !strings.ContainsRune("\\\"$`", rune(s[i])) {
				return "", ""
			}
			word.WriteByte(s[i])
		case quote == 0 && strings.ContainsRune(";|&<>`$", rune(c)):
			return "", ""
		default:
			word.WriteByte(c)
		}
	}
	if quote != 0 {
		return "", ""
	}
	return word.String(), ""
}
