# Core client protocol

> Status: Current — protocol v2 carriers, retained sessions, typed commands and pushed replicas.

Normal `crude` startup uses `app.ConnectCore` and `core/shellport/remote.Attach`.
The per-user core owns runtime workspaces/sessions, configuration/accounts,
catalogs and prompt history; independently rendered shells detach without stopping
peer execution. The explicit exception is [Incognito](session-commands.md#incognito-incognito):
`session.incognito` checks the creating client and epoch, reserves the empty
root and registers cleanup before publishing the flag. **New incognito chat**
sends `session.new` with `incognito`: the core turns Incognito on in the same
open, before it publishes the new root, so no shell sees it as saved. If the cleanup marker cannot be written, the open fails instead of starting a saved chat. Only the loss of the
current carrier ends these sessions immediately, not a delayed close of a
superseded carrier. The reconnect grace still protects ordinary sessions.

`--core [--server] [--core-grace d]`, `--core-status` and
`--core-stop [--force]` are implemented. There is no direct
in-process interactive CLI fallback. Connected startup is not universal resource migration or proof of uninterrupted
work after a core crash. Validation and release evidence live in the active plans,
not in a wire-version compatibility promise.

`agent.review` sets the session tree's live Auto Review override (on, off or
inherit), leaves YOLO and wakes waiting permission checks. It cannot enable
YOLO. `agent.child_connection` resolves a child in the named session at the
captured turn generation. It uses the parent-checked connection path. Both
are journaled worker operations. Shells render the published review choice
and pending child connection, not an optimistic local edit.

Same-build startup publishes one immutable staged executable under the data
directory using atomic no-replace hard-link publication. Concurrent losers never
replace the inode another shell is executing. Verify a closed candidate against
the selected full digest before publishing it. Verify an existing winner against
that same digest before reuse. Staging and the owner record use the process's
native image digest; the build ID is only its filename prefix. Unsupported
hard-link filesystems and invalid image type, mode or bytes fail explicitly.
All staged images are currently retained: Unix unlink success cannot prove that a
core, helper or concurrent starter no longer needs an image. Disk use can therefore
grow across builds; there is no automatic liveness-based pruning.

## Saved data update

Format 9 adds explicit root name provenance, a pin, and an optional program
title to the workspace registry. The update recognizes only the frozen
format-8 name pool. Old names that could have been allocated are ambiguous
and count as generated; explicit root renames always count as chosen.

Before admitting shells, the core surveys session, workspace and Local History
databases, including deleted workspaces and retained execution history. A
standalone session database that is empty or that SQLite identifies as corrupt
or not a database isolates that root and all its subagents. The survey checks
the entire family before migrating any member. `sessiondb.Damage` protects the
family until core shutdown. The next startup checks it again. The registry
keeps the saved row and marks it `Damaged`. `session_damaged` is not a missing
session and never authorizes a replacement. A retention check that needs the
unavailable records cannot infer that a checkout is unused.

Unknown layouts, newer formats, access errors, failed migrations and unreadable
shared databases still block startup. A shell can follow measured progress or
retry after freeing space. `DataUpdateBlocked` names the first file and gives
recovery instructions. The backup folder is shown when the update created one;
a failed survey does not imply that a backup exists.
Noninteractive clients wait for the same result. If the work finishes before a shell
connects, only an explicit `TakeDataUpdate` startup inspection consumes the final report.

