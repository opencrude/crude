# Git parity with OpenIDEA

> Status: IN PROGRESS. Repository navigation and the parent status timeout
> are addressed. The matrix lists the remaining OpenIDEA workflow gaps.

## Why

Users who come from JetBrains IDEs use [OpenIDEA](https://github.com/l0ng-ai/openidea)
every day. They must be able to do their Git work in Crude. The reference is
OpenIDEA's [version control guide](https://github.com/l0ng-ai/openidea/blob/main/docs/en/guide/vcs.mdx)
(Apache-2.0). Use it for behavior and edge cases only: Crude keeps its own
look, its shared controls and its Git owners in `workspace/`. Do not copy code.

## How to work on this plan

- Work on the current checkpoint. Each row is done only when the whole user
  journey works in the Git panel or the review, with keyboard and mouse,
  within terminal bounds, and has a behavioral test.
- Crude runs the `git` executable for repository mutations, as OpenIDEA does, so
  hooks, credentials, signing and the user's Git config behave as on the
  command line.
- Measure with the 2000-repository fixtures before and after any change
  that reads more than one repository.
- Update the matrix and the reference documents in the same change.

## Decisions

| Date | Decision | From |
|---|---|---|
| 2026-12-02 | OpenIDEA's Git guide is the acceptance reference for Git features. | User |
| 2026-12-02 | Repositories is a separate Git tab: one full-width row per repository (name, branch, location), a filter and **Open path…**. No permanent repository sidebar in the dock. | User |
| 2026-12-02 | Choosing a repository scopes only the Git panel (Changes, History, Branches, commit, fetch, pull, push). Files, terminals, sessions and agents keep the workspace root. **Open as workspace** moves everything, as an explicit action. | Agent, user asked |
| 2026-12-02 | Discovery reads `.git` and `HEAD` files, follows `.gitmodules` at any depth and does not walk inside other repositories. Measured: 2001 repositories in 0.5 s (was 20 s). | Agent |
| 2026-12-12 | A workspace with several repositories opens Changes on every repository, not the Repositories tab. Stage, Unstage, Discard and Commit work in the grouped list without opening a repository first. **Current repository** stays one keystroke away. | User |
| 2026-12-30 | Changes and History are separate tabs. In Changes the files are on the left, and the commit message, Commit and the push controls are on the right. A file opens in a review tab, never as a preview in the panel. Replaces the shared tab of 2026-12-28. | User |
| 2026-12-30 | A selected commit shows its folder tree and its message in the right half of History; a file there opens the same clean diff. The commit page starts with the files: its message is closed. Each change has a check box, and its color crosses the middle of the diff. | User |
| 2026-12-30 | With a Nerd Font, check boxes and frequent commands are filled icons with tooltips, and a button that is only an icon has no brackets. Without one they are words. Replaces the text-only rule of 2026-12-02. | User |
| 2026-12-30 | The diff has few header rows, side by side by default, icons when a Nerd Font is there and a short tab title. The look stays Crude's own. | User |
| 2026-12-30 | The editor menu always has a Git group, and blame is a column. The column stays slim: a short name and an age, never a full date. | User |

## Matrix

Status: **Done** works end to end; **Partial** exists with gaps named in the
row; **Missing** is not in Crude.

### Repositories and discovery

| OpenIDEA | Crude | Status |
|---|---|---|
| Finds the project repository and nested repositories up to four levels; submodules show as nested repositories | Repositories tab; submodules at any depth; 2000 repositories measured | Done |
| Status, commit, fetch and update cover all repositories together (changes grouped by repository) | With several repositories Changes opens on all of them in collapsible groups. Checked files stage and unstage per worktree, Discard reviews in its own worktree, and one message commits every staged index after a reviewed confirmation. Fetch all and group Update, Check out and Push use the included repositories; Update defaults to fast-forward only. | Done; see sync options below |
| Branches popup: common branches across repositories, a submenu per repository, roll back the others on failure | The header offers **Common branches…**. Group checkout reviews each local tip. If a later switch fails, earlier successful switches return to their original refs only if still clean and unchanged. | Done for local branches |
| Status of a superproject with thousands of submodules | The parent lists its own file and pointer changes. Child changes appear in their own groups. The 2,000-submodule Windows fixture took 46.79–49.57 s with recursive status and 0.30–0.34 s through the parent snapshot. | Done for the tested dense layout; see Performance evidence |
| Directory mappings: exclude a detected repository | Exclude or include a worktree from Repository actions. Workspace lists, grouped changes, common branches and new batch operations use the same mapping. Open drafts and files stay intact. | Done |
| Clone (URL, directory, shallow, recursive submodules); Create Git Repository (`git init`) | Repository actions can initialize an existing folder or clone into a new folder. Clone supports full or limited history and recursive submodules; publication does not replace an existing destination. | Done |
| Fetch Full History for shallow clones | **Fetch Full History** in Repository actions; native fetch, no checkout or index change | Done |
| Update detached submodules with their parent | Review detached checkouts after a pull or from Repository actions. Branches, missing objects and edits stay put. | Implemented; detached and dense fixture tests |

### Commit

| OpenIDEA | Crude | Status |
|---|---|---|
| Changes grouped by changelist or staging state; unversioned files separately | Merge Conflicts, Staged, Changes, Untracked sections; changelists | Done |
| Select files before staging | File and tri-state section checkboxes; Select all for working/untracked files and exact Stage N / Unstage N actions | Done for the open worktree |
| Partial commit by hunk and by line | Stage hunk; stage selected lines | Done |
| Commit, Commit and Push, message history, `commit.template`, pre-filled merge message | Commit, Commit and Push and message history. Opening a blank full message editor reads `MERGE_MSG` or `commit.template`; a nonempty draft is not replaced. | Done for the full message editor |
| Amend, Author, Sign-off, Run Git hooks off | **Amend** above the message, or **Amend…** in the latest commit's row menu. **Commit with options…** sets the author, sign-off and hook choice for the reviewed index. | Done |
| Commit checks (reformat, analyze, TODO, tests) and warnings (detached HEAD, large files, CRLF, problem file names) | Optional diagnostics and tests; staged review warns about detached HEAD, large files, CRLF, Windows-incompatible names and additional TODO markers. Format selected saved files before single or grouped commits and review any new changes. No automatic fix-all step. | Partial |
| GPG and SSH signing settings | Commit options → Repository signing changes the repository defaults for commits, tags, format and key. Each setting can inherit again. A reviewed commit can override the default. | Implemented; configuration preimage tests |
| Rollback, Add to VCS, Add to .gitignore | Discard with Local History; Stage; **Add to .gitignore…** previews a literal rule for the selected untracked file and refuses to overwrite a changed ignore file. | Done for individual files |
| Gutter markers with rollback of changed lines | Gutter markers; the change window of the editor rolls back one change; blame in the header and as a column | Done |

### Branches, sync and merge

| OpenIDEA | Crude | Status |
|---|---|---|
| Branches popup: recent, local, remote, tags; New Branch; Checkout Tag or Revision | Recent, local and remote branches, favorites, Manage tags, **Check out revision…** and historical branch creation. Detached checkout shows the exact commit before switching. | Done |
| Smart Checkout (stash, check out, unstash) when local changes block | Smart Checkout saves reviewed local edits in a named stash and restores the index and working edits after the switch. Conflicts retain the backup. | Done for local branches; remote tracking still uses ordinary checkout |
| Compare with branch (log both ways, file diff) | Search the changed files or open either side's unique commits. File comparisons read only the reviewed pair of commit objects, including across renames. Refresh cannot substitute a moved ref or a local edit. | Done |
| Rename, delete with Restore, push a branch, track | Manage branches; a deleted branch can be restored from the branch menu and Manage branches | Done |
| Incoming and outgoing commits; background fetch | Header counts open the fetched ranges in History. Background fetch walks distinct upstreams of attached worktrees in bounded pages. | Implemented; linked worktree and credential pause tests |
| Update Project (merge or rebase, stash and restore) | Group Update defaults to clean fast-forwards. **Update method…** also offers merge, rebase and native autostash of tracked edits. Conflicts stop the group and remain available in the resolver. | Done for selected branches; detached submodules are separate |
| Pull and Merge options (`--rebase`, `--ff-only`, `--no-ff`, `--squash`, `--no-commit`) | Selected Pull and Merge offer fast-forward only, a merge commit, squash into the index or stop before committing. Pull also offers rebase. | Implemented; native outcome tests in `TestGitMergeAndPullOptionsHonorReviewedCommitMode` |
| Push: outgoing commits, target branch, force with lease, protected branches, push tags | Review a branch push or an individual tag push. A same-name topic branch can use an explicit remote-object lease after typed confirmation; group Push never forces. The default branch, main/master/trunk and `crude.protectedBranch` patterns are protected. | Branch and individual tag flows implemented |
| Conflicts dialog and three-way merge editor | Resolve opens a synchronized Current / Result / Incoming preview on wide screens for operation and working-tree conflicts, including a conflicted stash apply. Choose current, incoming or both on the conflict row. **Files** switches files in a narrow window. Decisions stay only for the same file version. **Suggest choices…** asks Errand only after confirmation and preserves manual decisions. **Resolve simple conflicts…** writes the conflicts in which both edits can stay, after a review. | Partial: free-form editing still opens the editor, not the middle pane. |
| Rebase dialog (`--onto`, `--rebase-merges`), interactive rebase | Review a linear plan from History. Keep, reorder, drop, fix up or squash commits. Rebase from a branch, or move only the commits after a selected commit onto another branch. Optionally keep merges. | Implemented; connected rebase and native merge tests |

### History

| OpenIDEA | Crude | Status |
|---|---|---|
| Log with graph, filters (text, branch, user, date, path), go to hash | History has its own tab. A selected commit shows its files and message beside the log, and opens in a main review tab. It draws colored parent lanes in text or Kitty/Sixel, with local, incoming and shared commits relative to the fetched upstream. Both tips are pinned per walk. Fuzzy search includes commit hashes. The Filters dialog combines filters, and browsing to the end continues the same query. Pull shows the commits and files of one pull, or of fetched work. | Implemented; painted merge, paging and filter tests |
| Commit actions: cherry-pick, revert, reset (soft, mixed, hard, keep), new branch or tag here, undo commit, patch, compare versions | Cherry-pick, revert, reset (soft, mixed, hard, keep), save or copy as patch, push up to here, amend, interactive rebase, branch or tag here, checkout and **Undo last commit**. **Compare with revision…** compares the selected commit with a branch, tag or commit without switching. Undo keeps the index and working bytes, creates a recovery branch, and refuses commits present on a fetched remote branch. | Done |
| Rewrite: edit message, fixup, squash, drop, extract or drop selected changes | Edit the message, fix up, squash, reorder or drop. On linear history, take files, folders or a single change into another commit, stage them or remove them. A recovery branch retains the old tip. | Implemented; connected extraction tests |
| File history, history for selection, annotate options, show repository at revision | Editor Git menu: file history, selection history, blame options, revision and branch comparisons. History → All files reads the project at a commit one folder at a time. | Implemented; connected project browser and blame tests |

### Stash, shelf, patches, tags and worktrees

| OpenIDEA | Crude | Status |
|---|---|---|
| Stash with message, keep index, untracked; unstash as branch; stash selected files | Manage stashes supports each choice. Selected-file stash refuses unselected staged content that native Git would also save. Restore on new branch starts at the stash's original base and keeps the backup. | Done for supported file selections |
| Shelf: shelve, unshelve with three-way merge, silent shelve | Shelves with Local History | Partial |
| Create Patch, Apply Patch, Apply from Clipboard | Export staged or working changes, or copy and save the checked files as one patch. Apply a patch from a file or the clipboard after checking the affected files. Local History keeps their original bytes; the index stays unchanged. | Done for edits to existing regular files |
| Tags: annotated, push to remote, delete on remote, restore | Review a push, list remote tags, delete with an exact object check and restore local or server tags from this window. | Implemented; native recovery tests |
| Worktrees: create, open, lock, move, remove, prune, `.worktreeinclude` | List, create, move, lock, unlock, remove and prune. Review ignored files selected by `.worktreeinclude` and an optional setup command before creating a worktree. | Done |

## Explanations

**Explain commit…** uses the commit under the pointer. Select a pull in
History, then use **Pull → Explain this pull…** for the selected range.
The confirmation names what Errand will receive. Its response is read-only.

## Recovery beyond the matrix

**What Git did** uses the local checkout and branch logs. It offers a review,
a recovery branch, undo and redo for recorded moves. It does not roll back a
server, expired objects or arbitrary commands that did not move a ref. Lost
commits can be saved on a new branch. A deeper object scan is explicit.

**Find the first broken commit** searches in a separate locked checkout. Mark a working version in History and use a later failing commit. Review each verdict manually or approve a program for one or more tests. Resume from Repository actions. Git owns the progress and skip evidence.

## Performance evidence

On Windows amd64, Intel i7-9850H, Git 2.51.2.vfs.0.1, the three matched
2,000-submodule reads were 46.79, 48.04 and 49.57 s with the former
recursive status. `--ignore-submodules=dirty` on its own still took
4.76–5.67 s. Trace2 attributed about 4.65 s to the serial index refresh.
The parent snapshot, including branch information and recent history, took
0.30–0.34 s in the same fixture (about 150× faster by median). These are
repository-read times, not native frame or cold all-worktree sweep times.
The checked-in fixture also reproduced the gain while other validation ran:
58.57–79.60 s for recursive Git status versus 0.303–0.313 s for the snapshot.
A later run, after opening the live index with delete sharing on Windows,
measured 0.67 s for the first read and 0.33–0.34 s for the next two.

To reproduce, use a fresh destination on the same filesystem:

```sh
python scripts/git_submodule_fixture.py "$CRUDE_TEMP_DIR/git-fixture"
CRUDE_GIT_SCALE_ROOT="$CRUDE_TEMP_DIR/git-fixture/parent" \
  go test ./workspace/gitrepo -run '^$' -bench '^BenchmarkGitSubmoduleStatus$' -benchtime=1x -count=3
```

The fixture has 2,000 initialized gitlinks, a dirty parent file and dirty
tracked and untracked child files. `TestGitDenseStatusMatchesNativeWithoutWritingLiveIndex`
compares the accelerated read with native Git and checks the live index bytes.
`TestGitStatusSeparatesSubmoduleFilesFromParentPointers` checks reviewed pointer
staging, stale review refusal, and the independent child file list.

## Current checkpoint

1. **Done.** Repositories tab, discovery cost, a folder of repositories
   starts on every repository's Changes, the active file's or the only
   repository opens by itself, status row and header name the open
   repository, one row style and one column grid for every Git list.
2. **Done.** Parent status, grouped Changes and reviewed staged commits in
   selected worktrees. `TestConnectedGitAllChangesRoutesExactWorktree` checks
   grouping, metadata refresh and exact worktree selection.
   `TestConnectedGitAllChangesStageDiscardAndCommitAcrossRepositories` checks
   staging two worktrees in one step, a reviewed Discard and one message that
   commits both, without opening either repository.
   `TestGitGroupCommitChecksEveryStagedPreimageAndPreservesUnselectedWork`
   checks that replacing staged bytes at the same path blocks every commit
   before a mutation. A fresh review commits only the chosen worktrees.
3. **Local branches verified.** `TestGitGroupCheckoutRestoresEarlierBranchOnFailure` and `TestGitGroupSmartCheckoutPreservesIndexAndLocalEdits` cover rollback, stale preimages and staged versus unstaged content.
4. **Clone and Init verified** from the Repository actions menu. `TestGitRepositorySetupFromEmptyWorkspace` checks that the new repository opens and existing files survive.
5. Commit options and staged warnings implemented. Blank message editors read the Git template. Repository signing settings apply to subsequent commits and tags. Automatic checks still need work.
6. History supports a two-tip tracking graph, incoming/outgoing ranges, pinned file comparisons, ref creation, detached checkout, a recoverable undo and linear fixup/squash. The project browser opens files without checking out the commit.
7. Daily task switching and team recovery include selected-file stashes, restore on a new branch, autostash updates and push with lease. `TestGitReplacingARemoteBranchAsksTwice` checks that the remote ref changes only after the second question, which names the commits that it removes.
8. Repository actions check pasted patches without creating an intermediate file. File and clipboard patches use the same keyboard confirmation and safety snapshot.
9. Selected and grouped commits can format saved files in a single transaction.
   Review edits before staging. Worktree setup is optional and bound to the reviewed command.
   Compare the conflict workflow with [Rider](https://www.jetbrains.com/help/rider/Resolve_conflicts.html):
   keep result navigation synchronized and check the narrow combined layout.

The matrix is not a full-parity declaration. Close the remaining settings,
repository setup, branch/sync, history and stash/shelf/worktree rows before
closing this plan. Keep read coverage and successful mutations separate.
