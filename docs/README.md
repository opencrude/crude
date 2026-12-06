# Crude Documentation

> Status: Current — this index describes the documentation set as it exists
> today; the acceptance gate enforces it.

This directory documents Crude's application, retained core, workspace services
and TUI, including its agent runtime, editor and embedded terminals.

Canonical startup instructions live in the root [`AGENTS.md`](../AGENTS.md).
It holds only cross-cutting rules and a topic map; detailed contracts live here.

## Layout

| Directory | Contents |
|-----------|----------|
| `architecture/` | How the system is built and why. Durable design documents that change only when the architecture changes. |
| `reference/` | Durable facts and contracts: catalogs, matrices, baselines, settings model, width rules. |
| `guides/` | How to do things: authoring components, running the design audit. |
| `plans/` | Active execution plans, handoffs, and checklists. Remove completed or superseded plans once current architecture/reference documents cover the result. |
| `issues/` | Dated records of user-reported defects: what was reported, the cause and the fix, linking the current contracts. |

## Index

Start with the root [`AGENTS.md`](../AGENTS.md); its topic map says which of these
documents to read before changing each area.

### Architecture

- [Code map](architecture/code-map.md) — which package owns each responsibility,
  and the key viewmodel files.
- [Shell host and frame pipeline](architecture/shell-host.md) — the root Host,
  shell surface, floating/docked overlay ownership, unconditional repaint and
  popup frames.
- [Compositing engine](architecture/compositing-engine.md) — cells, surfaces,
  per-cell compositing, floating windows and blit semantics.

### Reference — runtime and agents

- [Model prompts and project guidance](reference/prompt-architecture.md) — prompt
  ownership, bounded guidance intake, profile overlays, provider adapters,
  Responses delta uploads and continuity rules.
- [Adaptive context handling](reference/adaptive-context.md) — request budgeting,
  compaction, continuity handoff, memory jobs and harness comparison.
- [Agent orchestration](reference/agent-orchestration.md) — bounded delegation,
  child reporting, ownership and connections.
- [Unfinished run recovery](reference/run-recovery.md) — supervised attempts,
  provider failure classification, durable pending work and cooldowns.
- [Model tool failures](reference/model-tool-failures.md) — tool failures that
  come from how a model family calls tools, with causes, fixes and tests.
- [Workspace collaboration runtime](reference/workspace-collaboration.md) —
  durable agents/runs, directed delivery, reports, controls and recovery.
- [Skills, MCP and capabilities](reference/capabilities.md) — registration,
  binding, acquisition approval, session gates and built-in sources.
- [Durable evidence](reference/durable-evidence.md) — live working set, exact agent runs, retained file receipts and build comparisons.
- [Crude semantic control](reference/control-contract.md) — shared native/MCP
  command catalog, exact-shell targeting and truthful receipts.
- [Managed execution contexts](reference/managed-executions.md) — worktree
  baselines, exact run/tool roots, guarded integration and retention.
- [Background commands](reference/background-commands.md) — tracked command
  lifetime, termination, completion delivery and bounded output.
- [Session commands](reference/session-commands.md) — Plan mode, verified goals,
  core-owned scheduled loops, session fork and where commands live.
- [Local history](reference/local-history.md) — immutable snapshots,
  operation-scoped agent undo and precondition-checked restore.
- [Codex tool adapters](reference/codex-tools.md) — native patch, command,
  permission, wire and history contracts.
- [Network transport](reference/network.md) — routing, proxy, TLS trust, client
  identity, timeouts and stalled-connection recovery.
- [Tool store](reference/tool-store.md): read-only folders for acquired
  code-intelligence tools, bounded downloads, safe extraction, accounting,
  history and previewed removal.

### Reference — core, shell and lifecycle

- [Core client protocol](reference/core-client-protocol.md) — connected CLI,
  retained actors, core/shell ownership, shared editors and SSH, with explicit
  acceptance limits.
- [Checkpointed core restart](reference/core-restart.md): exact original-terminal
  handoff, durable goal permits, receipts and the explicit bootstrap boundary.
- [Shell port](reference/shell-port.md) — the `shellport.Workspace` interface the
  TUI consumes and the matching `coreprotocol` methods.
- [Async ownership and lifecycle](reference/async-lifecycle.md) — the Update
  goroutine, generation boundaries, shutdown ordering and retained resources.
