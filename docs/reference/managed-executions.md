# Managed Execution Contexts

> Status: Current service and control contract. Parent-owned hygiene, reviewed integration/discard and explicit recovery are implemented; native platform coverage remains separate acceptance.

## Logical workspace versus execution checkout

`worktree.Service` owns current-format manifests and bounded checkout artifacts
under the workspace data directory, disjoint from project and Git administration.
If a top-level workspace contains its own profile, Crude does not create a
managed checkout inside that workspace. Ordinary editing and sessions remain
available; isolated work needs a disjoint store.
`livedoc.ExecutionService` borrows the logical workspace's accepted document and
Local History owners; an artifact is not another settings/workspace authority.
`agent/session/` captures the exact execution selection for new input and delegates via
`agent_start isolation: auto|shared|worktree`. Selection changes never move a live
run or already queued input. Relative native paths, commands, guidance, claims,
MCP roots and Git operations use the resolved execution root. Logical settings,
collaboration and accounting retain the logical workspace identity.

Auto isolates supported independent delegated writers in Git projects. Read-only,
coupled and non-Git tasks stay shared with a stated reason. Shared execution is a
binding, not a new snapshot or retained worktree record. Under an isolated parent
it pins that exact checkout for the child's run. Explicit worktree
requires a supported Git checkout; explicit shared preserves deliberate partitioned
editing. This is a conservative policy, not universal automatic task analysis or
a security sandbox. File claims cannot constrain opaque command/MCP effects.
Use the service, not `git worktree` in a shell: Crude cannot see or clean that one.

Every agent can make its own worktree, also a main agent without subagents:
`execution.create {"mode":"worktree"}` returns the folder in `root`, and the
agent uses it as cwd and in absolute paths. The run that made it can review,
apply and remove it before it ends. While that run is live, no other agent can
apply or remove it; they can review it.

## Plan investigations

