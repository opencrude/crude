# Crude — Agent Working Rules

This file is the startup contract for every agent working in this repository.
It is injected into each request, so it holds only rules that apply to every
change plus a map to the detailed contracts. Area-specific contracts live in
[`docs/`](docs/README.md); read the ones your change touches before editing.

## Boot contract

1. Run `git status --short`; preserve unrelated user and agent changes.
2. Read this file, then the topic-map entries for every area you will touch.
   Read only the documents and sections relevant to the decision at hand; do not
   recursively load every linked document.
3. Discover code with search tools over the repository. Ignore `.claude/`,
   `third_party/` (unless the change is there) and build output.

## Active plans by responsibility

Remove this section when the plan below is no longer active.

**Next: phone-size presentation.** The shell feature refactor is finished:
each feature owns its state in a `<feature>_feature.go` struct (see the
[code map](docs/architecture/code-map.md)). Do not add a field to `App` that
belongs to one feature. The next work is tracked in
[phone-size presentation](docs/plans/phone-presentation.md) and its
[paired HTTPS transport](docs/plans/core-protocol-v2.md#remote-transport-replacement).

The path to a stable v1 is tracked in [stable v1](docs/plans/stable-v1.md).
Its six gates are release requirements: weak-machine smoothness, the trampoline
sandbox, history import, native ACP, bidirectional text and plugins. Native
Jupyter notebooks and paired remote shells are additional release
requirements. Do not drop, rename or reorder a gate; change the plan first
and say why.

Editor interaction gaps and the complete target experience are tracked in
[Complete editor experience](docs/plans/editor-parity.md). Use its ownership,
UX and acceptance contracts; it describes remaining work, not shipped features.

General editor file work is tracked in
[Editor file workflows](docs/plans/editor-file-workflows.md).
Read its current checkpoint and integration criteria before changing unnamed
buffers, file encoding or Save File. Keep work in the plan owned by the feature;
autonomous code intelligence is not a catch-all IDE backlog.

Ask Crude (Ctrl+K in the editor), editor AI suggestions by Errand, prediction
context and the workspace text index are tracked in
[Ask Crude and Errand suggestions](docs/plans/ask-crude-and-errand-suggestions.md).
Read its top sections and open decisions before that work.

Language-intelligence work is tracked in
[autonomous code intelligence](docs/plans/autonomous-code-intelligence.md).
Before any work on language support, language servers, diagnostics, Problems,
project discovery or tool acquisition, read its top four sections: **How to
work on this plan**, **Decisions**, **Stage status** and **Current
checkpoint**. They override older text in the plan and your own assumptions
about how an IDE works.

- **Assembly first.** Crude is not a traditional IDE. Go code implements
  generic discovery, resolution, acquisition, evaluation and activation.
  Knowledge about a language, tool or server lives in data, never in Go code.
  Never add a language-named branch or a special case for one language, even
  as a first step.
- Work only on the written current checkpoint. If the task needs another
  direction, change the plan first and tell the user.
- Keep the plan's Decisions section current; remove superseded decisions.
- Tool acquisition decisions live in
  [code-intelligence setup](docs/plans/code-intelligence-setup.md). Trust is a
  separate, finished flow.
- **Setup uses workspace Errand.** The setup plan separates remaining acceptance
  and managed-store gaps from the working agent-driven path. These gaps do not
  block unrelated Settings or agent work.

## Engineering standard

Crude is held to production IDE standards. A change is complete only when the
system is coherent, dependable in real workloads, understandable to future
maintainers and pleasant to use. A narrow passing test is necessary, never
sufficient.

### Diagnose before changing

- Reproduce the user-visible failure through the real product path, preserving
  the workload shape that exposes it: resumed dense sessions, paced pointer
  input, nested panes, narrow terminals, dirty buffers, concurrent agents,
  cross-platform filesystems.
- Measure the stage the user says is slow or broken. Separate mutation,
  derivation/reflow, presentation, persistence and asynchronous completion. A
  proxy counter is not the outcome ("zero message renders" did not prove dense
  resize was fast while an O(N) export still ran each frame).
- Use profiles and call paths when cost scales with data; compare empty and
  dense/hydrated workloads.
- The user's observation is acceptance evidence. If the reported defect is still
  visible, the issue is open, whatever the tests say.
- When a fix does not improve the measured result, say so, remove the false
  assumption and go to the actual owner instead of layering patches.

### Choose the right-sized fix

- **Keep one current reader.** Change internal formats without legacy readers or
  fallback adapters. For saved data, ship frozen, tested steps in the startup
  updater. Back up the committed preimage before changing a file; refuse newer
  and unknown layouts. Verify content, identity, provenance, history and resume.
- **Publish verified checkpoints.** For work authorized for publication on
  this repository, commit and push to `origin/master` at coherent, tested
  milestones. Do not accumulate independent changes until the end of a long
  session. Review the exact paths, exclude unrelated or user-staged work,
  sync incoming commits and run the push gates. Never force-push. A checkpoint
  is not permission to tag or release.
- **No destructive Git rollbacks.** Never use `git checkout --`, `git reset`,
  `git restore`, `git clean` or equivalents to undo work. Reverse only your own
  edits by hand and preserve everything else.
- Check cost against benefit before broad work. Use the smallest correction when
  one owner is clearly wrong and the invariant can be guarded; research
  established designs when several caches, clocks or layers compete.
- **One authoritative owner per state.** Layout computes geometry, configurators
  publish it, projections derive rows, screens paint them; no second layer
  writes the same state in a frame.
- Eliminate bug classes, not screenshots: shared primitives must cover every
  consumer, and no second interaction, cursor, scrollbar, persistence or
  rendering path may remain to drift.

### End-to-end means end-to-end

- Follow the whole lifecycle: create, update, render, persist, resume, switch
  workspace/session/tab, resize, cancel, fail, retry, restore, prune, shut down.
  Verify generation boundaries and stale asynchronous results.
- Correctness includes focus/capture, loading/empty/error states, confirmations,
  recovery, discoverability and clear status. A backend API without usable
  product UX is not a finished feature.
- **Design every surface for phone-size use.** Verify a narrow and short grid
  as well as desktop. Give the primary content room, stack controls when needed,
  and keep important actions reachable by touch without hover, right-click or
  a hardware keyboard. Reuse the same action and state owners at every size.
- Integrate each feature with its related system capabilities: meaningful
  application/workspace preferences and inheritance, semantic self-control,
  shared commands, persistence and recovery. Do not add settings for internal
  mechanics or duplicate an existing control. Verify the whole interaction
  within terminal bounds, with the shared UI assets and Settings as the form
  reference; a desktop-shaped design clipped into a terminal is not accepted.
- **Talk to the user like a production IDE.** Every user-visible word follows
  [user language](docs/reference/user-language.md): ASD-STE100 sentences,
  the state and the next step, no internal state names or zero counters. Ask
  at the moment a decision is needed (for example, trust a new workspace)
  instead of assuming the user knows how Crude works. Be clear, not verbose.
- Prefer an established, respected implementation (a direct dependency or a
  pinned copy in `third_party/`) over fragile hand-rolled logic, and do not
  over-depend either: choose what keeps the result small and dependable.
- Safety-sensitive operations need immutable preview, precondition checks,
  transactional rollback, durable audit context and an undo path. Fail closed on
  ambiguity; never guess ownership or overwrite later work.
- Moving blocking work into another callback without ownership, cancellation and
  generation checks is not asynchronous architecture.

### Performance

- **Never remove, hide, truncate or simplify a feature to make it faster.**
  Make its cost bounded instead (incremental work, caches, per-frame budgets).
  The protected features are listed in
  [performance baselines](docs/reference/performance-baselines.md#features-are-not-a-performance-budget);
  a change that weakens one is rejected, whatever it measures.
- Optimize measured work, not frame suppression. Model mutations are never
  dropped, delayed or slowly replayed; presentation coalesces independently and
  commits the latest state within 16 ms.
- Never lock frames at zero FPS: idle cadence stays at least 2 FPS.
- Cache derived data by explicit source/geometry/theme generations. Focus, tab
  selection, ticks and presenting a frame are not invalidation.
- Add the benchmark that would have caught a regression before optimizing; gate
  mutation and presented-frame latency separately with dense content. Never
  loosen a gate to land a regression. If a required feature has an irreducible
  measured cost, document why and set the new ceiling from repeated
  measurements with limited headroom.
- CPU, allocation, memory, I/O and startup all count. Avoid per-item
  maximum-size buffers, per-frame O(N) exports, eager offscreen reflow and
  repeated verification of immutable data in hot paths.

### Validation and accountability

- Every regression test must fail for the original reason and assert the user
  outcome as well as internal state.
- Run focused tests, affected packages, race paths, build, lint, docs and bench
  gates, and the full suite when feasible; cross-compile cross-platform code.
  See [validation](docs/guides/validation.md).
- After production-source edits, run `go run ./tools/wiregen` in the native
  cgo environment. Review the generated diff and run `go run ./tools/wiregen
  -check` before handoff or release. Never edit generated output by hand.
- Use the repository visual capture workflow for UI acceptance at desktop and
  constrained sizes: `scripts/tuishot.sh` on Linux, `scripts/tuishot.ps1` on
  Windows. It drives the real product and screenshots it; do not search for or
  install a screenshot or computer-use capability instead. Never run two
  captures at once; close every capture window.
- Never call a task complete while a known reproduction still fails. Report
  blocked or aborted gates explicitly.
- Keep architecture docs, plans, baselines and this file synchronized with the
  code. A stale invariant is a future defect.

## Architecture

```
app/        IDE shell: CLI, app config, core spawning, workspace catalog.
            No session, agent or orchestrator knowledge.
core/       Per-user core: retained workspace actors, serialized ingress,
            receipts. Shells attach over typed RPC (core/coreprotocol,
            core/corewire).
workspace/  Per-project state machine: sessions, agents, documents, LSP,
            files, terminals, Git, Local History. Never imports crude/tui.
agent/      Group: the turn loop (agent/turnloop), sessions, providers,
            prompts, tools, memory, plans, safety and collaboration.
tui/        Renderer and input router. Holds a core/shellport.Workspace,
            calls its methods, renders events. Owns no domain persistence.
insight/    Group: code-intelligence data, project facts, native syntax.
lsp/        Group: language-server transport and result normalization.
text/       Group: text derivation (diff, search, encoding, indentation).
types/      Group: neutral contracts by subject (setting, conversation,
            insight, statuscenter, ...), shared by every layer.
internal/   Group: shared support with no product rules (buildinfo, logger,
            metrics, network, retry, terminalvt, ...).
tools/      Group: development programs (wiregen, namesgate, layoutcheck).
```

- **TUI → workspace** is method calls; **workspace → TUI** is the event bus. No
  callbacks between layers. Presentation-neutral contracts live in `types/` or
  workspace view data. Swapping Bubble Tea for a web UI must leave
  `workspace/` and `app/` unchanged.
- Every CLI shell attaches to the user's core through `core/shellport/remote`;
  closing a shell detaches it and never stops sessions. Never attach two Apps to
  one mutable Workspace.
- The shell (`App`) owns selected session, agent, focus and tab visibility; the
  workspace owns inventory and canonical state. Neither keeps a shared "active"
  field for the other.
- The TUI is one component tree on one root `ui.Host` painted into one shell
  surface every frame; floating windows use `ui.WindowFrame`; session decks use
  `PanelDeck`.

Package ownership is in the [code map](docs/architecture/code-map.md).

**Where code goes and how it is named** is fixed by
[code layout](docs/reference/code-layout.md) and enforced by
`make conventions` (layout gate, golangci-lint naming rules, doc comments on
new exported names). Run `make hooks` once per clone so `git push` runs the
same gate. Fix a reported error with the rule section it links to; never add
an `allow.txt` exception without a reason a reviewer can check.

## Rules that apply to every change

- **Never block Bubble Tea's `Update` goroutine.** No file, clipboard, Git, DB,
  network or subprocess I/O there; `eventbus.Bus.Send` is synchronous and must not be
  called from code already running on `Update`. Every async result carries an
  owner and generation and is dropped when stale.
- **Workspace switch and shutdown are generation boundaries**: stop watchers,
  cancel work, invalidate callbacks, then rebuild; shutdown joins what it owns.
- **The agentic loop is sacred.** Tool-level failures are tool results the model
  handles; only run-level faults stop a run, and stopped work stays recoverable.
- **Model instruction text lives only in `agent/prompt/`.** Tool schemas and results
  live with their tools; provider differences live in the narrowest adapter.
- **Tree search:** use `textsearch.SortTree` for every hierarchical search.
  Rank shallower hits before deeper ones, even stronger matches. Measure depth
  from the searched root. Paint, navigation and initial selection must agree.
  See [tree search](docs/reference/interaction-matrix.md#tree-search-order).
- **Width:** `VisibleWidth` (shared grapheme profile) is the only layout width
  API; never use `uniseg`/`runewidth` directly or add platform corrections.
- **File labels:** show the shared file-type icon on known files wherever
  they appear when file icons and Nerd Fonts are enabled. Supply the real
  path separately (`ListItem.FilePath`, `ContextMenuItem.FilePath`,
  `ui.FileLabels` or `TokenSet.PaintFileIcon`). Measure the glyph and gap;
  omit both in plain mode. Never decorate stored, searched or copied text.
- **Theme:** hard-coded hex only in `tui/theme/`; raw ANSI SGR only in
  `tui/cell`, `tui/compositor`, `tui/rendering`. Use design tokens elsewhere.
- **Child bounds are parent-local** in both layout and paint.
- **Crude data lives under `buildinfo.Home`** (`CRUDE_HOME`); never call
  `os.UserHomeDir` for Crude paths. Tests that can reach it use
  `internal/testhome`.
- **Never print raw JSON tool arguments** in any title or status;
  `tools.SummarizeArgs` is the single operand authority.
- **Automatic retries** go through `internal/retry` (five-minute per-wait ceiling);
  replay safety stays with the operation owner.

## Topic map

Read the listed document before changing the area. Each line names the rule
most often broken there.

| Area | Read | Most-broken rule |
|---|---|---|
| Plan mode, goals, fork, slash commands, palette | [session commands](docs/reference/session-commands.md) | Runtime enforces modes; only the verifier's verdict completes a goal |
| Prompts, guidance intake, instruction text | [prompt architecture](docs/reference/prompt-architecture.md) | One policy for every model; overlays are escaped and lower priority |
| Context budget, compaction, continuity, memory jobs | [adaptive context](docs/reference/adaptive-context.md) | Never delete history to fit; never replay accepted output |
| Children, delegation, reports | [agent orchestration](docs/reference/agent-orchestration.md) | `publish_report` is mandatory; child connections are complete |
| Run recovery, provider failures, stops | [run recovery](docs/reference/run-recovery.md) | Classify permanent only on positive evidence |
| Agent collaboration, Board, claims | [workspace collaboration](docs/reference/workspace-collaboration.md) | Delivery is automatic at safe boundaries; no polling |
| Skills, MCP, capability grants | [capabilities](docs/reference/capabilities.md), [workflows](docs/guides/capability-workflows.md) | Application-bound by default; approval binds exact bytes |
| Crude self-control tools | [control contract](docs/reference/control-contract.md) | Never replay or retarget an uncertain receipt |
| Worktrees, managed execution | [managed executions](docs/reference/managed-executions.md) | Worktrees are not sandboxes |
| Background commands | [background commands](docs/reference/background-commands.md) | Signal only the exact retained command tree |
| Local History, undo, restore | [local history](docs/reference/local-history.md) | Preview first; mandatory safety snapshot; fail closed |
| Network, timeouts, TLS | [network](docs/reference/network.md) | Proxy failure never falls back to direct |
| Core/shell protocol, shared documents | [core client protocol](docs/reference/core-client-protocol.md), [shell port](docs/reference/shell-port.md) | Shells are detached mirrors, never a second authority |
| File tree, file searches, watching the disk, writing files | [files on disk](docs/reference/file-sync.md) | A notification only says "look"; every queue and retry has a limit |
| Async I/O, workspace switch, shutdown | [async lifecycle](docs/reference/async-lifecycle.md) | Owner + generation on every async result |
| Release updates and installation | [release updates](docs/reference/updates.md) | Development builds never check; installation never forces a restart |
| Process crashes and fatal logs | [crash reports](docs/reference/crash-reports.md) | Write before cleanup; keep runtime fatal capture and TUI recovery connected |
| Administrator, root, file ownership | [elevation](docs/reference/elevation.md) | Keep chosen core rights after a warning; only a person can grant shell access |
| Settings model and persistence | [settings](docs/reference/settings.md) | Only explicit choices are stored; absent fields inherit live |
| Settings pages | [settings design](docs/reference/settings-design.md) | One page anatomy and control dialect |
| Shell layout, Host, overlays, frames | [shell host](docs/architecture/shell-host.md), [compositing engine](docs/architecture/compositing-engine.md) | No frame-level dirty flag; parent-local rects |
| New screens and components | [component authoring](docs/guides/component-authoring.md), [control usage](docs/reference/control-usage.md), [surface catalog](docs/reference/surface-catalog.md) | One shared `ui.Tabs` look; no bespoke controls |
| Keyboard/mouse behavior | [interaction matrix](docs/reference/interaction-matrix.md) | Esc is back; Ctrl+C is copy |
| Dialogs and confirms | [dialog design language](docs/reference/dialog-design-language.md) | Use the shared confirm frame |
| Any user-visible text: status, errors, prompts, help | [user language](docs/reference/user-language.md) | State and next step; never show internal state names |
| Voice: conversations, dictation, speech, audio devices | [voice](docs/reference/voice.md) | One catalog, no per-provider branches; the shell never holds a credential |
| Desktop notifications, shell presence | [desktop notifications](docs/reference/desktop-notifications.md) | Only the elected shell notifies an away user; never announce what the user saw |
| Main panes, tabs, agent tabs | [main view panes](docs/reference/main-view-panes.md) | Closing a tab never stops work; only a proven unused new agent can end automatically |
| Chat transcript, tool rows, activity strip | [chat activity](docs/reference/chat-activity.md) | Live and hydrated rows must paint identically |
| Rich text, links, pictures, document previews | [rich content](docs/reference/rich-content.md) | Preserve destinations through layout; prepare pictures off Update |
| Composer, text fields, clipboard, cursor | [text input](docs/reference/text-input.md) | Lifecycle events never consume the draft |
| Editor, gutter, save, LSP | [editor](docs/reference/editor.md) | Dirty means byte identity; LSP pipes never block |
| Native syntax, grammars, parser bindings | [native syntax](docs/reference/native-syntax.md) | Native callbacks have explicit lifetimes; syntax is not semantics |
| Embedded terminals | [in-app terminals](docs/reference/in-app-terminals.md) | One parser in the core; PTY writes never block |
| Unicode width, ANSI | [terminal width](docs/reference/terminal-width.md) | One shared width profile |
| Right-to-left, bidi text | [bidi](docs/reference/bidi.md) | Paint logically, then `ApplyLine`; models stay logical |
| Performance work | [performance baselines](docs/reference/performance-baselines.md) | Benchmark first; never raise a ceiling to land |
| Performance dashboard, `internal/metrics` | [performance baselines](docs/reference/performance-baselines.md#performance-dashboard-and-dense-session-freezes-2026-10-22) | An observation never allocates or does I/O; snapshot only while visible |
| Folders, packages, file and identifier names | [code layout](docs/reference/code-layout.md) | Group folders hold no Go files; names never repeat their package |
| Gates, tests, visual capture | [validation](docs/guides/validation.md), [Windows capture](docs/guides/windows-visual-capture.md) | Never two captures at once; close the window |
| Website, GitHub Pages | [website](docs/guides/website.md) | `site/` is plain HTML, CSS and JS; relative URLs only; Pages deploys only by explicit dispatch |

Active plans are listed in the [docs index](docs/README.md#plans-active-work-only).
Treat a plan as remaining work, not as a description of current behavior.

## Gates

```bash
go build ./...
go test ./<affected>/... && make test
make conventions
make design-audit docs-check bench-gate
```

Do not update golden output unless the visual change is intentional and
verified. Documentation rules are in the [docs index](docs/README.md#documentation-rules):
when a contract changes, update its reference in the same change and keep this
file to cross-cutting rules and topic-map lines.