- [Release updates](reference/updates.md) — quiet installer-managed updates, source-build isolation, explicit restart and retention.
- [Process crash reports](reference/crash-reports.md) — synchronous TUI/core
  disaster reports, private paths, framework panics and hard-stop limitations.
- [Settings layers](reference/settings.md) — the app → workspace → session model,
  agent settings, LSP settings and semantic settings control.
- [In-app terminals](reference/in-app-terminals.md) — libghostty-vt PTY engine,
  placement, focus, core lane and input backpressure.
- [Desktop notifications](reference/desktop-notifications.md) — native
  Windows/Linux notifications, presence election across shells, what is news
  and when a message is shown, replaced or withdrawn.

### Reference: code layout

- [Code layout and naming](reference/code-layout.md): where Go code goes, how
  packages, files and exported names are named, and the gates that enforce it.

### Reference — interface

- [Settings design language](reference/settings-design.md) — the one page
  anatomy, control dialect, help strip, footer and live store search.
- [Dialog and prompt design language](reference/dialog-design-language.md) —
  confirms and prompts.
- [User language](reference/user-language.md) — ASD-STE100 wording, plain
  status and errors, when to ask the user, and one owner for each message.
- [Chat activity projection](reference/chat-activity.md) — tool activity,
  reasoning, activity strip, header/footer telemetry and live/hydrated parity.
- [Main view panes](reference/main-view-panes.md) — tab groups, splits, agent tab
  minimize, Git and local comparisons.
- [Editor and language servers](reference/editor.md) — editor geometry, motion,
  dirty/save authority, gutter and LSP transport.
- [Retained project artifact context](reference/project-context.md): bounded
  explicit metadata observations, native identities, stale evidence and joined
  workspace/core lifetimes; provider/autonomous bindings remain open.
- [Native syntax analysis](reference/native-syntax.md): bounded parser/query
  ownership, selected grammar pins, corpus and explicit integration limits.
- [Code-intelligence catalog](reference/code-intelligence-catalog.md):
  languages, language servers and installable tools as data, with pinned
  sources, provenance, detection and pack validation.
- [Text input and composer](reference/text-input.md) — shared text controls,
  cursor, clipboard, composer pastes, attachments and prompt history.
- [Interaction matrix](reference/interaction-matrix.md) — keyboard/mouse
  contracts, collection navigation and file-tree geometry.
- [Control usage map](reference/control-usage.md) — control categories, tab bars,
  docks, hover and scrollbars.
- [Surface catalog](reference/surface-catalog.md) — every user-visible surface
  and where it lives in the code.
- [Terminal display width](reference/terminal-width.md) — the canonical Unicode
  column-measurement contract.
- [Right-to-left and bidirectional text](reference/bidi.md) — UAX #9
  arrangement, Arabic joining, caret, pointer and selection mapping, terminal
  rows, host BiDi mode and the right-to-left settings.
- [Provider simulator](reference/provider-simulator.md) — independent wire fixtures,
  synthetic cache accounting, stateful replay and exact-wire exceptions.
- [Performance baselines](reference/performance-baselines.md) — recorded paint
  and allocation numbers, CI-enforced ceilings and `CRUDE_PERF_LOG`.
- [Design token bypasses](reference/design-token-bypasses.md) — the frozen
  allowlist of theme-system bypasses, mirrored from
  [bypass-manifest.json](reference/bypass-manifest.json), which
  `scripts/tui_design_audit.sh` enforces.

### Guides

- [Validation and visual capture](guides/validation.md) — gates, test isolation,
  helper ownership and the Linux capture workflow.
- [Offline protocol conformance](guides/protocol-conformance.md) — replay synthetic
  provider fixtures and run the official MCP client checks.
- [Releases and installation](guides/releases.md) — native Linux/Windows packages,
  verified/instant release modes, beta-risk consent, setup advice, and
  public-launch requirements.
- [Website and GitHub Pages](guides/website.md) — hand-written static page in
  `site/`, local preview, command-only Pages deployment and custom-domain rules.
- [Component authoring](guides/component-authoring.md) — building TUI screens
  with the native `tui/ui` component system.
- [Core and shell workflows](guides/core-shell-workflows.md) — local/SSH
  commands, shared-editor recovery and review acceptance limits.
- [Remote network lab](guides/remote-network-lab.md) — container replay of
  measured link conditions against a real shell and remote core.
