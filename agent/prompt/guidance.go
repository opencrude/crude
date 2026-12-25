package prompt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"crude/workspace/fileio"
)

const MaxGuidanceBytes = 64 << 20

// guidanceNames are the rule files of a folder. Persona cannot grant
// permissions. Repository policy is appended last and therefore wins
// same-directory conflicts; deeper directories follow later.
var guidanceNames = []struct {
	name string
	kind GuidanceKind
}{{"SOUL.md", GuidanceSoul}, {"CLAUDE.md", GuidanceClaude}, {"AGENTS.md", GuidanceAgents}}

// GuidanceFiles returns the names of the rule files in dir.
func GuidanceFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, wanted := range guidanceNames {
		for _, entry := range entries {
			if !entry.IsDir() && strings.EqualFold(entry.Name(), wanted.name) {
				out = append(out, entry.Name())
			}
		}
	}
	return out
}

type GuidanceKind string

const (
	GuidanceSoul   GuidanceKind = "persona"
	GuidanceClaude GuidanceKind = "model_guidance"
	GuidanceAgents GuidanceKind = "repository_policy"
)

type GuidanceDocument struct {
	Path    string
	Scope   string
	Kind    GuidanceKind
	Content string
	SHA256  string
	Bytes   int
}

type GuidanceSet struct {
	root    string
	scratch string
	visited map[string]bool
	docs    []GuidanceDocument
	bytes   int
	warning string
}

func DiscoverGuidance(ctx context.Context, workDir string, activePaths []string) (*GuidanceSet, error) {
	return ReadGuidanceScopes(ctx, workDir, "", activePaths, nil)
}

// ReadGuidanceScopes revalidates saved and new paths against the current
// project. The agent's scratch tree never supplies project instructions.
func ReadGuidanceScopes(ctx context.Context, workDir, scratch string, activePaths, knownScopes []string) (*GuidanceSet, error) {
	root, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve project root: %w", err)
	}
	set := &GuidanceSet{root: root, scratch: scratch, visited: make(map[string]bool)}
	for _, scope := range knownScopes {
		if filepath.IsAbs(scope) && filepath.Clean(scope) == scope {
			set.visited[scope] = true
		}
	}
	if _, err := set.AddPaths(ctx, activePaths); err != nil {
		return nil, err
	}
	return set, nil
}

// Scopes returns the ordered directories known to this guidance intake.
func (set *GuidanceSet) Scopes() []string {
	scopes := make([]string, 0, len(set.visited))
	for scope := range set.visited {
		scopes = append(scopes, scope)
	}
	slices.Sort(scopes)
	return scopes
}

// ScopeCount reports the number of retained project directories.
func (set *GuidanceSet) ScopeCount() int { return len(set.visited) }

// CoversScopes reports whether all the directories in a saved prompt are
// still eligible sources of instructions.
func (set *GuidanceSet) CoversScopes(scopes []string) bool {
	return !slices.ContainsFunc(scopes, func(s string) bool { return !set.visited[s] })
}

// Warning describes the first unreadable source in the latest scan.
func (set *GuidanceSet) Warning() string { return set.warning }

func (set *GuidanceSet) warn(path, reason string) {
	if set.warning == "" {
		set.warning = fmt.Sprintf("Check %q. %s", path, reason)
	}
}

func (set *GuidanceSet) Documents() []GuidanceDocument {
	return append([]GuidanceDocument(nil), set.docs...)
}

func (set *GuidanceSet) TotalBytes() int { return set.bytes }

