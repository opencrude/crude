package viewmodel

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/core/shellport"
	"crude/types/control"
)

type treeControlCompletion struct {
	treeRevealTraversal
	sequence uint64
	query    string
	filter   bool
	message  tea.Msg
}

func (m *App) shellControlStillOwned(msg shellport.ControlRequestMsg, generation uint64) bool {
	port, ok := m.ws.(shellport.ShellControl)
	if !ok || port != msg.Owner || m.asyncIOStopped.Load() || generation != m.workspaces.switchGen.Load() {
		return false
	}
	want, got := msg.Envelope.Request.Target, port.ControlIdentity()
	if want.WorkspaceID != got.WorkspaceID || want.Shell == nil || got.Shell == nil || *want.Shell != *got.Shell {
		return false
	}
	if want.SessionID != "" && m.ws.SessionsByID()[want.SessionID] == nil {
		return false
	}
	s := m.inspectShell()
	p := msg.Envelope.Request.Preconditions
	return (p.OpenEpoch == nil || *p.OpenEpoch == s.OpenEpoch) && (p.Revision == nil || *p.Revision == s.Revision)
}

func (m *App) beginTreeControl(msg shellport.ControlRequestMsg) tea.Cmd {
	if m.Tree == nil || m.Tree.Model == nil || m.tree.screen == nil {
		return m.failShellControl(msg, control.Unavailable, "tree owner unavailable")
	}
	if _, ok := m.ws.(shellport.ClientFiles); !ok {
		return m.failShellControl(msg, control.Unavailable, "connected tree service required")
	}
	c := treeControlCompletion{model: m.Tree.Model, screen: m.tree.screen}
	r := msg.Envelope.Request
	if r.CommandID == "tree.filter" {
		var in struct {
			Query *string `json:"query"`
		}
		if err := decodeShellInput(r.Input, &in); err != nil {
			return m.failShellControl(msg, control.Invalid, err.Error())
		}
		if in.Query == nil {
			return m.failShellControl(msg, control.Invalid, "query required")
		}
		c.filter, c.query = true, *in.Query
	} else {
		var in struct {
			Paths []string `json:"paths"`
		}
		if err := decodeShellInput(r.Input, &in); err != nil {
			return m.failShellControl(msg, control.Invalid, err.Error())
		}
		if len(in.Paths) == 0 || len(in.Paths) > control.MaxPageLimit {
			return m.failShellControl(msg, control.Invalid, "1 to 128 paths required")
		}
		traversal, err := newTreeRevealTraversal(c.model, c.screen, in.Paths)
		if err != nil {
			return m.failShellControl(msg, control.Invalid, err.Error())
		}
		c.treeRevealTraversal = traversal
	}
	if m.control.pending >= 16 {
		return m.failShellControl(msg, control.Unavailable, "shell operation capacity exceeded")
	}
	m.cancelTreeReveal()
	state := asyncIOStateFor(m)
	state.mu.Lock()
	state.treeControlSequence++
	c.sequence = state.treeControlSequence
	state.mu.Unlock()
	if !m.Tree.Visible || m.compactShell() && !m.sidebarHostVisible() {
		return m.failShellControl(msg, control.Unavailable, "show tree before revealing or filtering")
	}
	if c.filter {
		// BeginPathSearch synchronizes the visible filter field; the existing
		// service owns cancellation, catalog generation and ranking.
		m.pauseTreePathSearch(c.screen)
		cmd := m.beginTreePathSearch(c.query)
		if cmd == nil {
			if strings.TrimSpace(c.query) != "" {
				return m.failShellControl(msg, control.Unavailable, "search command unavailable")
			}
			m.forceFrame()
			return m.replyShellControl(msg, control.Result{State: control.Applied})
		}
		return m.awaitTreeControl(msg, c, cmd)
	}
	m.pauseTreePathSearch(c.screen)
	c.screen.ClearPathSearch()
	return m.continueTreeReveal(msg, c)
}

func (m *App) awaitTreeControl(msg shellport.ControlRequestMsg, c treeControlCompletion, cmd tea.Cmd) tea.Cmd {
	return m.awaitShellControl(msg, cmd, func(message tea.Msg) tea.Msg { c.message = message; return c })
}

func (m *App) continueTreeReveal(msg shellport.ControlRequestMsg, c treeControlCompletion) tea.Cmd {
	if len(c.directories) != 0 {
		path := c.directories[0]
		c.directories = c.directories[1:]
		if !c.directoryValid(path, false) {
			return m.failShellControl(msg, control.Invalid, "ancestor missing or unsafe")
		}
		cmd := c.model.RequestRemoteDirectory(path)
		if cmd == nil {
			return m.failShellControl(msg, control.Unavailable, "directory owner unavailable")
		}
		return m.awaitTreeControl(msg, c, cmd)
	}
	if !c.selectPaths(false, false, true) {
		return m.failShellControl(msg, control.Invalid, "requested path missing, unsafe, or not visible")
	}
	m.configureShell()
	m.rootHost.MarkLayout()
	m.rootHost.Layout()
	m.forceFrame()
	return m.replyShellControl(msg, control.Result{State: control.Applied, ResourceIDs: c.paths})
}

func (m *App) finishTreeControl(done shellControlDoneMsg, c treeControlCompletion, valid bool) tea.Cmd {
	state := asyncIOStateFor(m)
	state.mu.Lock()
	latest := state.treeControlSequence
	state.mu.Unlock()
	if !valid || c.sequence != latest || m.Tree == nil || m.Tree.Model != c.model || m.tree.screen != c.screen {
		// A stale reveal cannot select rows, but its completed directory page
		// can still settle the current tree refresh under its own fences.
		var settled tea.Cmd
		if result, ok := c.message.(clientTreeDirectoryMsg); ok {
			settled = m.applyClientTreeDirectory(result)
		}
		return tea.Batch(settled, m.failShellControl(done.request, control.Stale, "tree owner or intent changed"))
	}
	if c.filter {
		result, ok := c.message.(treePathSearchResultMsg)
		if !ok {
			return m.failShellControl(done.request, control.OperationFailed, "unexpected search completion")
		}
		state.mu.Lock()
		current := state.treePathSearch.latest[c.screen] == result.generation && state.treePathSearch.query[c.screen] == c.query
		state.mu.Unlock()
		if !current || result.query != c.query {
			return m.failShellControl(done.request, control.Stale, "tree query changed")
		}
		if result.err != nil {
			return m.failShellControl(done.request, control.OperationFailed, result.err.Error())
		}
		settled := m.applyTreePathSearchResult(result)
		m.configureShell()
		m.rootHost.MarkLayout()
		m.rootHost.Layout()
		m.forceFrame()
		return tea.Batch(settled, m.replyShellControl(done.request, control.Result{State: control.Applied}))
	}
	result, ok := c.message.(clientTreeDirectoryMsg)
	if !ok {
		return m.failShellControl(done.request, control.OperationFailed, "unexpected directory completion")
	}
	if result.latest == nil || result.result.Generation != result.latest() {
		// A refresh of the same folder overtook this read. Read it again.
		settled := m.applyClientTreeDirectory(result)
		c.directories = append([]string{result.result.Path}, c.directories...)
		return tea.Batch(settled, m.continueTreeReveal(done.request, c))
	}
	settled := m.applyClientTreeDirectory(result)
	if result.result.Err != nil {
		return tea.Batch(settled, m.failShellControl(done.request, control.OperationFailed, result.result.Err.Error()))
	}
	return tea.Batch(settled, m.continueTreeReveal(done.request, c))
}