- [Capability workflows](guides/capability-workflows.md) — manual Skills/MCP,
  composer selection, Board, workspace Memory and Git review.
- [Windows visual capture](guides/windows-visual-capture.md) — native Windows
  Terminal launch, exact-HWND input, screenshots and cleanup.

### Plans (active work only)

- [Command review friction](plans/command-review-friction.md) — fewer routine
  interruptions without changing execution isolation.
- [User message audit](plans/user-message-audit.md) — producers, surfaces, and
  recovery checks for user-facing copy.
- [Phone-size presentation](plans/phone-presentation.md) — next work: Crude on a
  phone screen, reached through a tunnel to the user's core.

- [Stable v1](plans/stable-v1.md): the six gates that make v1 a promise
  (weak-machine smoothness, trampoline sandbox, history import, native ACP,
  bidirectional text and plugins), built on the shipped baseline they apply to.

- [Complete editor experience](plans/editor-parity.md) — audited gaps, one complete
  target UX, implementation owners and behavioral acceptance for later agents.

- [First-use acceptance handoff](plans/broad-workspace-ux.md): remaining native
  Windows, distinct-host SSH, and reported memory-workload acceptance.
- [Agent experience roadmap](plans/agent-experience-roadmap.md) — vision and
  ordered roadmap for survivable, economical, frictionless agent work: working-set
  budgets, background compaction, lazy tool families, search providers, fast mode.
- [Compaction and model handoffs](plans/compaction-and-model-handoffs.md) — implemented;
  remaining Anthropic Messages/Gemini real-route and native-platform acceptance.
- [Agentic control, MCP capabilities, and worktree execution](plans/agentic-control-and-capabilities.md)
  — remaining integrated and native-platform acceptance.
- [Core protocol v2](plans/core-protocol-v2.md) — implemented refactor with measured
  local latency/GC/wire gates, full normal/race suites and native Linux visual/fuzz
  evidence. Native Windows, distinct-host/netem and the full per-feature visual
  matrix remain open; exact boundaries and implementation differences are recorded.
- [Core and shell separation](plans/core-shell-separation.md) — remaining native
  Windows, distinct-host and resource-baseline acceptance.
- [Autonomous code intelligence](plans/autonomous-code-intelligence.md) —
  assembly-first discovery, acquisition, evaluation and
  activation, with coverage-qualified, resource-governed editor and agent
  views. Its top sections hold the rules, decisions, stage status and current
  checkpoint.
- [Ask Crude and Errand suggestions](plans/ask-crude-and-errand-suggestions.md)
  — Ctrl+K and editor-menu asks on the real agent loop beside the code;
  integrated Errand suggestions and workspace text index remain in progress.
  Includes the verified checkpoint and next-work handoff.
- [Git parity with OpenIDEA](plans/git-parity.md): the Git feature matrix
  against OpenIDEA, repository navigation and the checkpoints that close the gaps.
- [Editor file workflows](plans/editor-file-workflows.md): unnamed buffers,
  Save File, IDE-wide encoding, meaningful preferences and semantic controls,
  with terminal-sized interaction and recovery acceptance.
- [Code-intelligence setup](plans/code-intelligence-setup.md): how Crude
  tasks Errand and accounts for code-intelligence tools, separate from workspace
  trust. Remaining work covers installation/platform acceptance and managed-store
  package methods, not replacement of the working setup screen.
- [Human-workflow IDE acceptance](plans/ide-workflow-acceptance.md):
  proposed: actual TUI developer tasks, auditable feature checkpoints,
  independent VM devices, same-core pair/trio editing and local-first promotion
  to remote Chromium scale, with separate physical-device calibration.
- [LSP acceptance](plans/lsp-acceptance.md) — process containment and
  installed-server acceptance.
- [Shell frame padding review](plans/shell-frame-padding-review.md) — open
  hardening findings for the configurable shell frame.
- [Tree picker and internal Fastwalk plan](plans/tree-picker-fastwalk-plan.md)
  — approved design replacing picker lists with bounded tree/path search.
- [Thought rendering cost](plans/thought-rendering-cost.md) — proposal, not
  approved: measured Markdown rendering costs behind long thoughts, with the
  effort, risk and return of each option.

### Issues (dated user reports)

