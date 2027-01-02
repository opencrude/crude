# Adaptive context handling

> Status: Current - connection-scoped capacity, reasoning-aware extraction, transactional recovery, and owner-authored continuity.

Prompt ownership, guidance budgets and development rules are defined in
[model prompts and project guidance](prompt-architecture.md). This reference owns
context admission, extraction and recovery, not a second set of prompt templates.

## Product rules

These are the user's decisions. Every change in this area keeps them; the
sections below describe how.

1. **Native first, then the whole history.** For automatic compaction, Crude
   tries the provider's [native compaction](#native-compaction-on-custom-connections)
   on the selected account while the provider holds the conversation in its
   cache. When it is not available, not worth it or fails, Crude writes a portable
   checkpoint of the whole history, as manual `/compact` does. It never trims
   or drops history to fit. If the provider confirms a quota limit or asks
   Crude not to retry, only a different connection can write that checkpoint.
   Without one, Crude keeps the history and reports the reason.
2. **A running agent keeps its momentum.** Automatic compaction happens at a
   safe request boundary and does not stop the run. After the checkpoint the
   agent continues the same step: the turn in progress, its steering, running
   commands and children stay current, and answered requests are marked as
   answered.
3. **The continuation keeps its contract.** Every request after a checkpoint
   carries the current system prompt and all tool definitions. Only the
   history is replaced.
4. **The user's own words survive.** The prompt and steering of the turn in
   progress stay verbatim and pending whenever they fit the continuation, even
   when they are larger than the checkpoint. Earlier, answered prompts are kept
   verbatim, newest first, up to the retention budget (**Keep word for word**: by
   default the size of the checkpoint; the agent setting allows 1,000 to
   200,000 tokens). Prompts that were already answered stay verbatim in one marked
   `<answered_human_requests>` block, so their requirements still bind but are
   not answered again. Each later checkpoint selects from that block and newer
   human input. It does not need the model to quote older requirements. A child
   keeps its whole latest assignment when it fits.
   An input too large for the budget is carried by the checkpoint text, and the
   full original history stays archived.
