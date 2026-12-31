package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/memory"
	"crude/agent/prompthistory"
	"crude/core/shellport"
	"crude/tui/screens/memorybrowser"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/workspace"
)

const memoryBrowserTimeout = 5 * time.Second

type memoryBrowserController struct {
	owner           shellport.Workspace
	generation      uint64
	searchCancel    context.CancelFunc
	detailCancel    context.CancelFunc
	mutationCancel  context.CancelFunc
	searchRequest   memorybrowser.SearchMsg
	detailRequest   memorybrowser.DetailMsg
	mutationRequest memorybrowser.MutationMsg
}

var memoryBrowserControllers sync.Map

type memoryBrowserSearchResultMsg struct {
	Request             memorybrowser.SearchMsg
	Owner               shellport.Workspace
	WorkspaceGeneration uint64
	Records             []memory.ScoredRecord
	Episodes            []memory.Episode
	Prompts             []prompthistory.Entry
	Err                 error
}

type memoryBrowserDetailResultMsg struct {
	Request             memorybrowser.DetailMsg
	Owner               shellport.Workspace
	WorkspaceGeneration uint64
	Detail              memorybrowser.DetailData
	Err                 error
}

type memoryBrowserMutationResultMsg struct {
	Request             memorybrowser.MutationMsg
	Owner               shellport.Workspace
	WorkspaceGeneration uint64
	Record              memory.Record
	Err                 error
}

func (m *App) memoryBrowserController() *memoryBrowserController {
	value, loaded := memoryBrowserControllers.LoadOrStore(m, &memoryBrowserController{owner: m.ws, generation: m.workspaces.switchGen.Load()})
	controller := value.(*memoryBrowserController)
	if loaded && (controller.owner != m.ws || controller.generation != m.workspaces.switchGen.Load()) {
		controller.cancel()
		controller.owner, controller.generation = m.ws, m.workspaces.switchGen.Load()
	}
	return controller
}

func (controller *memoryBrowserController) cancel() {
	for _, cancel := range []context.CancelFunc{controller.searchCancel, controller.detailCancel, controller.mutationCancel} {
		if cancel != nil {
			cancel()
		}
	}
	controller.searchCancel, controller.detailCancel, controller.mutationCancel = nil, nil, nil
	controller.searchRequest, controller.detailRequest, controller.mutationRequest = memorybrowser.SearchMsg{}, memorybrowser.DetailMsg{}, memorybrowser.MutationMsg{}
}

func (m *App) memoryBrowserVisible() bool {
	return m.memoryBrowser != nil && m.memoryBrowser.IsOpen() && m.workspacePageShown(workspacehub.TabMemory)
}

func (m *App) toggleMemoryBrowser() (tea.Model, tea.Cmd) {
	if m.terminals.dock == nil {
		return m, nil
	}
	if m.memoryBrowserVisible() && m.panes.placementOf(termdock.PanelWorkspace) == placeDock {
		m.hideWorkspacePanel()
		m.closeMemoryBrowser()
		return m, nil
	}
	return m, m.showWorkspacePage(workspacehub.TabMemory)
}

func (m *App) newMemoryPage() *memorybrowser.Screen {
	m.memoryBrowser = memorybrowser.New(m.Theme)
	m.memoryBrowser.SetProjectPaths(m.fileLabels().Paths)
	m.memoryBrowser.SetFocusHandler(func(id ui.ComponentID) {
		if host := m.hostOf(id); host != nil {
			host.Focus(id)
		}
	})
	m.memoryBrowser.SetClipboardCopy(func(text string) tea.Cmd {
		request := m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncWriteText, text: text})
		return m.clipboardAsyncCommand(request)
	})
	return m.memoryBrowser
}

func (m *App) closeMemoryBrowser() {
	if m.memoryBrowser != nil {
		m.memoryBrowser.Close()
	}
	if value, ok := memoryBrowserControllers.Load(m); ok {
		value.(*memoryBrowserController).cancel()
	}
	m.markMemoryBrowserDirty()
}