- [Prompt cache continuity across core restart](issues/2026-12-03-restart-cache-continuity.md) — why unchanged SQLite history lost replay proofs and how Crude keeps request prefixes and Codex routing stable.
- [Markdown line edges and sparse tables](issues/2026-12-02-markdown-line-edges.md) — a Persian list row lost its shaping and a table column lost its text.

- [Slow compaction on a long history](issues/2026-11-27-slow-compaction.md) — repeated source reads, account-wide admission, and the limits of the live timing evidence.
- [Prompt send lag in dense sessions](issues/2026-11-27-prompt-send-lag.md) — why pressing Enter in a long session waited one to two seconds, longer with several agents, why the Performance dashboard showed false problems, and how recovery lists now extend instead of rewriting the history.
- [LSP environment variable names with "0" or "x" turned servers off](issues/2026-11-27-lsp-env-var-name-validation.md) — why a saved language whose `environment` map had a name like `PORT_8080` silently failed validation, and how the name check now matches only `=`, `\`, and a NUL byte.
- [Completion resolve leaked documentation through an error](issues/2026-11-27-completion-resolve-leak.md) — why a resolve that added documentation together with malformed additionalTextEdits returned the populated documentation alongside an error, and how Resolve now returns the zero Resolution on that path.
- [Metrics events split multi-byte UTF-8 at the truncation boundary](issues/2026-11-27-metrics-truncation-utf8.md) — why an event label or detail longer than its byte ceiling could split a multi-byte character and show as `\ufffd` after JSON marshaling, and how truncation now cuts at a rune boundary.
- [Scope file watcher misclassified nested .git paths as non-git](issues/2026-11-27-file-watch-scope-git-nesting.md) — why a change inside a nested .git directory (refs, objects, logs) was reported as non-git by the scope watcher while the recursive watcher called it git, and how both now share one classification.
- [validateChanges reported the wrong agent as the orphaned one](issues/2026-11-27-projection-missing-parent.md) — why a malformed agent tree produced a resync error that named the wrong agent, and how the orphaned agent is now the one whose parent is actually missing.
- [Tab follows its file type](issues/2026-11-26-tab-follows-file-type.md) — why a saved or renamed file kept its old viewer until the tab was reopened, and how every view now follows the new name.
- [Wayland clipboard](issues/2026-11-26-wayland-clipboard.md) — why Ctrl+V pasted an older clipboard entry on KDE Wayland, and how Crude now reads only the session's own clipboard.
- [Errand compaction limits](issues/2026-11-26-errand-compaction-limits.md) — why Errand compaction failed with "Request Entity Too Large" on every run, and how it now plans within, adapts to and remembers route limits.
- [Unified diff counts hid ++ and -- lines](issues/2026-11-26-unidiff-double-plus-counts.md) — why a tool write or edit whose changed lines began with `++` or `--` reported zero added or removed lines and a suppressed diff, and how the counts now come from the structured edits.
- [Composer chips, slash parity, workspace entry and Errand setup](issues/2026-11-25-composer-entry-and-errand-setup.md) — fixes and acceptance evidence for composer editing, workspace entry, file-to-folder promotion and first AI setup.
- [Windows emoji input](issues/2026-11-25-windows-emoji-input.md) — why a correct draft could show a second emoji or caret, and how native console text reaches the focused editor.

- [Cold requests after automatic compaction](issues/2026-11-24-compaction-cache-misses.md) — measured cache reads, all seven wire contracts and the portable fallback.
- [Prompt cache reporting](issues/2026-11-25-cache-reporting.md) — why a full cache miss showed as a high hit rate, and what the header and details report now.
- [Checkpoint recovery on custom connections](issues/2026-11-25-checkpoint-recovery.md) — native-first recovery, retained prompts, and both persisted threshold journeys.
- [Provider checkpoint read-back](issues/2026-11-25-native-checkpoint-read-back.md) — why a working provider compaction was discarded, and how the read-back now gets the serving model's allowance.
- [UI stalls from the performance dashboard](issues/2026-11-25-ui-stalls.md) — measured paint costs behind the reported freezes, the fixes and their gates.

- [LSP completion reliability: immediate action (2026-11-23)](issues/2026-11-23-lsp-completion-immediate-action.md)
  — reproduced Ctrl+Space request loss, open protocol gaps and exit tests.

- [Workspace GC crash on Windows (2026-11-11)](issues/2026-11-11-workspace-gc-crash.md)
  — unresolved memory-safety failure, exact reproduction and diagnostic evidence.

- [Editor completion, paste and capacity (2026-11-11)](issues/2026-11-11-editor-polish.md)
  — argument suggestions, CR/CRLF paste, server quotas, indentation and block comments.

- [IDE navigation and splits (2026-11-07)](issues/2026-11-07-ide-navigation-and-splits.md)
  — Ctrl+click navigation, split showing the same file, pane-local opens,
  Go Back / Go Forward and linked views.
- [Each client keeps its own view (2026-11-07)](issues/2026-11-07-client-view-memory.md)
  — minimized agents, tree and layout choices persist per client profile.
- [Problems, code copy and menus (2026-11-07)](issues/2026-11-07-problems-code-copy-and-menus.md)
  — pointer-following menus, restored editor panes, clean code copy and an
  ordered, copyable Problems pane.
- [Windows agent commands (2026-11-07)](issues/2026-11-07-windows-agent-commands.md)
  — command-line `%` meaning, refused quoted line breaks, shell launch costs.

## Documentation rules

These rules are enforced by `scripts/docs_check.sh` (run in CI, `make
docs-check`). A docs change that breaks them fails the build.

1. **Categorize by kind, not by team.** New documents go in
   `architecture/`, `reference/`, `guides/`, or `plans/` by what they
   describe, not by who wrote them. A user-reported defect is recorded in
   `issues/` as `YYYY-MM-DD-<topic>.md`.
2. **kebab-case filenames.** Lowercase, hyphen-separated, no spaces, no
   `SCREAMING_CASE`, no underscores. The filename should describe the
   document (`terminal-width.md`, not `TERMINAL_WIDTH.md`).
3. **Every document has a status header.** Line 1 is the `#` title; a
   `> Status: …` blockquote must follow within the first 5 lines and
   contain one of: `Current`, `Current reference`, `Current architecture`,
   `ACTIVE HANDOFF`, `DONE`, `LANDED`, `RESOLVED`, `SUPERSEDED`,
   `IN PROGRESS`.
