package gitpanel

import "crude/workspace/gitrepo"

// The right half of History can also show the whole project as it was at the
// commit. Git reads one folder at a time, when the person opens it.

const (
	actionCommitProject = "gitpanel.commit-project"

	// projectPage is the number of entries requested at once.
	projectPage = 512
)

type projectFolder struct {
	entries []gitrepo.RevisionEntry
	end     int  // exclusive row after the visible subtree, or zero when folded away
	next    int  // where the next page starts; 0 when all are there
	read    bool // the first page is there
	asked   bool
	problem string
}

// commitProject is the project at one commit.
type commitProject struct {
	commit  string
	open    map[string]bool
	folders map[string]*projectFolder
}

func newCommitProject(commit string) *commitProject {
	return &commitProject{commit: commit, open: map[string]bool{"": true}, folders: map[string]*projectFolder{}}
}

// wanted is the next page that an open folder needs. Each page is asked for
// one time.
func (p *commitProject) wanted(visibleEnd int) (gitrepo.RevisionDirectory, bool) {
	for _, folder := range p.folders {
		if folder.asked {
			return gitrepo.RevisionDirectory{}, false
		}
	}
	for path, folder := range p.folders {
		if folder.end == 0 || folder.problem != "" || folder.read && (folder.next == 0 || folder.end > visibleEnd+16) {
			continue
		}
		folder.asked = true
		return gitrepo.RevisionDirectory{Commit: p.commit, Path: path, Offset: folder.next, Limit: projectPage}, true
	}
	return gitrepo.RevisionDirectory{}, false
}

// rows are the names that the open folders show, folders first.
func (p *commitProject) rows(changed map[string]*gitrepo.CommitFile) []*commitNode {
	for _, folder := range p.folders {
		folder.end = 0
	}
	return p.add(nil, "", 0, changed)
}

func (p *commitProject) add(rows []*commitNode, path string, depth int, changed map[string]*gitrepo.CommitFile) []*commitNode {
	folder := p.folders[path]
	if folder == nil {
		folder = &projectFolder{}
		p.folders[path] = folder
	}
	prefix := ""
	if path != "" {
		prefix = path + "/"
	}
	if folder.problem != "" {
		return append(rows, &commitNode{name: folder.problem, path: prefix + ".", depth: depth, note: true})
	}
	for _, entry := range folder.entries {
		if entry.Directory {
			name := prefix + entry.Name
			rows = append(rows, &commitNode{name: entry.Name, path: name, depth: depth, files: -1})
			if p.open[name] {
				rows = p.add(rows, name, depth+1, changed)
			}
		}
	}
	for _, entry := range folder.entries {
		if entry.Directory {
			continue
		}
		name := prefix + entry.Name
		file := changed[name]
		if file == nil {
			file = &gitrepo.CommitFile{Path: name}
		}
		rows = append(rows, &commitNode{name: entry.Name, path: name, depth: depth, file: file, whole: true, link: entry.Submodule})
	}
	folder.end = max(1, len(rows))
	return rows
}

// WantedProjectFolder is the next part of the project that the half beside the
// log needs to read, if it shows one.
func (panel *Panel) WantedProjectFolder() (gitrepo.RevisionDirectory, bool) {
	d := panel.details
	if !d.shown || !d.browsing() {
		return gitrepo.RevisionDirectory{}, false
	}
	scroll := d.files.Scroll()
	return d.project.wanted(scroll.Offset() + scroll.Viewport())
}

// SetProjectFolder shows a part that was read, or why it is not there.
func (panel *Panel) SetProjectFolder(asked gitrepo.RevisionDirectory, page gitrepo.RevisionPage, problem string) {
	d := panel.details
	if d.project == nil || d.project.commit != asked.Commit {
		return
	}
	folder := d.project.folders[asked.Path]
	if folder == nil || folder.next != asked.Offset {
		return
	}
	folder.asked = false
	if problem != "" {
		folder.problem = problem
	} else {
		folder.entries, folder.next, folder.read = append(folder.entries, page.Entries...), page.Next, true
	}
	if d.browsing() {
		d.syncRows(true)
	}
}

// browsing reports that this half shows the project and not the changed files.
func (d *commitDetails) browsing() bool {
	return d.all && d.ready && d.base == "" && d.project != nil && d.project.commit == d.commit.Hash
}

// showProject changes between the project and the changed files. The choice
// stays while the person walks through the log.
func (d *commitDetails) showProject(on bool) {
	d.all = on
	d.followProject()
	d.syncRows(false)
}

// followProject starts the project of the commit on show. Folders that were
// open stay open, because the next commit has mostly the same ones.
func (d *commitDetails) followProject() {
	if !d.all || !d.ready || d.base != "" || d.project != nil && d.project.commit == d.commit.Hash {
		return
	}
	next := newCommitProject(d.commit.Hash)
	if d.project != nil {
		next.open = d.project.open
	}
	d.project = next
}

func (d *commitDetails) changedFiles() map[string]*gitrepo.CommitFile {
	files := make(map[string]*gitrepo.CommitFile, len(d.view.Files))
	for i := range d.view.Files {
		if file := &d.view.Files[i]; file.Code != "D" {
			files[file.Path] = file
		}
	}
	return files
}

// projectNote is the words of the head while the project shows.
func (d *commitDetails) projectNote() string {
	if root := d.project.folders[""]; root == nil || !root.read && root.problem == "" {
		return "Reading files…"
	}
	return "All files at " + d.commit.ShortHash
}

// closeAll closes every folder but the first one.
func (p *commitProject) closeAll() {
	clear(p.open)
	p.open[""] = true
}

// BrowseCommit opens the project of a specific row without changing the log
// selection. A short or narrow screen uses the whole list for the files.
func (panel *Panel) BrowseCommit(commit gitrepo.CommitSummary) {
	d := panel.details
	d.pinned = commit
	d.showProject(true)
	panel.focusID(CommitFilesID)
}

func (d *commitDetails) leaveBrowser() {
	d.pinned = gitrepo.CommitSummary{}
	d.showProject(false)
	d.panel.focusID(HistoryID)
}
