package gitpanel

import (
	"slices"
	"strings"

	"crude/workspace/gitrepo"
)

// commitNode is one row of the folder tree of a commit. The nodes stand in the
// order of the tree with every folder open; a closed folder hides the nodes up
// to its end.
type commitNode struct {
	name  string // the last part of the path, or the parts of joined folders
	path  string
	depth int
	end   int // the index after the last node inside a folder
	files int // in a folder
	file  *gitrepo.CommitFile

	// The rows of the whole project (commit_project.go).
	whole bool // opens the file as it was, also when the commit changed it
	link  bool // a submodule
	note  bool // words, not a file
}

func (n *commitNode) folder() bool { return n.file == nil && !n.note }

// rowID keeps a folder apart from a file that had its name.
func (n *commitNode) rowID() string {
	if n.folder() {
		return n.path + "/"
	}
	return n.path
}

// CommitFiles is the prepared folder tree of one commit.
type CommitFiles struct {
	nodes          []commitNode
	added, removed int
}

// PrepareCommitFiles builds the tree on the worker that read the commit.
// Folders stand before files. A folder that holds only one folder shares its
// row, so that a deep path costs one level.
func PrepareCommitFiles(files []gitrepo.CommitFile) CommitFiles {
	sorted := slices.Clone(files)
	// A review can contain both the staged and working change of a path.
	// Keep them in document order so each row opens its own comparison.
	slices.SortStableFunc(sorted, func(a, b gitrepo.CommitFile) int { return strings.Compare(a.Path, b.Path) })
	tree := CommitFiles{nodes: make([]commitNode, 0, len(sorted)+len(sorted)/2)}
	for i := range sorted {
		tree.added += sorted[i].Added
		tree.removed += sorted[i].Removed
	}
	tree.add(sorted, "", 0)
	return tree
}

// add appends the files below prefix, which is empty or ends with a slash.
func (tree *CommitFiles) add(files []gitrepo.CommitFile, prefix string, depth int) {
	var here []int
	for i := 0; i < len(files); {
		name, _, inside := strings.Cut(files[i].Path[len(prefix):], "/")
		if !inside {
			here = append(here, i)
			i++
			continue
		}
		dir := prefix + name + "/"
		last := i + 1
		for last < len(files) && strings.HasPrefix(files[last].Path, dir) {
			last++
		}
		group := files[i:last]
		i = last
		for {
			next, _, deeper := strings.Cut(group[0].Path[len(dir):], "/")
			// The paths are in order, so the first and the last decide.
			if !deeper || !strings.HasPrefix(group[len(group)-1].Path, dir+next+"/") {
				break
			}
			dir += next + "/"
		}
		at := len(tree.nodes)
		tree.nodes = append(tree.nodes, commitNode{name: dir[len(prefix) : len(dir)-1], path: dir[:len(dir)-1], depth: depth, files: len(group)})
		tree.add(group, dir, depth+1)
		tree.nodes[at].end = len(tree.nodes)
	}
	for _, i := range here {
		file := &files[i]
		tree.nodes = append(tree.nodes, commitNode{name: file.Path[len(prefix):], path: file.Path, depth: depth, end: len(tree.nodes) + 1, file: file})
	}
}

// visible are the nodes that no closed folder hides.
func (tree *CommitFiles) visible(folded map[string]bool) []*commitNode {
	rows := make([]*commitNode, 0, len(tree.nodes))
	for i := 0; i < len(tree.nodes); {
		node := &tree.nodes[i]
		rows = append(rows, node)
		if i++; node.folder() && folded[node.path] {
			i = node.end
		}
	}
	return rows
}

// under is the file of a node, or the files in a folder.
func (tree *CommitFiles) under(node *commitNode) []*gitrepo.CommitFile {
	if !node.folder() {
		return []*gitrepo.CommitFile{node.file}
	}
	var files []*gitrepo.CommitFile
	for i := range tree.nodes {
		if at := &tree.nodes[i]; !at.folder() && strings.HasPrefix(at.path, node.path+"/") {
			files = append(files, at.file)
		}
	}
	return files
}

// folders are the paths of every folder.
func (tree *CommitFiles) folders() []string {
	var paths []string
	for i := range tree.nodes {
		if tree.nodes[i].folder() {
			paths = append(paths, tree.nodes[i].path)
		}
	}
	return paths
}