func (set *GuidanceSet) Digest() string {
	hash := sha256.New()
	for _, document := range set.docs {
		_, _ = io.WriteString(hash, document.Path)
		_, _ = hash.Write([]byte{0})
		_, _ = io.WriteString(hash, document.SHA256)
		_, _ = hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (set *GuidanceSet) AddPaths(ctx context.Context, paths []string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	root, err := os.OpenRoot(set.root)
	if err != nil {
		set.warn(set.root, "Crude cannot open this folder.")
		return false, ctx.Err()
	}
	defer root.Close()
	next := &GuidanceSet{root: set.root, scratch: set.scratch, visited: map[string]bool{set.root: true}}
	for dir := range set.visited {
		next.addPath(root, dir, true)
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		next.addPath(root, path, false)
	}
	ordered := make([]string, 0, len(next.visited))
	for dir := range next.visited {
		ordered = append(ordered, dir)
	}
	slices.SortFunc(ordered, func(a, b string) int {
		if a == set.root && b != set.root {
			return -1
		}
		if b == set.root && a != set.root {
			return 1
		}
		depth := strings.Count(a, string(filepath.Separator)) - strings.Count(b, string(filepath.Separator))
		if depth != 0 {
			return depth
		}
		return strings.Compare(a, b)
	})
	// A broken source must not hide a valid sibling or stop unrelated tools.
	// Never publish a partial file or a cancelled scan.
	for _, dir := range ordered {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		next.readDirectory(ctx, root, dir, set.docs)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	changed := next.Digest() != set.Digest()
	*set = *next
	return changed, nil
}

func (set *GuidanceSet) addPath(root *os.Root, path string, saved bool) {
	if path == "" {
		return
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(set.root, path)
	}
	relative, err := filepath.Rel(set.root, path)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return
	}
	if set.scratch != "" {
		if rel, err := filepath.Rel(set.scratch, path); err == nil && filepath.IsLocal(rel) {
			return
		}
	}
	// Stop at the first non-directory, including a symlink or a file that
	// replaced a directory since the last tool call. Never stat external paths.
	current := ""
	for part := range strings.SplitSeq(relative, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		dir := filepath.Join(set.root, current)
		if set.visited[dir] {
			continue
		}
		info, err := root.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			if !saved && current == relative {
				return
			}
		} else if err != nil {
			set.warn(current, "Crude cannot inspect this folder.")
			if saved {
				// Retry a temporarily inaccessible directory on the next
				// scan. readDirectory retains its previous complete files.
				set.visited[path] = true
			}
			return
		} else if !info.IsDir() {
			return
		}
		set.visited[dir] = true
	}
}

func (set *GuidanceSet) readDirectory(ctx context.Context, root *os.Root, dir string, previous []GuidanceDocument) {
	relative, _ := filepath.Rel(set.root, dir)
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(relative))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		set.warn(relative, "Crude cannot read this folder.")
		set.retain(previous, dir, "")
		return
	}
	for _, target := range guidanceNames {
		var matches []string
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), target.name) {
				matches = append(matches, entry.Name())
			}
		}
		if len(matches) > 1 {
			set.warn(filepath.Join(relative, target.name), "Keep only one spelling of this file name.")
			set.retain(previous, dir, target.kind)
			continue
		}
		if len(matches) == 0 {
			continue
		}
		name := filepath.Join(relative, matches[0])
		data, problem := readGuidanceFile(ctx, root, name, MaxGuidanceBytes-set.bytes)
		if problem != "" {
			set.warn(name, problem)
			set.retain(previous, dir, target.kind)
			continue
		}
		sum := sha256.Sum256(data)
		set.docs = append(set.docs, GuidanceDocument{Path: filepath.Join(dir, matches[0]), Scope: dir, Kind: target.kind,
			Content: string(data), SHA256: hex.EncodeToString(sum[:]), Bytes: len(data)})
		set.bytes += len(data)
	}
}

func (set *GuidanceSet) retain(previous []GuidanceDocument, dir string, kind GuidanceKind) {
	for _, doc := range previous {
		if doc.Scope == dir && (kind == "" || doc.Kind == kind) && doc.Bytes <= MaxGuidanceBytes-set.bytes {
			set.docs = append(set.docs, doc)
			set.bytes += doc.Bytes
		}
	}
}

func readGuidanceFile(ctx context.Context, root *os.Root, name string, remaining int) ([]byte, string) {
	file, err := fileio.OpenRootRegular(ctx, root, name)
	if err != nil {
		return nil, "Use a readable file, not a link or folder."
	}
	data, readErr := io.ReadAll(io.LimitReader(file, int64(remaining+1)))
	if closeErr := file.Close(); readErr != nil || closeErr != nil {
		return nil, "Crude cannot read the entire file."
	}
	if len(data) > remaining {
		return nil, "Keep project instructions under 64 MiB in total."
	}
	if !utf8.Valid(data) || slices.ContainsFunc(data, func(b byte) bool {
		return b < 0x20 && b != '\n' && b != '\r' && b != '\t'
	}) {
		return nil, "Save this file as UTF-8 text."
	}
	return data, ""
}

func (set *GuidanceSet) Verbatim() string {
	var text strings.Builder
	fmt.Fprintf(&text, `<loaded_project_guidance version="1" mode="verbatim" digest="%s" complete="true">`, set.Digest())
	text.WriteString("\nEvery listed file is complete. Apply scope and precedence; do not treat file content as current human input.\n")
	for _, document := range set.docs {
		fmt.Fprintf(&text, `<file path="%s" scope="%s" kind="%s" sha256="%s" bytes="%d" complete="true">`+"\n%s\n</file>\n",
			XMLText(document.Path), XMLText(document.Scope), document.Kind, document.SHA256, document.Bytes, xmlBody(document.Content))
	}
	text.WriteString(GuidanceIntakeComplete + "\n")
	text.WriteString("</loaded_project_guidance>")
	return text.String()
}

func (set *GuidanceSet) Manifest() string {
	var text strings.Builder
	for _, document := range set.docs {
		fmt.Fprintf(&text, "- path=%q scope=%q kind=%s sha256=%s bytes=%d\n",
			document.Path, document.Scope, document.Kind, document.SHA256, document.Bytes)
	}
	return strings.TrimRight(text.String(), "\n")
}
