# Code Map

> Status: Current reference — where each responsibility lives in the repository.

Use this map to find the owner of a responsibility before editing. The layer
rules in the root [`AGENTS.md`](../../AGENTS.md) decide what each owner may
import; the topic references under [`docs/reference/`](../README.md) hold the
detailed contracts.

## Start with what you want to change

| I want to change… | Start here | Keep this separate |
|---|---|---|
| How Crude starts, selects a workspace, or connects to a core | `app/cli.go`, `app/startup.go`, `app/shell_client.go`, `app/core_host.go` | A shell connects to existing state; it does not load a second workspace. |
| Checking, downloading, or installing a release | [`app/internal/releaseupdate/`](../../app/internal/releaseupdate/) | App/core coordinate restart and relaunch; the update worker does not own them. |
| Updating saved databases before a core starts | [`app/internal/dataupdate/`](../../app/internal/dataupdate/), `app/data_formats.go` | Database packages own format steps. App chooses when to run them and serves startup progress. |
| Publishing and verifying the executable for a detached core | [`app/internal/corefiles/`](../../app/internal/corefiles/) | The file owner checks native permissions and exact bytes. `app/core_host.go` and `app/core_restart.go` choose what to start and when. |
| Whether a request runs, and what happens if its client reconnects | `core/runtime.go`, `core/server.go`; the record is in [`core/internal/receipts/`](../../core/internal/receipts/) | The journal stores intent and outcome; the core decides admission and replay. |
| Saved workspaces, disk usage, or deletion and Undo | [`workspace/projectstore/`](../../workspace/projectstore/) | The core decides whether storage is free to move. The workspace actor owns open databases and reports live activity. |
| Local History capture, message scopes and restore scheduling | [`workspace/historyruntime/`](../../workspace/historyruntime/) | `workspace/localhistory/` verifies and persists snapshots; the runtime owns their workers and leases. |
| Workspace status, notices and background job rows | [`workspace/workstatus/`](../../workspace/workstatus/) | Workspace ingress resolves resource identity. The status projection does not own job or agent lifetimes. |
| Publication cursors, retained bytes, and replay coverage | [`core/internal/topiclog/`](../../core/internal/topiclog/) | The core derives publications and admits ACKs; the log only retains immutable bytes. |
| Which file changes the project can observe | [`core/internal/filewatch/`](../../core/internal/filewatch/) | `core/runtime.go` maps coverage to text-index and analysis policy. `workspace/livedoc/watch.go` watches open documents. |
| Editor save deadlines or checked disk writes | [`workspace/docsave/`](../../workspace/docsave/) | The live document owner keeps text, revision and savepoint authority. Shells share the timer implementation but do not write files. |
| Writing or safely replacing other files | `workspace/fileio/`; `workspace/livedoc/service.go` for shared document ownership, `workspace/localhistory/` for snapshots | Disk effects, canonical editor text, and history evidence have separate owners. |
| Commands, background jobs, or process output | [`workspace/commandrun/`](../../workspace/commandrun/) (`start.go`, `stop.go`, `output.go`, `settlement.go`) | `agent/session/` admits agent tools. `workspace/` resolves session and execution ownership. |
| The embedded terminal, including PTY I/O, grids, or input leases | [`workspace/terminalruntime/`](../../workspace/terminalruntime/) (`terminalruntime.go`, `service.go`, `revive.go`) | `core/terminal_stream.go` streams grids; `tui/screens/shellterm/` handles local interaction and paint. |
| Git worktree or repository behavior | [`workspace/gitrepo/`](../../workspace/gitrepo/) (`service.go`, `comparison.go`, `worktree_manage.go`) | `workspace/git_integration.go` binds live documents, managed folders, and Local History. Core admits the requests; `core/internal/gitservice/` binds the repository-only calls. |
| Language-server lifetime, synchronization, assembly, and provider evidence | [`workspace/langserver/`](../../workspace/langserver/) | `workspace/livedoc/lsp_sources.go` provides canonical source snapshots and leases. `lsp/lspclient/` runs the transport. |
| Which agents appear in each shell and which one is selected | [`tui/agentnav/`](../../tui/agentnav/) | The shell binds tabs and panes. Navigation cannot change agent lifecycle or canonical inventory. |
| Prompt attachments, captured media and reference labels | [`workspace/promptrefs/`](../../workspace/promptrefs/) | Session storage records the references. Core resolves the exact session; the shell owns chip interaction. |
| Live transcript rows, tool completion facts or conversation deltas | [`workspace/transcript/`](../../workspace/transcript/) | Workspace admits the events. Session storage owns the saved archive, and the shell owns layout and scroll. |
| Agent turns, provider requests, or saved conversation history | `agent/turnloop/`, `agent/provider/`, or `agent/sessiondb/` respectively | `agent/session/` composes the conversation lifecycle. |
| A control, screen, or shell interaction | `tui/ui/`, the named `tui/screens/` package, or `tui/viewmodel/` respectively | Change domain state through the shell port. Do not start a second owner in the view. |

## Repository layout

A folder is one Go package. Group folders hold only packages; a package folder
holds only its own parts and extensions. The rules, and the gate that enforces
them, are in [code layout](../reference/code-layout.md).