The updater follows [Chromium’s versioned metadata](https://chromium.googlesource.com/chromium/src/+/main/sql/meta_table.h)
and [Signal Desktop’s ordered updates](https://github.com/signalapp/Signal-Desktop/tree/main/ts/sql).
It uses the [SQLite Online Backup API](https://www.sqlite.org/backup.html) to copy committed
pages into an exclusive destination under `backups/`, not a file copy that could miss WAL data.
Each database gets a checked backup and one transaction for all steps and its version stamp.
Local History holds its capture/pruning lock while it verifies manifests and changes the index.
A restart skips committed files and retries unfinished ones without replacing an older backup.
To recover an old database, stop the core, keep the current database and its sidecars together,
and restore the backup to the same relative path in a separate profile with the matching Crude version.
Keep the associated reference files and Local History objects with that profile.

## Startup before workspace attachment

The connected core can serve startup without a workspace attachment. Opening the
proposed project transfers this session to the workspace. Closing the chooser
cannot close the transferred session. A different folder keeps its own root-scoped
client identity and does not borrow the proposed folder's attachment.
If a read discovers that the session ended, `startup.inspect`, `.browse` and
`.catalog` can redial the selected host and repeat that exact read once. The
original cancellation still applies. Never replay a save or folder creation.
The application owns profile metadata and saves through the existing settings owner.
`tui/startup/` owns the detached introduction and project-selection screen.
The startup chooser retains the single introduction-save reply until handoff,
even if the picker closes before the UI receives it. An already received
reply takes precedence over an expired wait.
The current project layout, settings, and services remain unchanged.

`workspace/folderkind` identifies the native home, personal and volume-root
folders by directory identity, not name. `startup.inspect` resolves the launch
path on the selected core. An implicit launch there shows the chooser. Detached
browsing does not construct an actor, services, database, session or terminal.
**New workspace** opens the picker. The picker confirms its highlighted folder,
or its current folder without a highlight. Its confirmation is **Open Workspace**;
it opens an existing folder, including when switching from an attached shell.

`workspace.attach` rechecks the folder before the factory runs. A top-level root
requires `entry.explicit`; a plain working-directory attach receives
`project_folder_required`. Picker confirmation, a previous workspace, `--workspace`
and a positional path are explicit. Invalid directories remain errors. Optional
personal-folder metadata failures do not block unrelated folders. A different
choice cancels an original startup resume. A remote connection uses the selected host's paths.
`startup.browse` and `client_files.browse_external` carry the selected host's
assigned drive roots with its directory entries. The picker offers them without
probing every drive. **New Folder** inserts the name field under the selected
parent. Cancel returns to the same selection and ranked search.

For `crude PATH`, `startup.inspect` also accepts a regular file or a missing leaf
under an existing parent. It returns the canonical parent and the selected file.
`--workspace` remains directory-only. A missing leaf opens as a named, unwritten
buffer; manual Save checks the absent preimage and creates the file. A dangling
link, special file, missing parent or path spelled as a directory is not a
new file. The admitted filename is opened independently of the shell's
saved-pane path limit. Its missing-leaf status applies to that open only.
Core paths keep their host volume: `C:/` is a root, and `//server/share` is
one volume. A POSIX filename can contain a literal backslash.

`entry.file_only` describes demand, not a new workspace identity. The core uses
one actor per canonical parent. If only a file has requested it, language
servers stay off. A project attachment promotes that actor in place and restores
its effective project settings without restarting the core. Project demand
lasts for the retained actor, including work that outlives its shells. A file
attachment to that actor never stops or starts project services for its own
open document. A project view of the same document can use them as usual. A
file shell can send `workspace.open_folder` for its current attachment. This
uses the same project demand and enrolls that owner's existing buffers with
their current text; it does not detach, save, or change peer document owners.
Reconnect and [checkpoint handover](core-restart.md) use the acknowledged
entry intent. A different-workspace switch opens in project mode.
See [workspace settings](settings.md#workspace-entry-defaults).

A top-level actor first watches the root and each directory for which a shell
loads a listing. This includes cached collapsed rows; detach releases that
shell's directory interests. On reconnect the shell refreshes every loaded
listing, including collapsed ones, without reading unopened subtrees. On
Windows one recursive root handle supplies the listed folders and open
project documents. It needs no traversal or descendant handles. The tree
receives only changes in its scope. `filewatch.Listings` owns these
interests and compares each listed folder with the disk, so a lost notification
delays a row and never hides it; see [files on disk](file-sync.md).
Find in Files and Go to File scan on explicit requests, not at attach. No
project-wide language discovery, directory walk or text-index build runs by
default. An explicit request for indexed content or enabling language
servers starts project-wide observation; only a content query starts the text
index in a top-level folder. The scoped watch serves listings through takeover.
A pinned directory handle prevents a replacement from inheriting coverage.
Pinning and checking for a Windows deletion do not require access to list
the directory. Actual scans and native watches still require that access.
If a subtree denies access, the watcher continues with readable siblings and
retries the excluded branches. Status identifies the affected folder. Ranking
remains usable; neither the index nor project diagnostics claim full coverage
while folders are missing. Reopen the workspace after its root is replaced.

`files.search` and `files.replace_plan` use the same ordered hit list.
Hits on the same path and line can refer to an earlier identical line instead
of copying its text once per match. A receiver validates each reference and
restores the full line before display or replacement checks. Empty lines,
match positions, ranking and selection order are preserved. Exact hits use
their start and end coordinates. A multiline hit also carries a SHA-256
digest of the matched text. Replace checks the entire decoded span, not just
the first displayed line. Only fuzzy text needs sparse rune positions.
The reply checks the packed paths, text and minimum position bytes before
allocating its wire buffer. A conservative codec estimate alone cannot
reject a reply. The actual encoded length still determines whether it fits.

| Operation | Contract |
|---|---|
| `startup.inspect` | Return the resolved folder, optional positional file, chooser requirement, introduction eligibility, theme, profile choices, issues, and relevant previous-workspace metadata. No workspace creation. |
| `startup.browse` | Read directory-only pages from a requested path. Offsets count raw entries, including files. |
| `startup.catalog` | Discover directories for an explicit, non-empty picker query. Request-owned work reads no file contents. |
| `startup.history.browse`, `.folders` | Read the core's cached foreign sessions and folders before attaching a workspace. The same index serves attached history requests. |
| `startup.history.refresh` | Refresh the metadata cache from local files and application accounts. Do not start a program or open a project. |
| `startup.create_folder` | Create exactly one named child of an existing browsed directory on the core host, without attaching a workspace. The opened parent anchors the operation; names cannot escape it, existing entries are never overwritten, and the request has a durable receipt. An uncertain outcome is not replayed. |
| `startup.save` | Save only the two application-owned onboarding choices through sparse field edits. |
| `startup.onboarding` | Read committed application settings and redacted accounts from the selected core. |

| Startup boundary | Limit or policy |
|---|---|
| Directory read batch | 128 raw entries |
| Browse page | 512 returned directories |
| Browse scan | 100,000 raw entries per request, including skipped offsets |
| Search catalog | 10,000 visited entries and 2 MiB of accounted path storage |
| Detached picker retention | 4,096 directory entries across retained browsing rows |
| Detached UI request | 20-second deadline with cancellation and owner checks |

Browse offsets are best-effort cursors, not filesystem snapshots.
Limit results show an explicit notice and preserve more-specific path navigation.
Directory symlinks remain browsable, but catalog discovery does not follow them.
The catalog skips dependency, build, Git, and Crude data directories.
Shutdown cancels and joins started startup requests before attachment.
The same folder-creation operation is available from an attached shell for
workspace destinations outside its current project. Successful creation browses
the new directory; it does not attach or bypass workspace-switch confirmation.
These bounds do not establish native Windows or distinct-host acceptance.

See [settings](settings.md#first-use-profile-choices-and-ai-setup) for introduction and AI setup behavior.
See [shared folder-picker movement](interaction-matrix.md#shared-folder-picker-movement) for input behavior.

## The unit of the core

A shell starts the core detached, but on Linux the core stays in the systemd unit
of the terminal. When the memory runs out, the kernel stops one process. systemd
then stops all others in the unit of that process (`OOMPolicy=stop`, the default),
so one large build ended the terminal, the core and every session. The core
therefore moves to a scope of its own, `app-crude-core-<pid>.scope`, that
continues (`app.ownScope`). It does so before it starts a command: commands,
language servers and terminals are in the same scope.

The core stays where it is as a service that systemd started, without a user
service manager, and in a login session outside that manager, such as SSH without
one: the manager ends with the last login, and the core must not. A failure to
move is a warning in core.log. `TestCoreLeavesTheUnitOfItsTerminal` moves a real
core.

## Ownership and attachment

`core.Runtime` accepts an application-owned workspace factory and private SQLite
receipt journal. Concurrent creation converges on one actor per canonical project.
Actors admit commands and agent events, immediately reduce accepted text and
workspace state, and publish revisioned changes. Presentation pacing never holds
accepted tokens in a second 100 ms mutation buffer. Resource I/O is prepared or
performed off the actor where required and completed under owner fences.
Workspace publication arms a 16 ms one-shot only when accepted facts become
pending, coalesces the burst, and disarms after publishing. Retained idle actors
do not run a periodic publication clock; accepted mutations and state-topic
source-generation fences remain immediate and independent of presentation.

An attach from a shell on the same computer (an unauthenticated local
connection) carries that shell's environment
(`AttachRequest.Environment`, at most 4,096 entries and 1 MiB). The core refuses
an environment from any other connection. It keeps the environment of the most
recent successful local attach per workspace in memory only, as the base of new
terminals; it is never persisted, logged, put in a receipt or shown in
diagnostics, and detaching keeps it. See
[terminal environment](in-app-terminals.md#terminal-environment).

Passive LSP reads use the actor's existing bounded, cancellable, joined job
admission independently of the file-effect lane. Hover, signatures, navigation,
completion, inlay inspection, semantic tokens, code-action discovery and selection
formatting cannot hold document edits behind a slow provider reply. Source/provider fences
reject obsolete evidence. Setup, lifecycle operations and reviewed effects retain
the ordered effect lane; unknown methods never opt themselves into a read path.
This does not bypass the shared 16-job admission bound or process governor.

`lsp.selection_formatting` returns a detached, source-qualified edit plan through
`core/coreprotocol/formatting.go`. It never writes text or disk. The requesting shell
fences its private selection and applies the plan through ordinary document edits;
there is no second canonical formatting writer or raw caller-supplied LSP route.

`lsp.semantic_tokens` returns a bounded, source- and provider-qualified token set;
`lsp.semantic_tokens_release` retires the requesting owner's private view. Both
use the passive read lane and do not write documents. The core owns delta bases,
source/legend validation and sequence tombstones, including when a release arrives
before its request. The shell installs only the exact matching source and context;
it never sends a raw provider result ID or makes its own canonical token set.

Before publishing a retained actor, its factory worker restores saved Notices
and initializes configured capability metadata. Neither requires a model session
or a shell to open Settings. Initialization never connects MCP, downloads skills
or replays tools; failures retain a usable shell and an explicit workspace notice.

The workspace also retains an idle
[project-artifact context owner](project-context.md). Explicit artifact
observation runs off the actor, while core file facts/resyncs synchronously
invalidate selected metadata without requiring a shell watcher. It is an initial
bounded observation foundation, not provider-configuration or complete-context
acceptance. Idle handover reserves it and refuses active or queued observation.

A retained session has an immutable client ID and attachment epoch. Every request is
bound to the negotiated owner; selecting another tab is not a change of owner.
`workspace.attach` installs a subscription and captures its snapshot at the actor
boundary. Explicit detach/session close removes subscriptions and document/terminal
attachment authority, not the retained workspace or its model sessions. Carrier
loss alone retains attachment authority during the resumable session grace period. Explicit runtime
close owns final shutdown. Connected workspace switches prepare the destination before
teardown of client-local resources, then replace only that shell attachment. A
failed destination leaves the old attachment usable; peers keep the old workspace.

Saved workspace deletion is an explicit core-host operation, never a client-side
directory move. `workspace.delete_preview` releases a retained workspace only
after its actor proves there are no attached views, in-flight operations, active
agents/commands/maintenance, or live terminals. Session admission is fenced before
retirement; the full watcher, resource-lane, session, collaboration, history and
database shutdown joins off the actor. Immutable directory review follows those
flushes, not before. Cancelling the dialog leaves saved data intact; a later
attachment constructs a fresh actor.

Attachment preparation, including factories which outlive a cancelled request,
and delete/Undo share the saved-storage identity boundary. Catalog metadata
readers retain a read lease until their actual SQL handles close, including
timeout unwinding; directory review/move excludes them. Preview tokens are exact
connection-owned, single-use, ten-minute reviews. A new review replaces only
that project's earlier token on this connection. The group holds one reviewed
preimage per project. Commit rechecks use and directory preimages. **Delete N**
requires a complete actionable preview. **Review each** can skip a blocked item.
After review, deletes run in order; an error stops the group. Undo restores
confirmed moves in reverse order. `workspace.delete_saved` moves the complete saved directory to recovery
without touching project files. `workspace.restore_deleted` never closes or
overwrites a replacement workspace. Both mutations have durable receipts; lost
acknowledgements expose **Check result**, which observes the original receipt
without repeating an effect. Blocked dialogs explain the owner/activity and next
action, offer **Review again**, and default to Cancel/Close. Other processes can
still hold files open; genuine OS failures preserve saved/recovery data and remain
explicit rather than triggering retries or stopping unrelated work.
Preimages exclude only regular SQLite derived SHM and empty WAL sidecars after
checking the database header. Nonempty WALs, journals and accepted later writes
remain protected preconditions; ordinary catalog reads do not invalidate consent.

Successful attachments record durable workspace access time off the actor loop,
including returns to retained actors. Both recent-workspace views sort this
metadata newest-first; session creation and background activity never reorder it.
Different-workspace UI navigation requires an exact-destination Cancel-default
confirmation before attachment preparation, followed by the existing dirty/draft
checks. A cancelled confirmation performs no destination I/O.

Snapshots are detached values, not service pointers, SQL handles, callbacks or
reflected Workspace calls. `coreclient.WorkspaceView` installs snapshots and
conversation deltas on the client's serialized UI thread, retaining surviving
session/node/conversation identities. Paint reads its local projection without
RPC, persistence or semantic event reduction. Acknowledged push subscriptions
deliver detached batches; there is no invalidation-then-fetch worker in normal
replication. `StartReplica` releases publication only after the shell sink is
ready. Update preflights and atomically installs each batch, then releases its ACK
and presents neutral effects. Pane renderers use the
canonical replica Conversation. Create/open are off-UI; pending root activation
waits for replica inventory and peer-created roots preserve editor focus.

## Ownership across core and shell

### Operational inspection

`core.performance.inspect` and `core.diagnostics.inspect` serve bounded immutable
pages before workspace attachment without constructing a workspace. They reuse
the process metrics registry and retained runtime/connection/topic owners.
Semantic agent/MCP callers use the existing control gateway's Read descriptors;
core-owned diagnostic reads do not wait behind the workspace actor they inspect.
Their authorization still rechecks the exact native run/root session or immutable
external launch grant. Current-workspace capacities are read on their actor with
bounded waits and explicit partial evidence. See [diagnostic retrieval](control-contract.md#on-demand-diagnostics).

`core.status` preserves its successful per-workspace observations alongside
`partial` and per-workspace `observation_error` facts. Internal Status callers
still receive the inspection error; unknown workspace work is busy for lifetime
decisions. Shutdown reservation remains fail-closed and separate from diagnostic
partial success. Topic diagnostics copy metadata at existing send/applied-ACK,
reset and publication boundaries, never read live encoder state or own another
cursor. Normal replication is unchanged.

### Presentation ownership

Closing a shell detaches it; it never closes sessions or the retained workspace,
and server mode retains work with zero shells. Never attach multiple Apps to one
mutable Workspace.

- `App` owns selected session, model display alias and focus; `Workspace` has no
  active session. Lifecycle, backend lookup and hydration require explicit session
  IDs. `NewAgentSession`/`OpenAgentSession` return identities without selecting a
  shell; opening an already-live session reuses its backend.
- `App.AgentView` owns selected agent and exact-node tab visibility. AgentManager
  owns inventory only; no shared Hidden/active field may return. Width-dependent
  thinking panes are reversible shell projections of the canonical thought, not
  another Conversation or a core ThinkingPaneID. Each owner uses its own retained
  geometry and session latch; promotion never rewrites shared transcript content.
- `eventbus.Bus` accepts a neutral `eventbus.Sink`; the TUI owns the concrete program
  adapter. It remains synchronous single-sink ingress, not a queued/replayable
  subscription stream. Its debug log is not delivery or durable evidence.
- `Workspace.ApplyAgentEvent` owns semantic inventory, conversation, prompt,
  status and request-keyed usage reduction; `AgentState.ApplyEvent` returns neutral
  effects. Root registration and cold hydration install retained canonical state,
  never a one-shot client tail. Snapshot messages detach nested attribution and
  references. Core actors now own semantic ingress/ticks; connected shells install
  immutable deltas on Update and present accepted effects without reducing again.
  `workspace/` must not import Bubble Tea or TUI rendering.
- `lsp/lspclient/` owns the nonvisual LSP transport. Workspace installs its default
  runtime without TUI construction. Shared documents own didOpen/didChange/save;
  exact per-client views release only their own LSP interest. Detach never stops a
  peer's language server or replaces canonical text with shell-provided bytes.
- The new `core/` path owns retained workspace actors, atomic snapshot/subscription
  admission, bounded resource workers, durable mutation receipts and private framed
  client transport. `coreclient.WorkspaceView` is a detached read mirror, never a
  fake Workspace containing runtime services. `core/shellport/remote` is the only CLI
  runtime path; `shellport.Local` remains core/test infrastructure. Read
  `docs/reference/core-client-protocol.md` before extending it. Another
  computer's core is reached only over its paired HTTPS link; remote paths stay
  in frames. Transport choice does not establish native-platform, distinct-host or
  resource-efficiency acceptance.
- Retained core creation hydrates Notices and initializes capability metadata on
  its factory worker before actor publication, never from shell startup or a
  model session. Passive capability observations bypass long settings operations;
  editable settings reads remain ordered after preceding saves. Explicit refresh sequence plus
  workspace generation fences stale cancellations. Terminal create receipts mount
  exact returned identity before inventory; Notices→Terminals must repaint.
- `terminalruntime.Service` now owns the one `terminalvt` parser and reply source
  before PTY reads start in the retained core. `shellterm`
  consumes immutable rows and typed asynchronous intents; `termview` owns local
  scroll/selection/wrapping-aware copy. Never restore a second shell parser or raw
  reply-capable output feed. Input/resize use exact controller leases and ordered
  queues; OSC clipboard text is an explicit controller-local copy offer. Placement
  is shell-local. Detach revokes authority, not the PTY.
  Historical row requests carry the exact history epoch/base and desired recovery
  viewport through the same typed method; eviction displacement and the complete
  detached page are resolved under the terminal service's serialization. Shells
  atomically commit complete desired viewports, not an active-grid clear followed
  by a competing history refill. See [in-app terminals](in-app-terminals.md).
- `livedoc.Service` and the editor's shared-document adapter provide
  revision-fenced live text, safe pending edits and author-specific undo. The
  connected product editors use that authority for every open/edit/undo/save;
  shell PieceTables are optimistic projections with private cursors and no source
  watcher. SQLite current-format checkpoints plus revision-fenced operation deltas
  and exact receipts commit before accepted edits; cold recovery is passive.
  Stable document IDs survive durable file/directory relocation. Core file
  watchers publish ordered file facts and the exact diagnostic IDs they revoke.
  The shell retires those IDs without waiting for a later diagnostic read.
  Per-open document topics push
  canonical revision operations/savepoints. Explicit shell reads/transfers use
  typed commands or bulk streams.
  A `disk_full` fault preserves a known storage failure across hosts. The
  shell shows the cause and next step without parsing the host’s error text.
  Lost edit/save/format outcomes are recovered by sending the same request
  identity again; the core returns its recorded receipt or admits a request
  that never arrived once, so no effect runs twice. Native conflict decisions default to Keep; explicit Discard backs up
  private work and never overwrites collaborators. `document.snapshot_save`
  is checked disk infrastructure, not another live-text authority. `clientstate`
  persists private composers and unresolved editor evidence with profile locks,
  epochs and CAS; old data requires backed-up manual alignment outside product
  code. Prompt history has one core writer. Invocation account/model/provider/key
  selectors are captured per new/cold session, not application defaults; keys are
  write-only ephemeral and `--system` extends the canonical profile overlay.

## Wire format and bounded delivery

A stream that has consumed the peer’s FIN and sent its own has completed both
directions. Releasing its handle must not replace data or a FIN still in flight
with a reset. In particular, the SDK reads EOF to confirm release of a result. An unfinished stream can still be cancelled to
interrupt a blocked reader or writer.

Protocol v2 uses generated MessagePack tuple codecs from the Go types, not JSON
frame envelopes or a second handwritten schema. A uvarint byte length bounds each
application message; a role/header value is followed directly by its typed value.
Generated decoders bound collection counts against available bytes before
allocation, validate tuple shapes, and reject malformed or trailing data. JSON
required by an external contract remains a typed leaf, not the transport envelope.
Original provider rename JSON stays within the core transport/normalizer boundary;
only the detached reviewed-edit evidence crosses to the shell.
`Hello.Schema` must exactly equal `coreprotocol.Schema`, and `Hello.Build` must
exactly equal `buildinfo.ProtocolBuild`. Incompatible peers are refused before
application traffic, not adapted.

The schema fingerprint includes the generated codecs and the exact runtime
primitive bytes. Runtime paths use slash directory separators in the fingerprint
on every host; native path separators do not change wire identity.

The build cohort is a full 64-hex SHA-256 of platform-independent production
source, not the native image ID. `tools/wiregen/` includes all platform/tag
alternatives, checked-in local forks, embedded assets, prompt templates, module
manifests, generated codecs and native dependency pins; it does not hash local
native archives or executable bytes. Supported builds use the canonical cgo/native
profile. `.gitattributes` normalizes known text formats to LF and preserves
unlisted files byte-for-byte, including arbitrary embedded assets. This keeps
checked-out cohort inputs stable across hosts without treating binary data as
text. This establishes source equality, not user authentication or proof that an
arbitrary binary was built correctly.

Regenerate explicitly with `go run ./tools/wiregen` after production-source
changes. `go run ./tools/wiregen -check` verifies the cohort without writing or
regenerating anything. Make build/test/benchmark targets, `scripts/build.sh` and
`scripts/release.py` invoke that check; arbitrary direct `go build` does not run
generators or establish freshness. `app.BuildID` / `buildinfo.ExecutableID` identify
the exact local executable for staging and status only. Native images from the
same source cohort may differ and are admitted without replacing their core.

`corewire.Conn` supplies ordered, flow-controlled streams over the local
socket/named-pipe mux or the end-to-end device link inside a
WebSocket ([browser shell](browser-shell.md#link)). The byte-stream mux schedules
control/input/interactive/bulk classes with bounded weighted service **8:4:2:1**. This is local scheduling, not a
peer-negotiated priority protocol or a guarantee against physical network delay.
Every network carrier uses the same per-direction compression wrapper: control
and input select identity. Other directions send short writes as they are until
the first write of 256 bytes or more, and from there keep one standard zstd
frame/history through FIN, with synchronous flushes and bounded records. So a
large result is compressed although a short acknowledgment came before it. Streams never share compression history across trust boundaries. Local
IPC is uncompressed. There is no timer-delayed compression batch.

| Boundary | Limit/policy |
|---|---|
| Application message | 64 MiB maximum; narrower role-specific reader bounds apply |
| Byte-stream mux data frame | 16 KiB maximum |
| Mux stream receive credit | 256 KiB per stream; 256 admission slots per direction |
| Actor mailbox | 128 commands, 1024 agent events, 256 service events |
| Retained command results | 16 general commands and 128 prompts awaiting results; 128 MiB aggregate request preimages; the SDK keeps its unreleased commands within this window, so a burst waits instead of failing as busy; capacity never evicts an awaited result |
| Ordered topic journal | 256 entries / 8 MiB, with explicit snapshot reset on an evicted gap |
| Bulk chunk | 256 KiB, ordered offsets and whole-transfer digest verification; two-minute transfer lifetime |
| Private clipboard inbox | 16 outstanding offers / 1 MiB accounted bytes; explicit local refusal on overflow |
| Terminal history read | 512 rows per page; bounded engine grid/history |
| Retained session grace | 15 minutes by default after carrier loss |

A bulk transfer counts as a workspace operation only while it uses the workspace.
The core ends that operation before the last message, so a client that continues with
a clear or a close does not meet its own finished transfer.

The first control stream exchanges Hello/Welcome. The independent session secret
resumes the same owner over a replacement carrier; lease and topic cursors survive
within grace. Clean session close ends it; carrier failure does not. When a
carrier dies during a switch, callers wait for publication of a replacement,
cancellation or close. They do not retry a stream on the dead link. Resume
reattaches to exact command preimages and applied topic cursors, never replays an
effect under a new identity. A retained result exists only for a call the client
still awaits. The final ACK and the unretained `session.release_commands` request
release it. The caller gets a decoded result at once.
The SDK reads the core's confirmation later, and the result keeps its window slot
until then: that answer costs one more round trip, which doubled the time of every
request and opened file on a slow link. A stream failure alone never proves abandonment; no elapsed-time
heuristic drops a result that a reconnecting caller still awaits. The SDK queues
a release when it holds a result whose ACK was lost or abandons a call, and sends
it over the current or replacement carrier. A later call with the same identity
waits for any in-flight release before it starts; a stale release receipt cannot
remove a newer release record. An abandoned in-flight command keeps running
and is forgotten when it completes. Mutations stay deduplicated by durable receipts,
so a later call under the same identity never applies twice; a read may run again. Heartbeats detect failed carriers, not slow replica
application. Credit and bounded journals prevent unbounded backlog; a slow viewer
is paced or reset, not disconnected merely for reading slowly.

`Welcome.CoreBuildID` reports the connected core's native executable hash,
independently of the source-cohort prefix. `Welcome.CoreVersion` reports the
core binary's own release tag, or `dev` for an unstamped build. The SDK retains
both for that session and refuses to resume the same owner with a different
image identity. The version is display metadata, not an admission or resume
check. A fresh connection observes a replacement core. `BackendStatus` publishes
the retained version and hash to connection details; the TUI uses its own build
metadata and cached hash. Connection loss labels the retained core build as the
last connection. No image hashing or network read runs on paint.

Clean close sends control FIN, releases the core's topic/lease/document attachment
authority, then returns `SessionEnd` as the cleanup receipt. The client consumes
that receipt before closing its carrier; a queued FIN or successful write alone
does not prove cleanup. The live drain budget is one second plus two measured
round trips, capped at five seconds. The client waits for the control reader
to consume the receipt, even if the carrier has already ended. An empty stream
or an expired deadline does not confirm cleanup. Closing an already-lost carrier only
joins local workers; the core retains that session through its grace period.
The server joins its control reader and drains different clients concurrently,
so a hostile peer cannot multiply the shutdown timeout by client count.

## Push publication and application ACKs

Domain replication uses only the acknowledged workspace log, seven state topics,
and per-open document/terminal topics. There is no invalidation `Events`/`Change`
queue or command-progress event broadcast. The workspace topic is an ordered
semantic/inventory/conversation log. Status, settings, LSP, registry, terminal
inventory, Git and Board each have independent
latest-state slots and joined derivation workers. Slow Git or settings work cannot
hold status or input behind it. Each paced topic sends at most the latest state
at `max(display interval, min(RTT / 2, 250 ms))`, after the prior applied ACK; a
change after quiet is sent at once (terminal grids wait mosh's 8 ms
`SEND_MINDELAY`) and idle topics arm no timer. Conflation affects observation
only, never canonical mutation.

`core/internal/topiclog` owns retention, sequence, and wakeups for both
publication policies. The workspace actor still derives payloads, and the
connection still owns subscription pacing and exact ACKs.

The initial registry read and the registry topic use the same workspace index,
committed session summaries and durable collaboration links. Registry entries
carry the saved name and lightweight descendant identities, including closed
subagents. The sidebar derives the counts from those links. The registry does
not open conversation databases. A summary commit or a collaboration change
wakes the registry topic; unchanged topic snapshots are not republished.

The ordered workspace log sends up to 64 journal entries on the same stream
before it needs another applied ACK. This covers about one second at the
16 ms publication cadence without making each text delta pay a round trip.
The sender retains bounded flight metadata, not another queue of encoded
publications. Carrier byte credit still limits writes. ACKs advance only the
exact sent prefix, and resume starts at the shell's applied cursor. An
evicted gap drains the sent entries before reset; the initial and gap
snapshots each require their own applied ACK before any deltas follow.

**One view for each attachment.** The reply to `workspace.attach` carries the
workspace view and `topic`, the last workspace publication that the view
contains. The shell applies the view as its first publication and follows the
topic from there. The view is the largest message of an open, so the core never
sends it a second time as an initial snapshot.

**Notifications follow a cursor.** The Status topic changes with every step of an
agent, and a workspace keeps up to a thousand notifications. A status update
therefore carries only the last changes (`notices_from`, `notices`,
`removed_notices`), and a shell merges those that follow its own cursor. A shell
that is further behind, also a new one, reads `status.notices` once, after its
first screen. `status.snapshot` is complete; a shell on another computer does not
ask for it, because the topic brings the same state.

Workspace transcript publications compare semantic agent metadata independently
of conversation/token and Status Center observation clocks. Token suffixes carry
their own `LastTokenTime`; an unchanged status with a newer `UpdatedAt` does not
force another complete agent tuple. The independent Status topic retains the
actual observation timestamp. A real-carrier 20 KiB reply regression counts all
mux/application bytes across forty separately applied suffix publications rather
than using a re-encoded conversation-size proxy.

An initial or reset state subscription captures the actor's requested derivation
generation and waits for that source boundary to finish before sending its first
snapshot. Completion wakes waiters even when byte deduplication keeps the topic
sequence unchanged. Post-save Settings therefore cannot report an old projection
as refreshed merely because the new worker is still running; application ACK is
a separate, later boundary.

The shell owns the display clock. `perf.LoopObserver` measures actual nonempty
renderer writer duration, clamps it to 16–250 ms, and publishes it atomically.
Update declares that interval through `shellport.DisplayPacer`; the SDK carries
it on topic acknowledgements and terminal viewport declarations. Idle gaps are
not display cadence. This pacing is a contract, not evidence of 30 fps on an
outer emulator.

`ApplyReplicaChanges` runs on Update. It checks owner/client/topic generation,
sequence/reset boundary, the complete candidate inventory and every transcript
before committing any retained objects. Surviving sessions, nodes and Conversations
keep identity. Only a successful commit advances the applied cursor, emits neutral
effects and releases the subscription's `TopicAck`. Invalid publication leaves the
old projection intact and requests a bounded snapshot reset; a repeated malformed
or rejected publication surfaces failure rather than an infinite resync loop.

`SessionEvent` carries only private shell-control requests, capability-host
requests and controller-local terminal clipboard offers, never domain state or
command progress. The session topic is a one-event stop-and-wait journal. A successful carrier write is not delivery: the
ACK follows admission to the exact owner's inbox, not arbitrary callback return
or completion of the requested operation. The retained event crosses carrier
replacement; no second event bypasses an unacknowledged one. Clipboard inboxes
are capped at 16 offers / 1 MiB. A full shell inbox produces a visible, coalesced
local refusal rather than waiting for presentation and starving owner requests.
Offers are fenced by exact workspace, client/attachment and terminal lease
generation, never broadcast or automatically written to a system clipboard.

## Typed methods

The exact request/result definitions live in `core/coreprotocol/*.go`; dispatch is
closed and typed, not arbitrary method invocation. Current families are:

| Family | Operations |
|---|---|
| Detached startup | `startup.inspect`, `.browse`, `.catalog`, `.save`, `.onboarding` |
| Workspace | `workspace.attach`, `.detach`, `.snapshot`, `.delete_preview`, `.delete_saved`, `.restore_deleted`; `agent.changes`; Workspace panel data `workspace.usage` (model use summed from every session and sub-agent database, cached per database by size and modification time), `.storage` (the workspace folder measured by kind), `.agent-report` (one saved conversation read-only: disk use, running spend, main-agent context use, prompts and steering by hour and day, tool use) and the journaled `.cleanup` (temporary files of sessions the core has not loaded, Local History retention, worktree cleanup with the normal retention check); `.open-work` and `.open-work.report` ([what a new window opens](main-view-panes.md#client-view-memory)) |
| Session/agent | `session.create`, `.open`, `.ensure`, `.list`, `.snapshots`; `agent.submit`, `.steer`, `.decide`, `.cancel`, `.terminate`, `.close_unused`, `.yolo`, `.plan_mode`, `.plan_review_open`, `.plan_comment`, `.plan_review_settle`, `.goal`, `.loop`, `.recover`, `.recover_cancel`, `.stop_command`, `.compact`, `.append_messages` |
| Receipts | `request.receipt`, `request.cancel` (exact in-flight job) |
| LSP | `lsp.snapshot`, `.notify_watched_files_changed`, `.set_active_file`, `.start_for_workspace`, `.stop`, `.restart_server`, `.control_servers`, `.navigation`, `.navigation_target`, `.completions`, `.completion_inspect`, `.completion_release`, `.inlay_hints`, `.inlay_inspect`, `.inlay_release`, `.document_symbols`, `.hover`, `.signature_help`; retained actions `.code_actions`, `.action_preview`, `.actions_release`; reviewed `.rename_preview`, `.edit_apply`, `.edit_release`, `.edit_receipt` |
| Status | `status.snapshot`, `status.mutate` (notifications/issues/operations); shell transients stay local |
| Presence | `shell.presence` (one shell's present/notifies report); the election is published on `state.presence` ([desktop notifications](desktop-notifications.md)) |
| Documents | `document.open`, `.read`, `.close`, `.edit`, `.undo`, `.redo`, `.save`, `.format`; per-open document topic; `.sync` only for explicit recovery/shutdown; separate `.snapshot_save` checked disk commit |
| Bulk transfer | `StreamBulk` method-specific metadata, ordered chunks, final digest; no connection-private response tokens |
| Voice | `StreamLive` topic `voice`: `Open` and `voicelink.Start`, then `voicelink.Down` and `voicelink.Up` both ways in the input class until either side closes; only browser Talk retains the activity across carriers. `return` carries the same call ID and last receipt, not a second Start. `end` retires only that call ([voice](voice.md#voice-stream)) |
| Notebook kernels | `notebook.kernel_specs` (offline inventory or explicit source change with a write-only URL), `.kernel_list`, `.kernel_start`, `.kernel_execute`, `.kernel_events` (long poll), `.kernel_input`, `.kernel_interrupt`, `.kernel_restart`, `.kernel_shutdown`, `.kernel_complete`; see [shell port](shell-port.md#notebookkernels) |
| Terminals | `terminal.list`, `.create`, `.rows`, `.control`, `.release`, `.close`; terminal grid topics and ordered lease input streams; explicit typed input/resize commands remain available |
| Files | browse/catalog, chunked reads, create/folder/rename/delete/edit/search, canonical `files.replace_plan`, saved workspace listing and retained activity and resource reads |
| Local History | timeline/file/stats, `history.events` (points with changed paths and saved author names in agent ID order) and `.event_changes` (one point's file versions, paged), `.agent_receipts` (individual edits, or net changes and line totals for one run or restored prompt, with exact recorded versions), operation/path/message/agent plans, apply/verify/prune/capture |
| References | create/import/list, content/media reads, exact content save, rename/delete |
| Imported sessions | `startup.history.browse`, `.folders` and `.refresh` share the index with `settings.history.browse`, `.folders` and `.refresh`. Attached clients use `settings.history.latest`, `.save` and `.continuation`. ACP uses `settings.account.agent_sessions` and `session.create` with `agent_session` ([history import](acp.md#history-import)). |
| Prompt history | `history.list` and `.delete` are application calls; `.record`, `.restore`, `.import-attachment` and `.read-media` keep their exact attachment/session routing. |
| Clear session | `session.clear-preview` and `session.clear` use the same reviewed session owner as semantic control. The token binds privacy and the session family. An Incognito review and commit require the creating connection. Known refusals carry safe user text; other errors stay diagnostic. Only the composer starts a replacement with `session.new` after successful removal. |
| Session pin | `session.pin` is a journaled lifecycle change. The workspace registry owns `Pinned` and root `NameChosen` for both open and closed sessions. Entering Incognito clears the pin; deleting a registration removes it. |
| Agent name | `agent.rename` is a journaled lifecycle change. It checks the root session, optional child ID and previous name. The agent and registry topics publish the result. |
| Git | snapshot/comparison/annotation, paged history with pinned tracking tips and reachability labels, reviewed stage/unstage and hunks, staged commit, commit inspection, single or ordered cherry-pick and revert, checkout and reviewed discard |
| Memory/Board | search/episodes/inspect, revision-fenced pin/forget/correct; Board snapshot/read acknowledgement |
| Settings | redacted fetch, session read/save/reset/delegation toggle, account change/models (including optional OpenRouter provider or model endpoint discovery), application preference save; `workspace.overrides`, `.overrides_save`, `.startup`. Presentation layout is client-private, never a core method |
| Capabilities | runtime/snapshot/action, acquisition preview and exact skill-input preparation |
| Remote host administration | `remote.access.read`, `remote.access.watch`, `remote.pairing.show`, `remote.pairing.hide` (session-owned sidebar), `remote.pairing.open`, `remote.pairing.close`, `remote.pairing.decide`, `remote.device.revoke` (authenticated local host only) |

Connected adapters use these families; method existence is not proof that the real settings form, composer, Git review,
history preview or capability approval journey uses it. Existing domain rules
remain authoritative, including Local History safety previews and application vs
workspace capability registration; the transport cannot widen a grant.

## Mutation receipts and uncertainty

One command stream carries one request, progress notes in typed `Reply` values
and a final typed result. Its explicit `Reply.Admitted` note attests that the
original command has been synchronously enqueued by its retained owner, not that
its job succeeded, its result exists or any shell applied it. Exact reattachments
wait for that same enqueue boundary. Progress never enters a session or domain event queue.
Progress is coalesced per command; a stream sends its last pending note before the
final result when the worker ends. A different waiter may already have consumed
that note; progress is not replayed or proof of the final result.
The core retains the exact admitted preimage/result across carrier loss until the
client sends `TopicAck{Seq: 1}` after decoding the final result (including a known
fault). A failed final ACK or ACK-close cannot turn that known outcome into
uncertainty. Unknown outcomes still require exact receipt observation. Reusing an
identity with changed method, workspace or payload fails closed.

Explicit semantic queries, reviewed-edit calls and review-safety administration
use `coreclient.CallCancellable`, sharing the
ordinary framing/identity/decoding exchange rather than owning another server.
Caller cancellation retains the original waiter and uses typed `request.cancel`
against its original job only after the enqueue receipt. It joins and ACKs that
request and the original final result, with a five-second client-lifetime cleanup
ceiling. The Git panel's **Stop** uses the same joined exchange for its original
fetch, pull, push or merge. Unlike a cancelled read, the shell uses the Git
job's final result: a completed push stays successful, a hook rejection keeps
Git's reason, and a confirmed stop is not an invitation to resend the command.
Ordinary mutation `Call`/`CallWith` still abandon only their waiter on
cancellation and retain uncertainty; they do not acquire implicit effect cancellation.
A decoded result remains known even if release confirmation fails; that distinct
cleanup state (`ResultKnown=true`, `completed_cleanup_unconfirmed`) must never
authorize replay or be described as an unknown result. It exists only for a caller
that cancelled; without cancellation the result returns first and the release ledger
settles its confirmation. The joined path sends its
final ACK and client FIN before receiving the server's release-confirmation FIN;
the server waits for both instead of resetting an unread client direction.
Before a result is known, failed cancellation/cleanup preserves the original
request identity as unresolved. Cancellation is an idempotent control signal,
not a retained result: it bypasses both the SDK window and the core result table,
so it can retire a job while all 16 slots are occupied. It still goes through the
workspace actor and can cancel only the requesting client's exact job. Unrelated
awaited results remain retained, never evicted to make the next request succeed.

`lsp.navigation` accepts the invoking acknowledged canonical source, closed kind,
UTF-16 position and references-declaration choice. The core retains exact source,
provider, synchronized wire and context provenance for null, empty, unsupported
and target answers. Original provider JSON stays inside the core normalizer.
`lsp.navigation_target` revalidates that original boundary and URI policy before
observing a single explicitly selected current source. It grants no mutation or
execution authority. The returned content hash is not a target wire version;
standard destinations remain unversioned. The shell rechecks its actual opened
snapshot before landing. Both commands share the joined cancellable exchange;
the retired raw `.definition`/`.references` slice methods have no fallback.

`lsp.highlights` accepts the same acknowledged canonical source and UTF-16 caret
and returns the occurrences of the symbol there, qualified with source, provider,
wire and context. Null, empty and unsupported stay distinct. Every range is
checked against the exact source in the core. The answer is presentation
evidence only.
See [qualified location navigation](editor.md#qualified-location-navigation).

`lsp.inlay_hints` accepts an acknowledged canonical source, private view ID,
monotonic sequence and UTF-16 anchor range. The authenticated attachment is its
owner; the core stamps synchronized source/provider/context evidence and retains
the original objects. `lsp.inlay_inspect` accepts only original set ID/digest/index
and an explicit tooltip-resolve choice, never a caller-authored provider object.
`lsp.inlay_release` fences that owner's view through the released sequence, even
when it arrives before the corresponding read. An older release cannot revoke a
newer replacement. All three use the existing joined cancellable exchange. The
snapshot exposes a constant-size inlay gate/epoch so a coalesced
disable/re-enable cannot revive old labels or retained row authority. No route
executes hint edits, commands or label locations, and the local request wire
version is not a provider-reported result version. See
[read-only inlay hints](editor.md#read-only-inlay-hints).

`lsp.completions` accepts only acknowledged canonical source, private view ID,
monotonic sequence and UTF-16 cursor. The attachment supplies ownership. It returns
one retained set with opaque original-row IDs/indexes, frozen initial insertion
plans and distinct items/null/empty/unsupported evidence; no raw provider objects
cross the shell port. `lsp.completion_inspect` accepts only set ID/digest/item ID
and a resolve flag. Resolve is documentation/detail-only over the retained original
object; non-resolve validates all original edits before explicit editor acceptance.
`lsp.completion_release` fences that owner's view through the released sequence;
a late older release cannot revoke a newer replacement. All three use the existing
joined cancellable exchange. No method executes provider commands or applies newly
resolved edits.

Completion and inlay admission count provider calls until those calls return, even
when cancellation is ignored. Closing a file retires its original evidence while
keeping the owner's bounded sequence fence, including when another shell retains
the same source during reopen. Detaching the owner removes its fences. Semantic
colors follow the same close boundary and discard the prior delta base. Bounded
sequence tombstones preserve release order and expire independently of source changes. A full work or sequence budget returns
`busy` only when the request was not admitted. The shell retries only that definite
refusal with bounded backoff while the original view, source and context stay current;
unknown or uncertain outcomes are never replayed.

The LSP state topic also publishes each connected file's last synchronized source
and context. A completed document send advances the topic version; a wake alone
cannot publish readiness. Shells use this small per-file snapshot to avoid automatic
reads while that source is not synchronized. It is an admission hint, not a
replacement for the core's source, producer, wire or context checks.

The LSP state topic exposes a constant-size completion gate/feature generation;
coalesced disable/re-enable cannot revive an older invocation. Results retain
source/provider/context and synchronized wire evidence, not a server-reported
source version. Consumer bounds are 2 MiB source, 1 MiB raw result, 256 original
items, 64 additional edits per item and 1 MiB normalized output. Retention has
16 live views, 128 sequence records, 16 MiB accounted payload and five-minute
expiry per canonical document service. See
[completion documentation](editor.md#completion-documentation-and-original-insertion).

Reviewed rename is not a raw edit relay or `files.edit` shortcut.
`lsp.rename_preview` accepts the invoking acknowledged source and cursor/name.
The canonical coordinator obtains original provider JSON, normalizes it without
losing optional versions, and retains its exact source/provider/context/native
preimages. `lsp.edit_apply` accepts only the original review ID/digest and uses the
document resource lane, a journaled command and a durable non-agent operation
intent with selected retained safety evidence. No shell-supplied content or
attribution is accepted at Apply. Sparse canonical topics publish the source
effect; its private receipt cannot reload editors.

`lsp.edit_release` retires only a pending exact-owner preview, not an admitted
mutation or its safety evidence. `lsp.edit_receipt` observes the original durable
domain result for the same stable client across attachment epochs, while Apply
remains epoch-bound. An interrupted prepared intent is unconfirmed, never replayed.
Cancellation can refuse a pre-commit permit or trigger checked multi-file rollback;
it does not prove that no effect occurred. The UI retains Check result rather than
re-applying an unknown outcome. Bounds and unsupported forms are in
[reviewed symbol rename](editor.md#reviewed-symbol-rename).

`lsp.code_actions` accepts only the invoking canonical source and exact source-byte
selection. The actor supplies attachment ownership; the coordinator supplies
source/provider/context proof and retains original action/diagnostic JSON.
`lsp.action_preview` accepts set ID/digest/index, not raw provider objects or edits.
It returns the same immutable reviewed-edit capability as rename. The optional
lazy RPC must retain the original row and provider/wire/context; it grants no
command-execution authority. `lsp.actions_release` revokes the pending list,
including dependent prepared Apply permits, without changing durable mutation
outcomes or retained safety. All calls use the existing cancellable exchange;
no second raw mutation route is exposed.

`history.safety_list` is a bounded independent reference traversal;
`history.safety_inspect` returns detached original-operation and current
protection evidence. `history.safety_change` is a journaled native-shell mutation
with opaque reference/snapshot/operation identities, expected protection revision
and an exact inspection digest. It accepts neither caller-authored evidence nor
actor attribution. The document authority derives those from the sealed original
journal and verified selected manifest, then the existing history Store atomically
appends an audit event and changes its single current pin. Original edit outcomes
are immutable. The request's authenticated owner supplies the current actor;
retention administration does not renew the original client's mutation permit.

No semantic-domain release command grants this human retention decision. Its
native shell action and shared confirmation are human-only at every generic
control route. After transport uncertainty the shell observes the original
`operation.receipt`, preserving request identity, and never replays a change.
An unresolved Store acknowledgement requires positive matching audit-event
evidence; time, current bytes and absence are not settlement.

Journaled mutations persist request intent before effects and their exact response
afterward. Identity is client ID plus request ID; its digest binds workspace,
method and payload, not the reconnect epoch. Reuse with changed content fails.
Completed outcomes are immutable. A crash leaving pending intent marks it
`uncertain` on journal reopen, never completed or safe to replay.

After a lost response, retain the original request identity and query its receipt
after reconnect. Do not issue the same effect under a fresh ID just to discover
whether it happened. Receipt recovery is not a distributed transaction across all
external effects, and uncertainty needs explicit reconciliation. Input admission
also returns its domain receipt; a late acknowledgement cannot consume another
draft. Permission/question decisions resolve the exact pending block once, and the
answer to an [open question](agent-orchestration.md#questions) is admitted as input;
disconnect never implies approval.

Connected composer input has one authoritative route: `agent.submit`. The core
asks the execution owner whether that input can steer its exact live run,
otherwise reserves a fresh turn or durably queues input behind compaction or
terminal sealing. A shell's lagging running/idle projection never decides the
publication path. A `steered` receipt names its immutable event, run and runtime
epoch; queued input has no context revision until dequeued; a fresh turn has its
exact generation/context receipt. All consume only the submitting shell's
unchanged draft. Unknown storage/transport results never fall through to another
send, and explicitly stopped/unfinished work is never silently resumed.

An indexed root's initial `SessionSnapshot` carries the oldest boundary of
its current transcript page when older rows exist. `session.history_page`
seeks strictly before that boundary and returns the next page in display
order. It is an attachment-private read, not a publication: it does not
change the live conversation version, another shell's scrollback, or the
provider context.

The wire retains up to 128 awaited prompts separately from its 16 general
commands. Both share the request byte limit and the same cancellation, result
acknowledgment and receipt rules. A workspace actor admits up to 128 prompt
jobs separately from its 16 general jobs. This lets prompts to different
sessions start even while the general lane is full. Session lifecycle work
remains serialized.

Manual compaction has an operation identity independent of the last model-turn
generation. Acceptance by a running turn publishes `compaction_queued` in
the replicated transcript under that ID, not as human input or active work.
The start or terminal event updates that same row. `agent.cancel` carries
the exact active operation ID when present, rejecting
late Stop requests against replacement work. Compaction jobs observe exact request
and actor shutdown cancellation. Owner preparation starts only after capacity and
receipt checks; receipt replay must not reserve another operation. Queued input
receipts have no turn/context revision until their atomic dequeue/admission, and
pending message flags survive conversation reset/delta tuple projection.
Stop of the exact exclusive operation settles all waiting messages in the
same publication. A late queue event or receipt cannot reopen a cancelled
or admitted message. Transport cancellation does not withdraw queued input.

Connected preference saves carry exact path/value edits, not resolved form
snapshots or expected configuration revisions. Last explicit write wins;
untouched fields keep inheriting. Session saves likewise carry only edits to
their explicit local layer, never a second whole-settings wire writer. Account
and capability changes remain identity-scoped and preserve write-only secret
Keep/Replace/Clear. They do not have whole-settings conflict gates. Existing
settings jobs serialize persistence, then the actor alone publishes session/LSP
projections. Observation revisions prevent out-of-order replica installation;
they never reject an ordinary configuration write. Immutable install/grant
reviews and actual attachment/session lifetimes retain their own safeguards.

The effective settings carrier includes workspace-only prediction consent, but
the shell must not reconstruct it by application inheritance. Workspace preference
edits own its atomic root/connection/grant binding; generated metadata is not
caller-editable. Application/session and whole-entity snapshots cannot grant it,
and generic control Save/Reset cannot authorize an off-page consent draft. The
existing post-save settings-publication barrier also applies to this choice.
This settings projection does not add an editor prediction RPC or enable model
requests; that lifecycle and its budget-status topic remain integration work.

Passive `settings.capability.runtime` and `.snapshot` reads bypass the serialized
settings lane so a pending Connect/Sign in cannot starve home polling. Editable
settings reads and writes remain ordered after prior publication. A shell looks
every two seconds and names the digest of the observation it has; an unchanged
one comes back as a few bytes. Each shell's
explicit capability refresh has its own sequence as well as workspace generation;
cancelled or superseded results cannot replace newer success or cancel a newer poll.

## Shared resources and private state

An idle topic sender observes stream reset and carrier loss even when no
new revision arrives. This signal is not a data acknowledgement or a normal
half-close. A reset retires the sender, not the underlying resource. Explicit
close releases the matching saved document views or the closed terminal's
per-peer delta bases, even when its tab was already unmounted.

`livedoc.Service` is the universal connected editor text/revision,
savepoint, author-specific undo and LSP authority. `shellport.LiveDocuments`
provides Open/Edit/Close/Save and optional Format/receipt/topic interfaces; Sync
is explicit recovery/shutdown infrastructure, not a normal post-command poll.
`DocumentOwner` includes the attachment epoch. The Update coordinator installs
immutable snapshots/deltas, retains optimistic edits and orders off-UI commands.
Edits, undo, formatting and saves fence exact revisions. A response lost to a
carrier drop or to a call deadline during a long reconnect is recovered by
sending the request again with its original identity: the core's receipt store
returns the recorded outcome, or admits the request once if it never arrived. It
is never resent under a new identity. Until the core answers, the text stays in
the editor without a dialog and later publications of that document wait; only
an outcome that the core itself lost (it stopped while running the request)
asks the user to Keep, Compare or Discard. Each open
subscribes to a document topic: a snapshot boundary, then ordered revision
operations and savepoint metadata. The shell prepares a complete rebase of
canonical and optimistic private state before committing it atomically; receipt,
publication and draft identities remain distinct. Warm session resume retains
applied cursors; a cold reset with private pending work enters conflict/recovery,
not silent text replacement. Close/reopen, conflict resolution, workspace switch
and shutdown fence queued publications with exact topic-generation tokens.
Cursors, selection and scrolling stay private.

`document.editor_config` reads indentation rules on the selected core for an
already-owned document ID. It rechecks owner and mutable path after I/O and never
changes canonical text or history. File-open preparation installs the result
before mounting; background refresh uses the same read port and shell generation
fences. Explicit file indentation choices live in private client pane memory,
not in shared document snapshots. Linked panes share one table policy. Another
shell can use different file overrides while editing the same canonical bytes.


The independent `insight` document topic pushes bounded
`insight.DocumentInsight` snapshots derived from those canonical revisions.
Its service generation and version order analysis, not text or author history.
An insight ACK cannot delay document admission, text-topic ACKs or peer analysis.
Close/reopen and workspace/attachment fences use the same exact-open token.
The shell waits for matching source before projecting future analysis; pending,
limited, failed and unsupported results never become zero-error claims. See
[native syntax](native-syntax.md) for the initial producer and remaining limits.

Document GroupID identifies a logical editing transaction, not an RPC batch.
The shell retains group boundaries while publishing ordered optimistic edits;
Undo/Redo gestures and later input wait for exact command completion and matching canonical
topic publication. History deltas preserve the reversed group ID. Core operations retain
explicit inverse-of revisions in checkpoints/deltas, allowing cancelled history
pairs to normalize before safe disjoint rebase; equality of text never proves
cancellation. Undo/redo also roll bounded history by whole units. Old operations
without provenance stay opaque, not inferred. See the
[editor transaction contract](editor.md#edit-transactions-and-history).

Accepted unsaved text, savepoints, history and exact receipts persist in the
workspace SQLite store. Structural checkpoints and append-only command deltas
restore data without executing historical commands. This does not promise an
uninterrupted turn after core failure. Document IDs stay stable across rename;
Path is mutable metadata. An untitled document has a stable core identity but
no path, disk watcher or language-server file until its first explicit save.
Its accepted text and history are checkpointed like other shared documents.
`document.create_untitled` accepts an optional name and initial UTF-8 text.
The initial text is the savepoint, not an edit; attachment readers use this
to open a clean editable copy without changing the captured content. Releasing
the last view of an unchanged unnamed document discards it.
First save creates a new destination with a no-replace commit and keeps that
identity. For an eligible existing project file, a separate owner-bound review
retains its preimage, verifies it again and uses the shared reviewed-edit
transaction. Its receipt and safety snapshot survive uncertain outcomes.
Save requests carry the selected encoding; snapshots retain current and saved
encoding separately. `document.compare_untitled_overwrite` reads the exact
owner/digest-bound before/after text for the optional comparison, without another
disk read. `document.save` with an explicit encoding uses the same reviewed
replacement owner, not a second writer. `document.reload` reads saved bytes
without writing; replaced text remains in author undo.
Canonical text and positions are UTF-8, while hashes, preimages and byte APIs
stay encoded. `GitComparison.Before` and `.After` are byte fields so both binary
and JSON control transports preserve every byte.
Durable batch intents fence rename, preserve dirty
unsaved text and protect conflicted deletes. Core owns one project watcher and
lazy document-directory watching where the native root watch does not cover
the document. Connected shells do not watch or read project source files.
File browse/catalog/read and replace-plan RPCs use core paths.
The core includes personal places from `workspace/folderkind` in startup
and external directory listings. `client_files.resolve` returns the resolved
file or folder for an explicitly submitted absolute path. Browsing, search
and opening use host paths even when the shell uses a different OS.
Open File searches the folder currently shown in its picker. The project root
uses the project catalog. An explicitly browsed folder uses the authenticated
shell's `client_files.catalog_external` path-only read, with the startup
picker's visited-entry and path-byte bounds.
Only `FaultFileTooLarge` offers a paged open. A text file larger than the editor's document limit is read through
`client_files.read_range` (at most 1 MiB at a byte offset, with the file's
size and version) and saved through `client_files.splice`. A zero-length
request can check the version. On a pinned version, `Index` or `Search`
requests instead scan up to 16 MiB on the host (plus query overlap for
search). The reply contains sparse checkpoints, line counts and bounded
markup context or the matching byte offset, not the underlying pages.
A splice names the
version it read and lists pieces in order: a non-overlapping, forward range of the old file to keep, or
new bytes (at most 48 MiB of new bytes and 65,536 pieces in one call). The core
writes the result to a temporary file and replaces the old file in one step;
a version that no longer matches gives `FaultFileChanged` and changes nothing.
See [large files](editor.md#large-files).
For a refused manual write, `save_permission` lets a local human request a
single [protected save](elevation.md#protected-file-saves). Only the same
connection may name that prior request in the retry. Semantic controls and
remote sessions cannot authorize the retry.
The retained project watcher forwards ordered create, change and delete events
to language servers on a bounded worker queue independently of shell delivery.
The retained workspace fences project producers before assembly starts; the
watcher releases that fence only after its initial directory traversal succeeds.
Startup traversal and observation gaps fence project producer coverage. Overflow
discards queued events and requests a producer reindex after observation is
restored; failed directory admission stays unreliable. Populated directory moves
require subtree admission and a reindex, not just a directory notification.
Each gap cancels the prior event generation; the manager checks that generation
under its producer-selection lock, so an in-flight old callback cannot target
a replacement producer. Root removal or rename stays unreliable until the
watcher is restarted: the root's parent is not watched and a replacement root
cannot be readmitted safely by this watcher.
Reviewed workspace edits register their exact staging paths before creation.
Those staging events do not invalidate the review; a matching filename alone
never grants that treatment. Target events and subsequent events are retained
in order until the edit settles. Ambiguous or unrelated changes invalidate
semantic context immediately. A bounded queue applies backpressure, and a
watch gap revokes the in-flight edit. The writer checks staged files and the
committed postimages before it reports success. These checks do not make the
filesystem a security sandbox.
Shutdown cancels and joins the notification worker.

The connected tree consumes the same Git snapshot as the header and Git panel,
not a client-local resolver. It retains complete status and diagnostic metadata
before directory pages arrive, including collapsed descendants and filtered search
matches. Ordinary file changes as well as repository metadata arm reconciliation;
clean snapshots and removed diagnostics clear previous markers.
Desktop effects use original paths only with immutable authenticated same-host
admission provenance. Foreign-host effects require bounded client-local copies or
a containing directory preview, never a remote path guessed to be local.

Typed LSP uses per-client views and versioned diagnostics/health; document
open/close/detach releases only that client's views, never shared servers.
Server health publishes the exact running producer instance ID; stopped,
failed or retiring servers publish no instance ID. It is distinct from the
stable launch key and from aggregate active-file readiness.
Retained completion sets carry bounded numeric snippet plans beside expanded
primary text through their generated completion codec. The text digest and byte-span
ancestry are initial consistency checks, not authority. The editor independently
validates and applies the completion in the existing canonical document group.
Private field navigation and choice-picker state never become core text/history
or persisted collaboration state; peer deltas can retire them without mirroring
or refusing the publication. See [numeric snippets](editor.md#numeric-completion-snippets).
Signature-help results carry the coordinator's exact source/provider/context
boundary. The LSP state topic includes a separate semantic-context generation;
it is not a progress or diagnostic-publication version. A result can precede its
shell's state publication, so the bounded reader waits for that exact cursor and
rejects a replaced/newer one rather than repainting an old context as current.
`document.snapshot_save` remains a separate checked immutable disk-commit API,
not the ordinary connected editor text authority.

Private unresolved editor recovery lives beside composer drafts in `clientstate`.
Its current payload is version 2. Multiple selections retain bounded UTF-8
anchor/cursor pairs in that private payload. Validation walks complete grapheme
and CRLF boundaries once; no canonical document snapshot stores another shell's
selection. Deferred keys/paste/actions still wait for their exact original history
receipt before replay. Cursor and selection endpoints are UTF-8 byte
offsets in the retained optimistic source, independent of the restored tab width.
Source, command identity, author, pending transaction groups and unknown receipts
remain unchanged. There is no automatic reader/converter for version 1; back up
and align affected private records outside product code before using the new format.
The native **Changes not applied** dialog defaults to **Keep**; **Compare**
opens read-only immutable snapshots. **Discard** requires a durable private
backup and exact recovery tombstone. It discards only private pending text,
never collaborators' text. Pending/unknown commands must settle by receipt first
and are never automatically replayed. An external disk conflict is a different
precondition with its own dialog: `document.reload` with a `document.Resolution`
settles it, and saves report it with fault code `document_conflict`. The core
applies an outside edit itself (clean text follows the file, non-overlapping
changes merge into unsaved text) as a change with RequestID
`document.DiskRequestID`. `Snapshot.Removed` marks a conflict whose file was
deleted. Only an explicit `document.save` with reason `recreate` can write
that document while removed. It requires the same revision, a current removal
and a create-only disk commit. `document.reload` without a resolution discards
edits against the retained savepoint while missing, without clearing removal.
`Snapshot.DiskSeen` (set only during a conflict) names the latest
file version, so a comparison follows a file that changes again while the
decision waits. See [editor](editor.md#unsaved-changes-discard-and-disk-conflicts).

`terminalruntime.Service` installs one neutral `terminalvt` engine before first
PTY output and owns all child query replies. Readers receive packed changed-row grid publications and explicit on-demand
history pages, not bytes to parse again. Exact client/epoch/generation leases fence input and
resize. Selection, scroll, wrapping-aware copy, focus and dock/floating placement
are shell-local. OSC 52 writes are offers for explicit client copy, never automatic
broadcast system-clipboard effects. See [in-app terminals](in-app-terminals.md).

`agent.close_unused` takes an `AgentRequest` and returns a `DecisionResult`.
It only accepts a never-shared new root from the exact creating client epoch.
It rechecks emptiness under idle admission, not by inspecting the rendered
transcript. A refusal leaves the agent live. An accepted close uses the usual
inventory and session registry publications.

`clientstate` is a separate private composer store keyed by client profile,
workspace and session, with attachment epochs, record revision CAS and request
receipts. It preserves text, reference spans, cursor, selection and scroll; it
is wired to the product composer at `~/.crude/client-state.db`.
`--client-profile NAME` selects a durable exclusive namespace; the default uses
stable terminal/tmux identity, never a PID. The store keeps the newest 4,096 receipts:
each save removes up to 256 older ones. `Store.Tidy` removes the rest in the
background after a start and gives the free space back: without a limit one file
grew to 950 MB for 339 drafts. Local file and folder launches
without an explicit profile use a host-local desktop identity if no terminal
identity is available. If another window holds the default, the new window
locks the next free numbered slot. Update and fallback launches keep the
chosen profile. An OS profile lock excludes a live
owner before exact epoch-CAS crash-left takeover. Old drafts require backed-up
manual alignment outside product code, not automatic conversion.
Prompt history is core-owned (`history.*`); shells install detached lists through
`history.InstallReplica`, record via RPC and restore attachments into the exact
owning session off-UI. A replica is not a second persistence authority.
Restore returns the rewritten text and exact spans with the destination
reference identities. Composer Send transmits the authored spans with the
selected IDs; a second occurrence typed as prose does not become a link.
Opening one history attachment uses `history.import-attachment` with the exact
immutable entry ID and attachment index. The core resolves its retained snapshot
and imports only that item into the addressed session; neither a destination-session
reference lookup nor a client-provided source path may stand in for history.

## Trust, secrets and platform limits

Local transport is same-user authority, not multi-tenant isolation. Unix uses a
0700 user-owned socket directory and a 0600 socket. It binds a random unpublished
name no longer than `core.sock`, validates identity and private mode, then
atomically hard-links the canonical endpoint without replacement. Dialers see
absence or an already-private socket, never the bind-before-chmod interval.
Unsupported socket hard-link filesystems fail explicitly; no permission relaxation,
process-wide umask or replacement rename is used. Cleanup removes only exact owned
inodes, and listener Addr remains canonical. Windows
uses a user-SID/data-directory named pipe with a protected DACL granting that
user and denying network logons. Neither mechanism restricts an already trusted
same-user client to harmless reads.

`app/core_handover.go` and its Unix/Windows path-security implementations own a
private corewire/owner.json record: random owner generation, exact staged helper path
and full image digest, schema and source cohort. An exclusive `lifetime.lock` is
held through runtime shutdown, including the listener-close/data-flush interval.
The lock file is private before publication. Concurrent starters acquire the
same inode without replacing it or changing its ownership. On Windows, owner
readers use the shared root-regular opener with delete sharing, so an observation
cannot prevent the stopping core from retiring its own record. Reads reject links,
validate the opened file's identity and private access, and recheck its path after
reading. Long profile paths use the same root handling as other safe file reads.
Autostart requires positive endpoint absence and exclusive lifetime proof before
reclaiming a crash-left record; failed admission, permission errors and incomplete
probes never mean absence. Ordinary local startup waits for up to 90 seconds
for a predecessor to finish. A closed endpoint while the lock is held, or a
decoded `core_draining` refusal, makes startup wait and recheck ownership. The
shell identifies the profile lock, offers Ctrl+C to cancel the launch and
reports elapsed time and the log path every ten seconds. The fresh core has a separate 15-second readiness
budget. A caller's earlier cancellation still stops the wait. The wait does not
replay an uncertain Stop or relax the exact successor's handover deadline.

Securing one of these paths claims both its ownership and a private DACL for the
current user SID. A token whose default owner is another identity — an elevated
or SSH logon — creates paths owned by that identity, and leaving the creator's
owner in place would make the ownership check reject the very files the core
just published, so no core could start or hand over from that logon. Checks
accept the account itself, SYSTEM and the local Administrators group as owner:
an administrator window that an older version ran left the group as owner of
the account's own files, and only an administrator can assign it. A core with
administrator rights labels its pipe High integrity with no write up, so the
account's standard processes cannot drive it; they get `ErrAdministratorCore`
and wait for it to close. See [elevation](elevation.md).

Explicit `--core-stop` uses a frozen local lifecycle exchange before Hello, not
the generated application schema or source cohort. On the first control stream,
one bounded message is `CRUDE-STOP\0`, a byte (`0` graceful / `1` force), and an
optional exact owner generation (at most 256 bytes). The immutable reply is
`CRUDE-STOP-RESULT\0`, an accepted byte (`0` refused / `1` accepted), and an
actionable reason, at most 8 KiB total. FIN drains the result. This creates no
session and carries no application objects. An authenticated network carrier
cannot use this same-user local-host channel. Ordinary Hello/schema/cohort checks
remain strict; pre-contract cores require their retained original helper, not a
compatibility decoder. A lost response is an unknown outcome, never permission to
kill or replay against a replacement owner. The CLI asks the user to run
`crude --core-status` before they try the stop again.

The receiving core owns the busy decision. Building or running a newer CLI does
not replace that core before it processes the stop. An older core can therefore
still return its older idle-resource refusal. The caller must not parse refusal
text to bypass checks or silently change a graceful stop into a forced one.

For a mismatched cohort/schema, startup verifies and invokes only the retained
owner image with `--core-stop`, passing the exact generation as `ExpectedOwner`.
It does not decode foreign application traffic, force shutdown or kill the core.
Both explicit graceful stop and automatic handover refuse attached/resumable
shells, opening factories and storage operations. Idle retained actors are allowed
only under a transactional reservation: runtime admission closes first, then each
actor reserves commands/control, resource lanes, every session's existing history
admission and turn gate, autonomous child/collaboration/control work and memory
jobs, document views and terminal creation/controllers. Automatic idle exit
keeps every live PTY. Explicit stop permits idle interactive shells, but protects
foreground and background shell jobs and terminals running their own command.
Unobservable process state refuses the stop. Finishing resource/session admissions
use the shared typed settling refusal and get a bounded wait; active work still
refuses without cancellation. Saved-storage leases exclude catalog SQL readers
and directory moves. Pending/queued input,
turn finalizers, commands, compaction and active children all refuse. No active-work
sample alone authorizes shutdown. A refusal unwinds every reservation in reverse
order; it closes/removes no actor and changes no owner record or accepted work.
The reason names the workspace/session/resource and next action. Accepted leases
stay held through resource joins; the lifetime lock stays held through final data
flush. After the helper confirms Stop, handover waits for the lifetime lock
and checks that the owner record is gone. If another window wins that lock
between probes and publishes a different validated generation, ordinary
startup returns to the endpoint probe and strict Hello. It does not wait for
the new process to exit or ask it to stop. A missing or unreadable record is
not evidence of replacement. A pinned restart cannot adopt a different owner.
Explicit `--core-status` reads exclude the requester, distinguish disconnected
windows by their actual reconnect deadlines and list folders and terminal work.
The idle polling path does not acquire process snapshots. Force is available only as an explicit
user override, never handover.
Same-cohort native-image variants attach directly.

An explicitly admitted [checkpointed restart](core-restart.md) is a separate
local original-terminal path. It stages an exact image, waits for its root's
durable natural checkpoint, then releases the original shell before this same
idle-reserved stop. Only the exact unexpired Ready goal reservation can satisfy
active-goal protection. It never exempts peer work or resource joins. The
scheduled helper can retry up to eight dedicated refused/no-effect exits while
detached resource releases finish; it never retries an unknown or accepted stop,
and rechecks the same owner before every attempt. Internal status 75 is emitted
only after a decoded refusal; Go panic status 2 is never retried. Ordinary mismatch startup
retains its existing immediate-refusal behavior. Successor admission is exact
image/generation checked, not ordinary same-cohort attach, and an opaque
single-use permit authorizes only the original session's fresh continuation.

Web sessions authenticate before admission: the end-to-end link proves the
device's paired identity and the pinned core identity before the first session
message, and a device that the core does not know can only pair, never open a
session. Host-local authenticated settings own the pairing window, decisions,
device revocation and listener policy. Only this admission can request
`remote.certificates.read`. It returns public metadata, never a signer or key.
`Welcome.LocalHost` is immutable admission
provenance, not inferred from carrier or UI labels; resuming a web session
on a local carrier cannot grant host administration. `Hello.Device` can only
narrow an already OS-authenticated local admission to one paired device for its
hosted browser shell; it never authenticates a network caller. See [remote access](network.md#remote-core-access).

Unsolicited workspace snapshots exclude credentials. Explicit settings reads
redact account/connection secrets and return presence/precondition data.
Disconnecting a saved ChatGPT sign-in requires the account revision. The
core rejects a changed sign-in. The write clears OAuth on that account only;
it does not remove the account or clear references to it.
Application and effective settings report connection field presence separately.
Capability snapshot, runtime and action replies carry presence from the exact
snapshot they return. A shell never needs to join two reads to show **Stored**.
Keeping an OAuth client secret reference requires the same issuer and client ID
at the core; changing either requires an explicit replacement or clear.
Secret updates are write-only with explicit keep/replace/clear semantics; no raw
API keys, OAuth tokens, proxy passwords, credential headers or secret-bearing
extra bodies belong in read models or documentation examples. Keyed secret maps
(account extra headers; connection environment, headers and secret references)
publish their names only (`AccountView.HeaderNames`,
`ConnectionSecretPresence.*Names`). A `SecretMap` update keeps single stored
entries by name (`KeepKeys`) beside replaced or added entries (`Value`); a kept
name that is no longer stored fails the change instead of guessing a value. Client-local
desktop/clipboard effects require explicit interaction, not a core-side action
on every connected desktop. Desktop notifications are shown only by the one
shell that the `state.presence` election names, never by the core.

Terminal create acknowledgements mount their exact returned ID/title on Update
without waiting for the independently delivered inventory. Switching from Notices
to Terminals must replace the painted panel regardless of receipt/inventory order.
Saved and newly published Notices reach every shell; stale same-core snapshots
cannot erase newer notices. Warm resume preserves the retained status domain;
a replacement core admits a new revision domain explicitly.

## Invocation selection and acceptance limits

`--account`, `--model`, `--provider`, `--key` and `--system` enter typed
`session.create` / `session.open` as an immutable write-only invocation selection.
On `session.create`, `MainAgent` selects a built-in role or `profile/<name>`.
An empty value means the main agent. `AccountID` and `Model` select the new
session's root connection independently, including an ACP program and its
`default` model. A model alone uses the selected agent's effective account.
Creation records the same override that later connection edits use: `default`
or `root/<MainAgent>`. Removing the override restores the inherited connection;
the workspace role and profile are unchanged. Incognito enrollment, if asked
for, precedes publication of the new root.
Every explicit selection is refused for an already-live session rather than
silently changing its runtime. `--system` adds lower-priority profile instructions,
not a replacement for canonical policy. Key overrides use ephemeral accounts;
they never update application configuration or appear in snapshots/receipts.
`session.ensure` carries only the `errand` role and, for automatic preload,
the observed Errand policy generation. A direct request has no generation.
It returns the workspace's one
Errand, reopening the remembered session or creating it on first use. It never
selects a shell tab or starts a turn.

The settings snapshot carries the resolved policy. The installed replica
emits `ErrandPolicyChangedMsg` on a generation change. Automatic tool reviews
and suggestions carry `ErrandGeneration`; explicit requests are independent.

Prefer configured Accounts over command-line keys, which can leak through shell
history/process arguments even though the core read models are redacted.

All settings saves and shortcuts await their typed durable core result; the
queued application/workspace shell writers are removed. Capability previews
retain exact approval/preimage authority;
a zero-action preview result cannot publish application defaults.

Large files, reference content, Typst package archives and media use credit-controlled bulk streams
with method metadata, bounded chunks and whole-transfer digest verification.
`files.typst_package` requires an attached trusted workspace and echoes
the exact package spec in transfer metadata. Both ends enforce the 8 MiB
archive limit. The network request runs outside the actor.
Current owner caps are 64 MiB file and reference/media reads, 16 MiB editable
reference uploads and document text, and 64 MiB media upload admission. These
come from `coreprotocol.MaxFileRead`, `coreprotocol.ReferenceMaxBytes`,
`coreprotocol.ReferenceUploadMaxBytes` and `document.MaxBytes`, not the message
limit. Chunks are 256 KiB with a two-minute transfer lifetime. Bulk bytes are neither JSON nor
connection-private response tokens. Durable command receipts contain typed
outcomes, not ephemeral transfer tokens.

`WorkspaceUpload` uses the same quota and verified stream as a reference
upload, but has no session or reference metadata. `files.import` consumes
the exact owner's stage once and journals the result under the command ID.
The core verifies the digest again, confines the directory to the workspace,
checks the leaf, parent identities and open documents, and atomically creates
a new file without replacement. A reference commit cannot publish a workspace
stage or vice versa. A disconnected or abandoned stage is discarded on detach
or expiry (four minutes from admission). Never replay uncertain publication
as a fresh file operation.

The 64 MiB application-message bound is not permission for arbitrary-size edits;
each owner validates its own content, collection and transfer limits.

This reference describes contracts, not a release acceptance result. Native
Windows pipe/ConPTY, physically distinct hosts, full-process install/resume and
resource/performance gates require their own recorded evidence; cross-builds,
loopback and deterministic fault tests are not substitutes. Current remaining
acceptance belongs in the active plans and consolidated validation report.

## Semantic control and capability host channels

The implemented [control contract](control-contract.md) shares the command catalog
for native `crude_commands`/`crude_control`. Core/client typed
control describe/resolve/execute, shell registration/intent/results and immutable
external-client registration preserve original shell epoch and caller/run. Four
external tools expose discovery, invocation, informational shells and receipts;
startup effects and optional exact shell binding cannot be widened in-session.
Domain and shell mutations have caller-owned receipts, observed via
`operation.receipt`/`request.receipt`, never replayed or retargeted after ambiguity.
Bounded 1–128 semantic inspection pages are read-only; the retained 256 shell
mutation receipt cap does not consume a read-call budget.

Capability host dispatch separates core-host stdio from an explicitly selected
shell worker. Shell host requires its exact attached epoch, stdio, an absolute
shell-local directory and no forwarded environment/header credential values.
Secret references resolve at the selected host. No shell chooser is inferred from
focus or connection topology. Managed [execution contexts](managed-executions.md) preserve
logical workspace ownership while native paths, Git and MCP roots resolve to the
selected checkout. Native Windows/remote host-locality and full UI acceptance remain
separate unverified gates; transport implementation is not universal automation.
