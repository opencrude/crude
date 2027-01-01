package gitpanel

import (
	"fmt"
	"strings"
	"time"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// The Branches tab lists the local and the remote branches. A row says how far
// the branch is from the one on the server, and what its last commit is.

type branchKey struct {
	name   string
	remote bool
}

// branchColumns are the widest texts of all rows, so nothing moves while the
// list scrolls.
type branchColumns struct{ name, sync, upstream int }

const (
	branchNameMax   = 40
	branchCommitMin = 24 // columns of a last commit that still say something
)

// BranchesVisible reports that the list of branches is on show.
func (panel *Panel) BranchesVisible() bool {
	return panel.mode == ModeBranches && !panel.branchesBox.Bounds().Empty()
}

// SetBranchFacts gives the rows their last commits and distances. A fact about
// another commit than the tip of its branch is old, and its row does not use it.
func (panel *Panel) SetBranchFacts(facts []gitrepo.BranchFact) {
	panel.branchFacts = make(map[branchKey]gitrepo.BranchFact, len(facts))
	for _, fact := range facts {
		panel.branchFacts[branchKey{fact.Name, fact.Remote}] = fact
	}
	panel.syncBranches()
}

func (panel *Panel) branchFact(branch gitrepo.BranchSummary) (gitrepo.BranchFact, bool) {
	fact, ok := panel.branchFacts[branchKey{branch.Name, branch.Remote}]
	return fact, ok && fact.Tip == branch.Tip
}

type syncPart struct {
	text string
	role ui.SemanticColor
}

// branchSync is the distance of a local branch from the one that it follows.
func (panel *Panel) branchSync(branch gitrepo.BranchSummary) []syncPart {
	fact, ok := panel.branchFact(branch)
	switch {
	case !ok || branch.Remote:
		return nil
	case branch.Upstream == "":
		if panel.onServer[branch.Name] {
			return []syncPart{{"Not linked", ui.ColorMuted}}
		}
		return []syncPart{{"Only here", ui.ColorMuted}}
	case fact.Gone:
		return []syncPart{{"Not on the server", ui.ColorMuted}}
	case fact.Ahead == 0 && fact.Behind == 0:
		return []syncPart{{"Up to date", ui.ColorMuted}}
	}
	var parts []syncPart
	if fact.Ahead > 0 {
		parts = append(parts, syncPart{fmt.Sprintf("↑%d", fact.Ahead), ui.ColorSuccess})
	}
	if fact.Behind > 0 {
		parts = append(parts, syncPart{fmt.Sprintf("↓%d", fact.Behind), ui.ColorWarning})
	}
	return parts
}

func syncText(parts []syncPart) string {
	texts := make([]string, len(parts))
	for i, part := range parts {
		texts[i] = part.text
	}
	return strings.Join(texts, " ")
}

func (panel *Panel) syncBranches() {
	var local, remote []ui.ListItem
	panel.branchCols = branchColumns{}
	panel.onServer = make(map[string]bool)
	for _, branch := range panel.snapshot.Branches {
		if _, name, ok := strings.Cut(branch.Name, "/"); ok && branch.Remote {
			panel.onServer[name] = true
		}
	}
	nerd := panel.tokens.NerdFont()
	for _, branch := range panel.snapshot.Branches {
		item := ui.ListItem{ID: "branch:" + branch.Name, Label: branch.Name, Active: branch.Current, Payload: branch, Icon: BranchIcon(branch).ForFont(nerd)}
		cols := &panel.branchCols
		cols.name = max(cols.name, min(branchNameMax, rendering.VisibleWidth(branch.Name)))
		sync := syncText(panel.branchSync(branch))
		cols.sync = max(cols.sync, rendering.VisibleWidth(sync))
		if branch.Upstream != "" {
			item.Detail = "→ " + branch.Upstream
			cols.upstream = max(cols.upstream, min(branchNameMax, rendering.VisibleWidth(item.Detail)))
		}
		// A finger gets rows of two lines. The second one is the last commit.
		if fact, ok := panel.branchFact(branch); ok {
			item.Detail = strings.TrimPrefix(sync+" · "+fact.Subject, " · ")
		}
		if branch.Remote {
			remote = append(remote, item)
		} else {
			local = append(local, item)
		}
	}
	rows := make([]ui.ListItem, 0, len(local)+len(remote)+2)
	if len(local) > 0 {
		rows = append(rows, ui.ListItem{ID: "local", Label: " Local", Header: true})
		rows = append(rows, local...)
	}
	if len(remote) > 0 {
		rows = append(rows, ui.ListItem{ID: "remote", Label: " Remote", Header: true})
		rows = append(rows, remote...)
	}
	if len(rows) == 0 {
		rows = append(rows, ui.ListItem{ID: "empty", Label: "No branches", Disabled: true})
	}
	panel.branches.SetItemsStable(rows)
}

// paintBranchRow draws the name, the distance, the last commit with its age and
// the branch that it follows. A narrow row gives up the last column first.
func (panel *Panel) paintBranchRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	branch, ok := item.Payload.(gitrepo.BranchSummary)
	if !ok {
		paintLabelRow(buf, x, y, width, item, state, ctx, tokens)
		return
	}
	fill, ink, muted := paintRowFrame(buf, x, y, width, tokens, state)
	col, end, gap := x+1, x+width-1, repositoryColumnGap
	if width < 36 {
		end, gap = x+width, 1
	}
	if end <= col {
		return
	}
	iconInk, attr, cols := muted, cell.Attrs(0), panel.branchCols
	if item.Active {
		// The icon of the branch that is checked out has the accent.
		iconInk = tokens.Color(ui.ColorAccent)
		ink, attr = tokens.ResourceLabel(ink, state == ui.StateFocused)
	}
	if item.Icon != "" {
		buf.WriteString(col, y, item.Icon, iconInk, fill, 0)
		col += rendering.VisibleWidth(item.Icon) + 2
	}
	sync, fact := panel.branchSync(branch), gitrepo.BranchFact{}
	if known, ok := panel.branchFact(branch); ok {
		fact = known
	}
	name := max(cols.name, rendering.VisibleWidth(branch.Name))
	if name > cols.name && col+name+gap+cols.sync > end {
		name = cols.name
	}
	room := end - col - name // behind the name
	buf.WriteString(col, y, rendering.TruncateVisual(branch.Name, max(0, min(name, end-col)), "…"), ink, fill, attr)
	col += cols.name + gap
	if name > cols.name {
		return // the long name takes the other columns
	}
	if cols.sync > 0 {
		if room < gap+cols.sync {
			return
		}
		at := col
		for _, part := range sync {
			color := tokens.Color(part.role)
			if state == ui.StateFocused {
				color = ink
			}
			at = buf.WriteString(at, y, part.text, color, fill, 0) + 1
		}
		col += cols.sync + gap
	}
	if cols.upstream > 0 && end-col >= cols.upstream+gap+2*branchCommitMin {
		if branch.Upstream != "" {
			buf.WriteString(end-cols.upstream, y, rendering.TruncateVisual("→ "+branch.Upstream, cols.upstream, "…"), muted, fill, 0)
		}
		end -= cols.upstream + gap
	}
	age := ui.RelativeAge(fact.When, time.Now())
	if w := rendering.VisibleWidth(age); fact.Tip != "" && end-col >= w {
		buf.WriteString(end-w, y, age, muted, fill, 0)
		end -= w + gap
	}
	if end-col >= branchCommitMin {
		buf.WriteString(col, y, rendering.TruncateVisual(repositoryLabel(fact.Subject), end-col, "…"), muted, fill, 0)
	}
}