4. **Cross-reference by path, not by bare filename.** Links must resolve
   from the file's own location (relative paths) and use the current
   filename. Link the current architecture/reference contract, not a removed
   migration plan.
5. **Index everything.** New documents must be added to the index above (or to
   a sub-index) in the same change.
6. **Keep only actionable plans.** Once implementation lands and current
   architecture/reference documents describe the result, delete the obsolete
   execution plan instead of retaining duplicate archaeological truth. Plans
   contain current decisions, remaining work and exit checks, not completed
   checkpoint diaries. Remove superseded acknowledgements and stale blockers;
   Git retains the history. Do not move that material into an archive section.
7. **JSON manifests belong in `reference/`.** Enforcement artifacts consumed
   by scripts (e.g. `bypass-manifest.json`) are reference material, not
   narrative docs.
8. **No orphan docs.** Every file under `docs/` must be reachable from this
   index. `docs_check.sh` fails on orphans.
9. **One current contract per topic.** Link current references from related docs
   and active plans instead of copying policy or silently treating a plan as
   implementation truth. Prompt changes must update
   [model prompts and project guidance](reference/prompt-architecture.md); document
   tested guarantees and explicit limits separately.
10. **Cite only real paths.** A code span naming a repository file or directory
    must resolve; mention deleted files in plain text, not as code.
11. **Keep `AGENTS.md` lean.** It is injected into every agent request. Put
    area-specific contracts in the matching reference and add a topic-map line
    to `AGENTS.md`; only rules that apply to every change belong there.

## Acceptance gate

`scripts/docs_check.sh` enforces, on every CI run:

- **Naming** — all doc files are kebab-case.
- **Status headers** — every `.md` under `docs/` carries a `> Status:` header.
- **Links** — every relative `.md` link resolves to an existing file.
- **Cross-references from code** — doc references in Go comments, shell
  scripts, workflow YAML, and vendored `go.mod` comments point at existing
  files under `docs/`.
- **Orphans** — every file under `docs/` is listed in this index.
- **Stale references** — no reference to a moved/renamed legacy doc name
  (`TERMINAL_WIDTH.md`, `docs/tui/…`, etc.).
- **Cited code paths** — a code span in `AGENTS.md` or `docs/` naming a
  repository file or directory must exist. Name deleted files in plain text.

A failure is a broken build: fix the link, the name, or the header — do not
weaken the gate.
