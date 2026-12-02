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
| 2026-12-02 | Repositories is the fourth Git tab: one full-width row per repository (name, branch, location), a filter and **Open path…**. No permanent sidebar in the dock: it took the width of the diff preview. Controls are text, never icon-only. | User |
| 2026-12-02 | Choosing a repository scopes only the Git panel (Changes, History, Branches, commit, fetch, pull, push). Files, terminals, sessions and agents keep the workspace root. **Open as workspace** moves everything, as an explicit action. | Agent, user asked |
| 2026-12-02 | Discovery reads `.git` and `HEAD` files, follows `.gitmodules` at any depth and does not walk inside other repositories. Measured: 2001 repositories in 0.5 s (was 20 s). | Agent |

## Matrix

Status: **Done** works end to end; **Partial** exists with gaps named in the
row; **Missing** is not in Crude.

### Repositories and discovery

| OpenIDEA | Crude | Status |
|---|---|---|
| Finds the project repository and nested repositories up to four levels; submodules show as nested repositories | Repositories tab; submodules at any depth; 2000 repositories measured | Done |
| Status, commit, fetch and update cover all repositories together (changes grouped by repository) | Changes has an **All repositories** scope with worktree groups. Fetch all and group Commit, Update, Check out and Push are available. Group Commit reviews the staged paths and index for each selected worktree. Update is fast-forward only (options tracked below). | Done for staged group commits; changelist and sync gaps below |
| Branches popup: common branches across repositories, a submenu per repository, roll back the others on failure | Group checkout can select a branch shared by the chosen worktrees or pick branches separately; reviews each target. No rollback or common-branch list in the header popup. | Partial: checkpoint 3 |
| Status of a superproject with thousands of submodules | The parent lists its own file and pointer changes. Child changes appear in their own groups. The 2,000-submodule Windows fixture took 46.79–49.57 s with recursive status and 0.30–0.34 s through the parent snapshot. | Done for the tested dense layout; see Performance evidence |
| Directory mappings: exclude a detected repository | — | Missing |
| Clone (URL, directory, shallow, recursive submodules); Create Git Repository (`git init`) | — | Missing: checkpoint 4 |
| Fetch Full History for shallow clones | **Fetch Full History** in Repository actions; native fetch, no checkout or index change | Done |
| Update detached submodules with their parent | — | Missing |

### Commit

| OpenIDEA | Crude | Status |
|---|---|---|
| Changes grouped by changelist or staging state; unversioned files separately | Merge Conflicts, Staged, Changes, Untracked sections; changelists | Done |
| Partial commit by hunk and by line | Stage hunk; stage selected lines | Done |
| Commit, Commit and Push, message history, `commit.template`, pre-filled merge message | Commit; Commit and Push and message history in Repository actions | Partial: no `commit.template` |
| Amend, Author, Sign-off, Run Git hooks off | Amend in Commit actions; others not in the commit UI | Partial: checkpoint 5 |
| Commit checks (reformat, analyze, TODO, tests) and warnings (detached HEAD, large files, CRLF, problem file names) | Optional diagnostics and test command before commit | Partial: checkpoint 5 |
| GPG and SSH signing settings | — | Missing |
| Rollback, Add to VCS, Add to .gitignore | Discard with Local History; Stage | Partial: no Add to .gitignore |
| Gutter markers with rollback of changed lines | Gutter markers; blame in the header | Partial: no per-range rollback popup |

### Branches, sync and merge

