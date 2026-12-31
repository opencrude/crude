package viewmodel

import (
	"context"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/launcher"
	"crude/tui/ui"
	"crude/workspace/document"
	"crude/workspace/projectstore"
)

type workspaceResourceReader interface {
	shellport.LiveDocuments
	ReadWorkspaceResources(context.Context, string, string) (projectstore.Resources, error)
	OpenUnsavedDocument(context.Context, string) (document.Snapshot, error)
}

type workspaceResourceKind int

const (
	unsavedDocuments workspaceResourceKind = iota
	openTerminals
	runningAgents
)

// A selection travels with the switch intent, never with the next workspace
// that happens to attach. Only the destination can resolve the identities.
type workspaceResourceTarget struct {
	kind  workspaceResourceKind
	items []projectstore.Resource
}

type unsavedDocumentsMsg struct {
	owner                shellport.Workspace
	generation, sequence uint64
	items                projectstore.Resources
	err                  error
}

// Read identities only on activation. The activity badge can be older than
// the latest edit, and a document need not have a tab in this window.
func (m *App) openUnsavedDocuments() tea.Cmd {
	reader, ok := m.ws.(workspaceResourceReader)
	if !ok {
		return nil
	}
	root := m.ws.RootPath()
	m.panes.fileOpenSeq++
	msg := unsavedDocumentsMsg{owner: m.ws, generation: m.workspaces.switchGen.Load(), sequence: m.panes.fileOpenSeq}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		msg.items, msg.err = reader.ReadWorkspaceResources(ctx, projectstore.IDFromAbsolute(root), root)
		return msg
	})
}

func (m *App) applyUnsavedDocuments(msg unsavedDocumentsMsg) tea.Cmd {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() || msg.sequence != m.panes.fileOpenSeq || m.asyncIOStopped.Load() {
		return nil
	}
	if msg.err != nil || msg.items.DocumentsBusy {
		m.Feedback.NotifyError("Cannot read unsaved documents. Try again.")
		return nil
	}
	if len(msg.items.Documents) == 0 {
		m.Feedback.NotifyInfo("All documents are saved.")
		return nil
	}
	return m.revealWorkspaceResources(&workspaceResourceTarget{unsavedDocuments, msg.items.Documents})
}

type workspaceResourcesMsg struct {
	owner      shellport.Workspace
	generation uint64
	menu       *ui.ContextMenuState
	entry      launcher.WorkspaceEntry
	groups     []ui.ContextMenuItem
	items      projectstore.Resources
	err        error
}

// Read the names once per opened row menu, not once per workspace per poll.
// The same three levels also supply results for searches in the parent.
func (m *App) addWorkspaceResources(menu *ui.ContextMenuState, entry launcher.WorkspaceEntry) {
	reader, ok := m.ws.(workspaceResourceReader)
	if !ok {
		return
	}
	if entry.ID == "" {
		// Header rows use the full host path as their list identity.
		for _, info := range m.workspaces.infos {
			if info.ProjectDir == entry.Path {
				entry.ID = info.ID
				break
			}
		}
	}
	if entry.ID == "" {
		return
	}
	counts := m.workspaces.activity.counts[entry.ID]
	group := func(title, placeholder string, count projectstore.ActivityCount) ui.ContextMenuItem {
		item := ui.MenuGroup(title, ui.ContextMenuItem{Label: "Reading workspace…", Disabled: true})
		item.Submenu.SearchPlaceholder = placeholder
		if count.Observed && count.Value > 0 {
			item.Detail = strconv.Itoa(count.Value)
		}
		return item
	}
	groups := []ui.ContextMenuItem{
		m.withMenuIcon(ui.EditIcon, group("Unsaved documents", "Find a document", counts.Unsaved)),
		m.withMenuIcon(ui.TerminalIcon, group("Open terminals", "Find a terminal", counts.Terminals)),
		m.withMenuIcon(ui.AgentIcon, group("Running agents", "Find an agent", counts.Agents)),
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: groups})
	menu.SearchPlaceholder = "Find an item or action"
	request := workspaceResourcesMsg{owner: m.ws, generation: m.workspaces.switchGen.Load(), menu: menu, entry: entry, groups: groups}
	menu.Prepare = func(*ui.ContextMenuState) {
		ctx, cancel := context.WithCancel(context.Background())
		menu.OnClose = cancel
		m.runDetachedAsyncCmd(m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
			ctx, stop := context.WithTimeout(ctx, 3*time.Second)
			defer stop()
			result := request
			result.items, result.err = reader.ReadWorkspaceResources(ctx, entry.ID, entry.Path)
			return result
		}))
	}
}

