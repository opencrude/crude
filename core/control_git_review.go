package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/text/unidiff"
	"crude/types/control"
	"crude/workspace/gitrepo"
	"crude/workspace/localhistory"
)

// gitDiffLimit is how much of a diff one answer carries. The agent can read
// the rest from the file.
const gitDiffLimit = 60_000

// gitFile names one changed file for the Git commands of an agent. Fingerprint
// is what the review of it returned, so an agent need not send the change back.
type gitFile struct {
	Path        string `json:"path"`
	Staged      bool   `json:"staged,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// gitReview is a change as an agent reads it.
type gitReview struct {
	Path        string `json:"path"`
	Staged      bool   `json:"staged,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Diff        string `json:"diff,omitempty"`
	Note        string `json:"note,omitempty"`
}

// reviewResponse stays in the core: only the control result shows it.
func reviewResponse(request coreprotocol.Request, c gitrepo.Comparison) coreprotocol.Response {
	return coreprotocol.Response{ID: request.ID, Value: reviewOf(c)}
}

func reviewOf(c gitrepo.Comparison) gitReview {
	out := gitReview{Path: c.Path, Staged: c.Area == gitrepo.AreaStaged, Fingerprint: c.Fingerprint}
	if c.IsGitlink() {
		out.Note = "This is a submodule: its commit changed."
		return out
	}
	before, after, _, _, err := c.TextVersions()
	if c.Binary || err != nil {
		out.Note = fmt.Sprintf("This is no text. The size was %d bytes and is %d bytes now.", c.BeforeSize, c.AfterSize)
		return out
	}
	out.Diff, _, _ = unidiff.GenerateDiff(before, after, c.Path)
	if len(out.Diff) > gitDiffLimit {
		out.Note = fmt.Sprintf("The diff has %d bytes. This is its start. Read the file for the rest.", len(out.Diff))
		out.Diff = out.Diff[:gitDiffLimit]
	}
	return out
}

// gitChangeOf finds the change of path. A file can have a staged change and
// another one on disk.
func gitChangeOf(ctx context.Context, git *gitrepo.Service, path string, staged bool) (gitrepo.Change, error) {
	snapshot, err := git.Snapshot(ctx)
	if err != nil {
		return gitrepo.Change{}, err
	}
	other := false
	for _, change := range snapshot.Changes {
		if filepath.Clean(change.AbsolutePath) != path {
			continue
		}
		switch {
		case change.Area == gitrepo.AreaConflict:
			return change, errors.New("this file has a conflict. Resolve it first")
		case staged == (change.Area == gitrepo.AreaStaged):
			return change, nil
		}
		other = true
	}
	switch {
	case other && staged:
		return gitrepo.Change{}, errors.New("this file has no staged change. Leave out staged to see the change on disk")
	case other:
		return gitrepo.Change{}, errors.New("this change is staged already. Set staged to see it")
	}
	return gitrepo.Change{}, errors.New("Git shows no change of this file. git.snapshot lists the changed files")
}

// errGitChanged refuses a change that is not the reviewed one any more.
var errGitChanged = errors.New("this file changed after your review. Review it again and use the new fingerprint")

// prepareControlGitReview runs git.review and git.stage_reviewed. Shells use the
// typed calls with the whole comparison, which they show on the screen.
func (a *actor) prepareControlGitReview(in control.Request, request coreprotocol.Request, root string) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var file gitFile
	if err := rpccall.DecodeJSON(in.Input, &file); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	path, err := controlCheckedPath(root, file.Path, true)
	if err != nil {
		return controlFailure(in, control.Denied, err.Error())
	}
	git := a.ws.Git
	if root != a.ws.RootPath {
		git = gitrepo.New(root)
	}
	stage := in.CommandID == "git.stage_reviewed"
	run := func(ctx context.Context) coreprotocol.Response {
		if actual, err := a.controlDomainRoot(ctx, in); err != nil || actual != root {
			return rpccall.Fault(request, "ownership_blocked", "execution authority changed before effect")
		}
		change, err := gitChangeOf(ctx, git, path, file.Staged)
		if err != nil {
			return rpccall.FaultOf(request, "operation_failed", err)
		}
		comparison, err := git.Compare(ctx, change)
		if err != nil {
			return rpccall.FaultOf(request, "operation_failed", err)
		}
		if !stage {
			return reviewResponse(request, comparison)
		}
		if comparison.Fingerprint != file.Fingerprint {
			return rpccall.FaultOf(request, "stale_revision", errGitChanged)
		}
		release, err := a.controlDomainClaims(ctx, in, []string{path})
		if err != nil {
			return rpccall.FaultOf(request, "ownership_blocked", err)
		}
		defer release()
		// The Git owner compares once more under its lock.
		if err := git.StageReviewed(ctx, comparison); err != nil {
			return rpccall.FaultOf(request, "operation_failed", err)
		}
		return rpccall.Respond(request, coreprotocol.GitStageReviewedResult{})
	}
	if !stage {
		return wrapControlOperation(in, run, nil)
	}
	return wrapControlOperation(in, run, func(result coreprotocol.Response) error { a.applyService(request, result); return nil })
}

// discardPreview reads what git.discard_preview shows and git.discard_reviewed
// discards.
func discardPreview(ctx context.Context, root string, store *localhistory.Store, in control.Request) (gitFile, gitrepo.DiscardPreview, error) {
	var file gitFile
	if err := rpccall.DecodeJSON(in.Input, &file); err != nil {
		return file, gitrepo.DiscardPreview{}, err
	}
	path, err := controlCheckedPath(root, file.Path, false)
	if err != nil {
		return file, gitrepo.DiscardPreview{}, err
	}
	git := gitrepo.New(root)
	change, err := gitChangeOf(ctx, git, path, false)
	if err != nil {
		return file, gitrepo.DiscardPreview{}, err
	}
	preview, err := gitrepo.PreviewDiscard(ctx, git, store, change)
	return file, preview, err
}
