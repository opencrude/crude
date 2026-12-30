package fileio

import (
	"context"
	"crude/text/textencoding"
	"crude/text/textsearch"
	"crude/types/usertext"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"math"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// MaxProjectSearchResults is the most matches of one project search.
const MaxProjectSearchResults = 1000

const maxProjectSearchFileSize = 4 << 20

// ProjectSearchOptions controls recursive filename and content matching.
type ProjectSearchOptions struct {
	// Folder is relative to the workspace root. Empty searches the whole project.
	Folder string `json:"Folder,omitempty"`
	// Files is a comma-separated list of include and !exclude masks.
	Files         string `json:"Files,omitempty"`
	CaseSensitive bool
	Regex         bool
	WholeWord     bool
	IncludeHidden bool
	// NamesOnly matches file paths only (Go to File): contents are not read.
	NamesOnly bool `json:"NamesOnly,omitempty"`
}

// ProjectSearchMatch is one selectable Find in Files result.
type ProjectSearchMatch struct {
	Path         string
	RelativePath string
	Line         int // 1-based; zero means filename-only
	EndLine      int // 1-based; zero denotes the same line
	Column       int // rune index, zero-based
	EndColumn    int // rune index, exclusive
	LineText     string
	// MultilineDigest identifies the complete decoded match when LineText
	// shows only the first line. Single-line matches need no extra evidence.
	MultilineDigest string `json:"MultilineDigest,omitempty"`
	NameOnly        bool
	NameMatched     bool
	FuzzyOnly       bool  // discovery suggestion, never a replacement target
	PathMatches     []int // rune positions in RelativePath
	TextMatches     []int // sparse fuzzy positions; exact hits use Column..EndColumn

	Score int
}

// ProjectFile is one file that Find in Files visits. Text holds the decoded
// content when the caller already has it in memory; Load reads it otherwise.
// Large, Binary or Unreadable files are matched by name only.
type ProjectFile struct {
	Path, Rel  string
	Text       []byte
	Large      bool
	Binary     bool
	Unreadable bool
}

// ShouldSkipProjectDir reports a directory that Find in Files and the
// workspace text index never enter.
func ShouldSkipProjectDir(name string, includeHidden bool) bool {
	return shouldSkipDir(name, includeHidden)
}

// MaxProjectSearchFileSize is the largest file whose content is searched.
const MaxProjectSearchFileSize = maxProjectSearchFileSize

// SearchProject searches literal/regex content and fuzzy relative filenames.
// Every exact source occurrence is a distinct result. The walk is
// cancellation-aware and skips generated/dependency directories consistently
// with GlobFiles and GrepFiles.
func SearchProject(ctx context.Context, root, query string, opts ProjectSearchOptions) ([]ProjectSearchMatch, error) {
	return SearchProjectWithin(ctx, root, query, opts, math.MaxInt)
}

// SearchProjectWithin applies a caller's result byte budget during the walk.
// This counts only the minimum cost of distinct source lines and highlights;
// the caller checks the final encoded size. Never return partial search hits.
func SearchProjectWithin(ctx context.Context, root, query string, opts ProjectSearchOptions, maxBytes int) ([]ProjectSearchMatch, error) {
	scope, err := compileProjectScope(opts)
	if err != nil {
		return nil, err
	}
	if query == "" {
		return nil, nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	search, err := newProjectSearch(query, opts)
	if err != nil {
		return nil, err
	}
	search.remaining = maxBytes
	// Visit one level at a time. Sorting after a depth-first walk is too
	// late if an early subtree filled the content result limit.
	start, err := scope.start(ctx, absRoot, opts.IncludeHidden)
	if err != nil {
		return nil, err
	}
	pending := []string{start}
	for len(pending) != 0 && len(search.results) < MaxProjectSearchResults {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := pending[0]
		pending[0] = ""
		pending = pending[1:]
		err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if path == start && scope.folder != "" {
					return usertext.InputError(fmt.Sprintf("Cannot read the search folder %q.", scope.folder))
				}
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() {
				if path == dir {
					return nil
				}
				if shouldSkipDir(entry.Name(), opts.IncludeHidden) {
					return fs.SkipDir
				}
				if scope.paths {
					rel, err := filepath.Rel(absRoot, path)
					if err != nil || !scope.mayDescend(filepath.ToSlash(rel)) {
						return fs.SkipDir
					}
				}
				pending = append(pending, path)
				return fs.SkipDir
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			if !opts.IncludeHidden && strings.HasPrefix(entry.Name(), ".") {
				return nil
			}
			rel, relErr := filepath.Rel(absRoot, path)
			if relErr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if _, matched := scope.matchFile(rel); !matched {
				return nil
			}
			file := ProjectFile{Path: path, Rel: rel}
			if opts.NamesOnly {
				return search.file(ctx, file)
			}
			info, statErr := entry.Info()
			if statErr != nil || info.Size() > maxProjectSearchFileSize {
				file.Large = true
			} else {
				file.Text, file.Binary, file.Unreadable = readProjectFile(path)
			}
			return search.file(ctx, file)
		})
		if err != nil {
			return nil, err
		}
	}
	return search.finish()
}

// SearchProjectFiles is SearchProject over files that the caller already
// enumerated and loaded in walk order, such as the workspace text index.
// The results and their order are those of SearchProject on the same files.
func SearchProjectFiles(ctx context.Context, files []ProjectFile, query string, opts ProjectSearchOptions) ([]ProjectSearchMatch, error) {
	scope, err := compileProjectScope(opts)
	if err != nil {
		return nil, err
	}
	if query == "" {
		return nil, nil
	}
	search, err := newProjectSearch(query, opts)
	if err != nil {
		return nil, err
	}
	// The catalog knows which folders have entries but not whether an
	// absent folder is empty. Check that as we filter, without a second scan.
	folderSeen := scope.prefix == ""
	accepts := func(rel string) bool {
		inside, matched := scope.matchFile(rel)
		folderSeen = folderSeen || inside
		return matched
	}
	// Keep the caller's catalog immutable. Name-only discovery already ranks
	// all candidates before cutting the list, so it needs no traversal index.
	var order []int
	if !opts.NamesOnly {
		order = make([]int, 0, len(files))
		for i := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if accepts(files[i].Rel) {
				order = append(order, i)
			}
		}
		textsearch.SortTree(order, func(i int) int { return textsearch.PathDepth(files[order[i]].Rel) }, nil)
	}
	count := len(files)
	if order != nil {
		count = len(order)
	}
	for i := range count {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if order != nil {
			i = order[i]
		} else if !accepts(files[i].Rel) {
			continue
		}
		file := files[i]
		if file.Text == nil && !file.Large && !file.Binary && !file.Unreadable && !opts.NamesOnly {
			file.Text, file.Binary, file.Unreadable = readProjectFile(file.Path)
		}
		if err := search.file(ctx, file); err != nil {
			if err == fs.SkipAll {
				break
			}
			return nil, err
		}
	}
	if !folderSeen {
		return nil, usertext.InputError(fmt.Sprintf("No files are listed in folder %q.", scope.folder))
	}
	return search.finish()
}

