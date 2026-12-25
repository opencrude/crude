package viewmodel

import (
	"context"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"slices"
	"strings"

	"crude/tui/viewstate"

	tea "charm.land/bubbletea/v2"

	"crude/text/indentation"
	"crude/tui/editor"
	"crude/tui/screens/pdfview"
	"crude/tui/textsource"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/document"
)

// captureViewPanes records the docked pane tree and each pane's open documents.
// Agent, terminal and panel tabs stay with their own owners; this memory keeps
// the editor work a client expects to see again.
func (m *App) captureViewPanes() ([]viewstate.Pane, *viewstate.PaneNode, int, bool) {
	if m.Win == nil {
		return nil, nil, 0, false
	}
	groups := m.Win.GroupIDs()
	if len(groups) == 0 || len(groups) > viewstate.MaxPanes {
		return nil, nil, 0, false
	}
	index := make(map[window.GroupID]int, len(groups))
	for i, group := range groups {
		index[group] = i
	}
	panes := make([]viewstate.Pane, len(groups))
	hasFiles := false
	for i, group := range groups {
		for _, tab := range m.Win.GroupTabs(group) {
			if tab.Resource.Kind != window.ResourceDocument || tab.Resource.ID == "" || isAttachmentWindowPath(tab.Resource.ID) ||
				len(tab.Resource.ID) > viewstate.MaxPathBytes {
				continue
			}
			if len(panes[i].Files) >= viewstate.MaxFilesPerPane {
				break
			}
			panes[i].Files = append(panes[i].Files, tab.Resource.ID)
			if pdf := m.panes.pdfView(tab.ID); pdf != nil {
				if pos := pdf.Place(); pos.Valid() {
					if panes[i].PDF == nil {
						panes[i].PDF = make(map[string]pdfview.Place)
					}
					panes[i].PDF[tab.Resource.ID] = pos
				}
			}
			if view := m.panes.largeView(tab.ID); view != nil {
				if pos := view.Place(); pos.Version != "" {
					if panes[i].Places == nil {
						panes[i].Places = make(map[string]textsource.Place)
					}
					panes[i].Places[tab.Resource.ID] = pos
				}
			}
		}
		if active := m.Win.GroupActiveTab(group); active != nil && active.Resource.Kind == window.ResourceDocument && slices.Contains(panes[i].Files, active.Resource.ID) {
			panes[i].Active = active.Resource.ID
		}
		hasFiles = hasFiles || len(panes[i].Files) > 0
		for _, tab := range m.Win.GroupTabs(group) {
			if tab.Resource.Kind == window.ResourceSettings {
				hasFiles = true
				break
			}
		}
	}
	if !hasFiles {
		return nil, nil, 0, false
	}
	layout := capturePaneNode(m.Win.PaneRoot(), index, 0)
	active := index[m.Win.DockedGroup()]
	return panes, layout, active, layout != nil
}

func capturePaneNode(node *window.PaneNode, index map[window.GroupID]int, depth int) *viewstate.PaneNode {
	if node == nil || depth > viewstate.MaxPaneDepth {
		return nil
	}
	if node.Split == nil {
		leaf, ok := index[node.Group]
		if !ok {
			return nil
		}
		return &viewstate.PaneNode{Leaf: leaf}
	}
	direction := "row"
	if node.Split.Dir() == ui.Vertical {
		direction = "column"
	}
	first := capturePaneNode(node.First, index, depth+1)
	second := capturePaneNode(node.Second, index, depth+1)
	if first == nil || second == nil {
		return nil
	}
	return &viewstate.PaneNode{
		Split: true, Direction: direction, Fraction: node.Split.Fraction(),
		First: first, Second: second,
	}
}

