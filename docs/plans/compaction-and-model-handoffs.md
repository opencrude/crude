# Compaction and Model Handoffs

> Status: IN PROGRESS — 2026-11-30. §4's owner-built continuation facts landed
> (see [Landed](#landed)); the rest of this plan is design only.

## Outcome and scope

One integrated change: manual/native/automatic compaction and model changes
preserve the same unfinished work, with correct accounting and no large cold
history replay. Minimize **total cost to finish equivalent work**, then avoidable
blocked time; never buy apparent savings by losing instructions or repeating work.
This is not a new agent framework, settings system, recovery supervisor or ledger.

This plan owns the remaining work in this category. The
[agent roadmap](agent-experience-roadmap.md) retains its broader scope;
[adaptive context](../reference/adaptive-context.md), [recovery](../reference/run-recovery.md)
and [settings](../reference/settings.md) describe shipped behavior until changed.
The scope includes every consumer of the affected state, not unrelated editor,
language-server, terminal or sandbox rewrites. No claim of identical model
reasoning, guaranteed provider cache hits or permanently bug-free software.

## Landed

These §4 items are shipped and described in
[work record and exact recall](../reference/adaptive-context.md#work-record-and-exact-recall):

- Pending human input is reserved verbatim before answered history; **Keep older
  input** bounds older input only. Before, a running turn whose prompt and
  steering were each larger than the checkpoint kept none of them verbatim.
- Both native and portable continuations carry a code-authored work record:
  models in order, activated capabilities, the repository's uncommitted
  changes, changed and read files, and the latest calls with outcomes. It is extended exactly across repeated
  checkpoints and costs no model call.
- The handoff names `history.transcript`, which reads the agent's own exact
  earlier messages, calls and results instead of a guess or a repeated run.
- Command output delivered with a settle notice is reported in continuity, so a
  checkpoint no longer calls it unread.
- The extraction rule tells every writer, including the native read-back, what
  the runtime keeps beside the checkpoint.

## 1. Keep the existing authorities

| Authority | Responsibility and principal implementation |
|---|---|
| Settings owners | Persist desired choices and inheritance. Application/workspace/session fields and explicit child selections remain their only source. No duplicated “active preferences” store. |
| Session/context owner | Admit/coalesce operations, capture source and target, and install one result. Extend `agent/session/compaction.go`, `agent/session/child_connection.go` and existing run preparation; use the existing context-owner identity, not the selected tab. |
| Turn loop | Settle a request/tool round and execute the admitted handoff before its next request. Reuse `agent/turnloop/run.go`, `agent/turnloop/precompaction.go` and `agent/turnloop/context_compaction.go`. |
| Provider layer | Exact wire projection, replay eligibility, usage normalization, capability/limit evidence and account request admission. Prompts remain in `agent/prompt/`. |
| Publication and recovery | `sessiondb.PublishContext` remains the sole context commit; extend its existing runtime-state/compaction/recovery publication. `turnloop.Supervisor` alone owns unfinished-run recovery. |
| Ledger and presentation | Existing request ledger owns charges; workspace derives projections; core transports typed commands/events; TUI paints them. No UI-side eligibility, pricing or lifecycle rules. |

Desired settings, effective execution and historical request identity are different
facts, not competing authorities. An operation retains a versioned reference to
the desired selection; an in-flight request retains its exact dispatched selection.
No network/model work under publication locks or on Bubble Tea's Update goroutine.

## 2. Close writer and trigger contracts

| Trigger/policy | Decision |
|---|---|
| Human or authorized agent explicit compact | Errand writes the complete source regardless of automatic method/off setting. Preserve current disclosed serving-writer recovery when Errand cannot run, but never use a newly selected destination to ingest the old history. A pending model handoff follows the stricter row below. |
| Model/account/wire or replay-scope change | After the current model response and tool-result round settle, **Errand checkpoint, then destination activation**. No native probe or full-history serving request to the new destination. If Errand cannot finish, retain a recoverable pending handoff; repair/retry/cancel, not a hidden expensive fallback. |
| Automatic: Auto | Compare eligible native and portable writers using the existing economic planner plus measured end-to-end route cost. Prefer native only when worthwhile and replay-compatible. No simultaneous speculative native and Errand writers for the same source. |
| Automatic: Provider only | Use the serving connection only; native first, same-model portable after a definite refusal/unsupported operation. Transient faults retain recovery semantics. Never silently bill Errand. |
| Automatic: Errand only | No native discovery/requests. Use the portable Errand path; retain the documented last-resort portable serving-writer recovery at capacity when Errand cannot run and the serving account permits it. Report the change. |
| Capacity, child and workspace-Errand loop end | Same writer policy and publication machinery. Preserve explicit automatic-off semantics and current loop-end eligibility; no duplicate loop-end compact after a manual compact or handoff. A switch/manual request is not suppressed by automatic-off. |

Keep `/compact`'s existing root-tab scope, including workspace Errand; do not widen
agent permissions or add another compaction tool. Children use the shared machinery
for automatic compaction and explicit model handoffs. Empty history is a no-op.
An exact, complete Errand checkpoint already prepared for this source may satisfy
the handoff without another model call. A smaller context is not by itself proof
that a handoff occurred.

Automatic failure below capacity retains the source and continues on the unchanged
serving connection when permitted; at capacity, existing recovery owns the failure.
An intentional Errand/destination model match is valid: extraction is still charged
as Errand work, not permission to start destination inference before commit.

## 3. One durable handoff, one safe boundary

`requested → waiting for boundary → extracting → committing → applied`
uses the existing operation/recovery states and IDs, with explicit cancelled,
superseded and failed outcomes; it does not create a second run state machine.

1. Validate the destination locally, record the exact target/context owner and
   pending selection. Settings save means **requested**, not already executing.
   UI Save/reset/inheritance, semantic settings controls and `agent_configure`
   enter the same owner path. New credentials/authority still require their owners.
2. Freeze the current request's account/model/wire/options and billing attribution.
   Finish accepted streaming output and settle its tool round once. Partial calls,
   uncertain effects and request failures follow existing recovery; never replay
   them to make the boundary look clean. Existing wait interruption/background
   command promotion can reach the boundary without killing long-running work.
3. Capture immutable source revision, accepted input IDs, writer identity and the
   complete destination projection: system/guidance, tools and tool adapters,
   media policy, reasoning, output/context limits and request options. Compact
   within the **destination's** actual available space. Freeze the Errand selection
   for this extraction; a simultaneous Errand settings edit affects the next one,
   unless its account is revoked and the existing owner cancels further requests.
4. Serialize against manual/native/background compaction through the existing
   owner. Preserve completed paid work. Reuse extraction notes/checkpoints only
   with matching source provenance; finish any newer suffix through the reducer,
   never as raw tool history behind the checkpoint.
5. Refresh live owner facts and admit steering without losing acknowledgement or
   source identity. A new message after the source cut remains new input after the
   checkpoint. Resolve append-only changes through existing checked reconciliation;
   incompatible revision changes cannot be overwritten or restamped as current.
6. Revalidate the latest desired target. Coalesce A→B→C before dispatch, and skip
   A→B→A when nothing has changed. Reuse/refine a completed portable result for a
   changed target rather than rereading the original source. Stale workers cannot
   install their old target. Account removal/reconnection fences them.
7. Atomically publish the archived preimage, checkpoint, effective connection
   transition, input/recovery receipts and terminal operation record through
   `PublishContext`. Only then send the destination request. Reset/reseed the
   destination's context/cache/cost projections; never inherit another model's
   measured occupancy or cache share.
8. Stop cancels execution and pending handoff work, not submitted input or saved
   desired settings. The next explicit continuation resolves any remaining
   mismatch. Idle switches must not invent an answer. Natural task completion,
   child completion and cancelled work never become a new task.

Model/account changes require this handoff. Passive limits and display/price edits
do not. Effort/tier/tool/guidance changes use existing boundary and append-only wire
facilities where supported; do not manufacture a paid compact for every setting.
Permission revocation remains effective at its own effect boundary, not delayed
until compaction. Other children and sessions retain their own selections.

## 4. One continuation contract, not more instructions

- Keep the existing portable intent/work/state/continuation representation and
  unchanged full archive. Native items are connection-bound accelerators, never
  the only recoverable copy. Reuse a readable signed summary; an opaque result gets
  one portable export from the paid item. Preserve that item during format/output
  repair; do not repay the full native source because a text export needs repair.
- Both native and portable continuations carry the same owner-authored facts:
  active human request/steering, answered status, current plan, live handles,
  pending deliveries and effective selection. The model's summary does not own
  these facts, grant approval, change task scope or declare a command complete.
- Reserve verbatim pending human input/child assignment before optional answered
  history; **Keep older input** bounds older input, not the active request.
  When the active input cannot physically fit, summarize its complete source with
  attribution and retained references, expose that limitation, and never silently
  clip it. Fail recoverably only when no valid continuation can fit.
- Preserve accepted decisions and reasons, rejected approaches, work already done,
  pending work and the exact next unfinished action. A correction steers the task;
  it replaces the objective only when the human actually says so. Completed work
  remains completed through repeated compactions and cross-model switches.
- Keep origins and immutable IDs: human input, tool evidence, peer reports, memory,
  proposals and runtime controls remain distinct. Preserve attachment/reference
  identity and availability; no invented image/document contents or automatic
  replay of large media. New model modality failures are explicit, not data loss.
- Syntax/section validation proves structure, not semantic fidelity. Do not reject
  a paid native operation merely for stylistic differences, or add a second
  per-checkpoint “judge” call. Repair the portable representation from the paid
  artifact; verify fidelity with independent continuation tests. Installation still
  requires complete, nonempty, nontruncated, non-tool-calling text, valid replay and
  capacity. A small-source **switch handoff** need not shrink: accept a valid fitting
  checkpoint rather than retry forever for a reduction. Automatic compaction still
  must reduce pressure or justify its economic benefit.

## 5. Cost, cache and speed are one decision

- Snapshot request identity and applicable rate evidence at dispatch, scoped to
  account/route/model and price version. Reconcile the provider's actual served
  tier on that same request. Record uncached input, cache reads, writes by lifetime,
  output/reasoning and unavailable fields without double counting. Unknown rates
  stay unknown; catalog estimates are not invoices. Late usage replaces its exact
  request once; model/settings changes never reprice historical totals. Every paid
  call keeps its operation/stage and producing identity, including failed native
  work before a portable fallback; never sum iteration/hop counts twice.
- Extend the current economic planner, not a new router: include discovery when
  needed, extraction, export/repair, failed paid attempts, cold writes and first
  continuations. Learn checkpoint size/cost from the actual rendered request and
  reported usage. Separate billable repeated input from context occupancy,
  including multi-segment Gemini responses. Missing cache reports are not zero.
- Cache eligibility includes exact prefix/options, producing route, age and
  provider evidence. A stored response ID or same model name does not prove a
  cache hit. Check destination prompt/replay compatibility **before** buying a
  native checkpoint that a changed guidance prefix would make unusable.
- Keep stable system/tools/history bytes while work is unchanged. Never attach a
  guessed-warm raw recent-turn tail. Native windows obey their own ordered replay
  contract. Compaction may create one cold boundary; subsequent unchanged requests
  must not repeatedly rebuild it. Collect supported cache diagnostics on actual
  requests rather than spending large history on probes.
- Preserve current single-pass extraction and shared source notes; merge in source
  order, not completion order. Parallelize independent reads/merges only through
  existing account-wide admission; respect foreground work and learned concurrency.
  Adapt only affected parts after evidence-based limit changes. Preserve configured
  reasoning, source coverage, cancellation and proven last-resort recovery.
- Background preparation remains owned, cancellable and source-fenced; its suffix
  is summarized before adoption. No repeated full-source reads per section, hidden
  fast-tier upgrade, arbitrary fixed summary size, recent-turn count or new timeout.
  Existing guards are retained unless a measured replacement passes their original
  regressions. Reuse generated bytes and immutable source storage; no per-frame
  transcript export, DB scan, provider probe or full-history checkpoint rewrite.

## 6. Native support is a verified wire contract

| Wire | Decision |
|---|---|
| Anthropic Messages | Use documented `compaction.instructions`; keep cached source configuration and signed block bytes. Retain on-demand/threshold distinctions, pause semantics and iteration accounting. Do not add a default keep-tail mode. |
| Public Responses | Follow the [prefix contract](https://developers.openai.com/api/docs/guides/keep-prefix-unchanged): omit top-level instructions on `/responses/compact`, preserve returned order/window, and restore supported configuration/tool updates correctly. Schema support for a field is not advice to use it. |
| Codex HTTP / Responses gateways | Verify the exact route. Standalone versus final `compaction_trigger`, streaming, storage, instruction requirements and output limits remain adapter-owned, not copied blindly from public Responses. |
| Gemini generateContent / Interactions | Use their native conversation, signature, context and usage contracts. No standalone native-compaction artifact was established in this review; managed Antigravity compaction is not that API. Add an adapter capability only when documented/advertised and behaviorally verified on the actual route. |
| Chat Completions / Ollama and unsupported routes | Same portable continuation and accounting contracts. Never infer native support from the model name, server state or a cache handle. |

Keep lazy discovery scoped to account, endpoint, wire/API version and model;
require a valid typed artifact and accepted continuation. Reuse existing catalog,
single-flight discovery, expiry, forget/removal fences and request-limit evidence.
One outage does not erase support. Manual/Errand-only/switch work makes no native
probe. A possibly billed native POST is never blindly retried after a lost reply;
preserve the current paid-attempt guard and provider retry-veto/quota rules.
Public CLI prompts are comparison material, not proof of current hosted prompts
or a reason to give different models conflicting task instructions.

## 7. Complete product integration

- **TUI:** retain existing Settings controls and one operation row. Show pending
  destination separately from the active producer, then the actual writer/result.
  Short activity text: “Will switch after this step”, “Preparing context with
  Errand”, or an actionable failure. Header remains muted telemetry. Disclosure
  contains stages, route, measured usage/cost and uncertainty; no normal-state
  notice spam. Live, hydrated, background-tab and multi-shell views agree.
- **Input/control:** composer text, attachments, selection and undo survive every
  outcome. Steering remains deliverable during extraction; queued new turns wait
  behind the owner. Settings saves, `/compact`, Stop, Retry and agent controls
  preserve exact receipts and targets across disconnects; admission is not success.
- **Other owners:** goals/verifiers, Plan mode/review, scheduled loops, memory
  extraction/recall, Board deliveries, child reports/claims/worktrees, tool approvals,
  terminal commands and Local History retain their lifecycles. Compaction cannot
  complete a goal, approve a plan, consume a report, restart a process or trigger
  recursive memory extraction. New facts come from these owners, not a summary.
- **IDE/core:** tab close/minimize, session/workspace switch and shell/SSH detach
  do not retarget or cancel retained agent work. Editor/Ask Crude context and media
  keep captured source identity; unsaved buffers and terminal focus are untouched.
  Suggestions, memory and review share billing/admission fixes without inheriting
  conversational compaction. Core shutdown cancels/joins owned work before DB close.
- **Persistence:** resume is passive; recover a pending operation through existing
  recovery, never automatically replay paid work. Fork keeps durable context and
  provenance but not live handles/permits/operations. Any saved-format change uses
  a frozen startup update, committed-preimage backup and one current reader;
  preserve existing charges, IDs, history and unknown evidence. Existing authorized
  core-restart rules still apply, including revocation on settings/input changes.
  Diagnostics retain IDs, hashes and usage, not credentials or exported private
  transcripts; opaque provider items remain private replay data.

## 8. Acceptance matrix — one integrated delivery

Define expectations before implementation. Extend existing fixtures rather than
introducing another harness; simulators establish wire/ownership behavior, not
real-model fidelity or real bills.

| Exercise | Required result |
|---|---|
| Manual, automatic, overflow, loop-end and switch; Auto/Provider only/Errand only/off | Correct writer, one operation, complete source, no prohibited probe/fallback, truthful no-op/error. |
| Empty/tiny history, already prepared checkpoint, destination equal to Errand | No redundant extraction, false nonshrinking failure or role/billing confusion. |
| Root/child/workspace Errand; UI, semantic control and parent configuration | Same safe boundary, source/target ownership and continuation; no inherited authority or other-agent changes. |
| Every registered protocol-pair projection; same-account model, account-only, smaller window and media/tool differences | Destination receives only valid compact state; current request keeps its old identity; known unsupported combinations fail without history loss. |
| Warm, expired and unknown cache; dense 500K–900K histories; small Errand windows/body limits | No cold raw-tail replay; measured compaction/export/first and later continuation costs; correct capacity, cache writes and rate availability. |
| Repeated compaction and Claude/Gemini/Codex continuation on controlled real routes | Preserve goal, accepted corrections, conditional approval, completed effects and next action; no invented work, repeated replies or dropped steering. No claim of identical hidden reasoning. |
| Switch during upload/thinking/stream/tool batch/approval/wait/compaction; A→B→C and A→B→A | No half-switched request, duplicate tool, swallowed input, stale installation or unnecessary second extraction. |
| New steering, child/command completion, guidance/tool/settings change during extraction | Latest owner facts win; immutable source remains attributable; only valid suffix/result is committed. |
| Quota/veto, 413/context/output limits, timeout, malformed/truncated artifact, lost paid reply | Existing classification/adaptation/paid-write guards survive; recover or defer correctly; no silently charged retry or partial checkpoint. |
| Faults after admission, each provider response, before/after publication and during final ACK | Exact source survives pre-commit; committed state survives post-commit; restart adds no provider/tool call and no duplicate charge. |
| Price/selection edit during an in-flight request, concurrent accounts using one model ID, late usage and tier downgrade | Old producing identity/rates remain attributable; exact usage revision changes only its request; totals match live, resumed and exported views. |
| Two shells, SSH impairment, narrow/desktop sizes, stop/retry, minimize/switch/reopen/fork | Same pending/active/terminal state and historical costs; drafts, focus and other work remain intact. |
| Goals/loops/Plan, memory, approvals, claims/reports and Local History | Original scheduling, authority, history and recovery contracts unchanged. |
| Dense UI and low-resource core under concurrent extraction | Existing frame/allocation/publication gates pass; CPU time, admission wait, network wait, extraction/merge/export and commit time measured separately. |

### Completion gate

One implementation and acceptance set, not staged partial delivery:

1. Reproduce each confirmed defect; retain unresolved cost-repricing suspicion as
   unconfirmed until traced. Bind evidence to exact code, route and workload.
2. Add deterministic boundary/race/fault tests, then implement through the owners
   above. Preserve existing archive/publication, replay, recovery and extractor
   suites; do not weaken fixtures or ceilings to pass.
3. Run focused and full build/test/race, conventions, design/docs, benchmark and
   wiregen/check gates under the [validation workflow](../guides/validation.md).
   Record source/request counts, allocations and before/after latency distributions.
4. Run opt-in real-route tests with synthetic representative histories and explicit
   cost attribution, including first continuation and subsequent cache recovery.
   Compare equivalent completed work and repeated-boundary drift, not a tiny recall
   ticket alone. Use existing Linux/Windows tuishot workflows sequentially, close
   captures, and cover supported native platforms and clean/impaired remote links.
   Unavailable platforms/routes remain named unverified gates, not passes.
5. Update adaptive-context, prompt, recovery, settings, session-command, control,
   protocol, chat/usage and performance references together; reconcile dated
   evidence without presenting old implementations as current. Remove competing
   paths and obsolete plan text. No implementation-complete claim while a known
   reproduction or required acceptance gate fails.