func (m *App) resetMemoryBrowser() {
	m.closeMemoryBrowser()
	memoryBrowserControllers.Delete(m)
	m.memoryBrowser = nil
}

func (m *App) syncMemoryBrowserLifecycle() {
	if m.memoryBrowser != nil && m.memoryBrowser.IsOpen() && !m.memoryBrowserVisible() {
		m.closeMemoryBrowser()
	}
	if value, ok := memoryBrowserControllers.Load(m); ok {
		controller := value.(*memoryBrowserController)
		if controller.owner != m.ws || controller.generation != m.workspaces.switchGen.Load() {
			// A pending switch can still roll back. Retire this generation's
			// requests, not the page still mounted by the current Workspace.
			m.closeMemoryBrowser()
			memoryBrowserControllers.Delete(m)
		}
	}
}

func (m *App) ownsMemoryBrowserResult(owner shellport.Workspace, generation uint64, target *memorybrowser.Screen) bool {
	return owner == m.ws && generation == m.workspaces.switchGen.Load() && target == m.memoryBrowser && m.memoryBrowserVisible()
}

func memoryBrowserWorkspace(owner shellport.Workspace) shellport.MemoryStore {
	if owner == nil {
		return nil
	}
	return owner.BindMemory()
}

func (m *App) handleMemoryBrowserSearch(msg memorybrowser.SearchMsg) tea.Cmd {
	if !m.memoryBrowserVisible() || msg.Target != m.memoryBrowser || !msg.Target.OwnsSearch(msg) {
		return nil
	}
	controller := m.memoryBrowserController()
	if controller.searchRequest.Target == msg.Target && controller.searchRequest.Epoch == msg.Epoch && controller.searchRequest.Sequence == msg.Sequence {
		return nil
	}
	controller.searchRequest = msg
	if controller.searchCancel != nil {
		controller.searchCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), memoryBrowserTimeout)
	controller.searchCancel = cancel
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	var service shellport.MemoryStore
	if msg.Mode != memorybrowser.ModePrompts {
		service = memoryBrowserWorkspace(owner)
	}
	history, _ := owner.(shellport.PromptHistory)
	prompts := m.composer.history
	return func() tea.Msg {
		defer cancel()
		result := memoryBrowserSearchResultMsg{Request: msg, Owner: owner, WorkspaceGeneration: generation}
		switch msg.Mode {
		case memorybrowser.ModePrompts:
			switch {
			case history != nil:
				result.Prompts, result.Err = history.ListPromptHistory(ctx)
			case prompts != nil:
				result.Prompts = prompts.Entries()
			default:
				result.Err = errors.New("prompt history is not available")
			}
		case memorybrowser.ModeEpisodes:
			result.Episodes, result.Err = service.SearchMemoryEpisodes(ctx, msg.Query, 100)
		default:
			result.Records, result.Err = service.SearchMemories(ctx, memory.ListQuery{Text: msg.Query, Status: msg.Status, Limit: 200})
		}
		return result
	}
}

func (m *App) applyMemoryBrowserSearch(msg memoryBrowserSearchResultMsg) {
	if !m.ownsMemoryBrowserResult(msg.Owner, msg.WorkspaceGeneration, msg.Request.Target) {
		return
	}
	applied := false
	if msg.Request.Mode == memorybrowser.ModePrompts {
		applied = m.memoryBrowser.ApplyPrompts(msg.Request, msg.Prompts, msg.Err)
	} else {
		applied = m.memoryBrowser.ApplySearch(msg.Request, msg.Records, msg.Episodes, msg.Err)
	}
	if applied {
		m.markMemoryBrowserDirty()
	}
}

