package fileio

import (
	"bytes"
	"crude/text/textencoding"
	"crude/text/textsearch"
	"crude/types/usertext"
	"fmt"
	"os"
)

// MaxWorkspaceEditBytes is the transaction limit for original and replacement bytes combined.
const MaxWorkspaceEditBytes = 256 << 20

const errReplacementSize = usertext.InputError("The replacement is too large. Narrow the search or use a shorter replacement.")

// ProjectFileReplacement is one file's planned content after project replace.
type ProjectFileReplacement struct {
	Path         string
	RelativePath string
	OldContent   string
	NewContent   string
	Count        int
}

// ReplaceableMatch reports whether a search hit is a contiguous content span
// that project replace can rewrite. Filename-only and fuzzy subsequence hits
// are skipped so replace cannot scatter characters across a line.
func ReplaceableMatch(m ProjectSearchMatch) bool {
	if m.NameOnly || m.FuzzyOnly || m.Line < 1 || (m.EndLine > 0 && m.EndLine < m.Line) || m.Column < 0 || m.EndColumn < 0 || ((m.EndLine == 0 || m.EndLine == m.Line) && m.EndColumn < m.Column) {
		return false
	}
	if len(m.TextMatches) >= 2 {
		for i := 1; i < len(m.TextMatches); i++ {
			if m.TextMatches[i] != m.TextMatches[i-1]+1 {
				return false
			}
		}
	}
	return true
}

// PlanProjectReplace reads each unique file in matches and builds replacement
// contents. It does not write disk. Skipped is the number of hits that were
// not contiguous content matches.
func PlanProjectReplace(matches []ProjectSearchMatch, query, replacement string, opts ProjectSearchOptions) ([]ProjectFileReplacement, int, error) {
	return PlanProjectReplaceWithReader(matches, query, replacement, opts, os.ReadFile)
}

// PlanProjectReplaceWithReader shares one exact planning contract with the core's
// canonical live documents. The caller supplies an immutable bounded read; a
// stale match never edits a different range just because its coordinates fit.
func PlanProjectReplaceWithReader(matches []ProjectSearchMatch, query, replacement string, opts ProjectSearchOptions, read func(string) ([]byte, error)) ([]ProjectFileReplacement, int, error) {
	return PlanProjectReplaceWithin(matches, query, replacement, opts, read, MaxWorkspaceEditBytes)
}

// PlanProjectReplaceWithin checks the caller's budget for all changed files'
// old and new content. A smaller transport budget can apply before commit.
func PlanProjectReplaceWithin(matches []ProjectSearchMatch, query, replacement string, opts ProjectSearchOptions, read func(string) ([]byte, error), maxBytes int) ([]ProjectFileReplacement, int, error) {
	scope, err := compileProjectScope(opts)
	if err != nil {
		return nil, 0, err
	}
	remaining := min(maxBytes, MaxWorkspaceEditBytes)
	if remaining < 0 {
		return nil, 0, errReplacementSize
	}
	if query == "" {
		return nil, 0, nil
	}
	matcher, err := textsearch.Compile(query, textsearch.Options{CaseSensitive: opts.CaseSensitive, WholeWord: opts.WholeWord, Regex: opts.Regex})
	if err != nil {
		return nil, 0, fmt.Errorf("invalid query: %w", err)
	}

	type fileHits struct {
		path, rel string
		hits      []ProjectSearchMatch
	}
	order := make([]string, 0)
	byPath := make(map[string]*fileHits)
	skipped := 0
	for _, m := range matches {
		if !ReplaceableMatch(m) {
			skipped++
			continue
		}
		if _, matched := scope.matchFile(m.RelativePath); !matched {
			return nil, 0, usertext.InputError("The search scope changed. Find the files again.")
		}
		g, ok := byPath[m.Path]
		if !ok {
			g = &fileHits{path: m.Path, rel: m.RelativePath}
			byPath[m.Path] = g
			order = append(order, m.Path)
		}
		g.hits = append(g.hits, m)
	}

	out := make([]ProjectFileReplacement, 0, len(order))
	total := 0
	for _, path := range order {
		g := byPath[path]
		data, err := read(path)
		if err != nil {
			return out, skipped, fmt.Errorf("read %s: %w", g.rel, err)
		}
		text, encoding, err := textencoding.DecodeText(data)
		if err != nil {
			return out, skipped, fmt.Errorf("decode %s: %w", g.rel, err)
		}
		total += len(data)
		if total > 16<<20 {
			return nil, skipped, fmt.Errorf("replacement review exceeds 16 MiB; narrow the search")
		}
		limit := max(0, remaining-len(data))
		if encoding == textencoding.UTF16LE || encoding == textencoding.UTF16BE {
			// One two-byte UTF-16 code unit can need three UTF-8 bytes.
			limit += limit / 2
		}
		// A no-op needs no output budget. Check actual disk bytes below.
		next, n, err := applyReplacements(text, g.hits, replacement, matcher, max(limit, len(text)))
		if err != nil {
			return nil, skipped, err
		}
		if n == 0 || bytes.Equal(next, text) {
			continue
		}
		encoded, err := textencoding.EncodeText(next, encoding)
		if err != nil {
			return nil, skipped, fmt.Errorf("encode %s: %w", g.rel, err)
		}
		if len(encoded) > remaining-len(data) {
			return nil, skipped, errReplacementSize
		}
		remaining -= len(data) + len(encoded)
		out = append(out, ProjectFileReplacement{
			Path:         path,
			RelativePath: g.rel,
			OldContent:   string(data),
			NewContent:   string(encoded),
			Count:        n,
		})
	}
	return out, skipped, nil
}

