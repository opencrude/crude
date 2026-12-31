package filetree

import (
	"crude/tui/ui"
	"crude/workspace/pathbrowse"
)

// FolderMenu lists the hidden ancestors in path order, with the full
// relative spelling available to search, never as part of the row label.
func FolderMenu(root string, folders []string, tokens *ui.TokenSet, choose func(string)) *ui.ContextMenuState {
	var items []ui.ContextMenuItem
	for _, path := range folders {
		_, name := pathbrowse.SplitHostPath(path)
		if name == "" {
			name = path
		}
		relative, ok := pathbrowse.Descendant(root, path)
		if !ok {
			relative = path
		}
		items = append(items, ui.ContextMenuItem{ID: path, Label: name, SearchText: relative, Mark: ui.FolderIcon.ForFont(tokens.NerdFont()), Action: func() { choose(path) }})
	}
	menu := ui.QuickMenu("", items...)
	if len(items) >= 8 {
		menu.SearchPlaceholder = "Find a folder"
	}
	return menu
}