func (m *App) handleMemoryBrowserDetail(msg memorybrowser.DetailMsg) tea.Cmd {
	if !m.memoryBrowserVisible() || msg.Target != m.memoryBrowser || !msg.Target.OwnsDetail(msg) {
		return nil
	}
	controller := m.memoryBrowserController()
	if controller.detailRequest.Target == msg.Target && controller.detailRequest.Epoch == msg.Epoch && controller.detailRequest.Sequence == msg.Sequence {
		return nil
	}
	controller.detailRequest = msg
	if controller.detailCancel != nil {
		controller.detailCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), memoryBrowserTimeout)
	controller.detailCancel = cancel
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	service := memoryBrowserWorkspace(owner)
	return func() tea.Msg {
		defer cancel()
		result := memoryBrowserDetailResultMsg{Request: msg, Owner: owner, WorkspaceGeneration: generation}
		if msg.Mode == memorybrowser.ModeEpisodes {
			result.Detail.Episode = msg.Episode
		} else {
			detail, err := service.InspectMemory(ctx, msg.ID)
			result.Detail = memorybrowser.DetailData{Record: detail.Record, Revisions: detail.Revisions, Feedback: detail.Feedback, Exposures: detail.Exposures, Standing: detail.Standing}
			result.Err = err
		}
		return result
	}
}

func (m *App) applyMemoryBrowserDetail(msg memoryBrowserDetailResultMsg) {
	if !m.ownsMemoryBrowserResult(msg.Owner, msg.WorkspaceGeneration, msg.Request.Target) {
		return
	}
	if m.memoryBrowser.ApplyDetail(msg.Request, msg.Detail, msg.Err) {
		m.markMemoryBrowserDirty()
	}
}

func (m *App) handleMemoryBrowserMutation(msg memorybrowser.MutationMsg) tea.Cmd {
	if !m.memoryBrowserVisible() || msg.Target != m.memoryBrowser || !msg.Target.OwnsMutation(msg) {
		return nil
	}
	controller := m.memoryBrowserController()
	if controller.mutationRequest.Target == msg.Target && controller.mutationRequest.Epoch == msg.Epoch && controller.mutationRequest.Sequence == msg.Sequence {
		return nil
	}
	controller.mutationRequest = msg
	if controller.mutationCancel != nil {
		controller.mutationCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), memoryBrowserTimeout)
	controller.mutationCancel = cancel
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	service := memoryBrowserWorkspace(owner)
	history, _ := owner.(shellport.PromptHistoryRemoval)
	prompts, path := m.composer.history, m.composer.historyPath
	_, connected := owner.(shellport.Connection)
	return func() tea.Msg {
		defer cancel()
		result := memoryBrowserMutationResultMsg{Request: msg, Owner: owner, WorkspaceGeneration: generation}
		ids := make([]string, len(msg.Targets))
		for i, ref := range msg.Targets {
			ids[i] = ref.ID
		}
		switch msg.Kind {
		case memorybrowser.MutationDeletePrompt:
			switch {
			case history != nil:
				result.Err = history.DeletePromptHistory(ctx, ids)
			case !connected && prompts != nil:
				result.Err = workspace.DeletePrompts(ctx, prompts, path, ids)
			default:
				result.Err = errors.New("prompt history is not available")
			}
		case memorybrowser.MutationPin:
			result.Err = service.PinMemory(ctx, msg.ID, msg.ExpectedRevision, msg.Pinned)
			result.Record = msg.Replacement
			result.Record.Pinned = msg.Pinned
			result.Record.Revision++
		case memorybrowser.MutationDelete:
			result.Err = service.DeleteMemory(ctx, msg.Targets)
		case memorybrowser.MutationDeleteEpisode:
			result.Err = service.DeleteMemoryEpisode(ctx, ids)
		case memorybrowser.MutationCorrect:
			replacement := msg.Replacement
			replacement.ID, replacement.Revision = msg.ID, msg.ExpectedRevision
			result.Record, result.Err = service.CorrectMemory(ctx, replacement)
		default:
			result.Err = errors.New("unknown memory mutation")
		}
		return result
	}
}