| OpenIDEA | Crude | Status |
|---|---|---|
| Branches popup: recent, local, remote, tags; New Branch; Checkout Tag or Revision | Branches tab and Manage branches; favorites | Partial: no recent group, no tag checkout |
| Smart Checkout (stash, check out, unstash) when local changes block | — | Missing: checkpoint 3 |
| Compare with branch (log both ways, file diff) | Branch comparison shows ahead/behind and changed paths | Partial: no two logs or per-file diff action |
| Rename, delete with Restore, push a branch, track | Manage branches | Partial: no Restore after delete |
| Incoming and outgoing commits; background fetch | Ahead/behind counts and background fetch of the workspace branch’s upstream; push review lists outgoing commits | Partial: no separate incoming/outgoing reader for each worktree |
| Update Project (merge or rebase, stash and restore) | Pull; group Update fast-forwards clean branches | Partial |
| Pull and Merge options (`--rebase`, `--ff-only`, `--no-ff`, `--squash`, `--no-commit`) | Pull; merge into current | Partial: options missing |
| Push: outgoing commits, target branch, force with lease, protected branches, push tags | Push review with destination | Partial: no force with lease, no tags |
| Conflicts dialog and three-way merge editor | Merge resolver: ours, theirs, both per conflict | Partial: no Resolve Simple Conflicts |
| Rebase dialog (`--onto`, `--rebase-merges`), interactive rebase | Linear interactive rebase in Commit actions | Partial |

### History

| OpenIDEA | Crude | Status |
|---|---|---|
| Log with graph, filters (text, branch, user, date, path), go to hash | History tab with filters | Partial: no graph |
| Commit actions: cherry-pick, revert, reset (soft, mixed, hard, keep), new branch or tag here, undo commit, patch, compare versions | Cherry-pick, revert, amend, interactive rebase | Partial: checkpoint 6 |
| Rewrite: edit message, fixup, squash, drop, extract or drop selected changes | Reorder and drop in linear rebase | Partial |
| File history, history for selection, annotate options, show repository at revision | Line history; blame | Partial |

### Stash, shelf, patches, tags and worktrees

| OpenIDEA | Crude | Status |
|---|---|---|
| Stash with message, keep index, untracked; unstash as branch; stash selected files | Manage stashes | Partial |
| Shelf: shelve, unshelve with three-way merge, silent shelve | Shelves with Local History | Partial |
| Create Patch, Apply Patch, Apply from Clipboard | Patches in Repository actions | Partial |
| Tags: annotated, push to remote, delete on remote, restore | Manage local tags and review a push of an exact tag object to a selected remote | Partial: no remote delete or restore |
| Worktrees: create, open, lock, move, remove, prune, `.worktreeinclude` | List, create, move, lock, unlock, remove, prune | Partial: no `.worktreeinclude` or setup script |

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
  go test ./workspace -run '^$' -bench '^BenchmarkGitSubmoduleStatus$' -benchtime=1x -count=3
```

The fixture has 2,000 initialized gitlinks, a dirty parent file and dirty
tracked and untracked child files. `TestGitDenseStatusMatchesNativeWithoutWritingLiveIndex`
compares the accelerated read with native Git and checks the live index bytes.
`TestGitStatusSeparatesSubmoduleFilesFromParentPointers` checks reviewed pointer
staging, stale review refusal, and the independent child file list.

## Current checkpoint

1. **Done.** Repositories tab, discovery cost, folder-of-repositories start
   on Repositories, the active file's or the only repository opens by
   itself, status row and header name the open repository, one row style
   and one column grid for every Git list.
2. **Done.** Parent status, grouped Changes and reviewed staged commits in
   selected worktrees. `TestConnectedGitAllChangesRoutesExactWorktree` checks
   grouping, metadata refresh and exact worktree selection.
   `TestGitGroupCommitChecksEveryStagedPreimageAndPreservesUnselectedWork`
   checks that replacing staged bytes at the same path blocks every commit
   before a mutation. A fresh review commits only the chosen worktrees.
3. Branch operations across repositories with Smart Checkout and rollback.
4. Clone and Create Git Repository.
5. Commit options and pre-commit warnings.
6. History graph and the remaining commit actions.

The matrix is not a full-parity declaration. Close the remaining settings,
repository setup, branch/sync, history and stash/shelf/worktree rows before
closing this plan. Keep read coverage and successful mutations separate.