// restoreViewPanes rebuilds the saved split tree and queues each pane's files.
// It runs before the first frame and on a workspace switch, when the window is
// empty. Existing work always wins.
func (m *App) restoreViewPanes(memory viewstate.Memory) {
	if m.Win == nil || m.Win.TabCount() > 0 {
		return
	}
	if len(memory.Panes) == 0 || memory.PaneLayout == nil {
		if len(memory.Settings) != 0 {
			m.restoreSettingsPlacement(memory.Settings, m.Win.GroupIDs())
		}
		return
	}
	groups := m.Win.GroupIDs()
	if len(groups) == 0 {
		return
	}
	panes := make([]viewstate.Pane, len(memory.Panes))
	for i, pane := range memory.Panes {
		for _, path := range pane.Files {
			if clean, ok := m.rememberedEditorPath(path); ok {
				panes[i].Files = append(panes[i].Files, clean)
				if pos, ok := pane.PDF[path]; ok {
					if panes[i].PDF == nil {
						panes[i].PDF = make(map[string]pdfview.Place)
					}
					panes[i].PDF[clean] = pos
				}
				if pos, ok := pane.Places[path]; ok {
					if panes[i].Places == nil {
						panes[i].Places = make(map[string]textsource.Place)
					}
					panes[i].Places[clean] = pos
				}
				if c, ok := pane.Indentation[path]; ok {
					if panes[i].Indentation == nil {
						panes[i].Indentation = make(map[string]indentation.Choices)
					}
					panes[i].Indentation[clean] = c
				}
				if fold := pane.Folds[path]; fold != nil {
					if panes[i].Folds == nil {
						panes[i].Folds = make(map[string]*editor.FoldMemory)
					}
					panes[i].Folds[clean] = fold
				}
			}
		}
		if clean, ok := m.rememberedEditorPath(pane.Active); ok {
			panes[i].Active = clean
		}
	}
	// The launch target was admitted by the core, not read from the saved profile.
	if m.savedViews.launchFile != "" && memory.ActivePane >= 0 && memory.ActivePane < len(panes) {
		p := &panes[memory.ActivePane]
		if !slices.Contains(p.Files, m.savedViews.launchFile) {
			p.Files = append(p.Files, m.savedViews.launchFile)
		}
		p.Active = m.savedViews.launchFile
	}
	m.panes.restoring = 0
	restored := make([]window.GroupID, len(panes))
	if !m.buildRememberedPaneTree(memory.PaneLayout, groups[0], restored) {
		return
	}
	active := groups[0]
	if memory.ActivePane >= 0 && memory.ActivePane < len(restored) && restored[memory.ActivePane] != 0 {
		active = restored[memory.ActivePane]
	}
	m.Win.FocusGroup(active)
	queued := false
	for i, pane := range panes {
		if len(pane.Files) == 0 || restored[i] == 0 {
			continue
		}
		activePath := pane.Active
		// A pane without a selected file showed a chat or the home.
		restoreForeground := restored[i] == active && activePath != "" && m.workspaces.resourceArrival == nil
		for _, page := range memory.Settings {
			if page.Placement == "tab" && page.Pane == i && page.Selected {
				restoreForeground = false
				break
			}
		}
		entryFile, newFile := "", ""
		if restoreForeground {
			entryFile = m.savedViews.launchFile
			if m.savedViews.launchFileMissing {
				newFile = entryFile
			}
		}
		cmd := m.preparePaneFiles(context.Background(), pane.Files, restored[i], paneFileOptions{newFile: newFile})
		if cmd == nil {
			continue
		}
		queued = true
		m.panes.restoring++
		m.editor.commands = append(m.editor.commands, func() tea.Msg {
			msg, ok := cmd().(paneFilesOpenedMsg)
			if !ok {
				return nil
			} // The workspace closed before the read began.
			msg.activePath = activePath
			msg.entryFile = entryFile
			msg.restoring = true
			msg.folds = pane.Folds
			msg.places = pane.Places
			msg.pdfPlaces = pane.PDF
			msg.indentation = pane.Indentation
			msg.restoreForeground = restoreForeground
			return msg
		})
	}
	if len(memory.Settings) > 0 {
		m.restoreSettingsPlacement(memory.Settings, restored)
	}
	if queued {
		m.panes.restoreCeiling = m.panes.fileOpenSeq
	}
}

// buildRememberedPaneTree recreates the exact split tree. SplitPane keeps the
// existing leaf first, so the saved first child stays in group and the saved
// second child takes the added group.
func (m *App) buildRememberedPaneTree(node *viewstate.PaneNode, group window.GroupID, groups []window.GroupID) bool {
	if node == nil {
		return false
	}
	if !node.Split {
		if node.Leaf < 0 || node.Leaf >= len(groups) {
			return false
		}
		groups[node.Leaf] = group
		return true
	}
	direction := ui.Horizontal
	if node.Direction == "column" {
		direction = ui.Vertical
	}
	added := m.Win.SplitGroup(group, direction, false)
	if added == 0 {
		return false
	}
	// SplitGroup focuses the added leaf; the saved fraction belongs to the
	// branch that now contains both children.
	if scopes := m.Win.PaneScopes(added); len(scopes) > 1 && scopes[1].Split != nil && node.Fraction > 0 {
		scopes[1].Split.SetFraction(node.Fraction)
	}
	return m.buildRememberedPaneTree(node.First, group, groups) &&
		m.buildRememberedPaneTree(node.Second, added, groups)
}