func (m *App) applyMemoryBrowserMutation(msg memoryBrowserMutationResultMsg) tea.Cmd {
	if msg.Request.Kind == memorybrowser.MutationDeletePrompt && msg.Err == nil && msg.Owner == m.ws && msg.WorkspaceGeneration == m.workspaces.switchGen.Load() {
		m.forgetPromptReplica(func(entry prompthistory.Entry) bool { return msg.Request.Removes(entry.ID) })
	}
	if !m.ownsMemoryBrowserResult(msg.Owner, msg.WorkspaceGeneration, msg.Request.Target) {
		return nil
	}
	if !m.memoryBrowser.ApplyMutation(msg.Request, msg.Record, msg.Err) {
		return nil
	}
	m.markMemoryBrowserDirty()
	if msg.Err != nil {
		return nil
	}
	if kind := msg.Request.Kind; kind == memorybrowser.MutationDelete || kind == memorybrowser.MutationDeleteEpisode || kind == memorybrowser.MutationDeletePrompt {
		// The confirmation is gone: keyboard focus returns to the list, never
		// to a Delete button that now acts on another memory.
		if m.rootHost != nil {
			m.rootHost.Layout()
		}
		m.memoryBrowser.FocusList()
	}
	return tea.Batch(m.memoryBrowser.Refresh(), m.memoryBrowser.ReloadDetail())
}

func (m *App) memoryRowMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if !m.memoryBrowserVisible() {
		return nil
	}
	rect, mounted := m.screenRectOf(m.memoryBrowser.CollectionID())
	if !mounted || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	row, ok := m.memoryBrowser.RowMenuAt(mouse.Y - rect.Y)
	if !ok {
		return nil
	}
	return m.memoryRowMenu(row)
}

func (m *App) memoryRowMenu(row memorybrowser.RowMenuMsg) *ui.ContextMenuState {
	if !m.memoryBrowserVisible() || row.Target != m.memoryBrowser || row.Epoch != m.memoryBrowser.Epoch() {
		return nil
	}
	act := func(remove bool) func() {
		return func() {
			if m.memoryBrowserVisible() && row.Target == m.memoryBrowser {
				result := row.Target.ActivateRow(row, remove)
				m.markMemoryBrowserDirty()
				m.runDetachedAsyncCmd(result.Cmd)
			}
		}
	}
	count, text, selection := row.Target.RowActions(row.ID)
	if count == 0 || row.Mode != row.Target.Mode() {
		return nil
	}
	title := row.Label
	var items []ui.ContextMenuItem
	if count == 1 {
		items = append(items, ui.ContextMenuItem{Label: "Open", Mark: m.menuMark(ui.OpenFileIcon), Detail: "Enter", Action: act(false)})
	} else {
		title = fmt.Sprintf("%d selected", count)
	}
	items = append(items, ui.ContextMenuItem{Label: "Delete…", Mark: m.menuMark(ui.TrashIcon), Danger: true, Detail: "Del", Action: act(true)}, ui.ContextMenuItem{Label: "Copy", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(text) }})
	return &ui.ContextMenuState{Title: title, Sections: []ui.ContextMenuSection{{Items: items}, m.selectionSection(selection)}}
}

func (m *App) handleMemoryBrowserCancel(msg memorybrowser.CancelMsg) {
	if msg.Target == m.memoryBrowser && m.memoryBrowserVisible() && msg.Epoch == m.memoryBrowser.Epoch() {
		m.releasePlacement(termdock.PanelWorkspace)
		m.closeMemoryBrowser()
	}
}

func (m *App) refreshMemoryBrowser() tea.Cmd {
	if !m.memoryBrowserVisible() {
		return nil
	}
	return m.memoryBrowser.Refresh()
}

func (m *App) markMemoryBrowserDirty() {
	if host := m.hostOf(memorybrowser.ScreenID); host != nil {
		host.MarkLayout()
	}
}
