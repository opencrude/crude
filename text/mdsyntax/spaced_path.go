package mdsyntax

import (
	"strings"
	"unicode"
)

// MaxSpacedPath bounds the search for the end of a path with spaces and its
// title, so text with many unclosed links stays linear.
const MaxSpacedPath = 1024

// SpacedPath finds a file path with spaces that is written as a bare link
// destination, as in ![Map](my docs/map.png "Title"). i is the offset after
// the opening parenthesis. CommonMark ends a bare destination at its first
// space and leaves the whole link as text, so call it only where the
// standard finds no link. It reports false for text that does not name a
// file: a link's meaning never changes, and prose in parentheses stays prose.
func SpacedPath(t string, i int) (start, end int, ok bool) {
	for i < len(t) && t[i] == ' ' {
		i++
	}
	start, limit := i, min(len(t), i+MaxSpacedPath)
	depth, spaced := 0, false
	for i < limit {
		switch c := t[i]; c {
		case '\\':
			if i+1 < limit && isASCIIPunct(t[i+1]) {
				i++
			}
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return start, i, spaced && namesFile(t[start:i])
			}
			depth--
		case ' ':
			end = i
			for i < limit && t[i] == ' ' {
				i++
			}
			if i == limit {
				return 0, 0, false
			}
			if t[i] == ')' && depth == 0 {
				return start, end, spaced && namesFile(t[start:end])
			}
			if _, _, next, titled := linkTitle(t[:limit], i); titled && peek(t, spnl(t, next)) == ')' {
				return start, end, spaced && namesFile(t[start:end])
			}
			spaced = true
			continue
		case '\n', '\r', '\t':
			return 0, 0, false
		}
		i++
	}
	return 0, 0, false
}

// namesFile reports whether a destination can only be a local file: its last
// part has an extension, and it holds nothing that a file name cannot.
func namesFile(path string) bool {
	path, _, _ = strings.Cut(path, "#")
	if len(path) > 7 && strings.EqualFold(path[:7], "file://") {
		path = path[7:]
	}
	// Source coordinates, as in main.go:12:3.
	for range 2 {
		if head, digits, ok := strings.CutLast(path, ":"); ok && digits != "" && strings.Trim(digits, "0123456789") == "" {
			path = head
		}
	}
	if slash := strings.TrimLeft(path, "/"); len(slash) > 2 && slash[1] == ':' && (slash[2] == '/' || slash[2] == '\\') && isAlnum(slash[0]) {
		path = slash[2:]
	}
	if strings.ContainsAny(path, `<>:"|?*`) || strings.ContainsFunc(path, unicode.IsControl) {
		return false
	}
	dot := strings.LastIndexByte(path, '.')
	if dot < 0 || dot+1 == len(path) {
		return false
	}
	letter := false
	for _, r := range path[dot+1:] {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
		letter = letter || unicode.IsLetter(r)
	}
	return letter
}