// ReadProjectFile reads and decodes one file the way Find in Files does.
func ReadProjectFile(path string) (text []byte, binary, unreadable bool) {
	return readProjectFile(path)
}

func readProjectFile(path string) (text []byte, binary, unreadable bool) {
	data, err := ReadFileSharedDelete(path)
	if err != nil {
		return nil, false, true
	}
	if IsBinary(data) {
		return nil, true, false
	}
	decoded, _, err := textencoding.DecodeText(data)
	if err != nil {
		return nil, false, true
	}
	if decoded == nil {
		decoded = []byte{}
	}
	return decoded, false, false
}

type projectSearch struct {
	query                      string
	opts                       ProjectSearchOptions
	paths                      textsearch.PathQuery
	fuzzy                      *textsearch.FuzzyMatcher
	matcher                    *textsearch.Matcher
	results                    []ProjectSearchMatch
	suggestions                []ProjectSearchMatch
	remaining, suggestionBytes int
}

func newProjectSearch(query string, opts ProjectSearchOptions) (*projectSearch, error) {
	s := &projectSearch{query: query, opts: opts, remaining: math.MaxInt,
		results: make([]ProjectSearchMatch, 0, 128), suggestions: make([]ProjectSearchMatch, 0, 64)}
	var err error
	s.matcher, err = textsearch.Compile(query, textsearch.Options{CaseSensitive: opts.CaseSensitive, WholeWord: opts.WholeWord, Regex: opts.Regex})
	if err != nil {
		return nil, fmt.Errorf("invalid query: %w", err)
	}
	s.paths = textsearch.NewPathQuery(query, s.matcher)
	if !opts.NamesOnly && !opts.Regex && !opts.WholeWord && !strings.ContainsAny(query, "\r\n\t") {
		s.fuzzy = textsearch.CompileFuzzy(query, opts.CaseSensitive)
	}
	return s, nil
}

