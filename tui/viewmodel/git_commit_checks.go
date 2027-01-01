package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"crude/workspace/gitrepo"

	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"
	"github.com/mattn/go-shellwords"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
)

func (m *App) gitCommitChecksMenuItems(target gitRefTarget) []ui.ContextMenuItem {
	return []ui.ContextMenuItem{
		{Label: "Review diagnostics before commit…", Action: func() { m.openGitCommitDiagnostics(target) }},
		{Label: "Run tests before commit…", Action: func() { m.promptGitCommitTest(target) }},
		{Label: "Format files to commit", Action: func() {
			m.runDetachedAsyncCmd(m.formatGitFiles(target, gitpanel.CommitRequest{Paths: m.git.panel.CommitPaths()}, nil))
		}},
		{Label: "Repository signing…", Action: func() { m.runDetachedAsyncCmd(m.readGitSigning(target)) }},
	}
}

func (m *App) openGitCommitDiagnostics(target gitRefTarget) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	paths := m.git.panel.CommitPaths()
	if len(paths) == 0 {
		m.gitRefused("Could not commit", errors.New("there are no changes to commit"))
		return
	}
	items := []ui.ContextMenuItem{
		{Label: gitRefStashSubject(target.root), Disabled: true},
		{Label: "Files to commit · editor and working tree results", Detail: "These results do not check staged content.", Disabled: true},
	}
	for _, rel := range paths {
		path := filepath.Join(target.root, filepath.FromSlash(rel))
		// Use the same retained diagnostic batches as Problems. The editor
		// supplies exact-source matching when it has a canonical document.
		facts := m.lsp.facts[path]
		detail := gitCommitDiagnosticDetail(path, facts, m.canNavigateDiagnostic(path, facts))
		items = append(items, ui.ContextMenuItem{Label: gitRefStashSubject(rel), FilePath: path, Detail: detail, Disabled: true})
	}
	m.openGitMenu("Diagnostics before commit", items)
}

func gitCommitDiagnosticDetail(path string, facts insight.Diagnostics, matches bool) string {
	// Only a counted result for the current text of this file may say that it
	// has no errors. Old, unverified or setup results are not that evidence.
	if !matches || facts.ID == "" || facts.State != insight.Current || facts.Freshness != insight.FreshCurrent ||
		!facts.Counted() || facts.Boundary.Source.Path != path || !facts.HasExactSource() && !facts.FromProjectCheck() {
		return "No current result"
	}
	counts := countedDiagnostics(facts)
	switch {
	case counts.Errors != 0:
		return gitCountNoun(counts.Errors, "reported error")
	case counts.Warnings != 0:
		return gitCountNoun(counts.Warnings, "reported warning")
	default:
		return "No errors or warnings reported"
	}
}

type gitCommitTestRun struct {
	target    gitRefTarget
	id        string
	settled   bool
	earlyExit map[string]struct{}
}

type gitCommitTestCreatedMsg struct {
	terminalCreatedMsg
	run *gitCommitTestRun
}

func gitCommitTestArgs(input string) ([]string, error) {
	if strings.ContainsAny(input, "\x00\r\n") {
		return nil, errors.New("enter one program and its arguments on one line")
	}
	// Do not inherit parser globals. Input is argv only, never shell text.
	parser := shellwords.Parser{}
	args, err := parser.Parse(input)
	if err != nil || parser.Position >= 0 || len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return nil, errors.New("enter one program and its arguments. Shell operators are not supported")
	}
	return args, nil
}

func (m *App) promptGitCommitTest(target gitRefTarget) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	if run := m.git.testRun; run != nil {
		if run.id == "" {
			m.gitRefused("Could not run the test", errors.New("a test terminal is starting"))
			return
		}
		if _, present := m.terminalInfo(run.id); present {
			m.gitRefused("Could not run the test", errors.New("Close the previous test terminal before running another test"))
			m.focusTerminal(run.id)
			return
		}
	}
	m.openActionPrompt(ui.TextPromptGeneric, "Run", "Run tests in "+gitRefStashSubject(filepath.Base(target.root)),
		"Enter the test program and arguments. Press Enter to run.", "", func(input string) error {
			if !m.gitRefTargetCurrent(target) {
				return errors.New("the repository changed. Open the check again")
			}
			args, err := gitCommitTestArgs(input)
			if err != nil {
				return err
			}
			m.runDetachedAsyncCmd(m.startGitCommitTest(target, args))
			return nil
		})
}

