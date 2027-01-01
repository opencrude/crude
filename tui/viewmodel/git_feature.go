package viewmodel

import (
	"context"
	"sync/atomic"
	"time"

	"crude/core/shellport"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/window"
	"crude/workspace/gitrepo"
)

// gitFeature is the shell's Git feature state: the panel, open reviews, repository
// selection, snapshot reads and the generations that fence their results.
type gitFeature struct {
	help                 *gitHelpJob
	recovery             *gitRecoveryList
	discardPending       *gitrepo.Change
	discardPreview       *gitrepo.DiscardPreview
	discardSequence      uint64
	panel                *gitpanel.Panel
	reviews              map[window.TabID]*gitReviewView
	presentation         gitdiff.Presentation // the last choice, for the next review
	changesOnly          bool                 // the same for a lone file without its unchanged lines
	explorerReviewGen    uint64
	explorerReviewCancel context.CancelFunc
	// changes prepares the Changes comparisons in view first
	// (git_changes_loader.go); syntaxBusy owns the one lexing job.
	changes                gitChangesLoader
	syntaxBusy             bool
	evidenceCancel         map[window.TabID]context.CancelFunc
	evidenceSequence       uint64
	commitWriteSequence    uint64
	commitActionPreviewSeq uint64
	commitWriteCancel      context.CancelFunc
	refreshGen             atomic.Uint64
	repository             string
	repositoryService      shellport.GitService
	repositoryGen          uint64
	repositoryCatalog      gitRepositoryCatalog
	log                    gitLogState
	details                gitCommitDetailsState
	branchFacts            gitBranchFactsState
	lastPull               gitLastPull
	groupGen               uint64
	rebasePlanSeq          uint64
	branchFavorites        gitBranchFavorites
	deletedTags            map[string][]gitrepo.DeletedTag
	deletedBranches        map[string][]gitrepo.BranchDeletion // by repository, the last one first
	lineHistory            gitLineHistoryState
	changelists            map[gitChangelistKey]*gitChangelistState
	testRun                *gitCommitTestRun
	// Header Git reconciliation (git_snapshot.go): watcher events arm a
	// debounced, coalesced silent snapshot read so the header identity follows
	// the repository without the user opening the Git panel.
	snapshotEventAt time.Time // most recent unreconciled watcher event
	snapshotBurstAt time.Time // start of the current unreconciled burst
	snapshotAt      time.Time // when the last snapshot read settled
	readsInFlight   int       // snapshot reads (explicit or silent) awaiting a result
	// readsBoundary is the Git generation of the last workspace boundary:
	// results at or below it belong to an abandoned project and hold no slot.
	readsBoundary uint64
	// remoteSeq identifies the running fetch, pull, push or merge;
	// remoteCancel stops it.
	remoteSeq    uint64
	remoteCancel context.CancelFunc
	merge        *gitMergeDialog
	timeout      time.Duration
}