| Folder | Members |
|---|---|
| `main.go` | The `crude` command (`go run .`). |
| `app/` | CLI, application config, core spawning. Private owners: `app/internal/browsersession/`, `app/internal/configfile/`, `app/internal/corefiles/`, `app/internal/dataupdate/`, `app/internal/desktop/`, `app/internal/releaseupdate/`, `app/internal/webclient/`, `app/internal/webpage/`. |
| `core/` | Retained actor; private watcher, receipt journal, publication log, Git adapters, RPC binding, resource lanes and first-save ordering in `internal/`; public peers and seams in `coreclient/`, `coreprotocol/`, `corewire/`, `shellaccess/`, `shellport/` (with `shellport/remote/`), `projectpath/`, `remoteaccess/`, `remoteconn/`; test extensions `wiretest/`, `wirefault/`. |
| `workspace/` | Per-project composition plus `agentstate/`, `commandrun/`, `docsave/`, `document/`, `eventbus/`, `fileio/`, `fileops/`, `folderkind/`, `gitrepo/`, `historyruntime/`, `kernelruntime/`, `langserver/`, `localhistory/`, `projectcontext/`, `projectstore/`, `promptrefs/`, `subpane/`, `tempfiles/`, `terminalruntime/`, `transcript/`, `workstatus/`. |
| `agent/` | Group: `turnloop/` (the turn loop), `session/`, `sessiondb/`, `namecatalog/`, `provider/`, `prompt/`, `tools/`, `voice/`, `codexio/`, `capability/`, `collaboration/`, `acpserver/`, `harness/`, `docconv/`, `hostshell/`, `mcpclient/`, `memory/`, `plan/`, `prompthistory/`, `safety/`, `skills/`, `toolstore/`, `webmcp/`, `websearch/`, `worktree/`. |
| `tui/` | `tui/` itself hosts the Bubble Tea program; its parts are listed under Terminal UI below. |
| `insight/` | Group: `catalog/`, `facts/`, `governor/`, `predictionbudget/`, `predictioncontext/`, `project/`, `syntax/`, `textindex/`. |
| `lsp/` | Group: `lspaction/`, `lspclient/`, `lspcompletion/`, `lspedit/`, `lspinlay/`, `lspnav/`, `lspsemantic/`. |
| `text/` | Group: `anchor/`, `indentation/`, `jsonrepair/`, `nbformat/`, `snippet/`, `textdiff/`, `textencoding/`, `textsearch/`, `unidiff/`. |
| `types/` | Group of neutral contracts by subject: `setting/`, `conversation/`, `insight/`, `statuscenter/`, `syntaxdata/`, `accounting/`, `activity/`, `attachment/`, `capability/`, `command/`, `control/`, `handover/`, `inspect/`, `jsondoc/`, `reasoning/`, `recovery/`, `toolresult/`, `voicelink/`. |
| `internal/` | Group of shared support with no product rules: `audio/`, `audiodevice/`, `buildinfo/`, `clientstate/`, `clipboard/`, `conpty/`, `console/`, `corepath/`, `crashlog/`, `filelink/`, `fileuri/`, `hostenv/`, `logger/`, `metrics/`, `network/`, `perfdata/`, `providersim/`, `qrcode/`, `retry/`, `sysload/`, `terminalvt/`, `termstream/`, `testgit/`, `testhome/`, `testsymlink/`, `testterminal/`, `wasmcompile/`. |
| `tools/` | Group of development programs: `wiregen/`, `namesgate/`, `layoutcheck/`, `catalogimport/`, `coreshellobserver/`, `castrec/`, `webbuild/`, `iconwidth/`. |

## Application and runtime

