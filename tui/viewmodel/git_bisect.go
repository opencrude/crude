package viewmodel

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// A search runs only in the registered linked checkout. Resume always reads
// Git's own log. No mutable search state is mirrored by the shell.
type gitSearchResult struct {
	target   gitRefTarget
	sequence uint64
	state    gitrepo.BisectState
	output   string
	stopped  bool
	err      error
}

type gitSearchOp func(context.Context, shellport.GitBisect, *gitSearchResult) error

func (m *App) runGitSearch(target gitRefTarget, label string, op gitSearchOp) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	if m.git.panel.RemoteBusy() != "" || m.git.panel.Writing() {
		m.gitRefused(label, errors.New("wait for the current Git action to finish"))
		return nil
	}
	m.git.cancelRemote()
	m.git.remoteSeq++
	m.git.panel.SetRemoteBusy(label)
	ctx, cancel := context.WithCancel(context.Background())
	m.git.remoteCancel = cancel
	result := gitSearchResult{target: target, sequence: m.git.remoteSeq}
	return m.clientIOCommand(context.Background(), func(ioCtx context.Context) tea.Msg {
		stop := context.AfterFunc(ioCtx, cancel)
		defer stop()
		defer cancel()
		refs, err := target.resolve()
		if err == nil {
			var port shellport.GitBisect
			port, err = gitPort[shellport.GitBisect](refs)
			if err == nil {
				err = op(ctx, port, &result)
			}
		}
		result.err = err
		return result
	})
}

func (m *App) applyGitSearch(msg gitSearchResult) {
	if msg.sequence != m.git.remoteSeq || msg.target.owner != m.workspaces.switchGen.Load() || m.git.panel == nil {
		return
	}
	m.git.remoteCancel = nil
	m.git.panel.SetRemoteBusy("")
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	if msg.err != nil {
		if errors.Is(msg.err, context.Canceled) {
			m.Feedback.NotifyInfo("Test stopped. Resume the search to check the current commit.")
			return
		}
		if msg.state.Token == "" {
			m.gitRefused("Could not check the commit", msg.err)
			return
		}
	}
	if msg.stopped && msg.err == nil {
		m.Feedback.NotifyInfo("Removed the test worktree.")
		return
	}
	m.showGitSearch(msg)
}

func (m *App) resumeGitSearch(target gitRefTarget) tea.Cmd {
	return m.runGitSearch(target, "Read search", func(ctx context.Context, port shellport.GitBisect, r *gitSearchResult) error {
		var err error
		r.state, err = port.ReadBisect(ctx)
		return err
	})
}

// The clicked row is the known working version. The other end is the current
// branch tip, or another full commit selected by the person.
func (m *App) startGitSearch(target gitRefTarget, good gitrepo.CommitSummary) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	if !m.ws.AnalysisSettings().Trusted() {
		m.runDetachedAsyncCmd(m.openWorkspaceTrustPrompt())
		return
	}
	snapshot := m.git.panel.Snapshot()
	model := ui.NewFormModel()
	model.AddField(ui.ReadOnlyFieldState("good", "Works", gitRefCommitDetail(good.Hash)+"  "+gitRefStashSubject(good.Subject), ""))
	model.AddField(ui.TextFieldState("bad", "Fails", snapshot.Head, ""))
	path := ui.TextFieldState("path", "File or folder", "", "")
	path.Placeholder = "All paths"
	model.AddField(path)
	m.openGitForm(gitFormSpec{title: "Find the first broken commit", submit: "Start search", model: model, run: func(form *ui.FormModel) error {
		if !m.gitRefTargetCurrent(target) {
			return gitrepo.ErrReviewStale
		}
		start := gitrepo.BisectStart{Good: []string{good.Hash}, Bad: strings.TrimSpace(form.Field("bad").Value.String())}
		if start.Bad == good.Hash || len(start.Bad) != len(good.Hash) {
			return errors.New("enter the full ID of a later commit that fails")
		}
		if name := strings.TrimSpace(form.Field("path").Value.String()); name != "" {
			start.Paths = []string{name}
		}
		m.runDetachedAsyncCmd(m.runGitSearch(target, "Start search", func(ctx context.Context, port shellport.GitBisect, r *gitSearchResult) error {
			var err error
			r.state, err = port.StartBisect(ctx, start)
			return err
		}))
		return nil
	}})
}

