# Git parity with OpenIDEA

> Status: IN PROGRESS. Checkpoint 1 (repository navigation that scales to
> thousands of repositories) is done. Checkpoint 2 is next.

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
- Crude runs the `git` executable for every change, as OpenIDEA does, so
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
| Status, commit, fetch and update cover all repositories together (changes grouped by repository) | One repository at a time; group Update, Check out and Push across selected repositories | Partial: checkpoint 2 |
| Branches popup: common branches across repositories, a submenu per repository, roll back the others on failure | Group checkout with a review; no common-branch popup or rollback | Partial: checkpoint 3 |
| Status of a superproject with thousands of submodules | One `git status` that checks every submodule: 47 s for 2000 on Windows, over the 30 s limit; 5 s with `--ignore-submodules=dirty`. Opening a submodule takes 0.06 s | Partial: checkpoint 2 reads submodule changes per repository instead |
| Directory mappings: exclude a detected repository | — | Missing |
| Clone (URL, directory, shallow, recursive submodules); Create Git Repository (`git init`) | — | Missing: checkpoint 4 |
| Fetch Full History for shallow clones | — | Missing |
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
| Compare with branch (log both ways, file diff) | — | Missing |
| Rename, delete with Restore, push a branch, track | Manage branches | Partial: no Restore after delete |
| Incoming and outgoing commits; background fetch | Ahead/behind counts on the status row | Partial: no commit list, no background fetch |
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
| Tags: annotated, push to remote, delete on remote, restore | Manage local tags | Partial: no remote push or delete |
| Worktrees: create, open, lock, move, remove, prune, `.worktreeinclude` | List, create, move, lock, unlock, remove, prune | Partial: no `.worktreeinclude` or setup script |

## Current checkpoint

1. **Done.** Repositories tab, discovery cost, folder-of-repositories start
   on Repositories, the active file's or the only repository opens by
   itself, status row and header name the open repository, one row style
   and one column grid for every Git list.
2. **Next: one Changes view across repositories.** Add an **All
   repositories** scope that groups changes by repository, as OpenIDEA's
   Commit window does. Read status only for repositories whose files changed
   (watcher events map to the owning repository), with bounded concurrency,
   so thousands of repositories stay responsive. Commit, Stage and Discard
   keep their exact per-repository preimage checks.
3. Branch operations across repositories with Smart Checkout and rollback.
4. Clone and Create Git Repository.
5. Commit options and pre-commit warnings.
6. History graph and the remaining commit actions.