// Revalidate the selected coordinates in one forward scan of the immutable
// source. Never collect every match in a dense file to replace a few of them.
func applyReplacements(text []byte, hits []ProjectSearchMatch, replacement string, matcher *textsearch.Matcher, limit int) ([]byte, int, error) {
	content := string(text)
	type span struct{ line, column, endLine, endColumn int }
	selected := make(map[span]string, len(hits))
	lines := make(map[int]string)
	for _, m := range hits {
		if line, ok := lines[m.Line]; ok && line != m.LineText {
			return nil, 0, fmt.Errorf("%s changed; search again before replacing", m.RelativePath)
		}
		lines[m.Line] = m.LineText
		key := span{m.Line, m.Column, max(m.Line, m.EndLine), m.EndColumn}
		if prior, ok := selected[key]; ok && prior != m.MultilineDigest {
			return nil, 0, fmt.Errorf("%s changed; search again before replacing", m.RelativePath)
		}
		selected[key] = m.MultilineDigest
	}
	count := len(selected)
	var cursor sourceCursor
	var next []byte
	offset := 0
	for hit := range matcher.Matches(content) {
		m := cursor.locate(content, hit)
		key := span{m.Line, m.Column, m.EndLine, m.EndColumn}
		digest, found := selected[key]
		if !found {
			continue
		}
		if m.EndLine > m.Line && digest != matchDigest(text, hit) {
			return nil, 0, fmt.Errorf("%s changed; search again before replacing", hits[0].RelativePath)
		}
		if line, ok := lines[m.Line]; ok {
			if line != m.LineText {
				return nil, 0, fmt.Errorf("%s changed; search again before replacing", hits[0].RelativePath)
			}
			delete(lines, m.Line)
		}
		delete(selected, key)
		if hit.Start-offset > limit-len(next) {
			return nil, 0, errReplacementSize
		}
		next = append(next, content[offset:hit.Start]...)
		var ok bool
		next, ok = matcher.AppendExpansion(next, content, hit, replacement, limit)
		if !ok {
			return nil, 0, errReplacementSize
		}
		offset = hit.End
		if len(selected) == 0 {
			break
		}
	}
	if len(selected) != 0 {
		return nil, 0, fmt.Errorf("%s no longer matches the exact query", hits[0].RelativePath)
	}
	if len(content)-offset > limit-len(next) {
		return nil, 0, errReplacementSize
	}
	return append(next, content[offset:]...), count, nil
}
