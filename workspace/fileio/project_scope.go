package fileio

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"crude/types/usertext"
)

// A scope is compiled once per request. Keep the original folder spelling
// for disk access; masks always use paths relative to the workspace.
type projectScope struct {
	folder, prefix  string
	masks           []projectMask
	includes, paths bool
}

type projectMask struct {
	parts           []string
	exclude, byName bool
}

func searchPathCase(s string) string {
	if filepath.Separator == '\\' {
		return strings.ToLower(s)
	}
	return s
}

// A Windows drive must not become a relative folder on a Unix core.
func drivePrefix(s string) bool {
	return len(s) >= 2 && s[1] == ':' && (s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z')
}

func compileProjectScope(opts ProjectSearchOptions) (projectScope, error) {
	var scope projectScope
	for raw := range strings.SplitSeq(opts.Files, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		pattern, exclude := strings.CutPrefix(raw, "!")
		pattern = searchPathCase(strings.ReplaceAll(strings.TrimSpace(pattern), `\`, "/"))
		if strings.HasSuffix(pattern, "/") {
			pattern += "**" // "docs/" is everything in that folder
		}
		parts := strings.Split(pattern, "/")
		for i, part := range parts {
			if _, err := filepath.Match(part, ""); err != nil || part == "" || part == "." || part == ".." || strings.ContainsRune(part, 0) || i == 0 && drivePrefix(part) {
				return projectScope{}, usertext.InputError(fmt.Sprintf("Correct the invalid file mask %q.", raw))
			}
		}
		scope.masks = append(scope.masks, projectMask{parts: parts, byName: len(parts) == 1, exclude: exclude})
		scope.includes = scope.includes || !exclude
		scope.paths = scope.paths || len(parts) > 1
	}
	folder := strings.ReplaceAll(opts.Folder, `\`, "/")
	if folder == "" || folder == "." || folder == "./" {
		return scope, nil
	}
	folder = strings.TrimPrefix(strings.TrimSuffix(folder, "/"), "./")
	if !fs.ValidPath(folder) || !filepath.IsLocal(folder) || drivePrefix(folder) || strings.ContainsRune(folder, 0) {
		return projectScope{}, usertext.InputError(fmt.Sprintf("Choose a folder inside the workspace instead of %q.", opts.Folder))
	}
	scope.folder = folder
	scope.prefix = searchPathCase(folder) + "/"
	return scope, nil
}

// Check each component before traversing the next one. Selecting a folder
// directly must not bypass the ordinary hidden/dependency and link rules.
func (s projectScope) start(ctx context.Context, root string, hidden bool) (string, error) {
	if s.folder == "" {
		return root, nil
	}
	dir := root
	for part := range strings.SplitSeq(s.folder, "/") {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if filepath.Separator == '\\' && (strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ")) {
			return "", usertext.InputError(fmt.Sprintf("Choose an unambiguous folder name instead of %q.", s.folder))
		}
		dir = filepath.Join(dir, part)
		entry, err := os.Lstat(dir)
		switch {
		case os.IsNotExist(err):
			return "", usertext.InputError(fmt.Sprintf("The search folder %q does not exist.", s.folder))
		case err != nil:
			return "", usertext.InputError(fmt.Sprintf("Cannot read the search folder %q.", s.folder))
		case entry.Mode()&os.ModeSymlink != 0:
			return "", usertext.InputError(fmt.Sprintf("Choose a folder without links instead of %q.", s.folder))
		case !entry.IsDir():
			return "", usertext.InputError(fmt.Sprintf("Choose a folder instead of the file %q.", s.folder))
		case shouldSkipDir(searchPathCase(part), hidden):
			return "", usertext.InputError(fmt.Sprintf("The search excludes folder %q.", s.folder))
		}
	}
	return dir, nil
}

// matchFile reports folder membership separately so an in-memory catalog
// can distinguish an absent folder from a mask that matched no files.
func (s projectScope) matchFile(rel string) (inFolder, matched bool) {
	if len(s.masks) == 0 && s.prefix == "" {
		return true, true
	}
	rel = searchPathCase(filepath.ToSlash(rel))
	if !strings.HasPrefix(rel, s.prefix) {
		return false, false
	}
	var parts []string
	if s.paths {
		parts = strings.Split(rel, "/")
	}
	name := rel[strings.LastIndexByte(rel, '/')+1:]
	accepted := !s.includes
	for _, m := range s.masks {
		if accepted && !m.exclude {
			continue
		}
		target := parts
		if m.byName {
			target = []string{name}
		}
		if matchSegments(m.parts, target) {
			if m.exclude {
				return true, false
			}
			accepted = true
		}
	}
	return true, accepted
}

// mayDescend rejects only proven dead branches. A name mask can match at
// any depth. For a path mask the prefix up to the first ** is mandatory;
// beyond it a descendant can still supply all remaining segments.
func (s projectScope) mayDescend(rel string) bool {
	if !s.paths {
		return true
	}
	dir := strings.Split(searchPathCase(rel), "/")
	possible := !s.includes
	for _, m := range s.masks {
		if m.exclude {
			if m.parts[len(m.parts)-1] == "**" && matchSegments(m.parts, dir) {
				return false
			}
			continue
		}
		if possible {
			continue
		}
		if m.byName {
			possible = true
			continue
		}
		n := 0
		for n < len(dir) && n < len(m.parts) && m.parts[n] != "**" {
			n++
		}
		possible = n < len(m.parts) && matchSegments(m.parts[:n], dir[:n])
	}
	return possible
}
