package viewmodel

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"crude/tui/screens/details"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// The document owns its prepared files. Details keeps just the tree and the
// exact keys for this comparison generation, never a second copy of the diff.
type detailsReviewState struct {
	revision uint64
	tree     gitpanel.CommitFiles
	folded   map[string]bool
	keys     map[string][]string
	rows     []details.Row
}

func (r *detailsReviewState) prepare(doc *gitdiff.Document) {
	if r.revision == doc.FileRevision() && r.keys != nil {
		return
	}
	files := doc.Files()
	r.revision = doc.FileRevision()
	r.keys = make(map[string][]string, len(files))
	entries := make([]gitrepo.CommitFile, 0, len(files))
	for i := range files {
		f := &files[i]
		path := f.Path()
		if path == "" {
			continue
		}
		r.keys[path] = append(r.keys[path], f.Key)
		entries = append(entries, gitrepo.CommitFile{Path: path, OriginalPath: f.Comparison.OriginalPath, Code: f.Code(), Added: f.Added, Removed: f.Removed, Binary: f.Comparison.Binary})
	}
	r.tree = gitpanel.PrepareCommitFiles(entries)
	if r.folded == nil {
		r.folded = map[string]bool{}
	}
	r.project()
}

func (r *detailsReviewState) project() {
	visible := r.tree.Rows(r.folded)
	r.rows = make([]details.Row, 0, len(visible))
	seen := map[string]int{}
	for _, line := range visible {
		path, name, folder := line.Entry()
		id := "folder:" + path
		if !folder {
			key := r.keys[path][seen[path]]
			seen[path]++
			id = "file:" + key
		}
		r.rows = append(r.rows, details.Row{ID: "review:" + id, Label: name, Value: path, Line: line, Compact: true, Action: true})
	}
}

func (m *App) reviewDetails(now time.Time) details.Data {
	d := &m.details
	data := details.Data{}
	if d.nerd {
		data.Icon = ui.CompareIcon.Nerd
	}
	var rows detailRows
	if local := d.other.local; local != nil {
		c := local.screen.Comparison()
		data.Subject = fmt.Sprintf("diff:%d", local.tab)
		data.Title = local.screen.FindTitle()
		data.Subtitle = "1 file"
		rows.add("compared", "Compared", comparisonLabel(c.BeforeLabel, c.AfterLabel), false)
		rows.group(&data, "")
		if c.Path != "" {
			rows = append(rows, details.Row{ID: "review:local", Label: filepath.Base(c.Path), Value: c.Path, FilePath: c.Path, Compact: true, Action: true})
			rows.group(&data, "Files")
		}
		return data
	}
	view := d.other.review
	doc := view.screen.Document()
	files := doc.Files()
	data.Subject = fmt.Sprintf("review:%d", view.tab)
	data.Title = view.screen.Title()
	if len(files) > 0 {
		data.Subtitle = gitCountNoun(len(files), "file")
		file, ok := doc.CurrentFile()
		if !ok {
			file = files[0]
		}
		c := file.Comparison
		rows.add("compared", "Compared", comparisonLabel(c.BaseLabel, c.TargetLabel), false)
	}
	if commit := view.screen.Commit(); commit.Hash != "" {
		if d.nerd {
			data.Icon = ui.CommitIcon.Nerd
		}
		if title := agentLine(commit.Subject); title != "" {
			data.Title = title
		}
		rows.add("commit", "Commit", commit.Hash, false)
		rows.add("author", "Author", agentLine(commit.Author), false)
		rows.add("date", "Date", detailTime(commit.When, now), false)
	}
	rows.group(&data, "")
	d.review.prepare(doc)
	if len(d.review.rows) > 0 {
		data.Groups = append(data.Groups, details.Group{Title: "Files", Rows: d.review.rows})
	}
	return data
}

func comparisonLabel(left, right string) string {
	if left == "" || right == "" {
		return ""
	}
	return agentLine(left) + " → " + agentLine(right)
}

func (m *App) openReviewDetail(id string) {
	d := &m.details
	if view := d.other.local; view != nil && id == "local" {
		m.detailsDestination()
		m.unfocus()
		m.hostFor(view.screen.DocumentID()).Focus(view.screen.DocumentID())
		return
	}
	view := d.other.review
	if view == nil || view.screen.Document().FileRevision() != d.review.revision {
		return
	}
	if path, ok := strings.CutPrefix(id, "folder:"); ok {
		d.review.folded[path] = !d.review.folded[path]
		d.review.project()
		m.publishDetails(m.reviewDetails(time.Now()))
	} else if key, ok := strings.CutPrefix(id, "file:"); ok {
		m.detailsDestination()
		if view.screen.Document().OpenFile(key) {
			m.activateGitReviewTab(view)
			m.rootHost.MarkLayout()
		}
	}
}
