package viewmodel

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/memory"
	"crude/agent/prompthistory"
	"crude/core/shellport"
	"crude/tui/screens/memorybrowser"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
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
	return m.memoryBrowser != nil && m.memoryBrowser.IsOpen() && m.terminals.dock != nil && m.panelShown(termdock.PanelMemory)
}

func (m *App) toggleMemoryBrowser() (tea.Model, tea.Cmd) {
	if m.terminals.dock == nil {
		return m, nil
	}
	m.syncMemoryBrowserLifecycle()
	if m.memoryBrowser != nil && m.memoryBrowser.IsOpen() && m.revealPlacedPanel(termdock.PanelMemory) {
		return m, nil
	}
	if m.memoryBrowserVisible() {
		m.closeMemoryBrowser()
		return m, nil
	}
	m.memoryBrowserController()
	if m.memoryBrowser == nil || m.terminals.dock.Panel(termdock.PanelMemory) != m.memoryBrowser {
		m.memoryBrowser = memorybrowser.New(m.Theme)
		m.memoryBrowser.SetFocusHandler(func(id ui.ComponentID) {
			if m.rootHost != nil {
				m.rootHost.Focus(id)
			}
		})
		m.memoryBrowser.SetClipboardCopy(func(text string) tea.Cmd {
			request := m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncWriteText, text: text})
			return m.clipboardAsyncCommand(request)
		})
		m.terminals.dock.SetPanel(termdock.PanelMemory, m.memoryBrowser)
	}
	wasVisible := m.memoryBrowserVisible()
	if !wasVisible {
		m.terminals.dockHeight = defaultWorkspacePanelHeight(termdock.PanelMemory)
		if height := m.hub.heights[termdock.PanelMemory]; height > 0 {
			m.terminals.dockHeight = height
		}
	}
	m.terminals.dock.ShowPanel(termdock.PanelMemory)
	m.setSessionDeckFocused(false)
	m.setTermDockFocused(true)
	m.FocusStack.Clear()
	var command tea.Cmd
	if !wasVisible {
		command = m.memoryBrowser.Open()
	}
	m.markMemoryBrowserDirty()
	return m, command
}

func (m *App) closeMemoryBrowser() {
	if m.memoryBrowser != nil {
		m.memoryBrowser.Close()
	}
	if value, ok := memoryBrowserControllers.Load(m); ok {
		value.(*memoryBrowserController).cancel()
	}
	if m.terminals.dock != nil {
		m.releasePlacement(termdock.PanelMemory)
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
			m.resetMemoryBrowser()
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

func (m *App) memoryBrowserOwnsFocus(id ui.ComponentID) bool {
	return m.memoryBrowserVisible() && (id == memorybrowser.ScreenID || strings.HasPrefix(string(id), "memorybrowser/"))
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
			result.Detail = memorybrowser.DetailData{Record: detail.Record, Revisions: detail.Revisions, Feedback: detail.Feedback, Exposures: detail.Exposures}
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
		switch msg.Kind {
		case memorybrowser.MutationDeletePrompt:
			switch {
			case history != nil:
				result.Err = history.DeletePromptHistory(ctx, msg.ID)
			case !connected && prompts != nil:
				result.Err = prompts.Delete(path, msg.ID)
			default:
				result.Err = errors.New("prompt history is not available")
			}
		case memorybrowser.MutationPin:
			result.Err = service.PinMemory(ctx, msg.ID, msg.ExpectedRevision, msg.Pinned)
			result.Record = msg.Replacement
			result.Record.Pinned = msg.Pinned
			result.Record.Revision++
		case memorybrowser.MutationDelete:
			result.Err = service.DeleteMemory(ctx, msg.ID, msg.ExpectedRevision)
		case memorybrowser.MutationDeleteEpisode:
			result.Err = service.DeleteMemoryEpisode(ctx, msg.ID)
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
		m.forgetPromptReplica(func(entry prompthistory.Entry) bool { return entry.ID == msg.Request.ID })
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
	return &ui.ContextMenuState{Title: row.Label, Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		{Label: "Open", Detail: "Enter", Action: act(false)},
		{Label: "Delete…", Detail: "Del", Action: act(true)},
	}}}}
}

func (m *App) handleMemoryBrowserCancel(msg memorybrowser.CancelMsg) {
	if msg.Target == m.memoryBrowser && m.memoryBrowserVisible() && msg.Epoch == m.memoryBrowser.Epoch() {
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
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
}
