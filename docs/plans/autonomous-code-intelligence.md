# Autonomous Code Intelligence

> Status: IN PROGRESS — remaining project intelligence and acceptance work.

## How to work on this plan

Read Decisions, Stage status and Current checkpoint before changing this area.
Current behavior lives in [editor](../reference/editor.md),
[catalog](../reference/code-intelligence-catalog.md),
[project context](../reference/project-context.md) and
[settings](../reference/settings.md). This plan contains only unfinished work.
Do not add implementation diaries or retain superseded instructions; Git holds
that history. Update the owning reference when a feature lands, then remove its
completed plan item.

## Decisions

- **Assembly first:** generic discovery, resolution, acquisition, evaluation and
  activation. Language/server knowledge belongs in catalog data, not Go branches.
- Reuse mature semantic engines and their project importers/indexes. Tree-sitter
  supplies syntax, not type checking or proof of complete project coverage.
- Keep one document, diagnostic, process, settings and permission owner. Editor,
  Problems, agents and controls consume the same source-qualified results.
- Let servers analyze their own projects. Crude's responsive closed-file check is
  the fallback, not a second competing project index or a server restart cycle.
- Every retained result carries one freshness (current, unverified, rechecking,
  out of date) decided by the language-server manager. Counts, issues and agents
  never treat an out-of-date result as a current problem; Refresh rechecks
  without restarting working servers. See [editor](../reference/editor.md#freshness-pacing-and-delivery).
- A lurking error must show whether or not anyone opens its file. The
  closed-file check takes changed files first, then the closed files that use
  them; a disk change is a save for servers that check on save. A result whose
  only errors are the server's catalog `setup_codes` in a file never seen clean
  or changed is **setup**, listed but not counted, and agents fix its
  configuration, not the code.
- Rank optional setup and background starts from bounded evidence about the
  attached workspace and each resolved project root. Open files and explicit
  actions keep foreground priority. Neither repository size nor a guessed
  language order grants authority or increases the process or load budget.
- Workspace Errand handles setup and investigates failures through normal tools,
  permissions and modal questions. It has no separate installer or agent sidebar.
  [Setup](code-intelligence-setup.md) owns its remaining work.
- Trust, acquisition and execution are separate decisions. No model, catalog or
  remembered approval grants authority. Keep editing usable when analysis fails.
- Imported metadata stays pinned with source/license provenance. Use mason/aqua
  acquisition data, declarative launch data and Open VSX metadata; do not execute
  editor plugins or use the Visual Studio Marketplace as an acquisition source.
- Measure useful outcomes on real projects and supported native platforms.
  Initialization, a mock or a cross-build alone does not certify semantic quality.
- Keep explanations short and actionable. Coverage and provenance remain available
  in details; incomplete analysis must not appear as a clean whole project.
- AI suggestions and Ask Crude belong to
  [their plan](ask-crude-and-errand-suggestions.md); general editing belongs to
  [editor parity](editor-parity.md) and [file workflows](editor-file-workflows.md).

## Stage status

| Area | Remaining work | Owner/reference |
|---|---|---|
| Detection and resolution | Content-based disambiguation where needed; evaluate tool/runtime compatibility instead of assuming it from discovery. | `insight/catalog/`, `workspace/langserver/assembly.go`; [catalog](../reference/code-intelligence-catalog.md) |
| Project configuration | Bind retained build artifacts to autonomous configuration selection, provider scope and invalidation. Keep inferred versus observed flags/targets distinct. | `insight/project/`; [project context](../reference/project-context.md) |
| Acquisition | Broader Errand setup acceptance; private runtime handling and store-owned package-manager methods remain separate gaps, not a blocker on the working setup screen. | [Setup](code-intelligence-setup.md) |
| Evaluation and facts | Independent per-feature/configuration fixtures; richer fact kinds and dependency-aware invalidation beyond diagnostics. | `insight/facts/`; [workflow acceptance](ide-workflow-acceptance.md) |
| Resource governance | Extend admission beyond language-server processes; validate interactive/background/bulk priority, pressure response and supported process-tree limits. Do not claim sandboxing from process groups or environment filtering. | `insight/governor/`; [LSP acceptance](lsp-acceptance.md) |
| Native syntax | More quality-gated grammars, injections and source maps, with native memory/lifetime checks. Keep lexical fallback for unsupported files. Resolve the outstanding Windows GC report with a reproducible native verdict. | [Native syntax](../reference/native-syntax.md) |
| Cross-language analysis | Provider-backed embedded-language/configuration bridges with precise source maps. Same-named strings are not symbol identity; incomplete coverage cannot authorize rename. | Existing syntax/project/LSP owners |
| Project checks and policy | Trusted check/build producers, comparable baselines, reversible severity/filter rules and explicit export. Label the command and scope actually checked. | Existing facts/settings/Local History owners |
| Product acceptance | Installed-provider workflows, native containment and position-encoding checks across clients; local/device/remote progression. | [LSP acceptance](lsp-acceptance.md), [workflow acceptance](ide-workflow-acceptance.md) |

## Current checkpoint

Let agents read the originating shell's Problems panel without opening it,
starting a language server, or changing the user's filter. Return bounded
pages of its retained rows and check status. Distinguish stale or provisional
evidence from current results, and panel visibility from workspace coverage.
Keep the existing workspace diagnostics read for agents without a shell.

Make ordinary language-tool actions accessible from the Language Tools list.
Keep per-language preferences in the current Settings draft, and keep removal
behind the exact managed-store review. Link from the list to the server limit.
Verify pointer and keyboard routes, shared-command tools, external tools and
changes of Settings scope.

Extend installed-provider acceptance to large mixed projects on the supported
native platforms. Include nested repositories, distinct build roots and an
inventory that reaches the scan limit. Compare workspace and closed-file
results without opening their files. Preserve existing foreground admission,
process and system-load budgets when measuring broader coverage.

## Native syntax coverage floor

Use the [2026 Stack Overflow Developer Survey language table](https://survey.stackoverflow.co/2026/technology/data/languages),
All Respondents, as the initial baseline. Cover at least its entries used by
20% or more of respondents, with separate grammars for HTML and CSS and Bash
as the Bash/Shell baseline:

- Linked now: JavaScript, Python, and TypeScript (including JSX and TSX).
- Still needed: SQL, HTML, CSS, Bash, Java, C#, PowerShell, C++, and C.

The floor is native syntax, not the number of entries in the language picker.
Add each grammar with pinned source and query notices, independent highlight
fixtures, editing and cancellation coverage, size and native heap measurements,
and native Windows and Linux verification. Keep lexical highlighting available
while a grammar does not meet these requirements.

## Integration and exit checks

- Project/target/toolchain/dependency identities qualify every cached answer.
  Unknown inputs mean incomplete or stale evidence, not a reusable current result.
- Share canonical document revisions and provider results. Provisional paint may
  remain responsive but cannot authorize semantic edits. Preserve Unicode/CRLF,
  unsaved buffers, peer edits, exact preimages, reviewed changes and one-step undo.
- Stage tools and replacements through existing owners. Failed checks publish no
  tool; uncertain teardown retains its reservation. Never remove unmanaged tools.
- Preserve launch environment requirements without treating filtering as a sandbox.
  Native components require pinned ABI/license data, bounded work, cancellation,
  explicit lifetimes and sanitizer checks where available.
- Exercise known and held-out projects through the real editor and agent entry
  points: open/change/save, navigation/completion/actions, project changes,
  denied/offline setup, crash/restart and shutdown. Compare independent expected
  outcomes, including absent/unsupported results.
- Measure source mutation, presented frame, provider latency, CPU/RSS and teardown
  separately under dense concurrent work. Keep existing performance ceilings.
- Use the existing [validation workflow](../guides/validation.md) and
  [device/workflow matrix](ide-workflow-acceptance.md). Untested native platforms
  and semantic features remain explicitly open; one working fixture is not a
  blanket quality claim.