func (m *App) applyWorkspaceResources(msg workspaceResourcesMsg) {
	valid := func() bool {
		return msg.owner == m.ws && msg.generation == m.workspaces.switchGen.Load() && !m.asyncIOStopped.Load()
	}
	if !valid() || msg.menu != m.LastContextMenu {
		return
	}
	open := func(kind workspaceResourceKind, items []projectstore.Resource) func() {
		return func() {
			if valid() {
				m.menus.command = m.requestWorkspaceDestination(msg.entry.Path, "", &workspaceResourceTarget{kind, items})
			}
		}
	}
	paths := rendering.NewProjectPaths(msg.entry.Path)
	for i, items := range [][]projectstore.Resource{msg.items.Documents, msg.items.Terminals, msg.items.Agents} {
		kind := workspaceResourceKind(i)
		group := &msg.groups[i]
		group.Detail = ""
		var rows []ui.ContextMenuItem
		for _, item := range items {
			detail := paths.Relative(item.Path)
			var file string
			if detail == "." {
				detail = ""
			}
			if kind == unsavedDocuments {
				file = item.Path
				detail = strings.TrimRight(strings.TrimSuffix(detail, item.Name), `/\`)
			}
			rows = append(rows, ui.ContextMenuItem{ID: item.ID, Label: item.Name, FilePath: file,
				Detail: rendering.TruncateMiddleVisual(detail, 28, "…"), SearchText: item.Path,
				Disabled: item.ID == "", Action: open(kind, []projectstore.Resource{item})})
		}
		if len(items) == 0 {
			label := "No " + strings.ToLower(group.Label)
			if msg.err != nil || kind == unsavedDocuments && msg.items.DocumentsBusy || kind == openTerminals && msg.items.TerminalsBusy {
				label = "Cannot read the list. Reopen this menu."
			}
			rows = []ui.ContextMenuItem{{Label: label, Disabled: true}}
		} else {
			group.Detail = strconv.Itoa(len(items))
		}
		sub := group.Submenu
		sub.Sections = []ui.ContextMenuSection{{Searchable: true, Items: rows}}
		if len(items) > 1 && kind != runningAgents {
			label := "Open all unsaved documents"
			if kind == openTerminals {
				label = "Show all terminals"
			}
			sub.Sections = append(sub.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{Label: label, Action: open(kind, items)}}})
		}
		sub.Build()
	}
	// A user can already be typing in either level when the read finishes.
	for depth := 0; depth <= 1; depth++ {
		st, fw, frame := m.contextMenuLevel(depth)
		if st == nil {
			break
		}
		ui.RefreshContextMenu(frame)
		m.fitContextMenuResults(depth)
		fw.MarkContentDirty()
	}
	m.presentImmediateFrame()
}

func (m *App) revealWorkspaceResources(target *workspaceResourceTarget) tea.Cmd {
	switch target.kind {
	case unsavedDocuments:
		if _, ok := m.ws.(workspaceResourceReader); !ok {
			m.Feedback.NotifyError("Cannot open unsaved documents. Reopen the workspace.")
			return nil
		}
		names := make(map[string]string, len(target.items))
		ids := make([]string, 0, len(target.items))
		for _, item := range target.items {
			names[item.ID] = item.Name
			ids = append(ids, item.ID)
		}
		m.setSessionDeckFocused(false)
		m.setTermDockFocused(false)
		m.FocusStack.Clear()
		cmd := m.preparePaneFiles(context.Background(), ids, m.Win.ActiveGroup(), paneFileOptions{unsaved: names})
		if m.workspaces.resourceArrival == target {
			// Keep remembered tabs opening in the background. The explicit
			// destination belongs to the same arrival, not a later user open.
			m.panes.restoreCeiling = m.panes.fileOpenSeq
		}
		return cmd
	case openTerminals:
		focus := ""
		for _, item := range target.items {
			info, ok := m.terminalInfo(item.ID)
			if !ok || !info.Alive {
				m.Feedback.NotifyInfo(item.Name + " is no longer open.")
				continue
			}
			if focus == "" {
				focus = item.ID
			} else if _, placed := m.terminals.placements[item.ID]; !placed {
				m.placeTerminalInDock(info, false)
			}
		}
		if focus != "" {
			m.focusTerminal(focus)
		}
	case runningAgents:
		item := target.items[0]
		if m.ws.AgentMgr().Node(item.ID) == nil {
			m.Feedback.NotifyInfo(item.Name + " is no longer available.")
		} else {
			m.restoreAgent(item.ID)
		}
	}
	return nil
}