// sourceCursor converts ordered, non-overlapping byte matches to source
// coordinates. Search and replacement must count the same UTF-8 columns.
type sourceCursor struct {
	offset, column int
	line, start    int
	lineText       string
}

func (c *sourceCursor) advance(text string, end int) {
	part := text[c.offset:end]
	if n := strings.Count(part, "\n"); n != 0 {
		c.line += n
		c.start = c.offset + strings.LastIndexByte(part, '\n') + 1
		c.lineText = ""
		c.column = 0
		part = text[c.start:end]
	}
	c.column += utf8.RuneCountInString(part)
	c.offset = end
}

func (c *sourceCursor) locate(text string, hit textsearch.Match) ProjectSearchMatch {
	c.advance(text, hit.Start)
	if c.lineText == "" {
		c.lineText, _, _ = strings.Cut(text[c.start:], "\n")
	}
	m := ProjectSearchMatch{Line: c.line + 1, Column: c.column, LineText: c.lineText}
	c.advance(text, hit.End)
	m.EndLine, m.EndColumn = c.line+1, c.column
	return m
}

func matchDigest(text []byte, hit textsearch.Match) string {
	sum := sha256.Sum256(text[hit.Start:hit.End])
	return hex.EncodeToString(sum[:])
}

// file matches one file. It returns fs.SkipAll once results are full.
func (s *projectSearch) file(ctx context.Context, file ProjectFile) error {
	path, rel := file.Path, file.Rel
	pathPositions, pathScore, nameMatched := s.paths.MatchPath(rel)
	if s.opts.NamesOnly {
		if nameMatched {
			s.suggestions = append(s.suggestions, filenameProjectSearchMatch(path, rel, pathPositions, pathScore))
			if len(s.suggestions) >= 2*MaxProjectSearchResults {
				s.sortMatches(s.suggestions)
				s.suggestions = s.suggestions[:MaxProjectSearchResults]
			}
		}
		return nil
	}
	if file.Large || file.Binary || file.Unreadable || file.Text == nil {
		if nameMatched && len(s.suggestions) < MaxProjectSearchResults {
			s.suggestions = append(s.suggestions, filenameProjectSearchMatch(path, rel, pathPositions, pathScore))
		}
		return nil
	}
	text := string(file.Text)
	hits := s.matcher.FindAll(text, MaxProjectSearchResults-len(s.results))
	fuzzyContent := s.fuzzy != nil && len(s.suggestions) < MaxProjectSearchResults
	// Most files have no exact hit. Once discovery capacity is full, do
	// not split or index their lines just to throw that work away.
	if len(hits) == 0 && !fuzzyContent {
		if nameMatched && len(s.suggestions) < MaxProjectSearchResults {
			s.suggestions = append(s.suggestions, filenameProjectSearchMatch(path, rel, pathPositions, pathScore))
		}
		return nil
	}
	contentMatches := 0
	var cursor sourceCursor
	exactLines := make(map[int]string)
	for i, hit := range hits {
		if i%128 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		m := cursor.locate(text, hit)
		if m.EndLine > m.Line {
			m.MultilineDigest = matchDigest(file.Text, hit)
		}
		// A short hit must not pin the entire file. Reuse its detached line
		// for every occurrence, including on long single-line sources.
		line, ok := exactLines[m.Line]
		if !ok {
			line = m.LineText
			if len(line) > s.remaining {
				return errSearchResultSize
			}
			s.remaining -= len(line)
			if len(line) != len(text) {
				line = strings.Clone(line)
			}
			exactLines[m.Line] = line
		}
		m.LineText = line
		m.Path, m.RelativePath = filepath.ToSlash(path), rel
		m.NameMatched, m.PathMatches = nameMatched, append([]int(nil), pathPositions...)
		m.Score = 9000 + boolScore(nameMatched, 250)
		s.results = append(s.results, m)
		contentMatches++
	}
	// Fuzzy content is project discovery only. Exact hits remain authoritative
	// and every suggestion is explicitly non-replaceable.
	if fuzzyContent {
		lineIdx := 0
		for line := range strings.SplitSeq(text, "\n") {
			lineIdx++
			if len(s.suggestions) >= MaxProjectSearchResults {
				break
			}
			if _, exact := exactLines[lineIdx]; exact {
				continue
			}
			if (lineIdx-1)%128 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			positions, score, ok := s.fuzzy.Match(line)
			if !ok || len(positions) == 0 {
				continue
			}
			s.suggestions = append(s.suggestions, ProjectSearchMatch{Path: filepath.ToSlash(path), RelativePath: rel, Line: lineIdx, EndLine: lineIdx, Column: positions[0], EndColumn: positions[len(positions)-1] + 1, LineText: strings.Clone(line), FuzzyOnly: true, NameMatched: nameMatched, PathMatches: append([]int(nil), pathPositions...), TextMatches: positions, Score: score})
			s.suggestionBytes += len(line) + len(positions)
			if s.suggestionBytes > s.remaining {
				s.trimSuggestionText()
			}
			contentMatches++
		}
	}
	if nameMatched && contentMatches == 0 && len(s.suggestions) < MaxProjectSearchResults {
		s.suggestions = append(s.suggestions, filenameProjectSearchMatch(path, rel, pathPositions, pathScore))
	}
	return stopProjectSearchIfFull(s.results)
}