func (m *App) startGitCommitTest(target gitRefTarget, args []string) tea.Cmd {
	service := m.terminalService()
	if service == nil {
		m.gitRefused("Could not run the test", errors.New("Terminals are unavailable. No tests ran"))
		return nil
	}
	run := &gitCommitTestRun{target: target, earlyExit: make(map[string]struct{})}
	m.git.testRun = run
	controller := m.terminals.controller()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		msg := gitCommitTestCreatedMsg{run: run, service: service, generation: target.owner}
		if msg.err = validateGitCommitTestRoot(ctx, target); msg.err != nil {
			return msg
		}
		if msg.err = ctx.Err(); msg.err != nil {
			return msg
		}
		msg.info, msg.err = service.Create(terminalruntime.CreateOptions{
			CWD: target.root, Title: "Tests: " + gitRefStashSubject(filepath.Base(target.root)), Command: args[0], Args: args[1:],
			Cols: defaultTermCols, Rows: defaultTermRows,
		})
		if barrier, ok := service.(shellport.TerminalInventoryBarrier); msg.err == nil && ok {
			msg.err = barrier.AwaitInventory(ctx)
		}
		if msg.err == nil {
			// Acquire can lose to a fast exit. A dead terminal needs no input
			// lease; Update checks its applied inventory and opens the output.
			msg.lease, _ = service.Acquire(msg.info.ID, controller)
		}
		if ctx.Err() != nil && msg.info.ID != "" {
			service.Close(msg.info.ID)
			msg.info.ID = ""
		}
		return msg
	})
}

func validateGitCommitTestRoot(ctx context.Context, target gitRefTarget) error {
	ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
	defer cancel()
	service, err := target.port.ResolveGitRepository(target.root)
	if err != nil {
		return err
	}
	if service == nil {
		return gitrepo.ErrReviewStale
	}
	snapshot, err := service.Snapshot(ctx)
	if err != nil {
		return err
	}
	if snapshot.RepositoryRoot != target.root {
		return errors.New("the worktree changed. Select the repository again")
	}
	return ctx.Err()
}

func (m *App) applyGitCommitTestCreated(msg gitCommitTestCreatedMsg) tea.Cmd {
	if msg.run != m.git.testRun || msg.generation != m.workspaces.switchGen.Load() {
		return closeUnappliedGitTest(msg.terminalCreatedMsg)
	}
	run := msg.run
	run.id = msg.info.ID
	for id := range run.earlyExit {
		if id != run.id {
			m.closeTerminal(id)
		}
	}
	run.earlyExit = nil
	if msg.err != nil || !m.gitRefTargetCurrent(run.target) {
		m.git.testRun = nil
		if msg.err != nil {
			m.reportTerminalIOError("create", "", msg.err)
		}
		return closeUnappliedGitTest(msg.terminalCreatedMsg)
	}
	info, present := m.terminalInfo(run.id)
	if !present {
		m.git.testRun = nil
		m.gitRefused("Could not run the test", errors.New("the test terminal closed. No result is available"))
		return nil
	}
	if !info.Alive || msg.lease.Generation == 0 {
		// A fast command may already be finished. Mount with no input lease
		// and leave the finished output available in the normal terminal UI.
		m.ensureTermScreen(info.ID, info.DisplayName()).SetExited(!info.Alive)
		if m.ws.LoadAppSettings().Terminal.Placement == setting.TerminalPlacementFloating {
			m.floatTerminalInfo(info)
		} else {
			m.dockTerminalInfo(info)
		}
		if !info.Alive {
			m.handleGitCommitTestExit(info.ID)
		}
		return m.terminalRefresh(info.ID)
	}
	return m.applyTerminalCreated(msg.terminalCreatedMsg)
}

func closeUnappliedGitTest(msg terminalCreatedMsg) tea.Cmd {
	if msg.info.ID == "" {
		return nil
	}
	return func() tea.Msg {
		msg.service.Close(msg.info.ID)
		return nil
	}
}

func (m *App) handleGitCommitTestExit(id string) bool {
	run := m.git.testRun
	if run == nil {
		return false
	}
	if run.id == "" {
		// Core inventory can publish a fast exit before Create returns. Defer
		// an unmounted candidate in this checkout until Create supplies its ID.
		info, present := m.terminalInfo(id)
		if !present || info.Alive || info.CWD != run.target.root || m.terminals.screens[id] != nil {
			return false
		}
		run.earlyExit[id] = struct{}{}
		return true
	}
	if run.id != id {
		return false
	}
	info, present := m.terminalInfo(id)
	if !present {
		m.git.testRun = nil
		return false
	}
	if info.Alive || run.settled {
		return true
	}
	run.settled = true
	if screen := m.terminals.screens[id]; screen != nil {
		screen.SetExited(true)
		screen.SetControlled(false)
	}
	delete(m.terminals.leases, id)
	if m.Feedback != nil && m.gitRefTargetCurrent(run.target) {
		if info.ExitCode == 0 && info.ExitErr == "" {
			m.Feedback.NotifyInfo("The test command finished with exit code 0.")
		} else {
			m.Feedback.NotifyError(fmt.Sprintf("The test command failed (exit code %d). See its terminal output.", info.ExitCode))
		}
	}
	return true
}
