package coreprotocol

import "crude/workspace/gitrepo"

// The reviewed Git actions: each one reads a preview first and then applies
// exactly what the person saw.
const (
	// GitStartBisect starts an isolated search for a regression.
	GitStartBisect = "git.start_bisect"
	// GitReadBisect resumes the registered search.
	GitReadBisect = "git.read_bisect"
	// GitMarkBisect records one verdict on the reviewed commit.
	GitMarkBisect = "git.mark_bisect"
	// GitUndoBisect removes the latest verdict.
	GitUndoBisect = "git.undo_bisect"
	// GitStopBisect retires only the reviewed checkout.
	GitStopBisect = "git.stop_bisect"
	// GitRunBisectStep runs one test in a trusted search checkout.
	GitRunBisectStep = "git.run_bisect_step"
)

// GitStartBisectRequest selects the worktree and the action.
type GitStartBisectRequest struct {
	RepositoryRoot string              `json:"repository_root,omitempty"`
	Start          gitrepo.BisectStart `json:"start"`
}

// GitStartBisectResult is the answer of GitStartBisect.
type GitStartBisectResult struct {
	State gitrepo.BisectState `json:"state"`
}

// GitReadBisectRequest selects the worktree.
type GitReadBisectRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitReadBisectResult is the answer of GitReadBisect.
type GitReadBisectResult struct {
	State gitrepo.BisectState `json:"state"`
}

// GitMarkBisectRequest selects the worktree and the action.
type GitMarkBisectRequest struct {
	RepositoryRoot string             `json:"repository_root,omitempty"`
	Token          string             `json:"token"`
	Mark           gitrepo.BisectMark `json:"mark"`
}

// GitMarkBisectResult is the answer of GitMarkBisect.
type GitMarkBisectResult struct {
	State gitrepo.BisectState `json:"state"`
}

// GitUndoBisectRequest selects the worktree and the action.
type GitUndoBisectRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Token          string `json:"token"`
}

// GitUndoBisectResult is the answer of GitUndoBisect.
type GitUndoBisectResult struct {
	State gitrepo.BisectState `json:"state"`
}

// GitStopBisectRequest selects the worktree and the action.
type GitStopBisectRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Token          string `json:"token"`
	Force          bool   `json:"force"`
}

// GitRunBisectStepRequest selects the worktree and the action.
type GitRunBisectStepRequest struct {
	RepositoryRoot string   `json:"repository_root,omitempty"`
	Token          string   `json:"token"`
	Args           []string `json:"args"`
}

// GitRunBisectStepResult is the answer of GitRunBisectStep.
type GitRunBisectStepResult struct {
	Step gitrepo.BisectStep `json:"step"`
}