// FilePathMatchClass compares slash-normalized names without guessing about
// case or filesystem identity. A basename alone does not prove a directory suffix.
func FilePathMatchClass(rel, query string) int {
	if rel == query || strings.HasSuffix(rel, "/"+query) {
		return 0
	}
	if path.Base(rel) == path.Base(query) {
		return 1
	}
	return 2
}

// File-name discovery follows its case option. Chat links still require an
// exact-case locator before opening a file without asking.
func fileDiscoveryMatchClass(rel, query string, matchCase bool) int {
	if matchCase {
		return FilePathMatchClass(rel, query)
	}
	slashes := strings.Count(query, "/")
	i := len(rel)
	for range slashes + 1 {
		i = strings.LastIndexByte(rel[:i], '/')
		if i < 0 {
			break
		}
	}
	if strings.EqualFold(rel[i+1:], query) {
		return 0
	}
	if strings.EqualFold(path.Base(rel), path.Base(query)) {
		return 1
	}
	return 2
}

const errSearchResultSize = usertext.InputError("The search results are too large. Narrow the search.")

// Later exact hits can displace any suggestion. Only a ranked prefix can
// survive the result limit; once its bytes exceed the remaining budget we
// can discard the suffix's text, but not its ranking or place in the count.
func (s *projectSearch) trimSuggestionText() {
	s.sortMatches(s.suggestions)
	s.suggestionBytes = 0
	for i := range s.suggestions {
		m := &s.suggestions[i]
		if m.FuzzyOnly && (len(m.TextMatches) == 0 || len(m.LineText)+len(m.TextMatches) > s.remaining-s.suggestionBytes) {
			for j := i; j < len(s.suggestions); j++ {
				s.suggestions[j].LineText = ""
				s.suggestions[j].TextMatches = nil
			}
			return
		}
		s.suggestionBytes += len(m.LineText) + len(m.TextMatches)
	}
}

