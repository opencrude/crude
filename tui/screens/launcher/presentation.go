package launcher

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace/projectstore"
)

// WorkspaceBadges is the same compact presentation in each recent-workspace
// collection. Unknown and zero counts have no badge.
func WorkspaceBadges(summary projectstore.Activity, nerd bool) ui.RowBadges {
	var badges ui.RowBadges
	for i, value := range [3]projectstore.ActivityCount{summary.Agents, summary.Terminals, summary.Unsaved} {
		if value.Observed && value.Value > 0 {
			digits := "99+"
			if value.Value < 100 {
				digits = strconv.Itoa(value.Value)
			}
			icon := [...]ui.ActionIcon{
				{Text: "A", Nerd: ui.AgentIcon.Nerd},
				{Text: "T", Nerd: "\uea85"},
				{Text: "U", Nerd: "\uf040"},
			}[i]
			if badges[i] = digits + icon.Text; nerd {
				badges[i] = ui.IconText(icon.Nerd, digits)
			}
		}
	}
	return badges
}

// WorkspaceActivityWords is WorkspaceBadges for a finger, which has no
// tooltip to explain an icon: "2 agents · 1 terminal", or only the first
// count when the row would lose its name to the rest.
func WorkspaceActivityWords(summary projectstore.Activity) ui.RowBadges {
	const room = 21
	words := ""
	for i, count := range [3]projectstore.ActivityCount{summary.Agents, summary.Terminals, summary.Unsaved} {
		if !count.Observed || count.Value <= 0 {
			continue
		}
		word := strconv.Itoa(count.Value) + [...]string{" agent", " terminal", " unsaved"}[i]
		if count.Value > 1 && i < 2 {
			word += "s"
		}
		switch {
		case words == "":
			words = word
		case rendering.VisibleWidth(words+" · "+word) <= room:
			words += " · " + word
		}
	}
	return ui.RowBadges{words}
}

// WorkspaceFacts say in words what goes on in a workspace.
func WorkspaceFacts(summary projectstore.Activity) []string {
	var facts []string
	for i, count := range [3]projectstore.ActivityCount{summary.Agents, summary.Terminals, summary.Unsaved} {
		if !count.Observed || count.Value <= 0 {
			continue
		}
		words := [...]string{"working agent", "open terminal", "unsaved file"}[i]
		if count.Value > 1 {
			words += "s"
		}
		facts = append(facts, strconv.Itoa(count.Value)+" "+words)
	}
	return facts
}

// WorkspaceTooltip is the whole path and what goes on there.
func WorkspaceTooltip(path string, summary projectstore.Activity) string {
	if facts := WorkspaceFacts(summary); len(facts) > 0 {
		return path + "\n" + strings.Join(facts, " · ")
	}
	return path
}

type workspaceEmpty struct {
	ui.Base
	owner *Screen
}

func (e *workspaceEmpty) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r, s := e.Bounds(), e.owner
	if r.Empty() {
		return
	}
	title, detail, role := s.emptyText()
	buf.WriteString(ox+r.X, oy+r.Y, rendering.TruncateVisual(title, r.W, "…"), s.tokens.Color(role), cell.NoColor, 0)
	lines := rendering.WrapText(detail, r.W)
	for i, line := range lines[:min(len(lines), r.H-1)] {
		buf.WriteString(ox+r.X, oy+r.Y+1+i, line, s.tokens.Color(ui.ColorMuted), cell.NoColor, 0)
	}
}
func (e *workspaceEmpty) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleLabel, Label: "Workspace results", Value: e.owner.loadError}
}

// emptyText says why the list has no rows.
func (s *Screen) emptyText() (title, detail string, role ui.SemanticColor) {
	if s.phone || s.Query() == "" {
		switch {
		case s.loading:
			return "Loading workspaces…", "You can start a session now.", ui.ColorMuted
		case s.loadError != "":
			return "Couldn’t load workspaces", s.loadError, ui.ColorError
		}
		return "No other workspaces", "Open another project folder to add one.", ui.ColorMuted
	}
	return "No matching workspaces", "Try another name or path, or clear the search.", ui.ColorMuted
}

// LoadErrorText is the user-facing reason a workspace catalog read failed. The
// launcher and the Workspaces sidebar both show it. A slow read states the
// problem and the next step instead of "context deadline exceeded".
func LoadErrorText(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "Loading took too long. Try again."
	}
	return usertext.ReasonOr(err, "Crude could not read the list. Try again.")
}