func (m *App) showGitSearch(msg gitSearchResult) {
	s, target := msg.state, msg.target
	if s.Problem != "" {
		msg.err = errors.New(s.Problem)
	}
	title := "Test " + gitRefCommitDetail(s.Current.Hash)
	var items []ui.ContextMenuItem
	add := func(label, detail string, action func()) {
		items = append(items, ui.ContextMenuItem{Label: label, Detail: detail, Action: action, Disabled: action == nil})
	}
	run := func(label string, op gitSearchOp) func() {
		return func() { m.runDetachedAsyncCmd(m.runGitSearch(target, label, op)) }
	}
	commit := func(c gitrepo.CommitSummary) {
		add(gitRefStashSubject(c.Subject), gitRefCommitDetail(c.Hash), func() {
			if m.gitRefTargetCurrent(target) {
				m.runDetachedAsyncCmd(m.openGitCommitReview(c))
			}
		})
	}
	switch {
	case msg.err != nil:
		title = "Check the search"
		add(gitReason(msg.err), "", nil)
	case s.FirstBad != nil:
		title = "First broken commit"
		commit(s.FirstBad.CommitSummary)
	case s.Done:
		title = "Possible causes after skipped tests"
		for _, id := range s.Candidates {
			add(gitRefCommitDetail(id), "Open commit", func() {
				if m.gitRefTargetCurrent(target) {
					m.runDetachedAsyncCmd(m.openGitCommitReview(gitrepo.CommitSummary{Hash: id, ShortHash: gitRefCommitDetail(id)}))
				}
			})
		}
	default:
		commit(s.Current.CommitSummary)
		if s.Dirty {
			add("Save or move edits in the test folder first.", "", nil)
		} else {
			mark := func(label string, mark gitrepo.BisectMark) {
				add(label, "", run(label, func(ctx context.Context, port shellport.GitBisect, r *gitSearchResult) error {
					var err error
					r.state, err = port.MarkBisect(ctx, s.Token, mark)
					return err
				}))
			}
			mark("Works", gitrepo.BisectGood)
			mark("Fails", gitrepo.BisectBad)
			mark("Skip this commit", gitrepo.BisectSkip)
			steps := ""
			if s.StepsLeft > 0 {
				steps = gitCountNoun(s.StepsLeft, "step") + " left"
			}
			add("Run a test…", steps, func() { m.promptGitSearchTest(target, s) })
		}
	}
	if msg.output != "" {
		add("Copy test output", "", func() { m.copyToClipboard(msg.output) })
	}
	if n := len(s.Marks); n > 0 {
		if !s.Marks[n-1].Initial && msg.err == nil && !s.Dirty {
			add("Undo last answer", "", run("Undo answer", func(ctx context.Context, port shellport.GitBisect, r *gitSearchResult) error {
				var err error
				r.state, err = port.UndoBisect(ctx, s.Token)
				return err
			}))
		}
		add("Test history", gitCountNoun(n, "commit"), func() {
			var rows []ui.ContextMenuItem
			for _, entry := range s.Marks {
				c := entry.Commit
				label := map[gitrepo.BisectMark]string{gitrepo.BisectGood: "Works", gitrepo.BisectBad: "Fails", gitrepo.BisectSkip: "Skipped"}[entry.Mark]
				rows = append(rows, ui.ContextMenuItem{Label: gitRefStashSubject(c.Subject), Detail: label + "  " + c.ShortHash, Action: func() {
					if m.gitRefTargetCurrent(target) {
						m.runDetachedAsyncCmd(m.openGitCommitReview(c))
					}
				}})
			}
			m.openGitMenu("Test history", rows)
		})
	}
	if s.Path != "" && !s.Missing {
		items = append(items, ui.MenuGroup("Test worktree", m.placeItems(s.Path, true)...))
	}
	add("Refresh search", "", func() { m.runDetachedAsyncCmd(m.resumeGitSearch(target)) })
	if s.Token != "" {
		add("End search…", "", func() {
			note := "Your original worktree stays as it is."
			if s.Dirty {
				note = "This permanently removes local edits in the test worktree. Copy them first."
			}
			m.askGit(gitQuestion{title: "End search", question: "Remove the test worktree?", facts: []string{ui.ShortPath(s.Path)}, note: note, danger: true, current: func() bool { return m.gitRefTargetCurrent(target) }, answers: []gitAnswer{{label: "End search", danger: true, run: func() tea.Cmd {
				return m.runGitSearch(target, "End search", func(ctx context.Context, port shellport.GitBisect, r *gitSearchResult) error {
					r.stopped = true
					return port.StopBisect(ctx, s.Token, s.Dirty)
				})
			}}}})
		})
	}
	m.openGitMenu(title, items)
}

func (m *App) promptGitSearchTest(target gitRefTarget, s gitrepo.BisectState) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	m.openActionPrompt(ui.TextPromptGeneric, "Review", "Test commits", "Command to run in the test worktree", "", func(input string) error {
		args, err := gitCommitTestArgs(input)
		if err != nil {
			return err
		}
		answer := func(all bool) func() tea.Cmd {
			return func() tea.Cmd {
				return m.runGitSearch(target, "Test commits", func(ctx context.Context, port shellport.GitBisect, r *gitSearchResult) error {
					state := s
					for {
						step, err := port.RunBisectStep(ctx, state.Token, args)
						r.state = step.State
						r.output = string(step.Output)
						if err != nil {
							return err
						}
						if !all || step.State.Done {
							return nil
						}
						if step.State.Token == state.Token || step.State.Token == "" {
							return errors.New("the test did not advance. Review the search")
						}
						state = step.State
					}
				})
			}
		}
		m.askGit(gitQuestion{title: "Test commits", question: "Run this program on the selected revisions?", facts: []string{gitRefStashSubject(input), ui.ShortPath(s.Path)}, note: "The program runs with your permissions. Exit 0 means it works. Exit 125 skips a commit. Other codes from 1 to 127 mean it fails. Each test can run for 10 minutes.", current: func() bool { return m.gitRefTargetCurrent(target) }, answers: []gitAnswer{{label: "Test this commit", run: answer(false)}, {label: "Test until found", run: answer(true)}}})
		return nil
	})
}
