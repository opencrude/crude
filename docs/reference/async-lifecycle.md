# Async Ownership and Lifecycle

> Status: Current reference — UI-thread I/O, generation boundaries, shutdown ordering and resource lifetimes.

Every asynchronous operation has an owner, a generation, cancellation,
stale-result rejection and user-visible failure semantics. Background work
without a user watching it has a bound. A user-started operation with a visible
**Stop** control runs until it finishes or the user stops it; its owner still
cancels it at workspace switch or shutdown. Moving blocking work into a
different callback does not establish ownership. Terminal and network lifetimes
are specified in
[in-app terminals](in-app-terminals.md) and [network transport](network.md).

## The Update goroutine

Detached command bodies are admitted and joined by the App's async-I/O lifetime.
Shutdown rejects new bodies, cancels the owner and waits for admitted work before
workspace storage closes. Event delivery is separately fenced and never joined
while holding Update. Switch bootstrap tree/catalog/source-control reads use this
same owner. Catalog SQL deadlines remain cooperative: returning a timeout never
abandons a detached SQLite opener that can create WAL/SHM files after teardown.
The [picture cache writer](rich-content.md#pictures) belongs to one workspace's
`Sources`. A switch cancels the old writer without blocking Update. It cannot
publish to the new view. Shutdown cancels picture work before joining detached
command bodies, including any retiring writers.
Same-folder promotion runs on this attachment's client-I/O owner. Only its
reply can update the shell; a workspace switch drops the old completion.
The Notices replica queues durable entry notifications through its existing
status worker, not an RPC on Update.

- **Cancellation covers delivery.** `eventbus.Bus.SendContext` hands a
  producer's lifetime through to the shell program or core actor. A retiring
  producer can leave a stalled handoff without a helper goroutine. For a sink
  that implements only `Send`, completion remains the sink's responsibility.
  Find in Files uses the same latest-request owner locally and over RPC. A new
  search can start while its predecessor retires. One pending request replaces
  older work. Replacing an autosave deadline cancels delivery as well as the
  timer; the buffer and epoch still fence already delivered messages.
- **`eventbus.Bus.Send` is synchronous.** Never call it from a command that is
  already executing on Bubble Tea's `Update` goroutine. File mutations return
  `fileops.ResultMsg` directly, terminal close is command-owned, and OSC
  title publication runs from a `tea.Cmd`; reintroducing an event echo on any
  of those paths can deadlock `Program.Send`. The tree changes files in
  commands (`App.mutateTree`) and then reads the folders again; see
  [files on disk](file-sync.md). Backend agent events enter the TUI through its FIFO
  message pump so session teardown never waits on the active `Update`.
  File-tree delete confirmation returns a joined, cancellable command. Safety
  snapshots and deletion run off Update through the original core attachment.
  Intermediate phases use the same request's progress stream and a coalesced
  shell-owned channel. The footer shows the phase and shared animated progress
  rule, not a fabricated percentage. Completion removes progress on success or
  failure; workspace generations discard stale progress and final results.
  Only a current owner/generation result changes tabs or tree rows. Connected
  success explicitly reloads the affected parent through the core browse port,
  including dot-folders; it never relies on watcher delivery or client disk.
- Desktop drops retain one window, pane, workspace generation and draft
  owner. Terminal offers have an inactivity deadline. File reads and bulk
  transfers run on joined workers. Update samples byte counts and accepts
  only the current item. Stop and teardown cancel the transfer. Each
  successful file has its own commit; a late completion never opens in a
  new workspace or inserts an attachment into another draft.
- An outgoing gesture belongs to the captured tree row or tab. Only a
  matching live drag may hand the pointer to the OS. Native work runs on
  the client I/O lifetime, not Update. A desktop window request uses a
  separate acknowledgement and rechecks the original pane, resource and
  unsaved state before going through ordinary close.
- **Clipboard and picker I/O never run in `Update`.** Clipboard requests use
  the App-owned FIFO worker and carry the initiating control and workspace
  generation. Bubble Tea can deliver command notifications out of order; the
  worker stages results so Update applies them in admission order. Image
  reference persistence is a separate command.
  Directory reads are cancelable/bounded at the UI boundary and require the
  picker pointer, open epoch, intent sequence, and request generation; a stale
  result cannot mutate a reopened picker. Keep test-only backend seams in
  `async_io_test_helpers_test.go`, not production code. Editor Git blame and
  line-edit annotation (`AnnotateFile`) also run in a command, keyed by
  `editorGitGen` plus `workspaceSwitchGen`.
- **PanelDecks never shield the shell.** Pointer input outside a deck uses
  ordinary root-Host hit testing and capture; a deck-owned drag may release
  outside its slot. Modal shielding belongs only to floating `OverlayHost`
  windows.
- **The header Git identity reconciles itself from watcher events.** The
  branch, changed-file count, and tracking on the header segment come from the
  Git panel snapshot, so that snapshot must not depend on the user opening
  the Git dock panel: file-watcher and repository-metadata events arm a
  debounced (`gitSnapshotIdleDelay`), burst-capped (`gitSnapshotHoldLimit`),
  fallback-bounded (`gitSnapshotFallback`) silent read that the tick loop
  starts (`tui/viewmodel/git_snapshot.go`). Reconciliation is silent by
  contract — no panel loading flash, no toast, no `StatusCenter` operation, no
  commit-field touch — and it never starts while any Git read is in flight,
  so background evidence cannot compete with an explicit repository action.
  An unchanged projection must not rebuild the
  panel list or invalidate the editor gutter. `beginWorkspaceSwitch` abandons
  in-flight read slots and `restore` gives them back, so an old project's
  result can never occupy the replacement project's slot.
  Connected `GitService.Snapshot` performs a fresh core read; it never returns
  the shell's last topic cache as a successful refresh. The repository lane
  assigns each successful read a service-lifetime source ID and sequence.
  Every Git surface rejects older evidence from that same source, including
  queued topic data arriving after a fresh RPC. Equivalent reads advance this
  boundary without rebuilding lists or invalidating gutters. A fresh core has
  a new source identity. Mutation outcome settlement is independent of read
  supersession: a failed post-action status read cannot turn a completed commit,
  checkout, index action or remote operation into a reported failed effect.
  It reports the evidence-read failure separately and clears only the draft
  actually committed. Passive topic delivery defers working comparisons while
  an action owns the lane; it cannot requeue obsolete diffs ahead of that action.
  The **All repositories** Changes scope shares the repository-list status
  reader, with at most four worktree reads at once. Results install in
  batches, and a file or Git metadata event invalidates only its owning row.
  A late batch cannot clear a newer invalidation. An observation gap or
  explicit refresh checks all worktrees again; a slow fallback sweep covers
  paths outside the watcher. Failed reads retain the last rows and identify
  their repository. Closing the panel cancels its batch.
  Git read RPCs use the shared cancel-and-join exchange. Cancelling the shell's
  await alone does not retire a core job; exact admitted-job cancellation and
  final-result acknowledgement release that read's repository ownership.
  The Git topic waits for the repository lane on the actor's context, then
  bounds only the read. Branch enumeration skips temporary ref lockfiles in
  both ordinary and linked checkouts. It cannot display a branch before Git
  publishes it or hold the lockfile open while Git renames it. Each worker
  still conflates queued refreshes. A Git
  or Board topic read fault keeps its last successful data and shows an inline
  warning in that panel. It does not open a dialog or report a failed mutation.

- **Comparison preparation and search have explicit owners.** Git change sets,
  historical commits, disk/saved and shared/private snapshots carry tab/request
  and workspace generations. Superseding or closing cancels their contexts;
  shutdown also joins queued and running commands. Repository reads wait on a
  cancellable serialization lane, not an uninterruptible mutex behind a remote
  operation. Diff failure settles every affected surface, and an empty successful
  set is a completed clean state. Find scans immutable presentation snapshots off
  Update through one shared Git/local search projection; late results cannot
  change a closed reader or a newer query. See the bounds and pure-library
  cancellation limitation in [main view panes](main-view-panes.md#git-and-local-comparisons).
  Width-calibration reflow uses the same joined command owner, with one new
  geometry value per exact immutable source. Only Update installs it; pending
  readers suppress old-column paint and pointer selection. Replacement, repeated
  calibration, closed views, workspace boundaries and shutdown fence publication.
  Restoring a failed workspace switch schedules a fresh pass, never revives the
  cancelled command. Search highlights are discarded and re-derived with the
  retained query after geometry publication.

- **Completion invocations retain original identity.** One private view sequence
  owns its request, exact canonical source/caret/selection, settings feature epoch
  and original context. Selected-row documentation and initial-edit preflight run
  off Update through the joined cancellable exchange; only Update may publish a
  still-current reader or apply the initial editor transaction. Changing row
  cancels the former read, not the original insertion. Closing/switching/shutdown
  cancels the invocation and schedules its ordered sequence release on the App's
  joined async owner. A late old release/result cannot affect a newer chooser or
  another workspace's feedback. The canonical document service retains at most
  16 active views, 128 sequence records and 16 MiB accounted raw/display payload,
  expiring after five minutes. File close revokes retained evidence but keeps the
  bounded sequence fence across reopen; detach and shutdown remove that owner's
  fences. Actual completion and inlay provider work holds capacity until return,
  even after cancellation. Only a definite busy refusal can retry while the same
  source and view remain current. These bounds do not prove provider CPU/RSS
  containment. See
  [completion documentation](editor.md#completion-documentation-and-original-insertion).
  Completion and inlay publication/selected-row inspection recheck the retained
  invocation's own cancellation under the document lock. Release takes effect
  there immediately; an asynchronous RPC-cancellation relay interrupts work but
  cannot postpone retirement or authorize a late answer.

## Code-intelligence effects

Post-program shutdown retires parameter-help intent, its exact request and its
card before the shared-document flush, alongside completion and other semantic
readers. A late provider answer cannot keep that invocation alive or reacquire
input after Stop. Shutdown still waits for canonical document recovery; test
fixtures must not withhold a deliberately late answer until after that same
shutdown has joined.

Native project setup and tool removal have retained consent owners, separate from
ordinary settings and Trust. Setup previews expire, bind the exact shell/workspace
and reviewed project generations, and are consumed once before effects. Detach,
workspace change, cancellation and revocation invalidate active authority; saved
audit rows cannot revive it. Settings inventory/removal and setup commands run off
Update through the original attachment's joined cancellable exchange. Model,
request and workspace generations reject closed/reopened page results.
The ready-project tick must return its review command with the other frame
commands; retaining a request without scheduling it would also block the
explicit setup action. `TestProjectToolsReadyTickActuallyRunsNativeReview`
enters through `App.Update` and checks the mounted native review at both sizes.

New tool installation seals staged bytes, performs the independent inert-root
protocol check, joins the exact process, then prepares publication. Expensive
`PreparePublication` validation runs outside the store mutex;
`AdmitPublication` is a short no-I/O current/cancellation check under that mutex.
Usage similarly waits cancellably and rechecks current authority immediately
before accounting (`MarkUsedContext` / `MarkExecutableUsedContext`).
Publication is not admission for a later use or launch.
Shell detach synchronously cancels the retained removal lifetime, including an
already consumed review queued behind store work. Cancellation of an individual
RPC is also propagated. Consuming a preview is not an everlasting effect grant.

An uncertain evaluation `Stop` retains its exact client, independent root,
process reservation and staged executable bytes. The durable evaluation marker
prevents startup pruning; failed or uncertain staged checks cannot publish or
resolve. Published managed launches hold store-owned exact-client executable
leases until successful joined `Stop`. Removal shares the store gate and refuses
live leases; cancellation or manager shutdown is never retirement proof.
See [tool store](tool-store.md#executable-lifetimes).

Discovery invalidation fences old scans immediately, then debounces source
topology and ignore changes with root/settings/epoch checks. Watch recovery queues
a rescan even without producers; Close invalidates timers and joins scans.
On Windows, native watcher state and buffers are pinned through kernel completion
or cancellation. Close cancels I/O and joins the original readers before releasing
handles. A directory can disappear between a create event and the subtree
scan. If an open reports access denied but a fresh lookup proves the name is
gone or Windows reports that deletion is pending, the watcher keeps observing the root without a full resync. A present
denied directory still reduces coverage; unknown errors and event loss remain
gaps. Root loss keeps coverage unreliable until watcher restart; a recreated
path does not reauthorize old results.

## Pushed application and private effects

Domain state arrives through the acknowledged workspace log, seven state topics
and document/terminal topics, not an invalidation/fetch or `Events`/`Change` queue.
Command progress stays on its `Reply` stream. Private `SessionEvent` delivery is
stop-and-wait and retains the unacknowledged request across carrier replacement.
Control and capability-host requests ACK exact-owner inbox admission. Terminal
clipboard offers have a separate 16-offer / 1 MiB bound and visible local refusal;
a full presentation inbox cannot block those owner requests. Exact client,
workspace and lease generation fence offers before explicit local copy.

Workspace/document publications ACK only after the owning Update validates and
installs them. Terminal publication likewise waits for its `Applied` completion,
not merely FIFO admission: Update checks the service, active subscription/client
and terminal identity, installs the projection and caches/modes, then releases
the ACK. Stale, closed or rejected publications do not advance the applied cursor.
Shutdown cancels the wait; a queued message is not evidence of application.

The shell display owner measures nonempty renderer writer duration through
`perf.LoopObserver`, clamps 16–250 ms and declares it through `DisplayPacer` without
I/O on Update. State/terminal pacing spaces frames by
`max(display interval, min(RTT / 2, 250 ms))`; a first change after quiet is not
delayed by that interval and an idle view arms no timer. Idle gaps never become cadence.

Retained actors select the Status Center and LSP authorities' change broadcasts;
they do not poll every retained workspace on an unconditional 100 ms timer.
Capturing each broadcast before deriving its publication prevents a concurrent
change from being lost. A 100 ms one-shot maintenance clock exists only while
tool-phase completion or refused document release still needs a later attempt;
it disarms once those obligations settle. Workspace publication separately arms
its 16 ms one-shot only while accepted facts await publication. Shutdown stops
both clocks. Empty collaboration control sweeps use read-only eligibility and
pending observations; actual reservations still revalidate under the serialized
write transaction, preserving owner/epoch and receipt boundaries.

## Generation boundaries and shutdown

Actor inspection has a joined result lifetime. Cancellation can remove a queued
callback before it starts; once running, its caller waits for the callback to
finish before returning and reading captured results. A cancelled snapshot must
not keep writing caller-owned result memory after the caller has returned.

- **A workspace switch is an explicit generation boundary.** Cancel search without replacing its monotonic ID service;
  invalidate git/launcher/editor-git/LSP callbacks and request contexts; close every
  distinct editor and project-bound overlay; clear the old input draft;
  then rebuild managers and projections. Validate the target directory and DB
  before teardown, apply its effective theme before construction, and build
  the root tree asynchronously with generation checks.
  Terminal IDs are process-wide monotonic so queued old-manager messages cannot
  target a replacement PTY.
- **UI shutdown owns UI resources.** `App.StopAsyncIO` flushes drafts, rejects
  document-topic delivery and reconciles pending editor commands against an
  explicitly read canonical revision. That exclusive source-readiness proof is
  not a topic ACK and grants no normal Update authority; a newer revision must be
  observed again before another shutdown command. Read refusal retains the draft,
  and uncertain commands are inspected under their original IDs, never replayed.
  It then closes every distinct editor. It is idempotent. Closing `Workspace` cannot
  release TUI-owned editors; real-shell test fixtures must invoke the same UI
  teardown and standalone editor fixtures must register `Editor.Close`. Editors
  hold no file watcher: the core watches the files of open documents. A core that
  a test does not close leaks its watchers, which exhausts Linux inotify limits
  and makes later tests fail with EMFILE. Never hide that with retries, sleeps,
  skipped assertions or raised OS limits.
- **Collaboration shares the current workspace database lifetime.** Prepare the
  target collaboration attachment before switch teardown. Detach old sessions and
  release their store's runtime locks before closing its borrowed SQL handle;
  publish the new store with the target DB. Never carry a non-nil old store through
  `SwitchProject`. Verify launcher agent registration and passive resume, not just
  backend session construction.

## Data roots and retained resources

- **`buildinfo.Home` is the one crude data root.** `CRUDE_HOME` gives an
  isolated profile (own core, config, workspaces, sessions) for developing crude
  inside crude; never call `os.UserHomeDir` for crude data paths. Display-only
  `~` abbreviation keeps the real home.
- **Detached cores run from a staged image.** `spawnCore` executes
  `~/.crude/bin/crude-core-<build-id>`, never the starting executable, so
  `go run`/rebuilds can delete or replace it on Windows while the core lives.
  Verify the closed candidate against the selected full digest, then publish by
  no-replace hard link. Concurrent losers verify the immutable winner, never
  rename a writable inode over it (ETXTBSY). The core stores that full digest in
  its owner record without hashing the same file a second time. Invalid type,
  mode or bytes, or unsupported hard-link filesystems fail explicitly. All staged
  images remain retained; Unix unlink is not liveness proof and disk use can grow.
  `BuildID` names a native image, not the source cohort negotiated by Hello.
- **Core handover has lifetime ownership.** The private owner record binds a
  generation to its retained helper and full hash. The lifetime lock is held until
  runtime shutdown completes; closing a listener does not prove absence. Autostart
  and crash-left reclaim require positive absence plus the exclusive lock. A
  mismatched cohort uses the verified original helper and exact `ExpectedOwner`
  graceful stop, never a kill or force. Explicit stop has a frozen local minimal
  stop/result exchange independent of Hello/schema/cohort. Retained idle actors
  require reversible runtime/actor/session/autonomous-work/memory/resource/storage
  reservations, not a sampled activity count. Attached/resumable shells, opening
  factories, pending/queued input, running terminal programs and document/controller
  leases refuse. Explicit stop and handover permit idle terminal shells; automatic
  idle exit retains every live PTY. Finished command results and inactive saved
  goals or paused loops are retained state, not running work.
  Refusal rolls back all reservations without closing an actor or changing its
  owner; accepted reservations survive through shutdown joins. See the
  [core ownership contract](core-client-protocol.md#trust-secrets-and-platform-limits).
  Active session goals and scheduled loops are reported in core status and count
  as autonomous work even between turns. Their admission reservations prevent an
  idle handover from racing a newly scheduled task.
- **Closing has a limit.** After `CORE stopping`, the core joins what it owns.
  After 10 seconds it writes every goroutine to `core-stacks.log`
  (`stop_slow`). After one minute (`coreCloseLimit`) it removes its owner
  record and ends (`stop_forced`). Chats, drafts and receipts are already in
  their databases, so the next start recovers them as after a power loss.
  Keep this limit shorter than `coreOwnerWait`, the wait of a new window.
- **A new window shows its wait.** `launchWait` opens a small view below the
  command (`corestop.ShowWaiting`) with the reason, the time and Ctrl+C. It
  leaves nothing behind. Without a terminal it prints each reason once. Do not
  print lines beside it: give the text to `launchWait.say`.
- **Windows process control retains both signal and output ownership.** The
  detached core clears the inherited `CREATE_NEW_PROCESS_GROUP` Ctrl+C-ignore
  policy before spawning terminal children, without joining a shell console.
  On child exit, ConPTY closes its pseudoconsole exactly once while the parser
  drains final output; the manager publishes exited state only after EOF.
  Explicit removal and failed launch drain output directly until EOF and join
  that drain before releasing the pipe.
  Resize refuses a closing console, and pseudoconsole close never holds a lock
  required by the parser/output consumer.
- **Session retention has one owner.** `session.Close` prunes an empty session
  only when its DB holds no messages/queue/recovery and
  `collaboration.RetireUnreferencedSession` proves no run/event/delivery/
  artifact/claim/child refers to its agents (it then removes those directory
  rows). The workspace forgets a `Pruned()` session's registry row and name;
  it never re-registers a deleted DB. Automatic close of an unused new tab
  uses `CloseUnused` on a worker. It takes the idle admission lease, checks
  retained context and collaboration, then sets closing before releasing
  admission. It never uses the explicit Stop path. Normal shutdown joins
  optional memory maintenance and rechecks durable references before pruning.
  The legacy file journal is removed: undo
  is Local History operation receipts only.
- **Launcher workspace scans are bounded and leak nothing.**
  `projectstore.ReadInfo` cancels queries and joins their actual SQL handles
  before returning or making the metadata-only retry. There is no abandoned
  opener creating WAL files after teardown. Two concurrent readers load SQLite schemas
  without a CPU-bound open storm; one statement reads identity, recency and
  session count under the unchanged 150 ms query budget. Positive SQLite
  BUSY/LOCKED evidence uses the shared paced retry policy within that same deadline,
  not a one-ms failure that silently hides a briefly contended known project.
  No count query
  can wait on rows held by the same single-connection pool. Read-only SQLite catalog
  handles use the shared escaped file URI; literal `#`, `%` and query delimiters
  in the profile path are filesystem content, never URI options or fragments.
  One catalog scan runs at a time. The first listing without retained rows
  has 20 seconds, like the startup chooser. Refresh keeps its 10-second limit.
  Superseding a connected listing cancels and joins its exact core job.
  In memory, the catalog remembers missing project paths only when their
  hashes match the saved IDs. Each scan checks the path again. A restored
  folder, changed database stamp, nonempty WAL or uncertain observation goes
  through SQL again. Live projects always use fresh recency and session counts.

- **Saved workspace deletion belongs to the retained core.** It refuses actual
  view/activity owners, fences idle-session admission, fully joins an unused
  actor, and only then builds the immutable deletion preview. Saved-ID gates
  exclude attaching/opening factories through move/Undo. Catalog metadata reads
  hold storage leases through SQL close, even after their caller times out;
  preview/delete/restore exclude these temporary handles. Busy work is explained,
  never cancelled to make deletion succeed. Lost mutation acknowledgements are
  observed by their exact receipt, not replayed. Recovery includes accepted dirty
  documents and history; Undo never replaces newer saved work.

- **Workspace navigation has one catalog and one switch intent.** Home and the
  Recent Workspaces rail consume one generation-owned, cancelable catalog read;
  home unmount does not discard navigation. Durable `last_accessed_at` metadata is
  recorded on successful core attachments (including returns to retained actors),
  never session creation, background work, catalog reads or DB initialization.
  Unknown access times sort deterministically after known visits; no inferred
  session-time fallback. Every different-workspace UI route first shows the same
  exact-destination confirmation with Cancel focused, then starts the switch
  lifecycle. A tabless destination recreates home even if a session unmounted it.
  Cancel flows through the core resource
  lane and bounded metadata workers. A connected switch retains old editor views
  through dirty decisions and waits for pending edits/history/saves asynchronously.
  Exact editor/draft seals reject changed work before adoption. Esc advances the
  attachment sequence, so a context-ignoring backend cannot apply a cancelled
  result. Prepared attachments are command-owned until a validated Update claims
  them; context cancellation/timeout closes unclaimed candidates off Update even
  if the ready message was not delivered. Post-program teardown joins these exact
  preparations before flushing and detaching the old workspace.

