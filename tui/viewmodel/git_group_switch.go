package viewmodel

import (
	"context"
	"errors"

	"crude/core/shellport"
	"crude/workspace"
)

func gitGroupBranchTip(snapshot workspace.GitSnapshot, name string) string {
	for _, branch := range snapshot.Branches {
		if !branch.Remote && branch.Name == name {
			return branch.Tip
		}
	}
	return ""
}

type gitSwitchedWorktree struct {
	service shellport.GitReviewedSwitch
	plan    workspace.GitBranchSwitch
	index   int
	stash   string
}

func switchGitGroup(ctx context.Context, target gitGroupTarget, rows []gitGroupRow, outcomes []gitGroupOutcome) error {
	var completed []gitSwitchedWorktree
	failed := false
	for i, row := range rows {
		if ctx.Err() != nil {
			outcomes[i].state = "Stopped"
			failed = true
			break
		}
		if row.snapshot.Branch == row.branch && !row.snapshot.Detached {
			outcomes[i].state = "No switch needed"
			continue
		}
		service, err := target.port.ResolveGitRepository(row.root)
		switcher, ok := service.(shellport.GitReviewedSwitch)
		if err == nil && !ok {
			err = errors.New("reviewed branch switching is unavailable")
		}
		p := workspace.GitBranchSwitch{SourceID: row.snapshot.SourceID, From: row.snapshot.Branch, Head: row.snapshot.Head, To: row.branch, Tip: gitGroupBranchTip(row.snapshot, row.branch), FromDetached: row.snapshot.Detached, ChangesToken: row.switchToken}
		var stash string
		if err == nil {
			stash, err = switcher.SwitchReviewed(ctx, p)
		}
		state, err := settleGitGroupRow("Checked out "+row.branch, err)
		outcomes[i].state, outcomes[i].err = state, err
		if err != nil || state == "Stopped" {
			failed = true
			break
		}
		completed = append(completed, gitSwitchedWorktree{switcher, p, i, stash})
	}
	// Do not reapply edits until the branch switches have settled. Reverse
	// only successful switches, never an uncertain RPC. The core rechecks
	// both endpoints and refuses to overwrite changes made in the meantime.
	recovery := ctx
	if failed {
		var cancel context.CancelFunc
		recovery, cancel = context.WithTimeout(context.WithoutCancel(ctx), defaultSourceControlTimeout)
		defer cancel()
	}
	for i := len(completed) - 1; i >= 0; i-- {
		step := completed[i]
		row := &outcomes[step.index]
		plan := step.plan
		cleanup, cancel := context.WithTimeout(recovery, defaultSourceControlTimeout)
		if failed {
			plan = plan.Reverse()
			_, err := step.service.SwitchReviewed(cleanup, plan)
			row.state, row.err = settleGitGroupRow("Returned to "+plan.To, err)
			if row.err != nil || row.state == "Stopped" {
				row.state = "Could not confirm return to " + plan.To
				if step.stash != "" {
					row.state += ". Open Manage stashes for " + step.stash
				}
				cancel()
				continue
			}
		}
		if step.stash != "" {
			state, err := settleGitGroupRow(row.state, step.service.RestoreSwitchChanges(cleanup, plan, step.stash))
			row.err = err
			if err == nil && state != "Stopped" {
				row.state += ". Restored local changes. Backup stash: " + step.stash
			} else {
				row.state += ". Check the files. Manage stashes keeps " + step.stash
				if row.err == nil {
					row.err = context.Canceled
				}
			}
		}
		cancel()
	}
	return gitGroupSummaryError(outcomes, ctx.Err())
}