A root can open an explicit isolated checkout to gather evidence in Plan mode,
without selecting an execution or launching a child. Its session, planning
cycle and source identify it across turns; its creating run is still the
worktree owner. Creation retries observe the same manifest. A partial setup is
not runnable. Plan-only checkout access is distinct from a general execution
selection, child source, or integration target. The planning session retains
the checkout between turns; terminal run pins alone cannot represent review or
cold recovery. Ending the cycle can release it only after exact retention
checks and verified archival. Immutable revision evidence is independent of the
live checkout. For consent, review and handoff see [Plan mode](session-commands.md#investigation-worktrees).

The service writes the investigation baseline once, before publishing the first
state record. Readiness, pins, Keep and discard decisions write only that compact
record. Summary reads copy metadata without reading or exporting evidence. Cold
open verifies live baseline bytes and accepted document revisions before use.
The service verifies the durable baseline again before disposal and publishes
any result as separate checked evidence before changing or removing the checkout.
It retains these files after disposal for exact inspection. Files left by an
interrupted publication do not create a runnable checkout; startup does not
delete them.

## Records and project files

`<id>.json` is the record of an execution: its identity, owner, pins, readiness,
Keep and integration receipt. It holds no file data. The accepted baseline of an
ordinary execution is in `<id>.files` and the result that a cleanup archives is
in `<id>.result`; the record has the SHA-256 of each. They are written once.
Opening a workspace reads only the records. A review, a merge, a cleanup or an
exact inspection loads the files, checks them against the record and fails for
that execution alone when they are missing or changed. A pin writes only the
record. A removed execution moves both files into its archive.

Before format 2 the record held the files. Each open workspace then parsed and
kept a copy of the project for every saved worktree: 24 of them cost 3 GB of
memory and 16 seconds at each start. The startup data update converts those
records (`agent/worktree/format.go`), with the old record in the update backup.

## Faithful baseline

Creation captures the current dirty tracked/untracked files and accepted shared
document revisions, including unsaved **accepted** text, not private shell drafts.
Ignored paths require explicit inclusion (accepted documents are included).
Two bounded captures must agree by path, type, mode and content hash; HEAD and
common Git ownership are checked. Preparation honors cancellation at every
capture, Git command and per-file step until the context is Ready, so stopping
the launching turn does not wait for a whole checkout. The new private checkout
is written with plain writes: it is not Ready, and therefore never used, until
every file is written.
A child of a selected managed execution uses the current parent's exact
`SourceContextID` checkout, including its newer dirty bytes, rather than stale
logical-workspace document overlays. Missing/foreign/unready source contexts fail
closed. Absolute logical-checkout file claims cannot silently rebase into a new
checkout; relative claims bind its exact resolved root.

Ignored build dependencies are not provisioned by isolation. Use the repository's
existing build/bootstrap workflow in the resolved checkout, or explicitly
provision a verified matching dependency there before running native checks.
A dependency failure is not a reason to widen source ownership, share mutable
build state through a symlink, disable native functionality, or add another
execution/setup authority. See [the native build prerequisites](../../third_party/libghostty-vt/CRUDE.md).

Native file mutations in a managed checkout are checked against that checkout
independently of optional file ownership. Absolute shared-checkout operands,
`..` escapes and symlink-resolved escapes are rejected before claims or effects;
move sources and destinations and all patch operands are checked together. Only
the owning agent's private scratch directory is exempt. Launch, live claim repair
and interrupted-child continuation enforce the same checkout boundary; relative
child claim repairs resolve against the child's checkout, not the parent's logical
workspace. Explicit shared execution retains normal external-path authority.
This is not an OS sandbox: shell commands and external MCP effects can still
write outside the checkout and are not constrained by native ownership checks.

Git preparation disables hooks/fsmonitor and removes inherited `GIT_*` controls;
a detached no-checkout worktree plus captured bytes avoids executing setup hooks
or filters. Crude switches Git filter drivers such as LFS off for every command it
runs in the checkout; the captured files already have their real content. A
symbolic link is copied as a link and never followed. A submodule becomes an empty
folder. Unresolved index state, other nonregular files and alternate commit bases
fail. The supplied
base must resolve to local HEAD. This does not reproduce the original index's
staging state as a separate authority. Git administration (`.git` pointer files,
common directories and linked-worktree administration) is excluded from capture,
review, integration and Local History, even when ordinary ignore filtering is off.

There is no execution-count admission or reopen limit, and no retained-count,
age or storage threshold. Snapshot safety bounds remain 20,000 baseline files, 256 MiB
total and 32 MiB per file. They bound one isolated capture, not a pool of launch
slots, and never forcibly prune work. The core updates known session, Local History and execution record formats before attachment.
Execution manifests have one current reader; never guess an unknown layout.

## Review, apply, undo and crash recovery

Discover exact `execution.*` schemas via [control](control-contract.md). Current
commands include selection/select, list/create/inspect/review/apply,
reconcile/settle/keep/cleanup,
integrations/undo/recover. Trusted gateway caller attribution supplies owner identity, not caller-authored
owner fields. Review produces an immutable digest covering source delta and exact
merged accepted-document/disk postimages. Independent nonoverlapping later work
can be retained. A path that is the same on both sides is not a change. Review
lists every conflicting path at once; `execution.review` accepts them in `replace`
to take the worktree's version of exactly those files, and the replaced versions
stay in Local History. A generated file (its start says `Code generated`,
`DO NOT EDIT`) that changed on both sides stays out of the write set. The
project keeps its version. The review names the path in `regenerate`, even
when a build changed the disk behind an open tab or the two edits could
merge. Run the generator after integration. Changed links appear in `links`; apply does not change
them, because Local History cannot undo a link.

A review returns `id`, one `digest`, counts and pages of changed paths. The digest
covers everything above. The next step takes only `id` and `digest`:
`execution.apply` after an ordinary review, `execution.cleanup` with
`discard:true` after a review with `discard:true`. Apply reviews again on the core,
with the same `replace`, and rechecks the plan through the existing document/Local
History owner. File bytes never pass the 64 KiB control value boundary.
Before preparing writes, apply lists conflicting open files together. A refusal
reports that nothing changed. An unresolved earlier attempt or a possible write
requires reconciliation instead.
A matching committed integration receipt is observed before current preimages;
prepared or uncertain journals require explicit recovery, never a second apply.

Apply uses the shared document/mutation serialization boundary, persists a prepared
integration journal and mandatory Local History safety snapshot, checks exact
reviewed preimages, then commits disk and accepted document state. Failures roll
back; uncertain/prepared states remain explicitly inspectable. Undo is exact
operation-scoped inverse integration with current preimage checks and safety
history, not checkout/reset or whole-project restoration. Explicit recovery
reconciles the original journal; passive startup never replays prepared effects.
Unfinished integration blocks new creation/apply until explicit recovery.
Integration safety capture and scope registration are atomic against Local
History pruning. The existing operation journal protects apply/undo safety
evidence beyond scope closure, including restart-ambiguous operations; it does
not create a second execution pin store. Missing or corrupt safety evidence
still refuses cleanup and retains the checkout rather than weakening the receipt
or manufacturing a replacement backup. Preserve that evidence with an explicit
Keep reason when exact backed-up history cannot be recovered.

## Parent ownership and workspace hygiene

The parent owns final child disposition, including failed or cancelled attempts.
Read its final report and authoritative terminal outcome, then review and apply
useful work, or review and explicitly discard unwanted work. Completion never
automatically merges or deletes a checkout. Capable peers and children may also
perform permitted janitorial work on other parents' settled executions in this
workspace. Contact the exact owner through `agent_send` if intent is unclear;
age, silence and offline presence alone do not prove abandonment.

- `execution.list` and `execution.inspect` expose compact identity, roots,
  readiness, pins and storage facts, not whole repository snapshots.
- `execution.reconcile {id}` releases only pins whose exact runs are terminal
  and whose local work, saved selections, queued input and open recovery no longer
  retain that checkout. It returns retained reasons, never guesses or kills work.
- A genuinely unwanted parked task can be cancelled with `execution.settle`
  using its root session, exact agent, recovery ID and generation. Open its saved
  session with `session.open` first if cold. The existing recovery owner preserves
  transcript/history and refuses live, replaced or unrelated incidents. This is
  an explicit disposition decision, not automatic age-based abandonment.
  If launch committed only the child checkpoint before parent publication failed,
  settlement adopts that exact checkpoint after proving its parent/session,
  execution, incident/generation and terminal run. It never replaces an existing
  parent incident or open recovery, and never starts the obsolete task.
- `execution.keep {id, keep:true|false}` preserves intentional retention or clears
  it after that intention is resolved. A reason belongs in the report/handoff.
- Ordinary `execution.cleanup` removes a settled clean or integrated result.
  Unintegrated newer work remains protected. For unwanted work use
  `execution.review {id, discard:true}`, then cleanup with `discard:true` and
  the `digest` of that review. This source-only review works even when the logical
  destination has conflicting intentional human edits. It includes source HEAD
  and ignored bytes; changes since review refuse removal.
- Cleanup first releases pins of runs that have ended, with the same proof as
  `execution.reconcile`. A live run's pin still protects its checkout. The
  output lists the released pins (`released_pins`); they stay released when
  the cleanup fails later.
- A cleanup that a precondition stops removes nothing, so it is **failed**, not
  uncertain: `denied` for retained or unapplied work, `stale` for a discard
  digest that no longer matches. The message names the next step
  (`worktree.Refusal`). Any other cleanup failure stays **uncertain**, even when
  the checkout is still there: a cleanup archives, commits and updates refs
  before it removes the checkout, so a failure can follow some of its effects.
  A refusal after which Crude could not pin the execution to the calling run
  again is uncertain too.

A capture reads the files of a checkout on a few workers and checks each
parent folder once, because opening a file costs far more on Windows than
reading it. The workers count each file against the baseline byte budget
before they read it, and each byte that a file grew while it was read before
they keep it, so the reads hold at most one read call each beyond the budget.
After the reads, each folder is checked again; a folder that became a link, or
stopped being one, fails the capture. A link that appears and goes again
during the reads is not seen, as before, when each path was checked once just
before its read. A new checkout's files are written the same way: its folders
are made parents first and each is checked once before files are written
below it, so a folder that is a link refuses the checkout. Its index
records file times once (`git update-index --refresh`), so later `git status`
calls compare times instead of hashing every file. The decoded saved baseline
and archived result are kept for two idle minutes (`evidenceCache`, bounded to
twice the baseline budget). The cache saves decoding only: each use first
streams the evidence on disk through SHA-256, so missing or changed evidence
fails as it does on a cold service. The cache holds private copies of the file
data and returns new ones. A cleanup checks the
archived result it wrote by the hash of the bytes on disk, and builds the
removed execution's archive by joining the verified evidence bytes instead of
decoding and encoding every file again (`archiveRecord`). On a 12,467-file checkout
this took review from about 6.5 s to about 1.8 s, creation from about 22 s to
about 11 s and a discarding cleanup from about 52 s to about 16 s on the same
Windows machine (`TestMeasureExecutionStagesOnARealRepository`
with `CRUDE_MEASURE_REPO` set to a disposable clone).

Reviewed discard durably archives actual results before removal, with links as
links, also after a preparation that did not finish. Ignored build output is
archived when it is small (1 MiB for a file, 32 MiB and 2,000 files in total);
larger files are listed by size and dropped, because a build makes them again.
Ignored output never blocks cleanup. Failed preparation
is never runnable and does not masquerade as intentional Keep. Missing, partial
and linked setup remnants use the same review/discard controls. Filters stay
switched off, so cleanup never runs a repository's driver. A damaged state keeps
its evidence and says why.

Active pins, live commands/terminals, unsaved or unresolved checkout documents,
selected executions, queued inputs and recoveries remain protected. Cold saved
root/child session references count too. Selection, explicit checkout-input
commit, terminal admission and final retention-check/removal share the mutation
boundary. Document ownership stays locked through cleanup; save or resolve
accepted checkout text before review. Intentional logical-project text is never
an isolated child's delta. Integrated cleanup still verifies its durable
committed/undone receipt and Local History safety snapshot.

Removed executions retain a compact ledger with exact provenance and archive
reference; baseline/result bytes move to an on-demand archive, not live inventory
or every model warning. No passive startup cleanup or archive expiry is implied.
Undo evidence is never deleted to reduce storage.

The early root/child system contract states this workflow once. The only
reminder is a context-only disposition note on the outcome of a child that ran in
its own worktree, delivered once when that child stops. Shared children get none.
There is no per-turn or per-request workspace inventory reminder: it repeated on
every step and reached agents that never delegated. Leftovers of a parent that
never acted remain visible through `execution.list` for the human or any agent
asked to clean up. See [prompt architecture](prompt-architecture.md#execution-lifecycle-and-workspace-wide-hygiene).

## Evidence and limits

`agent/worktree/service_test.go`, `parent_baseline_test.go`, `integration_test.go`,
`workspace/livedoc/execution_integration_test.go`, `execution_parent_test.go`,
`agent/session/worktree_e2e_test.go`, `parent_execution_test.go`, the hygiene regression
tests in worktree/session/core/workspace, and core execution journey
suites cover focused service and product paths.
`TestExecutionCleanupRefusalsAreDefiniteAndSayWhatToDo` (`core`) covers failed,
not uncertain, cleanup refusals, their next steps and pins of ended runs. Test presence is not a claim that
all gates currently pass. Native Windows filesystem/Git behavior, remote host locality
and distinct-host execution remain separate acceptance.
`app/live_execution_hygiene_test.go` is opt-in actual-model acceptance through the
framed core. It forbids shell/manual Git escape, seeds conflicting failed results,
stale pins, cold parked recovery, intentional Keep/live work and manual edits, then
requires cleanup, another researcher child and continued task output. Its optional
connected TUI mode uses the repository visual capture workflow. Passing selected
models is evidence for those journeys, not a guarantee of universal autonomy.
The hygiene journey was exercised with configured GPT Sol 6.1 and DeepSeek 4.1
Flash accounts, including connected Linux TUI captures at 160x40 and 80x24.
That run predates removal of the per-request inventory reminder; its explicit
human cleanup goal does not depend on that reminder, but it has not been re-run.
Research designs motivate isolation; they do not guarantee every repository,
setup command, dependency, filter or developer workflow is supported.