5. **No raw history behind a checkpoint.** A checkpoint written by Errand or by
   the serving model replaces the old history. Crude does not attach earlier
   raw messages or tool output behind it: that costs money, and the checkpoint
   already carries the state. Beside every checkpoint, from every writer, Crude
   puts a small [work record](#work-record-and-exact-recall) that it builds
   itself from the tool calls, their results and the repository. Exact earlier
   detail stays readable on demand from the agent's transcript.
6. **Manual compaction is authoritative.** A compact order from the user or the
   main agent runs at the next loop boundary, also while the agent is running.
   Running work never makes Crude refuse it, and the user always sees the
   outcome. Errand writes it from the complete context, with every Compaction
   setting, and the agent continues from the checkpoint where it was.
7. **Recover instead of stopping.** A recoverable failure (rate limit,
   transient outage, rejected native artifact, output ceiling) is retried or
   adapted inside the loop. Only a run-level fault stops the run, and the run
   stays recoverable. User authority and short, plain messages stay intact.

## Failure and ownership

The reported manual-compaction failure sent about 498K estimated input tokens to
an extraction connection using a 256K window. The old implementation sent the
entire history to each of four stages, then retried the same impossible input.
Automatic compaction used only the main model's window, and explicit Errand
category capacity was not bound to its connection.

Provider request usage remains the ordinary-context authority. The per-agent
meter adds reported completion and semantic local deltas, including changes to
tool schemas during the turn. Normal request admission consumes that projection
instead of contradicting it with a fresh full-history estimate. A provider or
account switch cannot reuse another connection's persisted usage baseline.

Each explicitly configured context window is scoped to its category connection.
Unconfigured connections use discovered metadata or the existing default; that
default is a planning estimate, not proof of actual provider capacity.

## Authoritative context publication

`sessiondb.PublishContext` is the runtime publication transaction for a context
owner. It checks the source revision and atomically commits transcript deltas,
active context, immutable message identities, recovery and delivery receipts,
and compaction state as applicable. Full immutable identities retain facts absent
from the presentation transcript. Transcript comparisons use its actual persisted
representation; they never replace the full identity check or restamp an existing
message's metadata, turn, owner or timestamp.
Provider replay items in that transcript comparison use the JSON encoding written
to their column, not the provider's original JSON whitespace or HTML escaping.
This does not normalize or mutate opaque replay data in the active context, and
changed replay values, scope, order or provenance still fail the immutable checks.

Root publishers serialize publication and live-state installation under the
session message lock. A checkpoint can add accepted output between committed
deliveries only if it retains every committed source message in order. It cannot
relabel an old snapshot with a newly loaded revision. Failed finalization cannot
roll back a later admission. Complete tool rounds are published together after
partial checkpoints, never through successively shorter prefixes. There is no
root write buffer or child whole-transcript replacement writer.

The accepted admission checkpoint is a source for its execution, not a second
live revision owner. A journal control can commit between acknowledgement and
execution startup or preparation. Startup reconciles those exact facts into the
checkpoint under the message lock; it never assigns the checkpoint's older
revision or active-context snapshot back over the current owner.

Completed tool results obtain one stable message identity before their first
partial-round checkpoint and retain it at final publication. An unfinished native
parallel wrapper is different: its changing leaf evidence is stored in the recovery
envelope's `InFlightTools`, not committed as an immutable provider tool message.
Finishing the wrapper publishes its final result once and clears that evidence.
Typed tool outcomes are optional immutable message evidence. Ordinary history
does not allocate inline result strings on checkpoint copies. Tool-call metadata
is keyed by Crude's internal call ID, so a reused provider ID cannot rewrite a
prior result's duration, operands or disclosure evidence. Display snapshots keep
factual content separately from model-only repair advice in the existing metadata.
Passive interruption materializes captured completed leaves with an explicitly
unknown wrapper outcome; it does not replay the batch or erase attachments.

Root and child publication both reconcile independently admitted exact lifecycle
controls. Child revision conflicts re-read and validate the authoritative source
with a bounded retry; changed or missing committed non-control messages still fail
closed. The recovery lock spans publication and live installation, preventing a
late acknowledgement from overwriting a newer snapshot. Runtime-notice admission
commits its receipts first, then checkpoints the entire admitted batch together.
Rejected reservations are never prematurely checkpointed and subsequently removed.

Active request order and accepted archive order are different projections. Late
steering, its hidden preparation, controls and compaction can legitimately place
shared identities differently. Active-context reconciliation preserves committed
request order; archive reconciliation preserves its own existing chronology and
validates shared identities by exact bytes and uniqueness, not relative position.
Neither projection may reorder the other or turn a valid Stop into a storage
incident. Resume hydrates provider facts from full immutable identities, never
rebuilds canonical recovery input from the lossy display projection. Compaction
mints identities for new checkpoint/history/continuity messages at creation;
retained human messages keep their original identities.

Compaction retains the revision captured when its immutable source is published.
Installation fails closed if that source changed during extraction. Stopped
children use authoritative current context, retain newer facts and original
transcript metadata, and commit their stop boundary and recovery state together.
Parent result/mirror publication is a separate checked transaction; a mirror
failure leaves an actionable retry rather than acknowledging unfinished work.

Accepted local input consists of its immutable original plus an input-owned,
hidden preparation suffix. Reference bytes and exact source identity, supplied
ContextParts, current plan, recall, prior-session and runtime facts are captured
before acknowledgement. Duplicate admission returns the same receipt; Continue
reuses successful preparation rather than reloading mutable references. Invalid
ownership, configuration or storage preserves the original and selected identities
in the checkpoint and blocks unsafe advancement. Missing/empty pasted-image captures
and mismatched image bytes instead exclude that exact attachment, record immutable
unavailable-attachment evidence and publish a warning. The original human text,
good attachments and stored evidence remain intact; normal sends and mid-run
steering continue without replay or manual history editing.
MCP selection is not a grant, and external
context remains attributed data. Explicit empty model modalities remain disabled,
not unspecified. Storage errors during enabled recall fail closed.

Closing rejects new reservations and preserves prepared inputs without enqueueing
execution after the shutdown boundary. Stop changes execution ownership, not
accepted input ownership. Neither action may delete a submitted human input,
return it to the composer, or overwrite a newer unsubmitted draft.

New accepted wire messages receive their stable identity before archive, active
context and checkpoint installation. Finalization retries reuse those identities
and authoritative committed facts; rendered final text is not a second source
from which to manufacture another assistant message. A durable turn mirror must
succeed before completion is acknowledged. Input's owning turn and generation
are reserved before publication, and first/last human-prompt metadata commits in
the same transaction as the transcript row.

Known earlier session formats are updated by the core before it opens a workspace.
Backups include committed SQLite WAL pages; associated references and Local
History objects stay in place. Validate full typed
context/checkpoint sources before populating an identity registry; the lossy
transcript projection alone is not authoritative. Preserve existing IDs, unknown
historical identities, metadata, timestamps, provenance, pins, receipts and
history. A newly established revision baseline is not evidence of past publication
counts. Verify conversion in a transaction under the writer lock. Verify passive resume
without provider, tool or child replay.

## Layered policy

1. Admit BTW and runtime child-result notices before measuring pressure. During
   an ordinary provider upload, a newly queued BTW note cancels and rebuilds
   only that request while no model output has started and the uploaded body is
   at most 90 percent complete. The agent drains every ready BTW note, reruns
   context-pressure admission, and uploads one replacement request; this internal
   rebase is not a user cancellation or a successful provider request. Once the
   upload is past 90 percent, accepted, or streaming output, notes retain the
   normal next-request behavior. A queued note is rechecked if the transport
   starts another upload attempt with the old body.
2. Decide when to compact with the adaptive policy below (or the user's
   explicit percentage, bounded by the main model's normal response and
   safety reserves). Extraction plans each request independently against the
   selected writer's capacity; a small extraction model uses smaller
   source chunks instead of forcing early compaction of a larger main model.
3. Persist the exact source before any extraction. A source that fits the
   writer's known limits goes in one request and preserves message order;
   extraction on a different model, endpoint, or no-tools envelope need not
   share a cache entry. A longer source is divided into attributed parts. Each part
   keeps message order, Unicode boundaries, origin, tool identity and source
   offsets. Independent requests read the parts; the reducer merges their notes
   in source order, not completion order. A later correction can supersede an
   earlier decision. Missing sections use the same notes. A narrower limit
   splits the affected part rather than resending every completed part. Keep
   the full source if extraction or validation fails.
4. Prefer one request for the four sections (intent, work, state and
   continuation). When separate requests are needed, the first request over
   the common prefix starts before the others. When it yields output or
   finishes, the others can run in parallel. This can let the provider reuse
   the prefix; it does not guarantee a cache hit. Final usage and limit evidence
   guide new plans and retries, not requests already in flight. The model's configured
   reasoning remains active on every extraction request. The response
   allowance follows its model output capability and each request's available
   context, including hidden reasoning; it is independent of checkpoint text
   length. On truncation, the extractor carries less source per request so the
   next one has more response room. It never repeats an identical truncated
   request or installs partial text.
5. **Limits.** One extraction-limits owner decides what a request on the
   writer's connection may carry: the advertised context window, the
   configured and catalog output ceilings, and the limits learned for the
   connection. A provider or route often accepts less than it advertises, so
   the evidence in a rejection narrows them, and every later request and stage
   of the compaction plans within them:

   | Evidence | Adaptation |
   |---|---|
   | Context rejection with a stated window ("maximum context length is N", "N tokens > M maximum", Gemini's input token count, TGI, LM Studio, Cerebras) | Window = the stated maximum, converted into Crude's estimate with the provider's own count of the rejected request |
   | Context rejection without a number (llama.cpp, Ollama, DeepSeek wording) | Input limit = two-thirds of the rejected request |
   | Output parameter rejection (`max_tokens`, `max_completion_tokens`, `max_output_tokens`, `maxOutputTokens`, `max_new_tokens`, `num_predict`) naming the sent value | Output ceiling = the stated bound less one (a range can be exclusive), or half the sent value |
   | HTTP 413 from a provider or a proxy, `request_too_large`, a stated payload size | Body limit = nine tenths of a stated byte limit, or two-thirds of the rejected request's size |
   | HTTP 429 "Request too large ... tokens per min" | A per-request token limit, handled as a stated window; waiting never helps |
   | 400 or 422 without a parameter, credential, permission, model, policy or quota code | Halve the input and the output allowance until a request is accepted; when even a request below 4,096 estimated tokens is refused, or the limit no longer leaves room for the request's own instructions (when planning parts or merging notes), restore the limits and stop with the provider's refusal |
   | The same large request timed out twice (408, 504, 524, deadline, interrupted stream) | Halve the input |

   **Concurrent requests.** Model requests share admission by configured
   endpoint and account, including requests from other agents and models.
   Each accepted request can open a further place. A refusal that explicitly
   identifies overlapping requests reduces admission, including to one. Keep
   the place until the body closes, not just until headers arrive. The inferred
   upper bound expires. Generic 429s, per-minute token limits, quotas and
   retry vetoes are not evidence of a concurrency limit. Each request owner
   still decides whether replay is safe. Single-attempt operations are not
   replayed by the admission layer. Native checkpoint bytes and stored-response
   IDs remain bound to the producing wire; they never travel with this limit.
   Removing an account or forgetting its learned limits releases idle capacity
   records. Existing callers, including waiters, share the same gate until
   the last one leaves. The next use starts with fresh capacity.
   A delayed response cannot restore a retired gate's feature limits.
   The same account, route and model checks apply to rejected Gemini
   thinking levels. A request can adjust to the rejection without teaching
   another account to use a different level.
   A threshold receipt belongs to the exact compaction check that issued
   it. Removing and recreating an account does not revive old receipts.

   Rate limits and overloads are retried with the provider's advice, not
   shrunk. A compaction makes at most 16 adaptations; each makes the next
   request strictly smaller, so extraction converges or stops with the
   provider's evidence.

   The app-owned `model-catalog.db` keeps the learned window, input, output,
   body and sectioned limits under the Errand agent profile, the exact provider
   endpoint and protocol, account, and model. New sessions, workspaces and
   process restarts start within them, so the next compaction does not repeat
   the failure; other profiles and connections do not share them. A limit the
   provider stated or proved lasts seven days; a limit Crude inferred lasts one
   day and is saved only after the smaller request succeeds. An unexpired limit
   is never raised by a weaker observation; an expired one is rediscovered.
   Forgetting an account's compaction checks, or removing or reconnecting the
   account, deletes them. This is separate from the user-configured output
   ceiling, which remains an upper bound. Tighten estimates when reported usage
   exceeds the estimate.
6. Size the final XML checkpoint against the actual continuation model's
   remaining context after its system prompt and tool schemas. There is no
   independent 16K checkpoint ceiling or fixed per-stage quota. A complete
   extraction that exceeds the remaining space is refined with the same model;
   older verbatim human input is retained newest-first up to the size of the
   checkpoint itself (an explicit agent setting of 1,000 to 200,000 estimated
   tokens replaces that bound), then further bounded by whatever continuation
   space actually remains. The current turn gets this space first. Consider
   both newly answered requests and those retained at the previous checkpoint
   for the remaining space. The escaped history block must also fit. Leave an
   oversized request to extraction; the original source remains archived. Reject empty,
   tool-calling, control-invalid, truncated, nonshrinking, or over-budget results.
7. Commit the complete checkpoint, previous generation, and terminal lifecycle
   atomically. Only then consume notices and BTW admission. Cancellation or any
   pre-commit failure retains the source and installs no partial checkpoint.
8. A normal provider request rejected for canonical context overflow triggers
   bounded compaction and retry only when no output was accepted. Recovery
   targets at most half the projected input, with at most three recoveries before
   a successful normal response. Authorization, malformed schema, cancellation,
   and generic payload-size errors are not misclassified as context overflow.
9. The installed context ends with a fresh code-authored continuity handoff, not
   a retained historical prompt. Known durable human-turn state takes precedence
   when deciding whether the request was answered; the standalone path uses
   message-order evidence only when that state is unavailable. An answered
   request is represented by the checkpoint rather than appended as new-looking
   user input. Retain the active request and steering text first, then their
   captured attachments, newest bundles first within the remaining budget.
   A picture, document or recording that the model already had goes as the path
   of its captured copy, not as bytes: a reply comes after it in the source,
   the copy is on disk and the agent has `read_file`. Six screenshots made the
   first request after each compaction 1.7 MB instead of 0.2 MB. The changed
   bundle has its own identity (`-references-sent`); the archive keeps the first
   one. New input, and a file without a captured copy, keep their bytes.
   Keep each bundle whole, in source order and with its original hidden identity.
   Never reload the file, infer an attachment from a label or restore old
   turn context. Oversized bundles remain in the archive.
   A child's latest assignment is not reduced to that recent-input limit:
   it may use all available continuation space, but still falls back to extraction
   when it cannot fit safely.
10. Runtime owners are sampled again after extraction. The handoff carries the
    current plan and session selection plus exact async handle/command/cwd/PID,
    status, output length and observed cursor, and child identity/status. A
    running command has no exit code. Snapshotting never advances output,
    signals or restarts work; model extraction cannot override fresher owner data.

Command output admission is separately bounded before it can create pressure:
`read_async_output` returns one raw-byte page (32 KiB by default, 64 KiB maximum)
with `next_byte`, `total_bytes` and `has_more`. Completed synchronous commands
larger than the inline budget return a head/tail excerpt and a retained handle.
Agents are given a session-owned cross-platform `CRUDE_TEMP_DIR` for noisy logs
and intermediate artifacts. A tracked background command (explicit or promoted
after the foreground window) that completes, fails or times out on its own is
delivered to its owning agent as one durable runtime `command_outcome` event:
admitted at the next safe boundary or waking the idle agent, so agents never
poll for completion. Explicit kills, inline-reported exits and retained output
of already-settled commands are not reported again. Compaction continuity records only owner-observed
output length and cursor; it never reads the skipped bytes.

Extraction contracts, stage wording, attributed source-fragment envelopes and
checkpoint assembly live in `agent/prompt/compaction.go`; `agent/` retains admission,
chunk/retry execution and validation. `agent/prompt/runtime.go` renders the continuity
handoff from session/file-owner facts, not model-authored estimates of live work.

Across normal turns, earlier runtime handoffs remain in the accepted prefix and
fresh owner facts append with explicit supersession. This preserves prompt-cache
and [Responses delta-upload](prompt-architecture.md#responses-delta-uploads)
eligibility without making an old snapshot current. Compaction still replaces
the active context transactionally and starts a fresh transport chain. Context
admission and reported usage always use full inherited context, not delta bytes.

`ContextCompactionPercent: 0` still disables automatic pressure and overflow
recovery; manual `/compact` uses the same extractor, and a `/compact` accepted
by a running turn compacts at its next step regardless of that setting. That
request ends the turn's waits at once and always summarizes the complete
current source; extraction treats an earlier checkpoint in the source as older
state that later messages supersede. Checkpoints keep four
sections whether they were extracted together or one at a time; chunk progress is additional truthful detail within a stage.
The chat boundary and the agent activity strip report the same operation:
while manual compaction is active, its progress replaces the paused turn's
plan activity; after success the strip says the context is ready to continue.
The transcript remains archived, while the checkpoint replaces the active
context. On resume, the durable boundary supplies the settled status until a
new turn starts. Automatic compaction resumes its interrupted turn instead of
displaying a manual completion prompt.
Manual operations retain their own exact operation identity independently of a
completed/stopped model turn. Its terminal fence still prevents old output from
reactivating work, while compaction lifecycle/progress reaches every connected
shell. Duplicate or late progress cannot reopen a settled operation.

Input submitted during manual compaction is acknowledged only after it enters
the session's durable ordered queue. Both shells see one pending human row;
only the submitting shell may consume its exact unchanged draft. The pending
marker is part of the replicated message contract. A successful checkpoint
admits the next prompt. Stop of an exclusive compaction cancels every waiting
send, not just the head. The session fences outstanding reservations before
signalling the worker. A send that loses this race gets no receipt and keeps
its draft. The worker commits the cancelled operation, display-only copies
of all waiting messages and the empty queue in one SQLite transaction.
Neither cancelled text nor its attachments enter provider context. A Stop
after the checkpoint has claimed its commit cannot cancel replacement work.
Closing or losing a worker without a user Stop preserves waiting input.

A checkpoint failure holds the queue for `/compact`. A failed cancellation
holds it for a cancellation retry, not a new extraction. The hold survives
reopen; a delayed wake cannot dispatch the head. Normal dequeue, context
admission and its recovery checkpoint commit in one SQLite transaction before
execution or settlement is announced. A failed dequeue preserves the queue,
reports the problem in Notices and starts nothing. Queue-only
sessions are never pruned as empty; cold resume restores pending rows passively
and rejects corrupt queue data instead of overwriting it. Loading occurs in the
session creation/resume worker, not UI preparation, hydration or painting.

Core job capacity and durable receipt replay checks precede owner preparation,
so a refused/repeated request cannot leave compaction ownership reserved.
Shutdown cancels extraction and joins its owner before closing persistence;
final session metadata is mirrored from the settled on-disk database, never a
closed borrowed handle. Follow-up turns retaining an unchanged checkpoint do
not re-archive its evolving generation under an immutable archive identity.
The active plan lives in the session's plan store, outside the compacted
conversation. Each new human turn receives its current revision and complete
step snapshot as hidden runtime context; the stable system planning contract
asks the model to compare it with the new request and revise or close stale
work. The runtime snapshot is data and is never attributed as a user message.
Supplied steps replace the current ordered snapshot exactly; omitted obsolete
steps survive only in immutable revision history. A materially superseding goal
uses explicit `replace=true` with objective and complete steps, atomically resetting
step provenance while retaining the plan identity and its audit history. Generic
and native interfaces share this contract. Milestone updates and honest final
closure remain model obligations, not inferred successes by the runtime.

The September 29 failure sent roughly 598K input tokens with a 3,936-token
generation cap derived from a 16K checkpoint split. The DeepSeek extraction
model used high reasoning, consuming much of that response allowance before
the work stage returned `length`. The former workaround disabled thinking;
that quality regression has been removed. Request capacity and checkpoint size
are now calculated separately, preserving the user's selected reasoning mode.

## Request boundaries and provider replay

Responses delta uploads and inline-image replay recovery are specified in
[prompt architecture](prompt-architecture.md#responses-delta-uploads).

- Wire/model/account/config switches are ordinary request boundaries. Preserve
  the canonical transcript and exact tool identities; the destination adapter
  owns schema-valid projection and only outgoing opaque replay is filtered.
  Never clear history, force a producing protocol, or add transport-level tool
  vetoes for forms an adapter can encode. Cold transition requests are expected;
  unchanged subsequent projections must preserve their warm prefix. Guard every
  registered protocol pair through resume, real tool loops and compound settings
  changes, not only empty-session protocol switches.
- Provider-reported request input is the context authority. Project the next
  request from that baseline plus reported completion and semantic local deltas;
  fallback estimation is `ceil(runes/4)` over canonical content, never stream
  envelopes or repeated provider-item wrappers.
- Completed provider replay metadata is canonicalized before estimation,
  persistence, replay, and logging. OpenAI reasoning fragments merge once;
  signed or encrypted protocol blocks remain byte-exact.
- Opaque replay state is bound to the producing provider endpoint/protocol and
  exact request prefix. Request-local filtering never mutates the transcript:
  cross-provider or changed-prefix turns omit opaque reasoning, while a model
  switch on the same provider preserves it for the provider's documented
  compatibility check. Compaction summarizes visible/tool state only and never
  attempts to inspect ciphertext.
- Established partial stream interruptions never replay a stochastic request. Commit
  canonical partial assistant output and append one hidden continuation request;
  if tool-call construction was interrupted, execute none of those calls, drop
  malformed protocol fragments, and ask the model to issue complete calls from
  scratch. Upload/header stalls may retry the original request because no model
  output was accepted.
- Provider-reported output-parameter ceilings are distinct from context-window
  errors. A typed 400/422 naming the exact sent output token value and valid
  upper bound reduces that stage's allowance, not its source or thinking mode.
  App-wide `model-catalog.db` retains the lowest confirmed ceiling keyed by
  Errand agent profile, provider endpoint/protocol, account, and model across
  new sessions/workspaces and restarts, expiring after seven days. Never tie
  this learned transport capacity to one session DB or retry a known-invalid
  output request for every stage. Recursive source reduction still recomputes
  the response room for each smaller request under the learned ceiling.

## When to compact: adaptive policy and background preparation

`agent/turnloop/precompaction.go` owns the decision; there is no fixed fullness default.

- **Physical.** The next request must fit the window with the model's full
  output allowance and safety reserve (the hard limit). Reaching it, or a
  provider context-overflow rejection, requires a checkpoint before sending.
- **Economic (default).** With the dispatch rates of the main and compaction
  connections (a configured price, else the catalog), each accepted request
  adds the share of its input spend that a checkpoint would have removed,
  including reported cache writes at the cache-write rate. Compaction is due
  when that accumulated excess reaches the price of compacting (extraction plus
  the cold cache of the next request, at the cache-write rate where the
  provider bills writes): a ski-rental heuristic, not a guarantee about actual
  billing. Learned compaction cost and checkpoint size
  replace the first estimate. Prices and usage are optional provider data and
  a general rule covers their absence. Unknown prices use the common relative
  prices (uncached input 1, cached read 0.1, output 4, both models alike), so a
  cached context is cheap but never free and still earns a checkpoint past the
  quality floor instead of riding to the capacity cliff. Missing usage or cache
  reports read every previously seen token as cached and only the growth since
  the previous request as new: the cheapest physically possible reading, so
  missing data never compacts sooner than reported data and never switches the
  rule off. The planner lives in the agent's precompaction slot, so short human
  turns accumulate across runs.
- **Quality floor.** A checkpoint is lossy, a cost the spend accounting cannot
  see, so the economic rule never compacts below half of the hard limit
  (`economicFloor`), and a prepared checkpoint is not adopted below it either.
  Without the floor a cheap Errand model next to an expensive main model
  compacted a 1M-token window at ~90K tokens after a few steps. Below the
  floor only the physical trigger or an explicit percentage compacts.
- **Explicit.** A user percentage is a boundary: past it the next request
  waits for a checkpoint, unless a checkpoint that could not get below it
  deferred the next attempt (see below). `0` disables automatic compaction.
  Entering **Auto** chooses the adaptive policy even if a parent sets a
  percentage. Clearing the field instead inherits the parent choice.
- **Live choice.** Before every step the root run reads the session's current
  passive settings (`agent.LiveSettings`): compaction percentage, retention,
  maximum output and the Errand compaction connection. They change no system
  prompt, tool list or history bytes, so a change in Settings while a turn
  works applies at its next step without invalidating the cached prefix. The provider
  still decides the actual cache hit. Manual compaction and capacity protection
  remain separate from the economic rule. Connection and tool-list changes
  use their own request or attempt boundaries. A child follows its launch role's passive settings, including named profile
  overrides. This does not change its tool permissions or file ownership.
- **Preparation leads for the portable path.** **Prepare early** in Settings →
  Compaction turns it off (`Agent.NoPreparation`): the checkpoint is then written
  when it is due, with the same result. Background preparation starts halfway to the trigger
  (a quarter of the excess once three quarters of the quality floor is
  reached, halfway in tokens for capacity and explicit percentages) and runs while the agent keeps working, at most one job per
  agent. A ready checkpoint is adopted when the trigger fires; in adaptive
  mode it is adopted as soon as the accumulated excess covers the cold cache
  of the next request plus any outstanding reduction. Only the prepared prefix is already paid for. The job lives
  in a slot owned by the session (roots) or the child loop, so it survives the
  end of a run and the next run adopts it when its source is still the start
  of the context (`contextDigest` over message identities). A connection
  that refused concurrent requests (learned in `model-catalog.db`), or whose
  next checkpoint will try [native compaction](#native-compaction-on-custom-connections),
  compacts synchronously instead.
- **What is adopted.** Every model-written checkpoint covers the entire history at the boundary. A background snapshot covers complete rounds. If new messages arrive, finish the checkpoint from the prepared summary and the new messages, without rereading the old prefix. The full original history remains authoritative for archival and bounded human retention. Only the checkpoint, retained input, fresh runtime handoff, current system instructions and tools continue. No raw tool tail is attached behind a rewritten prefix. Manual and overflow requests use the complete current source directly.
- **Survival.** Background failures back off exponentially and never block.
  The capacity margin is the largest actual step growth since the last
  checkpoint. Compare the next projection with the accepted input size, not
  the old projection of that same request. The provider can correct an
  estimate in either direction. A correction changes fullness immediately,
  but is not a new reply, tool result or input and does not satisfy a
  growth-based retry. Real jumps can still bring a prepared or synchronous
  checkpoint forward. An exclusive checkpoint also resets the old planner.
  At capacity, after
  the compaction model's adaptive handling (parallel parts, staged sections,
  learned limits, retries) has failed because the connection is
  unavailable (credentials, missing model, outage) or cannot fit even a small
  part within its limits, the agent's own model can write that checkpoint. It need not have a separate endpoint.
  Provider only never switches to Errand. If no complete checkpoint fits, keep
  the original history for recovery. Do not send a partial rewrite.
- **Visibility.** Preparation is reported as `context_precompaction`
  (`started`, `progress`, `ready`, `failed`, `cancelled`, `discarded`). The
  owning slot publishes lifecycle directly; extractor progress uses one adapter,
  never an event filter that drops the slot's own terminal state. Exact job IDs
  fence stale progress and completion after discard, replacement or shutdown.
  Agent details explain **Context summary** preparation/readiness and that agent
  work is not blocked; the telemetry-only header shows no maintenance label.
  Adoption emits the normal compaction
  boundary with trigger `background`. When the run must wait for an
  unfinished job, that wait is announced as the job's boundary; if the job then
  fails or its checkpoint does not fit, the boundary settles as a deferred
  failure before the run compacts synchronously, so no boundary stays active.

### Reading the current room

A native agent can read `context_room` with [agent_inspect](control-contract.md#agent-context-compaction)
on itself. The tool batch carries an immutable reading from the accepted
request and its own planner. The token boundary is the earlier of the
explicit threshold (if set) and the input limit less the growth margin.
A current deferral can raise it, never beyond the input limit. This is not a
prediction of a cost-based decision, new tool output or provider rejection.
There is no periodic check, prompt notice or additional trigger.

### Auditing a compaction

Expand **Compacted context** for the reason, policy, input limit, largest
step and largest signed correction where known. The estimate after compaction
is split into instructions, tool definitions, summary (including native
replay), earlier requests, pending input with attachments, work record and
current state. Commands are a subset of current state. The estimate uses the
adopted handoff, not an earlier background snapshot. The next provider report
replaces the meter estimate; it does not rewrite the historical estimate.

Session format 7 adds `context_compactions.audit` and
`usage_requests.context_projected` via the backed-up startup update. Source
publication records the decision. The completed breakdown commits with the
replacement and archive. The audit stores numbers and the planner's reason,
not commands, output or prompt text. A rejected or cancelled attempt never
gets a committed breakdown. The [SQLite diagnostic](control-contract.md#on-demand-diagnostics)
exposes both columns. `configured_percent` is positive for an explicit
percentage, 0 for Auto and -1 for Off. `peak_correction` is the largest
correction by magnitude, with its sign. For example, a 175,196-token estimate
corrected to 352,824 plus a 5,110-token step adds **5,110**, not 182,738, to
the growth sample. The correction alone must not lower a 90% boundary to 75%.

## Native compaction on custom connections

**Settings → Compaction** selects **how** to compact (`setting.Compaction.Writer`), and an
account can choose for itself (`CompactionMethod`: the account's choice, else the
saved one). The fullness setting decides **when**: the agent's own, else the one in
Compaction (`compactionChoice`).
No capability check runs on startup, Settings entry, model selection or passive resume.
Auto waits for an actual compaction boundary before spending on either model when
its wire has a native candidate. Native work uses the serving connection, not the
extractor's credentials. Errand only keeps the portable path, including background
preparation. Provider only never charges an Errand fallback; on a wire without a
native operation the serving model writes the checkpoint.

**Who writes the checkpoint.** By default, the user's `/compact` is Errand's, in every
agent state and with every writer. Errand writes it from the
complete context; the serving model is not probed and does not receive the
history. Only when Errand cannot run with its settings does the automatic rule
below choose the writer, and Notices say why. When the user turns off **Errand
writes /compact** (`Compaction.Manual`), the automatic rule chooses for `/compact` too.

**Media follows the writer.** A portable checkpoint uses its writer's
configured input types, not the main agent's. Apply these limits before
the first request, including background preparation. A text-only writer
receives text, notices for unavailable inputs and, when available, local
measurements, not the original media. It can summarize observations already
in the conversation; a notice is not an image description, PDF extraction
or transcript. Responses video references require a client tool round, so
no-tools extraction uses a labeled preview or notice instead. A writer
switch also switches preview policy. None of these substitutions changes
the archive or the active attachment bundles retained for the next turn.

Automatic, child and loop-end checkpoints choose by cost. A provider checkpoint
is worth its price only while the provider has the conversation in its cache:
the serving connection and model wrote it (the latest message with replay
provenance carries its replay scope and model). Then Auto tries the native route
first. Otherwise the cache is empty: before any model output, or after a
[model or account change](#model-and-account-changes), which always gets an
Errand handoff before the new route's first request. Then Auto does not try
the native route and writes a portable checkpoint. Errand writes it unless the
serving model is cheaper with no cached input or Errand cannot run (see
**Recovery**). Errand is the default writer, not a rule for every checkpoint. For
such a context Errand can prepare in the background, as it does when the route
is known to refuse or is in a cooldown. Otherwise the native attempt needs the
exact boundary source. Provider only keeps the native route for automatic
checkpoints.

On 2026-11-25 a user changed models on one Responses gateway, stopped the turn
and typed `/compact`. Crude probed the new model, then sent it the whole history
(491,798 input tokens, none cached) for native compaction.
`TestManualCompactionUsesErrandAfterModelChange` covers `/compact` after a model
change, on the same model and with Provider only;
`TestCheckpointAfterModelChangeUsesErrand` covers the automatic cases.

| Wire | First-use decision |
|---|---|
| OpenAI Responses, including a translated model | Try `responses/compact`. A valid stored-response anchor and a delta of at most 32 KiB can do real work without a probe. Without that proof use an inert challenge. On a missing or incompatible standalone operation, test the final `compaction_trigger` item on the configured Responses endpoint using synthetic input. Learn the working operation; do not send the actual history to both. |
| Anthropic Messages | Read the exact model's `capabilities.compaction.summarize.supported` with `compact-2026-09-04`. Use the on-demand `compaction` parameter. A missing declaration is not a refusal. Check an unadvertised route with synthetic input and a continuation carrying its signed block. |
| ChatGPT Codex HTTP | Try the standalone `responses/compact` operation with top-level instructions. The alternate check sends a final `compaction_trigger` on the streamed Responses route with `store: false`. Keep only the returned compaction item from the trigger. Verify support on the selected account; public Responses support is not proof. |
| Chat Completions, Gemini generateContent, Gemini Interactions, Ollama | These adapters have no native check. Use a full portable checkpoint without probing. |

A successful HTTP status or a text summary does not establish support. Require a
valid native item and a continuation on that account. The synthetic check asks for a
random code that is absent from the follow-up prompt. It has a 20-second deadline,
a small input, no tools, no redirects and no automatic HTTP retries. It requests
small text output where the route supports a limit. A Responses
`compaction_trigger` requests a sealed item, not a text reply. Like
`responses/compact`, it leaves the item's size to the provider. Copying the
probe's text limit to the trigger can make a working route reject the request.
The verification reply and portable read-back keep their text limits;
Codex streaming sets its own limit.
Unsupported account request overrides are not silently discarded. The native
operation, verification and export each account for their own reported usage.

**The provider must read the whole conversation.** An item and a passed check do
not prove it. A gateway that offers `responses/compact` for Claude models writes
the item itself, from the last few messages only: on 2026-12-25 it reported 6,417
input tokens for a conversation of 904,302. Its item was valid, the small check
passed, and the agent continued without its task. The item is sealed, so the
reported usage is the evidence. When a compaction reports less than half of the
tokens of the conversation, Crude does not read the item back, does not install it
and marks the route as unavailable for a day. The next writer reads everything:
the serving model from its cache when that costs less, else Errand. A provider that
reports no usage gives no such evidence and is trusted as before.
`TestCheckpointOfAPartOfTheHistoryIsRefused` covers it.

**A reply must be a checkpoint.** A model that works on a task can take the request
for an interruption. Claude answered "Compaction request declined; I'm continuing
with ticket 5 instead", and that sentence became a section of the checkpoint. The
request now says who asks and that the task continues from this text alone, and the
system prompt says to write it. Each section starts with its marker line. A reply
without a marker is accepted when it is notes (a list, a table, "None" or a
long text), because weak models forget markers. Short prose is not: Crude asks once more
with the same cached prefix, then the attempt fails and the history stays.
`TestARefusalIsNotACheckpoint` covers it.

**Threshold requests.** A verified on-demand route takes precedence. Messages can
use a threshold-only route when the exact model advertises `compact_20260112`
or the account explicitly requests that edit.
Responses does not declare this in its public model list. A connection can supply
a `compaction` edit in **Extra JSON body**; `compact_threshold` can use the service
default. Other context edits stay in order on ordinary and boundary requests.
Crude reserves the compaction edit for a compaction boundary; it never enables
another server schedule. It does not send threshold probes or infer a capability
from a model name. Ordinary requests do not carry these edits.

At a boundary with room for an ordinary request, send that request once with
its current instructions, tool declarations, history and cache policy. Messages
uses the `compact-2026-01-12` beta, a 50,000-token trigger, the portable checkpoint
instructions and `pause_after_compaction`. A valid unsigned block becomes a
portable checkpoint; replaying the unsigned block would require leaving the edit on.
An empty block is not an answer. When the provider actually answers, keep the answer
or tool calls, not just the checkpoint.
Without a pending turn, or when an ordinary request cannot fit, use on-demand or
full-history extraction instead of generating an unsolicited turn.

A combined Responses reply settles under the original input prefix. Finish and
publish its tool round before reading the checkpoint. The latest encrypted seal and
its ordered suffix (including configuration updates, answer, calls and actual results)
are the bounded stateless export. Do not prune a stored-ID delta, replay an effect,
or rebind signed reasoning to a rewritten prefix. A changed route or input, ambiguous
output order or oversized suffix cannot authorize a native export. Use the existing
full-history writer when needed. Attribute separate Messages iterations to the
checkpoint and turn respectively; Responses aggregate usage belongs to only one
request. Read-back usage remains separate.

**What is saved.** Keep the complete returned Responses window, or the signed
Messages block. Reject oversized or unusable output rather than trim it into an
invalid artifact. A same-model continuation from an opaque window produces portable
text (also used if a signed summary does not provide the required sections).
This read-back is a normal request of the serving model. It gets that model's
normal response allowance, never a fixed cap, and its instructions never offer
more checkpoint space than that allowance (hidden reasoning shares it). On the
Responses wires it streams, so a long reply keeps the connection active. If the
reply still stops at its output limit, read the same paid window once more and
ask for the checkpoint in half the space. Only then fall back to a portable
checkpoint. A read-back at its limit is not evidence against native support.
The existing four-section validator, bounded human/assignment retention, refreshed
runtime handoff and transactional source archive apply before installation. A
compatible connection can replay the native item. Another account, model, wire or
changed system prefix gets the portable checkpoint; it never receives the opaque
item. Forgetting discovery does not invalidate a working conversation's prefix.

**Failure and deletion.** The application model catalog keeps model/route evidence,
not prompts or keys. A verified result lasts seven days; a definite negative lasts
one day. A transient check failure retains the last verdict and uses an exponential
cooldown (one to five minutes). A later eligible compaction rechecks; this is not a
background polling service. Concurrent checks share a route flight. Forgetting checks,
removing/reconnecting the account or changing its compaction policy fences in-flight
work. Removing the account clears its evidence and attempt records. A clone has a new
identity. Startup prunes orphaned or superseded support observations.

**Recovery.** In Auto, use a full portable checkpoint when the native operation
cannot finish. Errand can write it. The serving model can write it instead if
Errand is not configured to run, or if its cached context fits and costs less.
Prefer a working Errand connection after a transient native failure. The first
change of method goes to Notices; later fallbacks in the same cooldown are silent.
Provider only never charges Errand. On a definite refusal or an unsupported
wire, the serving model writes the portable checkpoint. A transient provider
error retains its cause for run recovery.

A quota limit or an explicit instruction not to retry is an account decision,
not a failed capability check. Crude does not record it in the model catalog.
Auto uses Errand only on a different connection, even when another model on the
same account would cost less. The notice gives the reason. If no writer can
finish, Crude keeps the source and stops with the provider's verdict. It does
not send the history back to the rejected connection as a last resort.

The decision lasts for the current run attempt. A successful main request on
that connection clears it. A provider's stated retry time permits a new check;
without one, Crude does not guess a time. A new attempt after **Continue run**
also checks again. None of these rules turns an
uncertain native submission into a confirmed rejection.

Only a refused synthetic check, or a second definite failure in a row, is negative
evidence. One failure of a verified route is a cooldown; the next eligible compaction
after it checks the route with synthetic input before real history is sent, even when
the model advertises support. An unverified stored-response delta that finds no
standalone operation is sent once to the create operation instead.

A native POST has no idempotency contract. A write-ahead fingerprint of the owner,
route and source stops automatic resubmission of that source for five minutes (the
shared retry ceiling), including after a crash. While the marker is active, use
portable compaction instead of repeating the native POST. A confirmed input
rejection releases the marker. Forgetting
a check does not clear it. If the core cannot open the catalog, skip the native
POST. Do not use an in-memory substitute for the billing guard.

A rejected saved artifact before output can use portable text without rerunning any
tool. If doing so would replay more than 8,192 estimated tokens behind a changed
prefix without an accepted portable turn, request a full checkpoint instead. A
timeout, partial output or arbitrary 5xx is not such proof. These limits protect
particular request paths; they are not a total billing guarantee.

## Compaction operations

- **Agent requests.** [agent.compact](control-contract.md#agent-context-compaction)
  shares the session admission rule with `/compact`. A note is saved on
  the control worker, not on the workspace actor. A native model takes the request before its next model step.
  The caller keeps its run and the control result enters the checkpoint source.
  An idle root uses the existing exclusive worker. A live child uses its own
  request, wake signal, context and checkpoint transaction, never the parent's
  gate. If the child ends before another step, its pending request ends with
  it. A duplicate cannot reserve another operation during extraction.
  After a native checkpoint, agent requests report `nothing` until there are
  8,192 estimated tokens of new input, replies or tool results. The original
  instructions that the checkpoint retained do not count again. This guard
  does not limit a person's `/compact` or automatic compaction.
- **One self-note.** An agent can supply `note` (1–512 Unicode characters,
  not all whitespace) for its own next checkpoint, not another agent or a
  group. The same turn admission gate saves the winning note before wake-up
  in the owner's session runtime state, bound to the exact recovery incident
  and operation. A duplicate cannot change it. Summary retries keep it. A
  restart does not launch work: continuing the same interrupted incident
  reclaims the note with a fresh operation ID. Cancellation, failure and
  successful checkpoint publication retire the operation's note. A fork
  or a new incident cannot claim a pending note.
  The continuation budget includes the escaped `agent_note` directly after
  the summary. Its origin is `checkpoint_note`, visible only to the model,
  not a human request. The archive keeps the original tool call. Extraction
  omits the note argument and earlier note messages, so the next checkpoint
  does not inherit them. No note changes the system prompt or tool list.
- **Agent programs.** An agent request uses the `/compact` command of the
  exact live [ACP session](acp.md). Only a command that the session advertised
  can run. Crude sends it alone after the current prompt or under the idle
  turn gate. The agent program owns its context. Crude records the operation
  without replacing local history. A person's `/compact` still requests a
  Crude checkpoint through Errand.

- **Errand compacts when its agentic loop ends.** The workspace Errand is
  permanent, so when one of its runs completes naturally (the model answers
  without another tool call), the session registers a compaction with trigger
  `loop_end` before the turn releases admission, like a `/compact` the turn
  accepted. It is a session operation, not part of the turn: queued input waits
  for it, Stop cancels it, and the transcript shows an automatic row "after the
  work finished". Stopped, failed or parked runs, other roots and children never
  do this. A loop whose context is under 8,192 estimated tokens is already
  about checkpoint size and is left alone. **Compact Errand after its work** turns
  this off. A human `/compact` already registered
  makes it unnecessary. The replaced context records reason `loop_end_compaction`.

- For portable compaction, the selected writer extracts four sections (intent,
  work, state, continuation) from one immutable source without tool calls.
  Start with one request. Use one per section if needed. Fitting sources preserve
  message order but are not guaranteed cache hits. Oversized histories or tool
  inputs/results are read as complete, origin-attributed parts within the writer's
  [limits](#layered-policy). Their shared notes merge in source order; missing
  sections reuse those notes rather than rereading completed parts. Each fragment
  retains source offsets, role/origin and tool identity, never orphan protocol calls
  or oldest-history deletion.
  The retained boundary records the actual model and real chunk progress.
  Context windows are connection-scoped when explicitly configured; ordinary
  pressure reserves normal output and includes runtime notices before admission.
  Every extraction request plans against its own model's available context.
  Provider-confirmed overflow retries only after checkpoint reduction; extraction
  shrinks its input budget on provider evidence. Preserve the configured thinking
  mode during extraction: hidden reasoning counts toward the response allowance,
  so checkpoint text size must never cap generation. Use the actual available
  continuation space for checkpoint size; refine complete sections if necessary.
  A truncated extraction reduces and reprocesses the complete source in smaller
  regions; never replay the identical exhausted request or install a partial
  checkpoint. Bounded genuine-input retention and continuation capacity are
  validated before installation.
  Models emit terse plain text; Crude escapes and wraps the four bodies in one
  deterministic XML checkpoint. Retry only the current stage, at most three
  recoveries; cancellation never retries. Previous-generation archival,
  checkpoint installation, and terminal operation state commit atomically.
  The exact source context is durable before extraction starts, including
  in-flight turn state. Failure, cancellation, or pre-commit crash leaves that
  source authoritative.
- Automatic compaction is best-effort while the next request still fits. Below
  the hard limit (window minus the normal output reserve and safety reserve), a
  failed attempt, or a checkpoint that does not leave room for a response, keeps
  the full context, emits a deferred `context_compaction_failed` boundary, and
  continues; the next attempt waits until the context grows by the largest
  step growth seen since the last checkpoint (at least 2% of the window). A checkpoint that reduces the
  context but stays above, or within one step growth of, an explicit threshold is
  committed and defers the next attempt the same way, so a system prompt and tools
  that nearly fill the percentage never compact after every step; the same holds
  in adaptive mode for a checkpoint that lands within one step of capacity. A
  deferral holds past an explicit percentage and coalesces every attempt it
  postpones into one after the growth; only the hard limit or overflow overrides
  it. It lives in the planner, so it survives the end of a run (a new human turn
  does not compact the same context again), and it belongs to one context
  generation: a manual compaction or any replaced context voids it.
  Only provider context-overflow evidence or reaching the hard
  limit makes a compaction failure stop the run.
- Every compaction is one retained, operation-ID-keyed tool row. It shows
  **(Manual)** for an explicit request and **(Auto)** for automatic work, both
  live and after the session reopens. Stage, retry, token counts and failures
  use the same [chat activity](chat-activity.md) presentation. Turn cleanup
  never consumes the durable operation row.
- Errand writes manual checkpoints by default (see
  [who writes the checkpoint](#native-compaction-on-custom-connections)). It is a separate exact-ID operation that owns the turn gate
  exclusively, never permission to reactivate old output. A human `/compact` is
  never refused for apparent busyness: during a running turn it is taken at the
  next step (trigger `requested`), and otherwise it waits for a finishing turn
  (see [session commands](session-commands.md#context-compaction-compact)).
  Taking the request clears its wake signal, not its ID. The turn releases
  that ID on settlement or attempt exit, including a failure before extraction.
  Only a request not yet taken can transfer to the exclusive operation.
  Connected composers
  queue input durably with replicated pending rows; dequeue, context and recovery
  commit atomically before execution. Stop cancels the waiting batch, cold resume is
  passive, and queue-only sessions are not empty. Core capacity/receipt checks
  precede owner preparation; shutdown cancels extraction before joining workers
  and mirrors final session metadata without reading a closed SQL handle.
- Checkpoint rows use normal transcript selection, copy, disclosure and row
  menus. A Local History restore remains a separate operation with its own
  boundary rules.

### Model and account changes

A change of model, account or wire is one handoff, the same for Settings,
semantic settings controls and a parent's `agent_configure`:

1. **Saved means requested.** The request in flight and its tool round finish
   on the route they started with, with that route's identity and rates. The
   activity strip says **Will switch to *model* after this step** and the
   agent details show **Next model**: for a root from its settings, for a
   child from the parent's `connection_pending` event until
   `connection_changed` or completion. A
   child's choice is also written to its recovery record at once, so a restart
   before the boundary continues on the chosen model.
2. **Install at the next request boundary.** `Agent.RequestBoundary` installs the
   latest saved selection: the root reads its session's effective settings, a
   child its parent's pending choice. A→B→C before the boundary installs C;
   A→B→A installs nothing. A different model, account or wire emits
   `connection_changed`; effort, tier and sampling changes install without a
   checkpoint.
3. **Choose what to send.** Every assistant message records its producing route
   (`ReplayScope`, `ReplaySourceModel`, `ReplayAccount`). When another route
   wrote the active context, both the main agent and its children ask before
   sending anything. The request appears in the agent’s deck when the family is
   visible, or in the usual background-agent window otherwise. **Send a summary** lets Errand prepare one. **Send
   the whole chat** sends the current context without a new summary. **Cancel** or Esc pauses the
   run with its context intact. A choice applies to the exact route in the dialog;
   if the route changes while the dialog is open, the replacement uses the
   current preference rather than that one-time answer.
   **Do not ask again** saves the choice for the next changes. Change
   it in **Application Settings → General → Conversations → When you change the model**.
4. **Only compact when chosen.** Send a summary uses trigger `model_change` and
   Errand writes the checkpoint, sized for the new route. It need not shrink a
   short source; it must fit. Crude may reuse a compatible prepared checkpoint.
   The activity strip says **Preparing context with Errand** and the row says
   **(Model change - Errand)**. Neither the old route nor the new route writes
   a native handoff checkpoint. If Errand is unavailable or the destination
   window is unknown, the run pauses with its original context. A manual
   `/compact` at the same boundary is already an explicit request to compact.
5. **Send the whole chat cannot fall back to compaction.** It bypasses automatic
   compaction for the handoff request. If the context will not fit, or the new
   provider refuses it as too large, the run pauses without compacting. Choose
   a larger model or request compaction, then continue. Earlier compactions
   are not undone; provider-specific replay items still use the normal portable
   replay rules. Automatic compaction settings apply to later requests as usual.
6. **A handoff is not a new conversation.** The new route starts with fresh
   cache and capacity measurements. Stop or restart retains the old active
   context; Continue checks the current route and preference again. Switching
   back, switching before any model output, or switching with only a portable
   checkpoint does not need another summary.

Idle `/compact` after a change is Errand's as before. When Errand cannot run, the
newly selected model does not write it from the old history.
`TestModelChangeMidRunHandsOffThroughErrand`,
`TestModelChangeWithoutErrandPausesWithOriginalContext`,
`TestPreparedCheckpointAcrossRequestBoundaries/new-model`,
`TestModelSwitchInsideOneTurnHandsOffAtTheNextRequest`,
`TestChildRequestsCarryConfiguredThinkingAndSamplingOnEveryPath`,
`TestChildPendingModelChangeShowsUntilItsBoundary` and
`TestLoopEndCompactionCountsOnlyWorkAfterTheLatestCheckpoint` cover it.
`TestLiveModelHandoff` is the opt-in real-route check (see
[validation](../guides/validation.md#live-model-handoff)).

## Continuity handoff

- Message origin and visibility, not provider role or string prefixes,
  distinguish human/BTW input, runtime context, continuation controls, child
  wakes, assignments, and checkpoints. Runtime or memory data is never
  attributed as human intent.
- A compacted context ends with one fresh code-authored `runtime_context`
  handoff. It states that compaction is not a new user turn, carries the latest
  durable human-turn state, current plan, session/model/account/capability
  selection, child identities/statuses, and command-owner snapshots. Extraction
  may describe those facts but never owns them. Refresh the handoff after all
  extraction stages because commands and children may settle during compaction.
- The pending turn keeps its input verbatim within the whole continuation
  space; the retention budget bounds answered input only. If durable state says
  the turn is running, keep its original prompt and steering in order, even
  across an interim answer. A completed turn has nothing pending. Without
  durable state, use human input after the last final answer. Input that cannot
  fit at all is left to the checkpoint text and the archive.
- Keep answered requests in one context-only `<answered_human_requests>` block.
  Save their original text and source IDs with that block in the active
  context. At the next checkpoint, select from these requests and more recent
  human input, newest first. Show the selected words in chronological order.
  Do not resend the archive or treat an answered request as new work.
- A child's latest assignment may use all available continuation space, not
  only the recent-input cap. Leave it to extraction only if it cannot fit.
- In-run automatic compaction rebuilds the continuation system message from the
  current guidance render. Guidance updates admitted during the run live in
  runtime messages that the checkpoint replaces; never continue on the run's
  initial render. The checkpoint starts a new guidance epoch: later runs of the
  context keep its system prompt and receive guidance changes as appended
  context ([guidance epochs](prompt-architecture.md#guidance-epochs)).
- Async continuity uses exact owner data: handle, command, cwd, PID, start time,
  running/terminal status, terminal exit only when known, total output bytes,
  the last observed byte cursor, and `settle_notice_output_bytes`: the output
  the owner already received in full with the settle notice. That output is not
  unread, although no `read_async_output` call moved the cursor; only a durably
  published notice of the exact run (handle, PID and start) counts. Taking a
  continuity snapshot must not read output, advance a cursor, signal a process,
  restart a command, or treat a running command as exit zero. Compaction
  preserves and observes existing handles; it never relaunches work to
  rediscover state.
- Fresh turns and checkpoints use the same self-contained command handoff.
  `async_commands` keeps running jobs, uncertain shutdowns and jobs with
  unread output in full. For terminal jobs whose observed cursor or complete
  settlement notice covers the output, `settled_commands` gives one count
  with a short retrieval hint. No per-job list or prior baseline is needed.
  Search `history.transcript` by command or handle for earlier evidence;
  `read_async_output` reads retained bytes while the command owner exists.
  This does not evict results, mark output read or change delivery.
- New-format resume is passive: restore exact per-agent active context and turn
  state, mark interrupted work, issue zero provider calls, and restart zero
  children. Existing development sessions have no compatibility path.
- Root checkpoints preserve human intent and child-result ownership; child
  checkpoints preserve assignment, policy, file ownership, evidence, and the
  `publish_report` obligation. Compaction requests never enter memory extraction.

### Work record and exact recall

A summary loses detail, whoever writes it. On an opaque native route (the
Responses `/compact` operation, including gateways that serve other models
through it) the model continues from the provider's own summary, which Crude
cannot shape or read; Crude's four-section directive only shapes the portable
read-back. Agents then reported that the handoff was not detailed enough,
re-ran `git status` and tests, re-read files, and took an earlier model's name
for an agent's. Two owner facts close that gap for every writer and route:

- **Work record.** Unless the user turns off **Add a work record**
  (`Agent.NoWorkRecord`), `finishCheckpoint` builds one context-only `<work_record>`
  message, after the checkpoint and answered history, from the exact source
  (`agent/turnloop/work_record.go`): replies by model in order, the
  capabilities it activated (connected servers keep their tools; a skill's
  instructions must be read again), the repository's uncommitted changes, the
  files the agent changed and read with file tools, and its latest tool calls
  with their recorded outcome (`exit 1`, `error`, `success`, `running`). Only a
  successful call counts as a change, a read or an activation; a started
  background job is not finished. A call's result is paired within its own
  reply, so a reused provider call ID cannot borrow another result. A call in
  a parallel batch counts by its own result; when a stored context no longer
  holds it, the call is listed as `unknown` and claims nothing. Operand labels come from `tools.SummarizeArgs`,
  first line only, with secrets redacted. The structured copy on the message
  (`ChatMessage.WorkRecord`) is extended exactly at the next checkpoint, so
  work from before the first checkpoint survives every later one. The record
  takes at most the checkpoint's own size or a fiftieth of the continuation,
  whichever is larger, never the space a pending input or an answered request
  needs, and never so much that the checkpoint would not reduce the context.
  Within it the latest calls take at most a quarter; older entries are counted,
  not listed. No model call is made to build it.
- **Repository state.** The workspace Git owner reads the uncommitted state
  of the agent's checkout once per checkpoint (`GitService.workingTreeBrief`,
  `--no-optional-locks`, at most three seconds including the wait for the
  repository lane). It covers edits by shell scripts and editors that no file
  tool recorded. An isolated run reads its own checkout, never the logical
  workspace's; paths are relative to the agent's working directory when inside
  it. A directory outside any repository gets no line, and a failed read (no
  Git program, a busy or broken repository) says the state is unknown instead
  of looking clean. An ordinary turn never reads the repository.
- **Exact recall.** The compacted handoff tells the agent that its transcript
  keeps every earlier message, tool call and result exactly, and to read a
  missing detail with `crude_control` command `history.transcript` rather than
  guess, repeat finished work, or ask the human. The command matches text in
  any case, newest first, shows the text around the match, and bounds the
  messages searched per call. Follow `source.next_scan` for older messages,
  even after an empty batch. Read the rest of one message by `message_id` and
  `text_offset`. With `agent_id` it reads any other agent of the workspace, but
  no Incognito chat; reasoning is never returned. Plan mode, which refuses `crude_control`, keeps `search_history`.
- The summarizer is told that the runtime keeps human input, the plan, live
  state and this record beside its checkpoint, so it neither reports those
  facts as missing nor copies long lists of them, and spends its space on
  findings, exact results, decisions, failed approaches and the next step.

Compared with the first-party agents: Claude Code reloads guidance, memory,
the plan, a fresh Git status snapshot and skill bodies, reminds the model of
running background work, and re-reads up to five recently read or edited files.
Codex keeps recent user messages verbatim beside its summary, and Antigravity
adds deterministic snapshots of recent requests, attachments, live tasks and
artifacts. Crude keeps the same owner facts (guidance in the system prompt,
memory recall per turn, the plan, live commands and children, verbatim human
input, Git state). It lists recently read files instead of re-attaching their
contents: an attached file is paid again, as cached input, on every later
request until the next checkpoint, while a re-read is paid once and only when
needed. Skills are listed for activation again for the same reason. The exact
transcript replaces Claude Code's pointer to its transcript file.

## Memory jobs and shutdown

The session Memory switch applies at the next session turn. Off skips
automatic recall for the request and its steering, learning,
and the turn mirror used by memory-backed search and extraction. Earlier
records and ordinary transcript rows are unchanged. The session cancels its
memory work at the boundary and does not backfill Off turns when turned on.

Each choice of memories has a count and an estimated token ceiling, not a quota.
Packing checks the escaped context block. A memory never blocks a message: with a
store that cannot be read, or a Memory Agent that does not answer, the agent works
without it, and the user gets one notice for a lasting problem.

**Choosing memories.** A model reads a list with one line for each active memory
(title and condition) and each of the last 80 sessions, and names at most eight
memories and two sessions that this request needs (`Store.Catalog`,
`recallForTask`). It knows which ones the agent has already. The full text of the
chosen ones joins the context as hidden workspace memory; the summary of a session
does not come when a memory from it does.

- It runs once for each message of the user, each steering message and each
  assignment, and again when a compaction replaced the context (`recallKey`).
- While an agent works, it runs again after every few rounds of tool calls (3
  by default, `workRecall`), with the request and what those rounds did: the
  operands that the tool rows show, and why a call failed. So a script, a tool
  or a failure that no word of the request names can bring its memory. **Follow
  the agent's work** turns this off.
- Only one choice runs at a time; rounds that pass meanwhile join the next one.
- It never makes the agent wait. It runs beside the agent, and its memories join
  the first request that goes out after it ends. A new message ends an
  unfinished choice. The request is optional: until the provider
  refuses more requests at once, up to four run beside the agent and never
  hold it back; after a refusal, one ends when an agent needs the place (`provider.YieldToServing`). Until 2026-12-26 the agent's first request
  ended it at once, so the memories of a task were usually lost.
- The list starts with the oldest memory and grows at its end. A list larger
  than 96 KiB is read in parts of at most 96 KiB, up to six at once, and a part
  that fails does not lose the others. Each part gives up to 24 candidates. The
  model then reads their full text, also seeing what the agent already has, so an
  old rule whose replacement it got earlier is not sent, and keeps at most eight,
  facts about what the work touches first. No memory is left out for size. Each
  part is a
  message of its own, before the request and the actions, so a provider reuses
  it: in a test through the proxy, 99 percent of the input of the second choice
  was cached, and none when the list and the request shared a message. A
  contradicted memory, and a session whose memory was contradicted later, are
  never in the list.
- It uses the account and model of the Memory Agent, without reasoning:
  reasoning did not choose better. **Recall account** and **Recall model** give
  it a model of its own, and **Model type** works as for Auto Review: a decision
  model judges one memory per question, at most 64 questions per request, and
  chooses those it rates above one half.

Until 2026-12-25 Crude matched the words of a request with those of the memories,
and an optional ranker scored up to eight word matches after every third tool
round. On 48 real requests of a workspace with 486 memories, a judge that read all
memories in full named 332 that would have helped. Word matching found 8 of them
(2 percent). The list found 173 (52 percent), and 64 percent of what it chose was
on the judge's list, against 57. The ranker had made 2,753 requests in that
workspace; 86 percent chose nothing, and 23 percent of what it sent in these turns
was needed. Judge and chooser were the same model, and the judge was generous, so
these are historical figures, not a clean estimate of user benefit. The old
replay also exposed later revisions and summaries and applied later feedback.

`TestLiveRecallQuality` now compares single-list choices against the same
historical candidate set on a copy of a workspace database. The history
mirror timestamps turn completion. Replay uses completion of the preceding
turn in that session as a conservative cutoff. First turns, gaps and tied
completion times are not eligible. The judge and chooser share one ordered
catalog of retained revisions. Feedback is cut off at that same time. Erased
records stay erased. An overwritten session summary cannot be reconstructed
and is omitted. Live recall still reads the current catalog directly.

**What the user said.** A recalled record marked `from="user"` may replace a
choice of the code; other records may only add to it (`memory.Said`). The mark
needs `/remember`, an edit by hand, or the user's words as evidence. A fact,
decision or convention with other evidence too, such as a tool result, stays
unmarked: the curator may have added what the user never said, and stale code
facts must not win over the code. A preference is the user's wish by kind, so
their words are enough.

**Standing rules.** Some records say how the user wants every task done:
batch the work, fix what you find, keep answers short. No word of a task leads
to them. The curator chooses at most eight active preferences and conventions and
writes each as one short instruction with its condition (`Store.ReviewStanding`,
`ChooseStanding`). It chooses again at session start and after a statement was
saved or restated, but only when a preference or convention changed, so the number
of reviews follows what the user says. Every review has all preferences and
conventions (at most 400 records, 128 KiB): the chosen ones first, then those that
changed, then the rest by how often the user said them. Until 2026-12-26 a later
review had only the chosen and the changed records. That was a ratchet: a record
the curator left out once was never shown again, and one workspace went from 8
standing rules to 2 of 246 in a day, without "use inline Python for bulk edits"
or "fix the failures you find". A choice saved by that version has no `whole`
mark, so the next review reads every record once
(`TestStandingReviewShowsEveryRuleAgain`). A forgotten or contradicted record
drops out. Each cached sentence is bound to the identity, text and scope
of the statement the curator read. A changed statement or a cache without
this binding needs a fresh review. Until a cache without a binding is reviewed,
Crude gives the current preference with its conditions instead of the old
sentence. A repetition with unchanged words keeps its rule. A late review cannot overwrite a newer choice. Each run of a
session's main agent gets the rules that its context lacks, before its first
request, and again when a compaction in the middle of a run removed them
(`standingMemoryNotices`). Pinned memories come with them, in full. Errand and
subagents do not get them; the parent gives an assignment its scope.

Never enforce a rule: no refusal, no check at the end of a turn, no message that
says a rule was broken. Agents that are pushed leave their task to satisfy the
rule. Of 109 times that the user repeated a saved rule in one workspace, the agent
had not received it 49 times and had received it 60 times, so delivery is only half
of the problem; wording and number of the rules are the rest.

`TestLiveStandingMemory` compared an agent without rules, with the full text of the
same memories, and with the short rules. The task met failing tests that the user
did not mention, and a saved rule says to fix them:

| Model | No rules | Full text | Short rules |
|---|---|---|---|
| GPT 6.1 Terra | 0 of 6 | 4 of 6 | 5 of 6 |
| GPT 6 Luna | 3 of 30 | 7 of 30 | 12 of 30 |

The rules did no harm where they do not apply (a question, a small edit, "change only
this file"): all 50 runs with short rules were good. The same rules in the system
prompt worked less well (Terra 2 of 6, Luna 2 of 6). These are small samples of one
rule. A small model still misses a rule more often than it follows it.

**Learning.** The curator reads finished turns after every third turn, or two
minutes after the last one when the user is quiet (`extractIdleDelay`), so that a
correction is there in the next session. It gets the new turns with their
evidence, the saved memories that match in full (16 KiB), and up to three earlier
turns of the session that the user may refer to (`Store.EarlierTurns`): "why is
that test still red" becomes the rule to fix failing tests, long after the test.

**Cleanup.** When extraction saves or restates something from the last hour,
the new records are compared with the whole store at once (`retireReplaced`), so
a replaced rule is not given with its replacement. Otherwise, at most every six
hours and only when the knowledge changed, the curator looks for groups of
memories that may repeat or replace each other. The
first pass, and a pass after more than 100 new memories, searches each part of
the list on its own. Later passes show the new memories to every part, so a rule
saved today can replace one saved months ago (`MemoryReplacedSystem`). A second
request reads the records of the groups in full, twelve groups at a time, and
decides which one can stay for others (`cleanMemoryStore`, `Store.Retire`). A
record saved while a pass runs is new for the next pass. Crude writes no new
text. The curator distinguishes equivalent assertions (`same`), a narrower
record (`covered`) and a correction (`replaced`). Only equivalent statements
with matching conditions and paths transfer human support. Changed targets
are rechecked before retirement. Retired records point to the survivor and
stay in history. A pinned record never goes. `TestLiveMemoryCleanup` prints each
decision for a copy of a database.

- **Prompt removal** resolves the original project and session. The core
  removes records citing the matching human message or its turn’s tool calls,
  including citations in earlier revisions. It drops the derived turn mirror,
  observations, episodes and rolling summary, invalidates old extraction
  work and fences replays of that turn. Opaque origin markers reject late
  memory or feedback writes citing the erased evidence. Both the UI and
  `history.remove_saved_prompt` use this path. The conversation stays intact.
  Unknown history origins cannot authorize deletion by text across projects.
- **Knowledge never goes for its age or the size of the store.** Only an explicit
  forget, or a record that says the same or replaces it, retires a record
  (`TestMemoryMaintenanceNeverArchivesKnowledgeForCountOrAge`).
- **A report is not consent.** The curator distinguishes quoted reports and
  observed outcomes from the user's decisions. A comparison of failing tests
  does not establish that the user accepts a failure. The prompt requires
  support for each clause; evidence identity checks alone cannot prove meaning.
- **Every human message reaches memory.** Steering sent while a turn runs is
  stored with that turn's number, like the request that started it. The turn
  mirror keeps each human message of the turn as the human typed it, and each
  is a human statement the curator can cite; the steering prompt's delivery
  instructions are not. Until 2026-11-25 steering was stored at turn 0, so no
  turn mirror, curator request or history search saw it: 233 of 533 human
  messages in one workspace, including a keyboard fact the user gave in five
  sessions. `TestHumanSteeringReachesMemoryCurator` covers the journey.
- **Learning needs evidence.** The curator compares complete assertions and
  conditions rather than titles. A request to apply a rule is not a restatement.
  Numeric literals in a proposed assertion must occur in the cited observations,
  not just in the agent's report. A matching literal does not prove its meaning.
  A correction must not reinforce the old advice. The curator may cite an
  exact human quote from this window to assess a presented unpinned revision.
  The store resolves the observation again and commits feedback, new records,
  reinforcements, summary and watermark together. A contradiction blocks that
  revision at selection and delivery, not a later correction. Automatic
  feedback alone cannot retire a record. Feedback is an assessment, not proof
  of causality. Neither exposure nor a successful turn is a reward.
- **Preserve reusable syntax.** A convention can cite `example_from`, a
  user statement in its evidence containing one complete triple-backtick
  example. The store copies the literal block, not generated code, and
  rejects partial, redacted or ambiguous citations. Comparison preserves
  case and whitespace in fenced examples. The normal size limits, escaping
  and instruction boundaries still apply. No example is executed by recall.
- **A lesson needs a failure and a later success.** Something failed, and a later
  run worked: a repaired test, or a command that needed a script first. An edit
  alone proves nothing. The outcome of a command follows its output: `go test |
  tail` exits with 0 whatever the tests did (`failedOutput`). The earlier rule asked
  for the same bare test command before and after an edit; in 674 real turns it
  never saved a lesson. If the failure was in one of the previous two turns, the
  curator sees it too.
- **An agent's own memory is never refused for its form.** `remember` drops a
  reference that names no call or outcome, and says so. One of six calls was
  refused for that.
- **A scope ranks; it never hides.** A memory's paths raise its rank when a
  context path lies inside them. A memory scoped to another file, a moved file
  or `.` stays available to recall by its words
  (`TestScopedMemoriesRankHigherInScopeAndStayVisibleElsewhere`).
- **The curator sees each turn's outcome.** A long turn states its subject
  first and its result last, so no stage of the memory pipeline keeps only the
  beginning. The turn mirror keeps the human text and the final report whole up
  to 8 KiB, and longer texts keep their beginning and end with an
  `[... N bytes omitted ...]` marker (`memory.TruncateMiddle`), as command output
  excerpts do. A turn keeps at most 40 observations; when more exist,
  `memory.SelectObservations` keeps human statements, then failures together with
  the change and the run that repaired them, then other failures, changes and
  results, newest first within each group, and stores them in their original order. One curator
  request takes the oldest pending turns whose transcript and evidence fit
  40 KiB, always at least one turn, and the next request continues from its
  watermark until the session is caught up. A full window never cuts its newest
  turn.
- **A session summary is a record, not a memory.** It may report a result that
  only the assistant states, with attribution. It never says that something did
  not happen only because the excerpts omit it, and newer turns replace what the
  previous summary said. Agents receive earlier summaries as lossy history and
  check the workspace (for example Git) before they state what earlier work
  finished.
- Memory extraction and maintenance are session-owned cancellable jobs. Closing
  cancels and joins them before the workspace DB closes, without launching new
  provider work. Durable turn mirrors finish, and pending extraction watermarks
  recover on next startup, including a resume of the same session.
- Workspace memory and the session registry are mandatory session dependencies.
  `CreateSession`/`ResumeSession` retry a transient workspace-DB startup failure
  and wire the recovered store before returning; never launch an agent with a
  nil memory store and a merely logged `db_open_failed` warning.
- Turn finalization writes its one batched transcript mirror synchronously on the
  off-UI orchestrator goroutine before releasing the turn. Never register a
  flush WaitGroup after observers may already be waiting; that races shutdown,
  manual compaction, and persistence acceptance tests.
- Async output length and cursors are owner facts, not permission to read the
  bytes during continuity or compaction. Snapshotting never drains output.

## Harness research and decisions

[Anthropic's just-in-time retrieval](https://www.anthropic.com/research/effective-context-engineering-for-ai-agents)
and [Deep Agents offloading](https://docs.langchain.com/oss/python/deepagents/context-engineering#offloading)
both separate a small reference from retrievable evidence. Crude already
archives calls and results, so it needs neither a second copy of every
script nor a size or age cutoff. The distinction here is outstanding work
versus finished work with no pending output, not how long ago it ran.

Primary sources were reviewed at pinned commits rather than assuming an older
implementation still matched the product:

- **Codex**, `1983c48fd186614529e4fad418ac38a1ae00c6b6`:
  [context manager](https://github.com/openai/codex/blob/1983c48fd186614529e4fad418ac38a1ae00c6b6/codex-rs/core/src/context_manager/history.rs)
  uses measured usage plus a local tail; live tool-output truncation is separate
  from full rollout persistence.
  [Local compaction](https://github.com/openai/codex/blob/1983c48fd186614529e4fad418ac38a1ae00c6b6/codex-rs/core/src/compact.rs)
  removes oldest paired history on overflow. Crude adopts accounting, reserves,
  and archival separation, but not silent source deletion during extraction.
- **Kilo Code**, `e9948b6000697757ceea194403750cd80effe70c`:
  the current implementation is the OpenCode-derived runtime, not the older Roo
  extension. [Overflow preflight](https://github.com/Kilo-Org/kilocode/blob/e9948b6000697757ceea194403750cd80effe70c/packages/opencode/src/kilocode/session/overflow.ts)
  combines a measured baseline with additions; [chunk extraction](https://github.com/Kilo-Org/kilocode/blob/e9948b6000697757ceea194403750cd80effe70c/packages/opencode/src/kilocode/session/compaction-chunks.ts)
  budgets and reduces oversized history. Its fixed estimate inflation and clipped
  transcript/tool excerpts are not copied; Crude submits complete attributed text
  fragments and learns a smaller budget from provider evidence.
- **DeepSeek Harness**, `639ed015397290b3745d163aafe02ffee4aa3f84`:
  [compaction backend](https://github.com/deepseek-ai/deepseek-harness/blob/639ed015397290b3745d163aafe02ffee4aa3f84/packages/compaction/compaction-basic/src/index.ts)
  reserves output/headroom and allows overflow retries only after surface
  progress. Its [token meter](https://github.com/deepseek-ai/deepseek-harness/blob/639ed015397290b3745d163aafe02ffee4aa3f84/packages/llm/token-meter/README.md#readme)
  scopes usage to the routed envelope. Crude adopts progress-gated recovery and
  connection-scoped capacity while keeping its stricter all-or-nothing checkpoint
  transaction; optional pruning is not a partial commit here.

- **Codex memories**, `177c406276b6757ffaf49da9de52cd7a64c97dd5`:
  [stage-one rollout input](https://github.com/openai/codex/blob/177c406276b6757ffaf49da9de52cd7a64c97dd5/codex-rs/memories/write/src/rollout_input.rs)
  selects evidence by provenance tier (human, final answer, other agents,
  commentary, context, tools), newest first within a tier, renders it in source
  order with omission markers, and cuts oversized rows in the middle. Its
  [stage-one prompt](https://github.com/openai/codex/blob/177c406276b6757ffaf49da9de52cd7a64c97dd5/codex-rs/memories/write/templates/memories/stage_one_system.md)
  lets rollout summaries be more permissive than durable memory while keeping
  attribution. Crude adopts the tiers, the newest-first selection and the
  middle cut. It does not drop older turns to fit: its rolling summary takes the
  next window instead, so every turn reaches the curator once.

## Validation and limits

**Live continuation.** `TestLiveContinuation` is the acceptance test for a change of
compaction, the handoff or the work record. A cheap model does ten tickets in a
window of 48,000 tokens. The rules, receipts that are printed once, and an
instruction in the middle exist only in the conversation. The desk counts questions
asked again, work done again and forgotten facts; the log shows each compaction
with its writer, size and price. Run it with the modes `auto`, `errand` and `manual`
(`/compact` after every second ticket). The source of the test names its settings.

**Live memory.** `TestLiveStandingMemory` gives an agent a real set of rules and
four tasks: one where a rule helps, a plain question, a task with a clear limit and
something small. A rule that makes an agent do more than the task costs more than
one that it forgets. `TestLiveMemoryLearning` checks what a curator learns from
eight short sessions, three of which must teach nothing.

Regressions cover an approximately 540K-token source against a 256K extractor,
real `Session.HandleCompact` histories above 350K with 64K/128K Errand connections,
huge tool arguments/results, UTF-8 boundaries, late child wakes, provider capacity
rejections, stage-local retries, reasoning-preserving output-cap recovery,
checkpoint refinement, typed output-ceiling learning across new sessions and
catalog reopen, connection/profile isolation, expiry, truncated output,
cancellation, exact source archival, and passive persisted checkpoint
restoration, answered-request non-replay, live async-state refresh, and bounded
project-guidance compilation. Name-allocation tests
also exhaust the full first-name/surname tier without duplicate numeric labels.

Connected regression journeys complete a real initial turn, start `/compact`,
hold the extraction request, and submit through both shell composers. They
assert painted compaction and pending rows, ordered single execution, no duplicate
answers, unchanged newer/peer drafts, exact Stop, passive cold resume, receipt
replay, and shutdown of a live extraction. Storage-failure tests reject
checkpoint, cancellation and dequeue writes and verify rollback and retry.
`FuzzCompactionQueue` compares the live queue, SQLite queue and cancelled
identities to an independent ordered model after each action. The workspace
tests permute receipt, queue event and settlement for both terminal outcomes.

This is not a promise of perfect recall: model summaries can omit facts, token
estimation without reported usage remains approximate, and media contents are not
text fragments. Oversized text extraction keeps media descriptors while the
exact media-bearing source remains archived. System/tool envelopes that alone
exhaust a model, unavailable providers, and reductions that cannot converge fail
closed with the source retained. General model-visible tool-output offload remains separate. Native support and its limits are described above.

Complete project-guidance intake is a separate pipeline, not conversation
compaction or permission to load every referenced document. Its 64 MiB source
ceiling, target-model token budget, model-backed verification limits and
session-local cache are documented in the
[prompt architecture contract](prompt-architecture.md#complete-guidance-intake).
Neither pipeline's per-request context bound is a total cost guarantee.
