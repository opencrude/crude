package startup

import (
	"time"

	"crude/tui/screens/launcher"
	"crude/tui/ui"
	"crude/workspace/projectstore"
)

// workspaces.go shows the workspaces of the start page. People open Crude to
// go on with their work, so the workspace they used last is a card of its own
// with the focus: Enter or a tap opens it. The others follow as rows, the
// newest first. A new workspace is the rare choice and comes last.

const (
	continueID ui.ComponentID = "startup/continue"
	searchID   ui.ComponentID = "startup/search"

	openWorkspaceAction = "startup.workspace"
)

// listWorkspaces fills the card and the list. The first workspace is the
// newest: the card shows it, and a search finds it in the list too.
func (s *screen) listWorkspaces() {
	nerd, query := s.tokens.NerdFont(), s.search.Value()
	var known []projectstore.Info
	for _, info := range s.initial.Workspaces {
		if info.ProjectDir != "" {
			known = append(known, info)
		}
	}
	s.others = max(0, len(known)-1)
	if len(known) > 0 {
		item := launcher.WorkspaceItem(known[0], time.Now(), nerd)
		s.last.Show(launcher.CardText{
			Icon: item.Icon, Title: item.Label, Detail: item.Detail, More: item.Trailing[0], Note: item.Trailing[1], Go: true,
		}, item)
		if query == "" {
			known = known[1:]
		}
	}
	s.previous.Show(known, query, nerd)
}

// hasSearch reports whether the page has its search field.
func (s *screen) hasSearch() bool { return s.others >= launcher.SearchFrom }

// hasLast reports whether there is a workspace to continue.
func (s *screen) hasLast() bool { return s.last.Text().Title != "" }