// rememberedEditorPath keeps restoration inside this workspace. A stale path
// from another project or a corrupted profile is ignored, never opened.
func (m *App) rememberedEditorPath(path string) (string, bool) {
	if document.IsUntitledID(path) && m.ws != nil {
		return path, true
	}
	if path == "" || len(path) > viewstate.MaxPathBytes || !filepath.IsAbs(path) || m.ws == nil {
		return "", false
	}
	root := m.ws.RootPath()
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return filepath.Clean(path), true
}

// openFiles lists every file that this window has open, once.
func (m *App) openFiles() []string {
	var files []string
	m.eachOpenFile(func(path string) {
		if !slices.Contains(files, path) {
			files = append(files, path)
		}
	})
	return files
}

func (m *App) eachOpenFile(yield func(string)) {
	if m.Win == nil {
		return
	}
	for i := range m.Win.TabCount() {
		if tab, _ := m.Win.TabAt(i); tab.Resource.Kind == window.ResourceDocument && tab.Resource.ID != "" && len(tab.Resource.ID) <= viewstate.MaxPathBytes && !isAttachmentWindowPath(tab.Resource.ID) {
			yield(tab.Resource.ID)
		}
	}
}

func (m *App) openFilesMark() uint64 {
	h := fnv.New64a()
	m.eachOpenFile(func(path string) { fmt.Fprintf(h, "%s|", path) })
	return h.Sum64()
}

// paneMemoryMark changes when the remembered editor panes change, so the one
// save trigger notices tab and split changes without mutation-site bookkeeping.
func (m *App) paneMemoryMark() uint64 {
	panes, layout, active, ok := m.captureViewPanes()
	if !ok {
		return 0
	}
	h := fnv.New64a()
	groups := m.Win.GroupIDs()
	for i, pane := range panes {
		fmt.Fprintf(h, "%d:", i)
		for _, path := range pane.Files {
			fmt.Fprintf(h, "%s|", path)
			if pos, ok := pane.PDF[path]; ok {
				fmt.Fprintf(h, "D%s:%d:%g", pos.Version, pos.Page, pos.Fraction)
			}
			if pos, ok := pane.Places[path]; ok {
				fmt.Fprintf(h, "P%s:%d:%d", pos.Version, pos.Top, pos.Caret)
			}
			if i < len(groups) {
				if view := m.groupEditorView(groups[i], path); view != nil {
					fmt.Fprintf(h, "F%dI%d", view.Editor.FoldGeneration(), view.Editor.IndentationGeneration())
				}
			}

		}
		fmt.Fprintf(h, ">%s;", pane.Active)
	}
	var visit func(*viewstate.PaneNode)
	visit = func(node *viewstate.PaneNode) {
		if node == nil {
			return
		}
		if !node.Split {
			fmt.Fprintf(h, "L%d", node.Leaf)
			return
		}
		fmt.Fprintf(h, "S%s%.2f", node.Direction, node.Fraction)
		visit(node.First)
		visit(node.Second)
	}
	visit(layout)
	fmt.Fprintf(h, "A%d", active)
	return h.Sum64()
}

func (m *App) captureEditorFolds(panes []viewstate.Pane) {
	if m.Win == nil {
		return
	}
	groups := m.Win.GroupIDs()
	for i := range panes {
		if i >= len(groups) {
			break
		}
		for _, path := range panes[i].Files {
			if view := m.groupEditorView(groups[i], path); view != nil {
				if c := view.Editor.IndentationChoices(); c != (indentation.Choices{}) {
					if panes[i].Indentation == nil {
						panes[i].Indentation = make(map[string]indentation.Choices)
					}
					panes[i].Indentation[path] = c
				}
				if fold := view.Editor.ExportFolds(); fold != nil {
					if panes[i].Folds == nil {
						panes[i].Folds = make(map[string]*editor.FoldMemory)
					}
					panes[i].Folds[path] = fold
				}
			}
		}
	}
}
