package filetree

import (
	"maps"
	pathpkg "path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"crude/text/textsearch"
	"crude/third_party/fastwalk"
	"crude/workspace/pathbrowse"
)

// PathMatch is a ranked path result. NamePositions are rune offsets in Entry.Name
// and are consumed by the shared tree row painter for highlighting.
type PathMatch struct {
	Entry         fastwalk.Entry
	Score         int
	NamePositions []int
}

// RankPathEntries performs Crude's filename/path fuzzy ranking without reading
// file contents. It is deliberately independent of the tree's loaded-node
// state, so unloaded descendants are searchable once the path catalog exists.
func RankPathEntries(entries []fastwalk.Entry, query string) []PathMatch {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	var result []PathMatch
	filter := textsearch.CompilePathFilter(query)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Path, "/") {
			entry.Relative = strings.ReplaceAll(entry.Relative, `\`, "/")
		}
		result = appendPathMatch(result, filter, entry)
	}
	sortPathMatches(result)
	return result
}

func appendPathMatch(result []PathMatch, query textsearch.PathQuery, entry fastwalk.Entry) []PathMatch {
	positions, score, ok := query.MatchPath(entry.Relative)
	if !ok {
		return result
	}
	// The tree paints only the name. Keep the matcher's original alignment
	// instead of running a second query that can highlight a different span.
	start := utf8.RuneCountInString(entry.Relative[:strings.LastIndexByte(entry.Relative, '/')+1])
	name := positions[:0]
	for _, pos := range positions {
		if pos >= start {
			name = append(name, pos-start)
		}
	}
	entry.Depth = textsearch.PathDepth(entry.Relative) + 1
	return append(result, PathMatch{Entry: entry, Score: score, NamePositions: name})
}

func sortPathMatches(result []PathMatch) {
	textsearch.SortTree(result, func(i int) int { return result[i].Entry.Depth }, func(i, j int) bool {
		if result[i].Score != result[j].Score {
			return result[i].Score > result[j].Score
		}
		if result[i].Entry.Relative != result[j].Entry.Relative {
			return result[i].Entry.Relative < result[j].Entry.Relative
		}
		return result[i].Entry.Path < result[j].Entry.Path
	})
}

// filterLoadedTree is the bounded, in-memory counterpart of catalog search.
// Both feed the same matcher and insert paths in the same ranked order.
func (m *Model) filterLoadedTree(pattern string) {
	query := textsearch.CompilePathFilter(pattern)
	budget := filterLoadBudget
	var hits []PathMatch
	var visit func(*TreeNode, string)
	visit = func(node *TreeNode, relative string) {
		if node == nil || node.Hidden && !m.showHidden {
			return
		}
		if node != m.Root {
			hits = appendPathMatch(hits, query, fastwalk.Entry{Path: node.Path, Relative: relative, Name: node.Name})
		}
		if !node.IsDir {
			return
		}
		if node.Children == nil && !m.noLocalIO && m.directoryLoader == nil && budget > 0 {
			budget--
			_ = m.loadDirectory(node)
		}
		if relative != "" {
			relative += "/"
		}
		for _, child := range node.Children {
			visit(child, relative+child.Name)
		}
	}
	visit(m.Root, "")
	sortPathMatches(hits)
	m.projectMatches(hits)
}

// projectMatches builds a tree in hit order, not a depth-first traversal of
// the entire catalog. Adjacent paths share their prefix. A later return to
// a branch repeats only its context, never the hit or the path's state.
func (m *Model) projectMatches(hits []PathMatch) {
	m.filterChildren = make(map[*TreeNode][]*TreeNode)
	m.filterMatchPos = make(map[string][]int, len(hits))
	for _, hit := range hits {
		node := m.nodes[hit.Entry.Path]
		if node == nil {
			node = m.nodes[pathbrowse.HostPath(hit.Entry.Path)]
		}
		if node == nil || node == m.Root || m.directoriesOnly && !node.IsDir {
			continue
		}
		if _, exists := m.filterMatchPos[node.Path]; exists {
			continue
		}
		m.appendBranch(node)
		m.filterMatchPos[node.Path] = hit.NamePositions
	}
}

func (m *Model) appendBranch(node *TreeNode) *TreeNode {
	if node == m.Root {
		return node
	}
	parent := m.appendBranch(node.Parent)
	siblings := m.filterChildren[parent]
	if n := len(siblings); n > 0 && siblings[n-1].Path == node.Path {
		return siblings[n-1]
	}
	if !node.Parent.IsExpanded {
		node.Parent.IsExpanded = true
		m.filterAutoExpanded = append(m.filterAutoExpanded, node.Parent.Path)
	}
	row := node
	_, earlierHit := m.filterMatchPos[node.Path]
	if parent != node.Parent || earlierHit || len(m.filterChildren[node]) != 0 {
		// Only the occurrence's parent and guides are distinct. Its path
		// still owns disclosure, marks, Git status and diagnostics.
		copy := *node
		copy.Parent, copy.source, copy.contextOnly = parent, node, earlierHit
		row = &copy
	}
	m.filterChildren[parent] = append(siblings, row)
	return row
}

// NewSearchModel builds a no-I/O tree projection from ranked path matches.
// Callers may enable the normal tree services when the projection belongs to a
// persistent workspace tree. Pickers use the same projection without services.
func NewSearchModel(rootPath string, options ModelOptions, matches []PathMatch) *Model {
	options.InitialLoad = false
	options.NoLocalIO = true
	m := NewFileTreeModelWithOptions(rootPath, options)
	root := m.Root
	if root == nil {
		return m
	}
	root.Loading = false
	root.IsExpanded = true
	for _, match := range matches {
		if options.DirectoriesOnly && !match.Entry.IsDir {
			continue
		}
		path := pathbrowse.HostPath(match.Entry.Path)
		rel, ok := pathbrowse.Descendant(root.Path, path)
		if !ok {
			continue
		}
		node := m.searchNode(path, rel)
		node.IsDir, node.IsSymlink = match.Entry.IsDir, match.Entry.IsSymlink
	}
	m.projectMatches(matches)
	m.rebuildVisibleNodes()
	m.selectFirstMatch()
	return m
}

// searchNode builds only the missing suffix of a validated descendant path.
func (m *Model) searchNode(path, rel string) *TreeNode {
	if node := m.nodes[path]; node != nil {
		return node
	}
	parent := m.Root
	if prefix, _, ok := strings.CutLast(rel, "/"); ok {
		dir, _ := pathbrowse.SplitHostPath(path)
		parent = m.searchNode(dir, prefix)
	}
	parent.IsDir = true
	name := pathpkg.Base(rel)
	node := &TreeNode{Name: name, Path: path, Parent: parent, Depth: parent.Depth + 1, Hidden: strings.HasPrefix(name, ".")}
	parent.Children = append(parent.Children, node)
	m.nodes[path] = node
	return node
}

// NewSearchModelFromBase preserves complete Git and diagnostic metadata, even
// for unloaded search matches, without a resolver or filesystem work.
func NewSearchModelFromBase(base *Model, matches []PathMatch) *Model {
	if base == nil {
		return NewSearchModel(".", ModelOptions{}, matches)
	}
	m := NewSearchModel(base.RootPath(), ModelOptions{}, matches)
	if !base.ShowHidden() {
		m.SetShowHidden(false)
		m.selectFirstMatch()
	}
	for path, node := range m.nodes {
		source := base.NodeByPath(path)
		if source != nil {
			node.ModTime, node.Size = source.ModTime, source.Size
		}
	}
	m.RefreshStatusFrom(base)
	return m
}

// KeepPlace gives a new projection of the same search the selection, the closed
// folders and the scroll position of the old one.
func (m *Model) KeepPlace(old *Model) {
	old.mu.RLock()
	var closed []string
	for path, node := range old.nodes {
		if node.IsDir && !node.IsExpanded {
			closed = append(closed, path)
		}
	}
	selected, offset, height := old.selectedPath, old.scrollOffset, old.visibleHeight
	old.mu.RUnlock()
	for _, path := range closed {
		m.Collapse(path)
	}
	m.mu.Lock()
	m.visibleHeight = height
	m.mu.Unlock()
	if selected != "" && m.SelectVisible(selected) {
		m.SetScrollOffset(offset)
	}
}

// RefreshStatusFrom updates only presentation metadata on an existing search
// projection. Its selection, disclosure and scroll remain privately owned.
func (m *Model) RefreshStatusFrom(base *Model) {
	if m == nil || base == nil || m == base {
		return
	}
	base.mu.RLock()
	statuses := maps.Clone(base.remoteGitStatuses)
	if base.gitResolver != nil {
		statuses = make(map[string]GitStatus)
		for path, status := range base.gitResolver.AllStatuses() {
			statuses[filepath.Join(base.gitResolver.RepoPath(), filepath.FromSlash(path))] = status
		}
	}
	diagnostics := maps.Clone(base.diagnosticResolver)
	base.mu.RUnlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.remoteGitStatuses = statuses
	for path, node := range m.nodes {
		node.GitStatus = statuses[path]
	}
	m.diagnosticResolver = diagnostics
	m.recomputeAggregateStatuses()
	m.recomputeAggregateDiagnostics()
}