| Package | Owns |
|---|---|
| `main.go`, `app/` | CLI parsing, application config, core spawning and handover, MCP control entry. |
| `app/internal/browsersession/` | The browser client's connection without browser code: device identity, pairing, the encrypted link and the terminal stream, with Kitty picture, size report and clipboard handling for the page. |
| `app/internal/configfile/` | Sidecar lock, atomic configuration replacement and joined file-change watch. The app decodes and publishes committed settings. |
| `app/internal/corefiles/` | Private core image paths, full-digest checks, immutable staging, and owner-file permissions. |
| `app/internal/dataupdate/` | Runtime-independent traversal and startup migration of saved data. The app supplies the known stores and gates core admission after the update. |
| `app/internal/desktop/` | Per-user [file-manager actions and bundled font repair](../reference/updates.md#desktop-actions-and-fonts) for installers and standalone launches. |
| `app/internal/releaseupdate/` | Release check, installer download and dispatch. The app owns restart choices. |
| `app/deviceshell/deviceclient/`, `app/deviceshell/` | The whole shell built for `GOOS=js`, which runs on the person's device ([browser shell](../reference/browser-shell.md)). |
| `app/webshell/`, `app/shellstart/` | The page terminal, and the start steps that all connected shells share. |
| `app/internal/pagebridge/` | Binds a browser session to the page (`globalThis.crudeClient`). |
| `app/internal/webclient/` | Go Wasm browser client: binds the browser session to the page ([browser shell](../reference/browser-shell.md)). |
| `app/internal/webpage/` | The embedded browser page (Ghostty Wasm, touch, notifications, service worker) and its handler. `tools/webbuild` makes its bundle. |
| `internal/buildinfo/` | Build identity and `buildinfo.Home`, the single Crude data root (`CRUDE_HOME`). |
| `internal/crashlog/` | Process-local synchronous fatal output and recovered TUI panic reports; no event-loop or normal-log dependency. |
| `internal/wasmcompile/` | Bounded, cancellable compiler admission and private native-code cache lifecycle for one immutable module per slot. The caller owns imports, instance memory and authority. |
| `core/` | Retained workspace actors, serialized ingress lanes, snapshot/subscription admission, receipt decisions. `core/attention.go` sends the workspace Errand one notice per Investigate issue; `core/presence.go` elects the shell that shows desktop notifications. |
| `core/internal/receipts/` | Durable SQLite request journal, exact intent digest, private file permissions and exclusive writer lock. |
| `core/internal/filewatch/` | Native observation, pinned folder identity, coverage promotion and ordered notifications. `Listings` owns what shells know of each shown folder and compares it with the disk ([files on disk](../reference/file-sync.md)). No analysis or index policy. |
| `core/internal/gitservice/` | Typed repository RPCs and checkout selection. Core owns worker admission and composes operations that need live documents or Local History. |
| `core/internal/rpccall/` | Typed request validation and result encoding shared by core handlers. |
| `core/remoteaccess/` | Host link identity, paired devices, pairing window and revocation. The app owns the web listener; core owns session admission. |
| `core/remotelink/` | Post-quantum pairing and link handshake, emoji check and encrypted records over a WebSocket. |
| `core/internal/resourcelane/`, `core/internal/saveorder/` | Joined FIFO resource effects and watched first-save ordering. The actor admits and applies effects. |
| `core/coreprotocol/` | Versioned, presentation-neutral core API types. |
| `core/projectpath/` | Bounded directory browsing and folder creation before attachment. `workspace/folderkind` owns native directory identity and home, personal-folder and volume-root classification for admission and service defaults. |
| `core/corewire/` | Bounded framed transport (local socket, paired web link). |
| `core/coreclient/` | Client multiplexer and detached read mirrors (`WorkspaceView`). |
| `core/shellaccess/` | One private, OS-approved connection for agent commands or a terminal. See [shell access](../reference/elevation.md). |
| `core/shellport/` | The `shellport.Workspace` seam the TUI consumes; `core/shellport/remote` is the CLI runtime path. |
| `tui/desktopnotify/` | Native desktop notifications for one shell process: `backend_windows.go` (WinRT toasts), `backend_linux.go` (freedesktop D-Bus), `backend_darwin.go` (not yet implemented), `backend_other.go`. Delivery only; policy is in `tui/viewmodel/desktop_notices.go` ([desktop notifications](../reference/desktop-notifications.md)). |
| `assets/` | Brand images; `assets.IconPNG` is the notification icon. `assets/fonts/` holds Crude RTL, the right-to-left fallback font the installers register, which also draws Crude's own symbols such as the logos of agents and round scrollbars (built by `scripts/build_rtl_font.py`, [bidi](../reference/bidi.md#fonts)). |
| `internal/clientstate/` | Client-private composer and unresolved-editor persistence with profile locks and epochs. |
| `workspace/` | Per-project state machine: sessions, agent inventory, conversation, LSP manager, live documents, file and search policy, and lifecycle coordination for terminals, Git, and Local History. Never imports `tui/`. |
| `types/setting/` | Application and workspace settings: the stored shape, defaults, sparse edits and validation ([settings](../reference/settings.md)). |
| `types/conversation/` | Conversation messages, turn identity, roles, goals, loops, plan review and runtime events. |
| `types/insight/` | Code-intelligence contracts: insight states, LSP results, assembly, project tools and editor prediction. |
| `types/statuscenter/` | Status, activity, usage and operation-issue snapshots for the status center. |
| `types/syntaxdata/` | Neutral native-syntax spans, problems and results shared by `insight/syntax` and the editor. |

## Agent and model (`agent/`)

| Package | Owns |
|---|---|
| `agent/turnloop/` | Agent turn loop, supervisor and recovery, request boundaries, guidance intake, tool dispatch. |
| `agent/session/` | Session runtime: tools execution, memory pipeline, children (live sub-agent limit), collaboration wiring, compaction triggers, agent code intelligence (`code_intelligence.go`) and plan discipline (`plan_discipline.go`). |
| `agent/namecatalog/` | Frozen root names shared by allocation and the registry update. |
| `agent/sessiondb/` | Session SQLite schema: transcript, recovery checkpoints, context publication and their row-stored message lists, queue. |
| `agent/prompt/` | Every code-authored model instruction template ([prompt architecture](../reference/prompt-architecture.md)). |
| `agent/provider/` | Wire protocols, streaming, failure classification, connection accounting. |
| `agent/provider/text_once.go`, `agent/provider/fim_once.go` | Bounded one-attempt no-tools text/FIM operations with original-wire usage-presence evidence; no prediction coordinator, consent authority, retry or adapter fallback. |
| `agent/session/editor_prediction.go` | Captured Errand account/role binding for usage-preserving one-shot requests; live connection preflight, no consent, endpoint probing or chat-session creation. |
| `agent/codexio/` | Native Codex/OpenAI interfaces such as freeform `apply_patch`. |
| `agent/tools/` | Tool schemas, argument summaries, parallel dispatch, effects. |
| `agent/voice/` | The voice catalog (`services.json`), account matching and Automatic choice, the wire families (REST, multipart, chat audio, Gemini, OpenAI realtime, Gemini Live, ChatGPT WebRTC) and the runners of speech, dictation and conversations ([voice](../reference/voice.md)). |
| `agent/session/voice_tools.go` | `generate_speech` and `transcribe_audio` with the person's voice choices, and the files of agent recordings and spoken turns. |
| `tui/viewmodel/voice_*.go`, `control_voice.go` | The shell's voice state, the composer button and panel, and the voice work that agents start (`voice_jobs.go`). |
| `workspace/voice.go`, `core/voice_stream.go` | Voice plans resolved on the workspace actor and the live voice stream of the core. |
| `types/voicelink/` | Messages of the voice stream between a shell and its core. |
| `internal/audio/` | PCM, resampling, WAVE, decoding (Opus, MP3, FFmpeg), voice activity and turn detection, echo cancellation. |
| `internal/audiodevice/` | Speakers and microphone of a voice activity: miniaudio on this computer, the page's Web Audio in a browser, with a speech queue. |
| `agent/plan/` | Revisioned declarative plan store and activity view. |
| `agent/memory/` | Workspace memory records, evidence grounding, history search, audit journal. |
| `agent/collaboration/` | Durable agents/runs, directed delivery, reports, claims and controls. |
| `agent/capability/`, `agent/skills/`, `agent/mcpclient/` | Capability discovery/acquisition/grants, skill loading, MCP client transport. |
| `agent/mcptools/` | Crude's agent tools on an MCP server, in one form for an app that drives an agent (`agent/mcphost/`) and an agent program that works for Crude (`agent/harness/`). |
| `agent/harness/`, `agent/acpserver/`, `third_party/acp-go-sdk/` | Agent Client Protocol: running other agent programs as Crude agents (registry, launch, client callbacks, terminals), serving Crude itself as an ACP agent (`crude --acp`), and the vendored ACP Go SDK. |
| `agent/safety/` | Command safety assessment and permission policy. |
| `agent/hostshell/` | Installed-shell inventory on the core's machine and the agent command shell resolver. |
| `internal/providersim/` | Test-only HTTP provider simulator: pinned wire schemas, scripted turns and faults, request journal, and synthetic prefix/cache accounting. |
| `internal/retry/` | The single automatic-cooldown contract (five-minute ceiling). |
| `internal/metrics/` | Bounded per-process performance history (latency, counters, gauges, keyed tables, stall events) and, per snapshot, OS resource usage (memory, CPU, started processes, disk via a registered source) read by the Performance surface ([performance baselines](../reference/performance-baselines.md)). |
| `internal/sysload/` | Observes the computer for background work: power source, CPU/memory/I/O pressure (Linux PSI) or idle cores, and available memory. Read off the UI goroutine by the closed-file check ([editor](../reference/editor.md#project-check-of-closed-files)). |
| `internal/perfdata/` | Neutral canonical performance findings, headlines and host-qualified resource projection, shared by dashboard and semantic inspection. Owns the host-local durable performance archive, its history reads and the shareable Markdown performance report, not the live registry. |
| `types/inspect/` | Owner-bound immutable diagnostic pages with encoded-byte/range/retention bounds; no telemetry registry, authorization or background collector. |
| `internal/network/` | Shared outbound HTTP transport, proxy, trust and client identity. |
| `agent/toolstore/` | Read-only folders for acquired code-intelligence tools under `CRUDE_HOME`: bounded downloads, safe extraction, manifests, usage, history and previewed removal ([tool store](../reference/tool-store.md)). Records the caller's approval; owns no approval or language knowledge. |
| `agent/websearch/`, `agent/docconv/` | Web search engines and binary document conversion for read/fetch tools. |
| `agent/worktree/` | Managed execution worktrees and integration plans. |

## Files, documents and history (`workspace/`, `text/`, `lsp/`)

| Package | Owns |
|---|---|
| `workspace/fileio/` | Bounded reads, native filesystem identity, search, atomic commit (`CommitAtomicFile`), mutation leases, desktop open. |
| `workspace/pathbrowse/` | Immediate directory listings and bounded path catalogues for Explorer, pickers, detached startup, and managed checkouts. Callers authorize the root; the scanners never read file contents. |
| `workspace/tempfiles/` | Temporary folders of agents: who uses one, and when an unused one goes. |
| `workspace/commandrun/` | Process-tree ownership for tracked and blocking commands, interactive sessions, activation jobs, and retained stdout/stderr. |
| `workspace/terminalruntime/` | Embedded PTY inventory, single parser/reply owner, grids, input leases, revival, and read-only views of retained command output. |
| `workspace/gitrepo/` | Git discovery, repository and remote lanes, immutable reviews, repo commands and undo evidence. Guarded document changes take a callback; worktree moves and removals require the workspace's closed-folder guard. |
| `internal/conpty/` | Opens the Windows pseudo console and builds its process startup parameters for agent commands, the terminal, and the recorder. Callers own process trees and I/O policy. |
| `internal/corepath/` | `path/filepath` for the shell in a browser: the rules of the computer that runs the core. Only `tools/webbuild` builds with it. |
| `internal/fileuri/` | Native path, local file URI and SQLite file DSN conversion. |
| `workspace/document/` | Presentation-neutral shared text commands. |
| `workspace/kernelruntime/` | Core-owned Jupyter kernels: spec discovery, process start, ZeroMQ wire protocol with HMAC signing, run queue, heartbeat, interrupt and restart generations, and a bounded event ring that shells long-poll (`core/notebook_kernels.go` admits the calls). |
| `text/nbformat/` | Jupyter notebook v4 read, edit and write that keeps the file's own JSON style and unknown keys, and builds outputs from kernel messages as Jupyter does. |
| [`workspace/livedoc/`](../../workspace/livedoc/) | The open, shared documents of a workspace: canonical text, revisions, undo, saves, reloads, unnamed buffers and disk watching, plus the work that reads that text under the same lock: language-feature views, reviewed edits, derived insight and managed-execution integration. The workspace actor composes it. |
| `insight/syntax/` | Bounded native syntax sessions, selected grammar/query pins, byte spans and syntax findings; not the canonical text owner or a semantic engine ([native syntax](../reference/native-syntax.md)). |
| `insight/catalog/`, `tools/catalogimport/` | Languages, language servers and installable tools as validated data with provenance, detection through Linguist data, resource hints and release assets; generated from pinned sources by the development importer, plus editor data (comment tokens, formatters, grammar names) and runtime packs ([catalog](../reference/code-intelligence-catalog.md)). |
| `tools/namesgate/` | Development gate: fails when product Go code names a language, tool or server that the catalog owns; reviewed exceptions in `allow.txt` ([names gate](../reference/code-intelligence-catalog.md#names-gate)). |
| `tools/iconwidth/` | Development generator: measures the icons of the bundled font and writes the ones that draw past their cell to `tui/fileicons/icon_width_gen.go` (`ui.IconText`). |
| `tools/castrec/` | Development recorder for the demo video: runs a console program in a Windows pseudo console, drives it from a step script and writes an asciicast; `scripts/demo-video` plays the casts back ([demo video](../../scripts/demo-video/README.md)). |
| `insight/project/` | Bounded passive compilation-database artifact observations with exact byte identity and detached argv/opaque command projections; not a project model, execution authority or semantic coverage. |
| `insight/project/cmake/` | Bounded passive CMake File API artifact observations with exact byte identity and detached configuration/target projections; native-shell fragments stay opaque, and parsing grants no read/execute authority, freshness or semantic coverage. |
| `insight/predictionbudget/` | Sessionless durable token reservations, single-attempt tickets and conservative unknown-usage settlement; library-only, not egress consent or an enabled editor request path. |
| `insight/predictioncontext/`, `agent/prompt/editor_prediction.go` | Bounded exact-source diagnostic subset, source window, digest and explicit missing-input coverage; narrow escaped insertion prompt, not complete semantic/project context. |
| `types/insight/editor_prediction*.go`, `types/setting/editor_prediction*.go`, `workspace/editor_prediction_preferences.go`, `tui/screens/settingspages/prediction.go` | Workspace-only human consent, strict authority decoding, one shared literal insertion contract and native preference rows; application/session inheritance and caller-generated grants are refused. |
| [`workspace/editorprediction/`](../../workspace/editorprediction/) | Errand suggestions for open documents: per-view sequence fencing, cancellation, cache, token budget, model request and answer checks. It reads text and recent edits through `workspace/livedoc`; the workspace configures it from saved preferences. |
| [`workspace/projectcontext/`](../../workspace/projectcontext/) | Retained explicit artifact-selection/observation owner, native root/file identity, coalesced worker, stale evidence and joined lifecycle ([project context](../reference/project-context.md)); not autonomous selection, provider configuration or complete semantic context. |
| `text/textsearch/` | Shared exact/regex source-span matching and replacement expansion; established fzf ranking for project discovery only. |
| `workspace/localhistory/` | Immutable snapshots, restore plans, verification, retention ([local history](../reference/local-history.md)). |
| `text/textdiff/`, `text/unidiff/` | Exact line changes from immutable text; unified diff helpers. |
| `agent/prompthistory/` | Prompt history with score-based eviction. |
| `agent/planevidence/` | Immutable bounded excerpts and exact archives of planning measurements. Session admits commands and commits their evidence journal. |
| `lsp/lspclient/` | Nonvisual LSP subprocess transport and pipe monitor, including pull and push diagnostics ([editor](../reference/editor.md#pull-and-push-diagnostics)). |
| `lsp/lspedit/` | Passive bounded original-JSON text-edit normalization and strict bidirectional UTF-8-byte/UTF-16 source positions; preserves nullable wire versions without filesystem or execution authority ([reviewed rename](../reference/editor.md#reviewed-symbol-rename)). |
| `lsp/lspaction/` | Passive bounded original-JSON literal-action parsing and edit-only resolve comparison; preserves opaque data and unsupported rows without provider, URI, source or mutation authority ([manual code actions](../reference/editor.md#manual-code-actions)). |
| `lsp/lspnav/` | Passive bounded original-JSON Location/LocationLink and DocumentHighlight normalization with distinct null/empty answers; preserves ranges/order/URI data without file-read or target-freshness authority ([qualified navigation](../reference/editor.md#qualified-location-navigation), [occurrences](../reference/editor.md#occurrences-of-the-symbol-at-the-caret)). |
| `lsp/lspinlay/` | Passive bounded original-JSON inlay parsing and tooltip-only resolve comparison; original opaque data and inert adjuncts carry no source, navigation, mutation or execution authority ([inlay hints](../reference/editor.md#read-only-inlay-hints)). |
| `lsp/lspcompletion/` | Passive bounded original completion parsing, documentation/detail-only resolve comparison and one strict initial-primary-edit/snippet normalizer; no provider, source mutation or execution authority ([completion documentation](../reference/editor.md#completion-documentation-and-original-insertion)). |
| `workspace/livedoc/reviewed_edit.go`, `workspace/livedoc/lsp_reviewed_edit.go` | Immutable canonical language-edit review, source/provider/context/native preconditions, non-agent safety reference and durable original mutation outcome; FileOps remains the only disk writer. |
| `workspace/livedoc/lsp_code_action.go`, `workspace/langserver/code_action_request.go` | Bounded original action-set ownership, source-byte selection, synchronized provider/context fencing and edit-only review composition; no action execution or second mutation writer. |
| `workspace/livedoc/lsp_highlight.go`, `lsp/lspclient/lsp_highlight.go`, `core/lsp_highlight.go` | Occurrences of the symbol at a caret: static-provider bridge, strict source-fitted ranges and the same semantic fence as navigation; presentation evidence only. |
| `workspace/livedoc/lsp_navigation.go`, `lsp/lspclient/lsp_navigation.go`, `core/lsp_navigation.go` | One qualified navigation request/negative-answer family, raw synchronized-provider bridge, strict URI/range policy and explicit selected-source observation; shell-port commands never confer target-version, execution or edit authority. |
| `workspace/livedoc/lsp_inlay*.go`, `lsp/lspclient/lsp_inlay.go`, `core/lsp_inlay.go` | Canonical visible-range read evidence, exact owner/view/sequence retention and original tooltip-only observation; separate feature epoch, cancellation and bounded expiry. No hint edit, command or label-location execution. |
| `workspace/livedoc/lsp_completion*.go`, `lsp/lspclient/lsp_completion.go`, `core/lsp_completion.go` | Original completion-set authority, source/provider/context/feature fencing, passive selected-row resolve and exact initial-edit acceptance preflight; view release, bounds and expiry, never a second text writer. |
| `workspace/livedoc/reviewed_edit_safety.go`, `core/history_safety.go` | Original-journal and selected-preimage evidence verification for native human retention decisions; core receipts and Store-owned atomic append-only audit/pin transitions, not a second file writer. |
| `text/snippet/` | Bounded passive numeric completion parser/validator; neutral expanded-primary byte plans, no editor state, environment or execution authority ([numeric snippets](../reference/editor.md#numeric-completion-snippets)). |
| `internal/terminalvt/` | libghostty-vt parsing and protocol encoding for in-app terminals. |
| `internal/clipboard/`, `internal/logger/`, `text/jsonrepair/` | Platform clipboard, structured logging, streamed-JSON repair. |

## Terminal UI (`tui/`)

| Package | Owns |
|---|---|
| `tui/viewstate/`, `tui/placenav/` | Private workspace layout records, ordered saves, and bounded Back/Forward state; App binds these to live panes. |
| `tui/viewmodel/` | The Bubble Tea `App`: presentation state, root Host, key/mouse dispatch, shell geometry ([shell host](shell-host.md)). |
| `tui/startup/` | Detached native introduction and project selection before workspace attachment. Uses the shared folder picker and request-owned startup services. |
| `tui/ui/` | The native component system: Host, Form, List, Tabs, TextArea/TextField, ScrollbarControl, WindowFrame. |
| `tui/screens/` | One package per retained screen (`shellchat`, `shelleditor`, `shelltree`, `shellheader`, `shellfooter`, pickers, decks). |
| `tui/screens/codeactions/` | Read-only manual action list/detail, complete literal/provenance reading, native safe-default buttons and explicit preview intents; no RPC or mutation authority. |
| `tui/screens/inlay/` | Native read-only hint list/detail with escaped bounded original-JSON previews and explicit tooltip Resolve/Back/Close intents; no provider, file or editor I/O. |
| `tui/screens/completion/` | One native List/Scrollbar and passive read-only selected-row TextArea, responsive adjacent/stacked layout, exact row intents and inert text; no provider, file or editor effects. |
| `tui/chatprojection/` | Generation-keyed chat row snapshots, activity strip, tool rows. |
| `tui/editor/` | Editor engine: PieceTable buffer, cursor, selection, undo, rendering, search. |
| `tui/input/` | Chat composer: attachments, large pastes, history recall. |
| `tui/filetree/` | File tree model and row painter. |
| `tui/fileicons/` | File-type glyph catalogue and terminal font preference. Tree rows and native file labels share the same lookups, without filesystem reads. |
| `tui/screens/agentrail/` | Right-hand rail of the agent programs and of the accounts with a plan. Shows a logo or initial and an overflow button. `tui/viewmodel/agent_rail.go` supplies accounts, visibility and actions. This is separate from the Agents list on the left. |
| `tui/screens/settingspages/` | Settings pages. |
| `tui/screens/remotes/` | The Remote guides: **Add a computer** (pairing link and comparison) and **Pair a device** (link, QR code and requests). `tui/viewmodel/remote_guide.go` mounts the window; `remotes.go` and `remote_host.go` own the decisions in both the window and the compact page. |
| `tui/window/`, `tui/wm/` | Main-pane tab groups and split tree; floating window manager. |
| `tui/cell/`, `tui/surface/`, `tui/compositor/` | Cells, surfaces and compositing ([compositing engine](compositing-engine.md)). |
| `tui/rendering/` | Width profile, Markdown, syntax styles, ANSI bridging. |
| `tui/bidi/` | Right-to-left arrangement: UAX #9 paragraphs and display lines, Arabic joined forms, column maps, caret stepping and the process-wide policy ([bidi](../reference/bidi.md)). |
| `tui/theme/` | Themes and design tokens; the only place for hard-coded hex. |
| `tui/termview/` | Terminal scrollback, selection and copy projection. |
| `tui/hostterm/` | Terminal for a TUI that a hosted browser shell runs: size, pictures, clipboard, notifications and sound go over `internal/termstream` to the paired page. |
| `tui/voicecall/` | One voice activity of the shell: the voice stream, the sound devices, interruptions and the hand-off of what the person said ([voice](../reference/voice.md)). |
| `tui/tools/` | Tool-result presentation helpers. |
| `tui/screens/perfdash/` | Performance presentation: sections (including Resources), charts, owner tables and Save report, consuming canonical `internal/perfdata/` findings and its Markdown report writer. |
| `tui/screens/markdownview/` | Markdown, Typst and SVG tabs: view switcher, split scrolling and SVG worker. |
| `text/mdsyntax/`, `tui/screens/markdownlive/`, `tui/textsource/` | Incremental syntax, live layout and edits against the editor or a paged window. |
| `tui/largetext/`, `tui/screens/largeview/`, `tui/viewmodel/large_files.go` | Paged text, search, undo and streaming save through the core. |
| `tui/imagepreview/`, `tui/viewmodel/pictures.go` | Bounded image preparation, source policy and lifecycle for [rich content](../reference/rich-content.md). |
| `tui/recolor/` | Document colors on dark themes: Dark Reader's filter, dynamic color roles and image analysis, anchored to the theme, with the photograph and white-backdrop choices ([document colors](../reference/rich-content.md#document-colors)). No UI state. |
| `tui/scene3d/` | 3D scenes (meshes, line sets, point sets), bounded OBJ, STL, PLY, OFF, 3MF, PCD, LAS, XYZ, glTF 2.0 (JSON and GLB, with buffer files read through a caller's `ReadResource` that never leaves the model's folder) and Plotly loaders, the orbit camera and the software renderer that draws a frame as pixels or cells. No UI state. |
| `tui/screens/notebookview/`, `tui/viewmodel/notebook_view.go` | The notebook cell view of an `.ipynb` editor tab: command and edit modes, cell operations, kernel attach and event polling on workers, outputs with pictures and embedded 3D figures. Cell changes are written back to the editor as minimal edits ([notebook files](../reference/main-view-panes.md#notebook-files)). |
| `tui/screens/sceneview/`, `tui/viewmodel/model_files.go`, `tui/viewmodel/model_reload.go` | The interactive 3D pane (pointer and key camera control, viewer toolbar, one frame worker per pane that posts owner- and generation-tagged frames) and the read-only `model:` file tabs that mount it and reload it, with the same camera, when the project watcher reports a change to the model or its buffer files ([3D model files](../reference/main-view-panes.md#3d-model-files)). |
| `tui/pdfdoc/` | The PDF engine: PDFium compiled to WebAssembly and run in wazero, with a pool of instances, documents read through a `Source` (a local file or the core's version-checked file ranges), page tiles, text with character boxes, find, links, the outline and page labels. No UI state. |
| `tui/screens/pdfview/`, `tui/viewmodel/pdf_files.go` | The PDF page view (tile layout, text reflow, scroll and zoom, tile workers that post owner- and generation-tagged results, find, selection, links, contents, password) and the read-only `pdf:` file tabs that mount it and reopen it at the same place when the project watcher reports a change ([PDF files](../reference/main-view-panes.md#pdf-files)). |
| `tui/perf/`, `tui/uitest/` | Perf logging and the UI test harness. |
| `internal/console/` | Console setup before the program starts (the UTF-8 code page on Windows). |

## Vendored replacements (`third_party/`)

`bubbletea`, `xansi`, `ultraviolet` carry the shared width profile
([terminal width](../reference/terminal-width.md)); `bubbletea` also owns the
host BiDi mode handshake and `typesetting` pins go-text's UAX #9 and HarfBuzz's
Arabic joining data ([bidi](../reference/bidi.md)); `powernap` carries the
non-blocking LSP transport hook; `jsonrpc2` retains original request/notification
params and atomic envelope validation ([fork provenance](../../third_party/jsonrpc2/CRUDE.md));
`fastwalk` is the internal directory walker. Each folder's `CRUDE.md` states
its upstream, base version, local changes and update steps.

The [AgentsView reader module](../../third_party/agentsview/CRUDE.md) reads
other agents' session files for [history import](../plans/stable-v1.md#gate-3-history-import),
through `agent/sessionimport`. The root module requires it with a local
replacement. The [extractor](../../scripts/agentsview/extract.py) publishes the
upstream parser package without the AgentsView app or archive and applies
Crude's patches. Change the extraction inputs, not the generated copy.

`bubbletea` also exposes a narrow `WithPanicHandler` observation hook in both
existing recovery paths. Crude writes the original panic and stack before
terminal cleanup; the framework keeps its normal restoration and error outcome.
`modernc-libc` and `modernc-memory` retain the complete pinned upstream modules
for the existing SQLite driver. Their narrow Windows call-adapter patches remove
temporary syscall argument slices without changing database formats, WAL,
durability, locking or allocator ownership. Versions and all non-Windows source
remain upstream-identical; provenance, local differences and pointer-lifetime
rules are in their [libc](../../third_party/modernc-libc/CRUDE.md) and
[memory](../../third_party/modernc-memory/CRUDE.md) notes.
Do not drop a `go.mod` replace without reading the owning reference.

## Key files

### `tui/viewmodel/`

| File | Role |
|---|---|
| `app.go` | App struct and construction. App holds one field per feature plus shell-wide routing, focus, presentation and frame state |
| `<feature>_feature.go` | One struct per feature (for example `gitFeature`, `panesFeature`, `problemsFeature`) that owns the feature's shell state. A method whose only state is that struct is its method. Do not add an App field that belongs to one feature |
| `update.go` | `tea.Model.Update` and message dispatch |
| `reviewed_edit_dialog.go`, `lsp_code_actions.go` | One shared immutable rename/action review and receipt owner, composed with an invocation-bound native manual action chooser |
| `lsp_navigation.go` | One qualified location invocation/chooser and strict selected-target async landing, shared by the editor's definition/type/implementation/reference actions |
| `lsp_highlight.go` | The focused editor's resting-caret occurrence question: one owned request, exact source/caret/provider fences, quiet failure |
| `lsp_inlay*.go` | Debounced per-visible-editor inlay owner, local show/hide/refresh and native original-row/tooltip inspector; source coordinates remain authoritative |
| `lsp_completion.go` | One canonical invocation/chooser and selected-row documentation reader; initial-edit preflight, original-context publication barrier and editor-owned acceptance |
| `view.go` | `tea.Model.View` and the frame pipeline |
| `shell_root.go`, `layout.go` | Root shell composite and geometry |
| `keyboard.go`, `mouse.go`, `popup_mouse.go` | Key and pointer dispatch |
| `main_panes.go`, `tab_bar.go`, `agent_tabs.go`, `editor_tabs.go` | Main-pane groups and tab lifecycle |
| `floating_panes.go`, `panel_placement.go` | Pane windows (floating tab groups) and dock/tab/window placement of workspace surfaces ([main view panes](../reference/main-view-panes.md#pane-windows)) |
| `git_sync.go` | Git fetch/pull/push/merge commands, results and the merge resolver lifecycle |
| `agent_events.go`, `agent_view.go` | Agent event presentation and shell-local agent visibility |
| `focus.go`, `focus_stack.go` | Shell-owned focus targets and LIFO |
| `session_selection.go` | Shell-selected session/model and owner-fenced settings results |
| `workspace_switch_lifecycle.go` | Workspace-switch generation boundary |
| `control_diagnostics.go` | Exact-shell on-demand metric/connection reads with joined client-I/O work and stale completion rejection |
| `frame_scheduler.go` | Presentation coalescing (16 ms deadline) |
| `git_snapshot.go` | Silent Git snapshot reconciliation |
| `slash_commands.go`, `command_palette.go` | Slash commands and palette |
| `desktop_notices.go` | Shell presence reports and the desktop-notification policy: news, settle, banner or quiet update, withdraw, click |

### `workspace/`
| File | Role |
|---|---|
| `workspace.go` | Workspace struct (composition root: managers + references) |
| `eventbus/`, `messages.go` | Neutral single-sink `eventbus.Bus` with its bounded log, and the messages the workspace sends through it |
| `subpane/` | Inline child-agent and thinking panes with their canonical messages and compact scroll |
| `agentstate/` | Agent inventory, callback-free event reducer, neutral effects, and snapshots. The workspace owns event admission and the shell owns presentation. |
| `session.go` | Exact session backend, references, settings and usage projection |
| `agent_status_events.go` | Accepted-event status reduction |
| `transcript/conversation.go` | Canonical live message store (Conversation/Message) |
| `langserver/manager.go`, `langserver/probe.go` | Connections, diagnostics cache, editor and probe document holders, and agent code-intelligence probes |
| `gitrepo/status.go`, `gitrepo/remote.go`, `gitrepo/conflicts.go` | Git process boundary, remote operations, merge state, and conflict resolution |
| `promptrefs/promptrefs.go`, `promptrefs/content.go` | Session-owned references, attachment import and checked content changes |
| `fileops/` | `fileops.Service`: every filesystem mutation, transactional and reviewed multi-file edits |
| `project_search.go` | ProjectSearchService (Find in Files execution) |
| `view_data.go` | Presentation-neutral view data seams (TreeRowView, TabView, StatusView) |
| `bootstrap.go` | Session create/resume/delete, launcher flows |
| `db.go`, `projectstore/projectstore.go` | Open workspace DB and cold catalog paths under `<CRUDE_HOME>/.crude/workspaces/<hash>/` |

### `tui/editor/`
| File | Role |
|---|---|
| `editor.go` | Editor struct (cursor, scroll, undo, selection, buffer view) |
| `buffer.go` | PieceTable (text data) |
| `buffer_manager.go` | Buffer + BufferManager (shared buffers across tabs) |
| `events.go` | Editor event handling |
| `render.go` | Editor rendering (syntax highlighting, diagnostics, search) |
| `search.go` | SearchState, SearchMatch, find/replace operations |
| `movement.go` | Cursor movement |
| `edit.go` | Edit operations |
| `selection.go` | Selection state |

### `agent/prompt/`
| File | Role |
|---|---|
| `build.go` | Canonical root/child prompt assembly and escaped profile/identity overlays |
| `contracts.go` | Shared behavioral, tool, planning, memory, and project-guidance contracts |
| `compaction.go` | Compaction stages, extraction requests, source fragments, manifests, and checkpoint envelope |
| `environment.go` | Stable environment projection and XML escaping |
| `guidance.go` | Complete `AGENTS.md`/`CLAUDE.md`/`SOUL.md` discovery, precedence, hashing, and bounded source representation |
| `guidance_compile.go` | Oversized-guidance compiler/verifier requests and compiled projection |
| `memory.go` | Memory extraction/consolidation instructions and prompt data envelopes |
| `permission.go` | No-tools permission-review policy and narrowing overlay |
| `runtime.go` | Turn context, continuity, plan (including drift notices), memory recall, diagnostics, delegation, and wake projections |

## Data locations

All Crude data lives under `buildinfo.Home` (the user's home directory unless
`CRUDE_HOME` is set), in `buildinfo.DataDir()` — `.crude` for normal builds,
`.crude-beta` for beta builds:

| Path | Contents |
|---|---|
| `.crude/config.json` | Application settings and app-global catalogs |
| `.crude/workspaces/<hash>/workspace.db` | Workspace settings overlay, memory, collaboration, references |
| `.crude/workspaces/<hash>/local-history/` | Immutable Local History objects, manifests and plans |
| `.crude/workspaces/<hash>/sessions/<id>.db` | One SQLite database per session |
| `.crude/workspaces/<hash>/sessions/<id>/` | Session-owned files (temporary directory, attachments, child-agent data) |
| `.crude/corewire/core.sock` | The per-user core socket |
| `.crude/notifications/icon.png` | The icon that desktop notifications show (written by the shell) |
| `.crude/bin/crude-core-<build-id>` | The staged, immutable core executable |
| `.crude/crashes/tui-<time>-<pid>-<nonce>.log` | Private synchronous TUI crash reports |
| `.crude/crashes/core-<time>-<pid>-<nonce>.log` | Private synchronous core crash reports on that core's host |