func (s *projectSearch) finish() ([]ProjectSearchMatch, error) {
	// Reserve space for every exact replacement span before ordering the
	// visible files. A shallow suggestion must never evict a real occurrence.
	if !s.opts.NamesOnly && len(s.results)+len(s.suggestions) > MaxProjectSearchResults {
		s.sortMatches(s.suggestions)
		s.suggestions = s.suggestions[:MaxProjectSearchResults-len(s.results)]
	}
	for _, m := range s.suggestions {
		if m.FuzzyOnly && (len(m.TextMatches) == 0 || len(m.LineText)+len(m.TextMatches) > s.remaining) {
			return nil, errSearchResultSize
		}
		s.remaining -= len(m.LineText) + len(m.TextMatches)
	}
	results := append(s.results, s.suggestions...)
	s.sortMatches(results)
	return results[:min(MaxProjectSearchResults, len(results))], nil
}

func (s *projectSearch) sortMatches(results []ProjectSearchMatch) {
	textsearch.SortTree(results, func(i int) int {
		return textsearch.PathDepth(results[i].RelativePath)
	}, func(i, j int) bool {
		if s.opts.NamesOnly {
			a, b := fileDiscoveryMatchClass(results[i].RelativePath, s.query, s.opts.CaseSensitive),
				fileDiscoveryMatchClass(results[j].RelativePath, s.query, s.opts.CaseSensitive)
			if a != b {
				return a < b
			}
		}
		iExact, jExact := !results[i].NameOnly && !results[i].FuzzyOnly, !results[j].NameOnly && !results[j].FuzzyOnly
		if iExact != jExact {
			return iExact
		}
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if results[i].RelativePath != results[j].RelativePath {
			return results[i].RelativePath < results[j].RelativePath
		}
		if results[i].Line != results[j].Line {
			return results[i].Line < results[j].Line
		}
		return results[i].Column < results[j].Column
	})
}

func filenameProjectSearchMatch(path, rel string, positions []int, score int) ProjectSearchMatch {
	return ProjectSearchMatch{
		Path:         filepath.ToSlash(path),
		RelativePath: rel,
		NameOnly:     true,
		NameMatched:  true,
		PathMatches:  append([]int(nil), positions...),
		Score:        score + 500,
	}
}

func stopProjectSearchIfFull(results []ProjectSearchMatch) error {
	if len(results) >= MaxProjectSearchResults {
		return fs.SkipAll
	}
	return nil
}

func boolScore(v bool, score int) int {
	if v {
		return score
	}
	return 0
}

// SourceColumns locates a result in the current line. A changed buffer may
// still contain the same match, but an ambiguous or missing hit never moves it.
func (match ProjectSearchMatch) SourceColumns(current string) (int, int, bool) {
	from, to := match.Column, match.EndColumn
	if match.EndLine > match.Line {
		to = utf8.RuneCountInString(match.LineText)
	}
	if current != strings.TrimSuffix(match.LineText, "\r") {
		needle := sourceRange(match.LineText, from, to)
		if needle == "" {
			return 0, 0, false
		}
		if sourceRange(current, from, to) != needle {
			// Relocate only one exact occurrence on the same line. Never guess
			// between repeated hits or overwrite the live buffer with disk text.
			if strings.Count(current, needle) != 1 {
				return 0, 0, false
			}
			from = utf8.RuneCountInString(current[:strings.Index(current, needle)])
			to = from + utf8.RuneCountInString(needle)
		}
	}
	return from, to, true
}

// sourceRange returns a nonempty interval of rune columns without converting
// an entire changed source line for each occurrence.
func sourceRange(line string, from, to int) string {
	if from < 0 || from >= to || to > len(line) {
		return ""
	}
	start, column := 0, 0
	for i := range line {
		if column == from {
			start = i
		}
		if column == to {
			return line[start:i]
		}
		column++
	}
	if column == to {
		return line[start:]
	}
	return ""
}
