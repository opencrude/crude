# Model Prompts And Project Guidance

> Status: Current reference (2026-10-02) - prompt ownership, bounded guidance intake, and runtime continuity.

This is the canonical development contract for model-facing instructions. Read
it before changing prompt assembly, instruction intake, compaction, or a
background model job. Root startup rules remain in [AGENTS.md](../../AGENTS.md).
This reference documents the system; it is not a runtime prompt asset or an
automatically ingested guidance file.

## Ownership

`agent/prompt/` owns code-authored model instruction templates and their assembly.
It is a shared library, not another application layer or execution engine.
Callers import it directly; do not recreate forwarding APIs in `agent/`,
`agent/session/`, or `agent/memory/`.

[Talk](voice.md) is the same agent’s ears and mouth. `VoiceConversation`
adds the speaking role to the root's instructions. It can respond directly
from shared chat. When work or uncertainty requires deeper reasoning the
service signals a request; it never authors the prompt for the human.
`VoiceInputNote` keeps the reply in first person. Voice acknowledgments are
not proof of work. Conversation history does not authorize actions or retry
earlier requests. Only normal admission can start or steer work. A spoken
aside does not cancel the assignment. `VoiceAgentProgress` gives the last
known state without a request to speak. `VoiceEarlierHistory` distinguishes
a limited service view from a new chat. Missing facts need a check, not an
assumption that the person never said them.

The shared engineering contract favors outcome-based regressions, one state
authority and established primitives. Abstractions and restrictions need a
concrete reason; text-level checks remain appropriate when text is the contract.
UI copy uses ASD-STE100-style sentences. Root communication leads with the
result and uses short paragraphs or a few bullets, with more detail when needed
for a decision, risk or requested explanation. These rules refine the existing
contracts rather than adding repeated checklists or provider-specific overlays.

Keep the shared rules in short, direct sentences. Put command details in
discovery and recovery advice at the failure that needs it. `TestRootPolicyFootprint`
checks the size of the fixed policy, not the environment, project files or
user input. It measures bytes, not provider tokens. Check prompt changes on
the [live diagnostic journey](../guides/validation.md#live-diagnostic-acceptance)
as well: extra calls from a missed instruction can cost more than the saving.

For XML element bodies such as command outcomes, checkpoints and guidance,
`xmlBody` leaves quotes literal so JSON and code stay readable. It escapes
markup and ampersands. Quoted attributes use `XMLText`, which also escapes
quotes. Both preserve line feeds and tabs. Do not rewrite accepted input.

Progress updates are ordinary assistant text in the same response as the tool
calls that start the work, as with Codex preambles and Claude Code text beside
tool use. A response without tool calls ends the turn (`ActivityCommunication`).

Some models hide that text. Claude Opus and Sonnet 5.5, Fable 5, Mythos 5.1 and
later return it as a thinking block that holds a short summary
([Anthropic's reference](https://platform.claude.com/docs/en/build-with-claude/thinking/progress-updates/reference)).
No wire tells such a block from reasoning, and some gateways drop it, so the
person saw only "Thought for 3s" where the answer to a question was. These
models get the `reply` tool, and `ActivityCommunicationReply` replaces the rule
above. The rules that keep it right:

- `provider.HidesTextBesideTools` is the only list of these models.
  `turnloop.OffersReply` is the only decision: it takes the user's choice
  (Settings › Agents › Main Agent › **Messages during work**), then the list. The
  tool list and the prompt both ask it, so they cannot disagree.
- Other models do not get the tool. With it they sent an update and then ended
  the turn with a second, near-identical message, which cost a model request
  each time.
- The tool goes on after the tool filters. A task allow-list does not remove
  the agent's only channel to the person; an explicit deny does.
- An agent program with such a model gets the tool too, because the program
  shows only the summary. An app that drives Crude over MCP does not: its user
  reads the app's own window.
- Do not guess from the order of thinking blocks which one is text, and do not
  read the block's signature. Both can show private reasoning as an answer.

| Owner | Responsibility |
|---|---|
| `agent/prompt/build.go`, `contracts.go` | Root/child policy, role contracts, runtime-capability awareness, bounded command-output/temp policy, escaped profile and identity overlays |
| `agent/prompt/compaction.go` | Four extraction stages, source attribution, manifests, checkpoint envelope |
| `agent/prompt/guidance.go`, `guidance_compile.go` | Named-file discovery, hashes, verbatim representation, compiler/verifier wording, compiled ledger envelope |
| `agent/prompt/memory.go` | No-tools memory extraction/consolidation policy and input envelopes |
| `agent/prompt/permission.go` | Fixed no-tools review policy and narrowing restrictions |
| `agent/prompt/editor_prediction.go` | Narrow single-line insertion-only, no-tools policy and escaped untrusted source/fact envelope; no consent, source selection or request execution |
| `agent/prompt/runtime.go` | Continuity, turn context, plans, memory recall, delegation, wakes, interruptions and exact unavailable-attachment explanations |
| `agent/prompt/recovery.go` | Typed, code-authored continuations for preserved unfinished work; never new human input |
| `agent/prompt/plan_mode.go` | Plan mode contract and its ended notice ([session commands](session-commands.md)) |
| `agent/prompt/goal.go` | Goal continuation, objective-updated notice, goal verifier contract and assignment |
| `agent/prompt/git_help.go` | One-shot Errand explanations of selected Git changes and proposed conflict choices. Repository text is escaped data. No tools or automatic writes. |
| `agent/prompt/persistent.go` | Per-request continuation guidance for a main agent using Persistent. It changes no permissions and never becomes a history message. |
| `agent/prompt/loop.go` | Escaped, attributed context-only input for an explicit scheduled task |
| `agent/prompt/execution.go` | Quiet context-only inventory and post-child disposition reminders; escaped execution facts |
| `agent/` | Model requests, admission budgets, guidance compilation/verification execution, tool-batch deferral, checkpoint validation |
| `agent/session/`, `agent/memory/`, `workspace/`, `workspace/fileio/` | Configuration and source selection, typed live facts, evidence validation, domain lifecycle and persistence |
| `agent/provider/`, `agent/tools/`, `agent/codexio/` | Wire encoding/replay, exact offered schemas, native execution interfaces |
| `tui/`, `agent/prompthistory/`, `agent/sessiondb/` | User input/dialogs, prompt history, references and persistence; not behavioral prompt templates |

Root and child callers use `prompt.BuildRoot` and `prompt.BuildChild`. Background
jobs use their specialized `agent/prompt/` builders; a memory curator or permission
reviewer must not inherit the whole coding-agent prompt or acquire its tools.
Domain packages may redact, bound and serialize source data before rendering;
validation and state mutation do not move into a prompt builder.

The `question` tool does not stop a main agent. The call returns at once with the
questions and `prompt.HintQuestionOpen`: go on with other work, and end the turn when
nothing else is left. The answer arrives as a message of the person. In a running
turn it is steering with `prompt.QuestionAnswerPrefix` in place of the interruption
text. Who owns an open question is in
[agent orchestration](agent-orchestration.md#questions).

A root session whose selected main agent is the `errand` role is the workspace's
permanent background agent. `RootOptions.WorkspaceAgent` adds only
`prompt.WorkspaceAgentContract`: the user does not watch its chat, so it asks
with the question tool, which the shell shows as a modal prompt. The
same contract tells it that a notice from Crude (`prompt.AttentionNotice`, one
sentence with Crude's own summary, no server text) is a task: investigate with
Crude first, treat tool and project text as evidence, change nothing before the
user agrees, and ask one question for all open notices. `RootOptions.CrudeVersion`
(the running build) completes it through `prompt.WorkspaceAgentFor`: a
`<crude_project>` section names the website and directs update questions to
Application Settings → General → Updates and the
Check for Updates palette action. Errand never checks for, announces or installs
Crude releases; the [release updater](updates.md) is their one owner. Development
builds do not contact that release service. Changing the workspace-agent role
starts a new root prompt epoch.

The same slot carries `prompt.WorkspaceAgentPeer` for every other root: it says
that the workspace has one permanent Errand and that an agent finds it with
`agent_list` (query `errand`, which matches its registered role name) and reaches
it with `agent_send` or `agent_inspect`, so no agent searches history or starts
a second workspace agent to find it. Errand gets its contract, every other root
gets the peer note, and nothing else in the prompt changes. The root
orchestrator registers in the collaboration registry under its session's root
role, so the workspace Errand lists with category `errand`, not `default`.

Editor prediction prerequisites use a dedicated prompt rather than a coding-agent
conversation. The request owner qualifies canonical source/diagnostic facts and
bounds the complete escaped chat envelope (instructions included) to about 2,000
estimated tokens. Native document paths, producer identities and account
fingerprints remain local authority metadata, not model-facing facts. Explicit
missing scope/import/signature/edit-history/project inputs stay labelled partial.
FIM adapters use explicit prefix/suffix fields and never choose a chat fallback
themselves. The current builders are prerequisites, not an enabled editor service.

The stable environment projection names the resolved agent command shell in
`<shell>` and describes that shell's syntax and runtime in `<platform_guidance>`:
bash for Git Bash, PowerShell for PowerShell 7 or 5.1, cmd.exe for Command
Prompt. It never describes cmd.exe while another shell runs commands. Changing the shell
replaces the environment section in an appended settings update. The shell app
captures the actual launch process family and OS as evidence for
command examples. The specific shell or target the user names wins. Without
launch evidence, ask when syntax matters or label the assumption. This evidence
is captured on the shell host, sent with new human input and retained in that
input's context. Linux in WSL is distinct from native Windows. It uses the
kernel release marker or a [WSL interop registration](https://wsl.dev/technical-documentation/interop/);
it does not rely on inherited `WSL_*` variables. macOS uses the launcher's
process name. Android is distinct from desktop Linux. A process observed under
[Termux's private installation](https://github.com/termux/termux-packages/wiki/Termux-file-system-layout)
is evidence of Termux; inherited environment variables alone do not turn a
Linux guest into Termux. A remote core does not substitute its own shell. Tool steps,
recovery and replay reuse the accepted bytes; launch evidence is not a new
system prompt or an execution grant.
On Windows, the Git Bash guidance tells agents to check which tool and helper
executables that shell resolves before treating a failure as a task error. It
prefers compatible installed tools and otherwise calls for a verified package
that matches the runtime and architecture, under the normal approval rules.
Use a task-local path rather than replacing another installation or changing
system `PATH`. For example, use an MSYS2 `sshpass` with Git Bash's MSYS OpenSSH,
not a Win32 `sshpass` build designed for Windows OpenSSH. This is on-demand
guidance, not a requirement to install `sshpass` or any other tool at setup.

The projection also includes the exact session-owned `temporary_directory`,
which is exported to command processes as `CRUDE_TEMP_DIR`.
The canonical tool contract tells agents to keep both streams connected for live
output and read only the bytes they need. Redirection to a separate file takes
those bytes out of the capture. `read_async_output` enforces 32 KiB default /
64 KiB maximum pages with raw byte cursors or an explicit tail read; a fast
synchronous command that completes with larger output returns a
bounded head/tail excerpt and retains the full capture under an async handle.
Background command completion is an owner notification (`command_outcome`
runtime event through the collaboration journal), not a polling contract; the
async/wait tool descriptions and canonical command rule say so.

`RuntimeCapabilities` gives every root and child a concise, model-neutral map of
Crude's collaboration, memory/history, capability and evidence surfaces. It does
not duplicate schemas or grant tools. Directed peer delivery is automatic;
live-running broadcast is rare and peer-note-only.
Diagnostics add only a short relevance/discovery/narrowing rule here. Detailed
selectors, range/expiry errors, next-page requests and coverage facts live in the
offered command schemas/results, not a permanent metrics manual in every prompt.
Debug project failures in the project. The common prompt names
`diagnostics.sqlite` for bounded queries and `diagnostics.crude` for cases
where the user or evidence points to Crude itself. It includes the official
source URL to prevent guessing, not the bug reporting workflow.

`diagnostics.crude` returns build and source links. Its first successful
use in a user-facing root turn adds `HintCrudeDiagnosis` to model input.
Discovery, other diagnostics, child agents and the workspace Errand do not
get that hint. A build lookup alone is not evidence of a defect.
Offer a draft once, as a statement rather than a question, only for a
confirmed, unresolved Crude IDE defect that needs maintainer action.
Skip project and dependency failures, work in Crude's own repository,
local fixes and existing reports. Do not repeat an offer, even if ignored.
On request or acceptance, `bug.report` opens a draft for review. If the
command is unavailable, the agent can provide the text instead. Only the
user chooses attachments, includes logs or sends the report.

Capability guidance asks for concise name/keyword discovery and exact returned
identity activation; reading catalog files is not a durable installation. The
tool descriptions own installed-path resolution, workspace persistence, explicit
post-restart MCP activation and call permissions. The
goal-only live acceptance is documented in
[capability workflows](../guides/capability-workflows.md).

`CollaborationWorkflow` supplies the practical decision path in every root/child
mode: direct work versus an existing suitable peer versus a bounded leaf,
exact request revisions/dispositions, no acknowledgement loops, exact artifact
reads, and report/control/lifecycle separation. Actual tool availability remains
authoritative; leaves cannot recursively delegate. Named child selection uses the
offered `agent_start.profile` field; the separate optional `nickname` names the
child itself and never selects a profile.
Runtime event envelopes include escaped exact evidence references and typed
dispositions. Summaries are notifications, not substitutes for reading evidence.
Enforcement and passive recovery live in the
[workspace collaboration runtime](workspace-collaboration.md), not prompt prose.

One shared workflow rule covers passive inspection in solo, orchestrator and child
prompts: resolve a name with `agent_list`, inspect the exact ID, and distinguish
presence, current run, latest attempt and durable recent work. Follow exact report
revisions with `artifact_read`, targeted events/threads with `board_read`, older
work with `search_history`, and changes with `execution.review`. Observation alone
never opens a session, sends a message, controls execution, waits or polls. Prefer
supported evidence to SQLite/log inspection and state missing evidence explicitly.

The child report contract describes `publish_report` as its required return
channel, outside optional task-tool allowlists. Launch validation rejects an
explicit denial; the prompt never overrides one. Runtime schema projection and
dispatch share that selection rule, and unavailable reporting is a configuration
failure rather than an endlessly repeated model reminder.

### Execution lifecycle and workspace-wide hygiene

`ExecutionHygieneContract` appears once, immediately after `instruction_priority`
in every root and child system prompt. Its first rule says how any agent gets its own
worktree; agents that knew only `agent_start` refused to work beside another agent.
It makes the parent primarily responsible
for each child's execution through final disposition, not merely launch and
report collection. Later collaboration, orchestrator and bounded-child rules
reference this shared contract rather than repeat it. Read final evidence and
inspect the authoritative terminal outcome, including failed or cancelled runs.
Discover the exact `execution.list`,
`execution.inspect`, `execution.review`, `execution.apply`, `execution.cleanup`,
and `execution.keep` schemas with `crude_commands`, and use `crude_control` for
the exact resource. Integrate useful changes through the document/Local History
owner, or explicitly discard unwanted work through reviewed cleanup, then clean
finished or failed worktrees. Explicit discard uses the `digest` of a review with `discard:true`,
not its integration digest, so ignored files and HEAD changes are reviewed too.
Respect intentional human work and reasoned Keep; active users and recovery must
settle before destructive cleanup. Completion never automatically merges or
deletes a worktree. A blocked cleanup retains the work and reports why, rather
than improvising forced Git
removal. The only cleanup reminder is the one attached to a worktree child's
outcome; it is not a launch blocker or an automatic cleanup policy.

Parent responsibility does not make janitorial inspection or cleanup
descendant-only. Any capable root or child may review and clean another parent's
settled worktrees in the same workspace within its permitted tools and policy.
Inspect workspace inventory with `execution.list`/`execution.inspect` and exact
agent/run/recovery facts with `agent_inspect`. Contact the exact owner or parent
through `agent_send` when disposition is uncertain. Silence, age or offline
presence alone never proves abandonment; respect reasoned Keep and explicitly
settle live or recoverable work instead of blindly releasing its pins.

Discover `execution.reconcile` through `crude_commands` and use `crude_control`
with the exact execution ID to release forgotten pins only when the runtime
proves their runs terminal with no live commands or open recovery. It is not a
force-unpin operation. Review evidence, apply useful changes or archive an exact
reviewed discard, then clean settled worktrees. Reconcile only proven-stale pins
before cleanup; anything still live, recoverable, kept or uncertain stays
protected and receives an explicit blocker, not a guessed disposition.

For a deliberately unwanted parked task, `execution.settle` routes its exact
recovery ID/generation through the owning session's normal cancellation path.
Cold sessions are opened passively with `session.open` first. This lets a capable
workspace janitor settle another parent's neglected parked experiment without
manually editing databases or terminating unrelated live work. It preserves
history and does not itself remove the checkout. A blocker is an instruction to
inspect and resolve the named owner/reference with supported tools, not an excuse
to abandon the harness or ask the human to perform routine cleanup.

`BuildChild` includes one escaped `execution_context` with the supplied execution
ID, root and resolved isolation mode. Missing facts remain empty, not inferred
from directory names; a resolved shared mode with no ID means no separate
checkout, not an identity the child should fabricate. Every child category's
final report must name those facts, changes, focused verification, risks and a
recommended integrate/discard/Keep disposition with a reason for Keep. A blocked
child sends the parent an `agent_send` blocker and publishes its final
partial/blocked evidence instead of waiting for unrelated work. It does not
delete its active worktree or integrate automatically. Its parent remains
responsible for that execution's disposition; this does not forbid permitted
hygiene of other settled executions. Backend ownership and safety checks remain
authoritative; prompt text alone neither
enforces cleanup nor grants permission to discard work or to bypass a role's
read-only policy.

There is no request-boundary workspace inventory reminder. An earlier design
re-sent a workspace-wide worktree inventory at every root turn and whenever any
execution's pins or manifest changed. It reached agents that had never delegated,
repeated during every orchestration step, and filled context with the same
warning. It was removed together with its threshold settings.

`ChildExecutionDisposition` supplies the one context-only reminder, appended to
the outcome of a child that ran in its own worktree (resolved mode `worktree`),
separately from the visible collaboration event body. A child runs once per
launch, so this is once per stopped child. It contains escaped exact ID/root
facts, references the shared contract, and reminds the parent to inspect evidence
and terminal outcome, review/integrate or explicitly discard and clean when safe.
Without an ID it returns empty. Shared children, including a child that pins the
parent's own worktree, get no reminder: they have no separate checkout and their
pin is released when their run ends. The session owns outcome-only delivery; this
pure helper does not schedule repeated reminders, mutate the visible event or
trigger automatic cleanup. Kept, human-owned, live and recoverable work retain
the same protection.

Exact tool schemas, descriptions, validation/denial messages and result payloads
stay with the executing interface. They are not competing system prompts. External
MCP prompt templates are source-attributed capability data, not shipped Crude
policy; see [capability workflows](../guides/capability-workflows.md).

There is no bundled vendor behavioral prompt tree and no agent/prompts.go
compatibility facade. If a future change genuinely needs shipped instruction
assets, their sole owner remains `agent/prompt/`, not a second provider-local loader.
Names such as `tui/ui/text_prompt.go`, `dirty_prompt.go`, or
`agent/sessiondb/promptref.go` describe unrelated UI/reference concerns and remain in
their owning packages.

## Policy And Adapters

GPT, Claude, Gemini, routed and local models receive the same canonical Crude
behavioral policy for the same role and settings. Different roles and no-tools
jobs still have different contracts. A model change does not select a different
root personality or lifecycle policy.

User-editable Instructions are escaped, lower-priority overlays. They do not
replace canonical policy, weaken permission review, expand tool grants, or turn
runtime/peer data into human instructions. Permissions remain enforced by the
execution system independently of prompt text. See [Agents settings](settings.md#agents-catalog).

Adapt only a real interface difference: system-message placement, function schema,
native freeform patch format, multimodal encoding, or signed reasoning replay.
For example, Responses/Codex uses native freeform `apply_patch`, while Chat
Completions wraps the same patch in a function argument. This does not justify
forking the behavioral prompt. Current model-sensitive tool selection is
documented in [Codex tool adapters](codex-tools.md); it is separate from policy
selection. Tool schemas/descriptions must match what the request actually offers.

The shared tool contract distinguishes a supplied attachment from a path.
Inspect the supplied content directly. The reference header names the chip,
the type of content, the source if known and a separate snapshot path when
one exists. Paths support processing and checking current files before edits;
they are not requests to fetch the same content. A preview, an unavailable
notice and a location-only code selection do not imply full-file access.

`read_file` is the native local multimodal read interface, not merely a text
reader. Its tool description owns the discoverability contract: line/range and
hashline reads, Markdown conversion for supported Office/EPUB/notebook formats,
directory listing, and image/PDF/audio/video attachments. Media admission uses
the active model's modality selection and the selected protocol's MIME support,
with size and filesystem safety checks. Native Responses video reads retain
the call ID, requested interval, ordered frames and audio across tool rounds.
Where native delivery fails, the request can offer `video_read` as a
function for metadata and timed samples from the same immutable video.
On a direct ChatGPT connection, `read_file` describes discovery of the
[hosted video app](codex-tools.md#codex-video-delivery). Only a matching
account catalog can add `source: "codex"` to the function schema. This
option does not grant upload permission.
Audio and video previews (see [settings](settings.md)) are not
transcripts or full-file evidence. Unsupported media fails explicitly.
Native image inspection does not require an additional viewer or discovered
integration. Do not duplicate this contract in a provider-specific behavioral
prompt or describe every binary document as automatically converted to text.

## Complete Guidance Intake

Before a normal project-task request, the runtime consumes the complete supported
set of readable, valid `SOUL.md`, `CLAUDE.md`, and `AGENTS.md` files.
These files are optional. Their absence is silent.
Compilation and verification may themselves call a model before normal work;
they receive no tools. This is not a promise that the task model sees every raw
byte, that arbitrarily large files are supported, or that an LLM follows every
instruction perfectly.

Discovery starts at the configured workspace root and known active/owned paths.
For an in-workspace path it visits the root-to-target directory chain, not every
directory in the project or ancestors above the workspace root. External paths, agent scratch directories, and directory symlinks do not
supply guidance. This also applies to saved paths on resume. A file replacing
a previously visited directory ends that branch of discovery.
Filename matching is case-insensitive; multiple case variants in one directory
are ambiguous and skipped. Guidance must be readable regular UTF-8 text;
symlink guidance and invalid text are rejected by the current loader.

Within each directory the order is `SOUL.md`, `CLAUDE.md`, then `AGENTS.md`:
persona, model guidance, repository policy. Deeper applicable scope wins broader
scope. Persona never grants permissions. Current human instructions, assignment
ownership and system/safety policy remain authoritative.

README, design, plan and reference files are not automatically ingested. Read
task-relevant documents or sections, including references explicitly required by
applicable guidance. A link is not a command to recursively read an entire doc
tree.

### Small And Large Sets

These terms refer to the estimated tokens of the complete rendered guidance,
not a fixed file size. `agent/turnloop/project_guidance.go` calculates the target budget:

```text
available = context_window - base_system_tokens - output_reserve - safety_reserve
guidance_budget = min(65,536, max(4,096, context_window / 8), available / 2)
```

Admission fails when available capacity is below 2,048 tokens or the resulting
guidance budget is below 1,024. Context discovery and token estimates are
planning inputs, not proof of the provider's actual capacity.

A set whose verbatim XML representation fits is supplied with every file body,
scope, byte count and SHA-256. An oversized set is compiled instead:

1. Read each accepted source file completely and retain its identity.
2. Process complete UTF-8-safe chunks with path, scope, hash and byte-range data
   through the configured extraction connection, or the acting connection when
   no extraction connection is provided. Its own capacity bounds each request.
3. Maintain a complete replacement instruction ledger; reject an empty,
   truncated or over-budget compilation result rather than deleting rules.
4. Verify the final ledger against every source chunk. A correction restarts the
   sweep; at most three sweeps are attempted. Normal work requires one full pass
   with no correction.
5. Supply the task model with the ledger and source manifest, not the original
   oversized blob. On failure, do not continue with a preview or partial ledger.

For example, with a 128K context and sufficient response headroom, the guidance
budget is about 16K tokens. A rendered 6K-token guidance set is verbatim; an
80K-token set requires compilation. The actual budget depends on the base prompt
and output/safety reserves.

Verification is model-backed, not a mathematical proof of semantic completeness.
Hashes establish which bytes were processed, not that no meaning was lost.

Both representations end with an explicit intake-complete notice after the
source bodies or ledger. Consuming supplied content satisfies a source's
startup requirement to find/read itself. The model should avoid redundant
discovery and unchanged rereads, but tools remain unrestricted: discovering
additional scopes, requesting exact source/hashline evidence, and explicitly
auditing or editing guidance files are legitimate. A reread returns the normal
tool result; it does not republish another guidance snapshot or change precedence.

### Resource Limits And Cache

`prompt.MaxGuidanceBytes` is a **64 MiB aggregate source-content ceiling**. The
loader reads at most the remaining allowance plus one byte to detect overflow.
A 10 GB `AGENTS.md` is rejected; its first 64 MiB is never used as a truncated
substitute. Only accepted sets are completely consumed.

The ceiling bounds accepted source volume, not total compiler calls, elapsed
time or monetary cost. Near-ceiling inputs can still be expensive. This does
not imply streaming intake or an additional cost budget.

Compiled projections are cached in session memory, with at most eight entries
and clearing on work-directory change. Keys include exact source digest,
compiler version, target model/budget, and compiler provider/account/protocol/
endpoint/model identity. This lookup cache is in memory. Separately, the active
context keeps the verified render already delivered to its model, including
a compiled ledger. Reopening rereads the source but does not pay to compile
that unchanged ledger again.

Snapshot format version and content digest identify the delivered guidance.
Directory and source order is deterministic regardless of active-path discovery
order; there are no per-request timestamps or counters in the guidance prefix.
Unchanged rereads leave its bytes unchanged. Model/protocol switches retain
canonical source identity and use the existing target/connection-specific
compilation cache; returning to the same model and budget reuses its cached
ledger. A different capacity may require another fitting representation, not
truncation. Provider cache residency and measured hit rates remain provider-owned.

### Newly Discovered Scope

If a planned tool batch first enters a directory with additional named guidance,
the runtime defers **effectful calls in that batch**, supplies a
superseding complete guidance projection, and requires reassessment. It does not
execute the original batch automatically after reading the files.

A glob operand (for example a `grep_files` path of `workspace/lsp*.go`) scopes
guidance discovery to its literal directory prefix. Operand validity is each
tool's own per-call decision: one call's operand never fails or defers its
siblings.

Known scopes are rechecked before a tool batch and after its execution, including
creation, modification, deletion and native/freeform patch operands. An unreadable, invalid, ambiguous or oversized source produces at most
one warning per run in Workspace → Notices. Scans keep a failed file’s last
complete in-memory version when available, never a partial file. Other valid
files still load. Discovery failures do not reject tools, grant permissions, or
change ownership checks. Context capacity and ledger verification remain separate
requirements. Only an actual source-digest change publishes an
update. The update replaces the complete earlier guidance set, so deleting the
last file publishes an explicit empty snapshot rather than leaving stale rules.
The accepted system/conversation prefix remains unchanged within the turn;
updates append as hidden runtime context. Compaction uses one current snapshot,
not both the startup and current copies.

### Guidance epochs

The prefix stays unchanged across turns, retries and core restarts while its scopes remain valid.
Crude discards a cached prefix that references a directory outside the allowed project scopes. A context
keeps the guidance its system prompt was built with (its epoch) until the base
contract changes or a checkpoint replaces the context. This follows how Codex
and Claude Code treat
`AGENTS.md` and `CLAUDE.md`: project instructions load when a context starts or
is compacted, and a later change is appended as a message, because any change to
the system prompt makes the provider re-read the whole history without cache.
Before this rule, an `AGENTS.md` edit rebuilt the system prompt at the next run
start; sessions re-sent up to 413k tokens uncached for a 4-character edit.

The root and each child publish the generation-qualified epoch with the context
that uses it, not just at normal turn completion. Recovery and in-run compaction
use the same context transaction. The next attempt rereads every known scope,
even one no longer open in the editor. When the digest changed, the
system prompt keeps the epoch's text and the current complete guidance arrives
once as a context-only `GuidanceProjectionUpdate`, as a mid-run change does.
A checkpoint (in-run, background-prepared or manual) uses the current guidance
for its request and starts a new epoch with it.

The root also keeps the system prompt of its context generation across turns
and retries. Changes to multi-agent mode, Plan mode, shell, profile instructions,
agent name, profile catalog or Errand's build label append one context-only
`<settings_update>` at the next applicable request boundary. It carries only
the changed named sections;
an empty slot removes that section. Plan mode applies from the next turn. Neither
mode changes tool declarations; the runtime enforces both at execution. A
checkpoint starts a new generation with the current contracts in the system
prompt instead of replaying old updates. Reopening restores the base options
and the effective settings together. When an actual contract or model change
keeps history from a previous prompt, one notice retires its settings updates.

The session Memory switch leaves tool declarations and the accepted system
and message prefix unchanged. A hidden runtime message tells agents which
mode applies when the accepted context does not already reflect it. The
default On mode adds no reminder. The session blocks the memory tools when
Off. Earlier recalled text remains in the accepted prefix; the runtime tells
agents not to use it. The switch is not a request to erase prior context.

This follows [Claude Code's prompt caching practice](https://claude.dev/blog/lessons-from-building-claude-code-prompt-caching-is-everything/):
append updates rather than rewriting the prefix and keep tools declared in Plan
mode. [Codex's context updates](https://github.com/openai/codex/blob/9a8730f3/codex-rs/core/src/context_manager/updates.rs)
likewise compare previous and next turn settings to append developer or user
messages. A model switch, workspace switch, a real catalog change (such as a
new MCP connection or a changed allow/deny list), or a build with changed
instructions or adapters can still change the prefix. A passive restart does
not reconnect external MCP servers; that is a real change to the offered tools until the
servers are activated again. Stable request bytes do not guarantee that the
provider retained its cache.

These boundary checks are not a filesystem transaction covering external
writers during a running tool call. A guidance mutation and other calls in the
same admitted batch use the pre-batch rules; the post-batch update governs the
next request. They do not recursively scan unrelated project directories.

For example, a first call targeting `backend/server.go` discovers
`backend/AGENTS.md`. No effectful call in that batch executes on that attempt;
pure reads (`read_file`, `grep_files`, `glob_files`, `list_directory`, memory,
history, plan, async-output, Board, artifact and agent inspection reads, and a
parallel wrapper made only of them) cannot violate rules and run now, sparing a
round trip. The next model request receives the new rules with those results
and can issue revised calls. A read error alone never defers a batch.

Deferral is a completed tool-error result, not a missing outcome. The collector
assigns its immutable message identity through the same acceptance path as an
executed call before any allowed sibling checkpoints. Partial and completed
rounds retain identical deferral evidence; guidance discovery must not poison
the recovery context with blank placeholder messages.

Current path discovery inspects recognized path/cwd arguments, parallel-call
parameters and parsed native patch operands. It is not an arbitrary shell-script
or remote-tool effects analyzer. New path-bearing tools must extend the actual
guard and its batch-deferral tests, not merely mention scope checking in a prompt.

## Compaction Continuity

### Current plan lifecycle

The shared root/child planning contract asks for plans only for three or more
substantive outcomes, review against latest human intent, milestone updates before
the next stage, and honest closure before the final answer. A supplied step array
is the exact desired ordered snapshot: obsolete steps are omitted, not accumulated
as cancelled entries. Immutable revision events retain prior snapshots.

Both generic and native Codex `update_plan` expose `replace=true`: supply a new
objective and complete nonempty steps (`steps` generically, `plan` natively) to
atomically supersede the goal within the same plan ID. Replacement resets step
provenance and records `plan_replaced`; validation, storage or commit failure
leaves the old goal, history and activity view unchanged.

Revisions are host-owned, as in Codex `update_plan` and Claude Code `TodoWrite`,
which take a full snapshot and no version. The owning agent is the only writer of
its plan, so neither tool interface accepts a revision: the handler applies the
update to the current revision and the store still fences the write, so a racing
update returns `plan_changed` with the current plan instead of being lost. Turn
context and drift notices show the plan without a revision number. A
model that lost the revision across compaction used to receive a conflict and
had to call `get_plan` before it could continue. Creating a second plan while one
is open fails with the open plan's ID and the two ways forward (update it, with
`replace=true` for a new goal, or close it). Native plans expose explicit
active/paused/completed/cancelled lifecycle states and all generic step statuses.
An empty native snapshot cancels existing work by default; it never implies
success. Fully completed native step snapshots retain their declarative completion
behavior. No runtime heuristic infers a new user goal or successful work.

The plan store publishes full ordered immutable activity steps in addition to its
existing current/next projections. Presentation and resumed context consume the
committed current snapshot, never the historical cancelled-step graveyard.

Plan drift is measured, not counted by a fixed rule (`agent/session/plan_discipline.go`).
While an active plan has open steps and stands still, the session counts model
steps since its last revision. Past a threshold (at least 8 steps, raised to
twice the plan's own observed pace per completed step), the next request carries
a context-only `RuntimePlanDrift` notice naming the open steps; an unheeded
notice doubles the threshold, and any plan revision resets it. The notice
rides a request the run makes anyway. A final answer ends the run: no runtime
notice asks for one more step after it, because the model then repeats its
answer. The notice never infers progress or edits the plan; it lives in
`agent/prompt/runtime.go`.

Capability discovery is proactive, but applicable project guidance takes
precedence: a workflow, script or tool that guidance names for a job (for
example `scripts/tuishot.sh` for screenshots) is used, never replaced by a
searched-for capability (`RuntimeCapabilities`). When another agent of the
session makes a capability usable, the next request carries a context-only
`RuntimeCapabilityShared` notice (see
[capabilities](capabilities.md#sharing-within-a-session)). Tool-failure hints
are model instruction text too: `agent/prompt/tool_hints.go` owns them. Producers
return them as `ToolResult.AgentHint`, separate from factual display evidence.
The provider composition boundary appends the hint to ordinary text without
changing a text-only tool result into a media message. Display snapshots carry
only facts and typed outcomes; no renderer strips instructions from prose.
Native JSON objects keep their machine-readable fields and receive an extra
`agent_hint` field only in model input, never JSON followed by unparseable prose.

`agent/prompt/` owns extraction wording and the checkpoint envelope; it does not own
turn completion, plans, child execution or command lifetime. Session/file owners
publish typed facts for the final code-authored handoff, refreshed after
extraction. Compaction is not a new user request.

Known durable human-turn state decides whether the request is completed. When
unavailable, the current standalone path uses message-order evidence. An answered
request must not be appended as new-looking human input after the checkpoint;
it is carried verbatim in one code-authored, context-only
`<answered_human_requests>` history block so its requirements stay binding
without being re-answered. A root's pending input may use all available
continuation space, and the recent-input budget bounds answered input; a
child's latest assignment may use all available continuation space. A
code-authored `<work_record>` beside the checkpoint carries the models, the
repository's uncommitted changes, the changed and read files and the latest
calls; the compacted handoff names `history.transcript` for exact earlier
detail ([work record and exact recall](adaptive-context.md#work-record-and-exact-recall)).
In-run compaction rebuilds the continuation system message from the current
guidance render. The original transcript remains unchanged.

Current command handles/status/cursors, plan state and child identities override
stale model-generated descriptions. Snapshotting observes existing owners; it
does not consume output, restart work or fabricate a successful exit for a
running process. Earlier handoffs remain in the immutable accepted prefix;
new turns append current facts that explicitly supersede earlier snapshots.
Full admission, transaction and resume contracts live in
[adaptive context handling](adaptive-context.md).

Unnatural attempt failures use the [run recovery supervisor](run-recovery.md).
Recovery continuation wording belongs to `agent/prompt/recovery.go`; pending input,
safe checkpoints, retry classification, lifecycle settlement and exact wake
fences remain domain-owned. A timer never grants permission or turns uncertain
tool effects into safe replay.

## Protocol Transitions

Changing a connection, model, wire protocol or generation setting is an ordinary
request boundary. The canonical local conversation remains intact, including
human/BTW/runtime origin, accepted assistant text and exact tool call/result
identities. Resume restores that same conversation passively. Never clear or
rewrite history, restart tools, or force the user back to the producing protocol
to make an adapter accept older messages.

The destination adapter owns the wire projection. Responses and Codex preserve
eligible native output values; a canonical historical assistant
without such an item uses the documented string-content input-message form,
never user-only `input_text` blocks or invented output-message IDs. Chat,
Anthropic and Ollama expose freeform/custom tools through one shared required
`input` string object schema; their returned JSON goes through the same canonical
execution path. The synthetic parallel tool has one legal flat wire name on
every protocol. The transport client does not override adapter capabilities with
another protocol-specific tool veto. Ollama maps developer instructions to its
supported system role.

Protocol/endpoint/prefix-bound signed or encrypted replay data is filtered only
for the outgoing request, never from local history. The first request after a
meaningful change may need a fresh cache/continuation seed. With unchanged
configuration, subsequent projections retain stable system/tool definitions and
the earlier semantic wire prefix, and newly produced replay state remains warm.
Neither cache residency nor support for a particular model/modality can be
guaranteed against an incompatible endpoint. A specific pre-output feature
rejection permits a [bounded change of encoding](run-recovery.md#provider-failure-classification)
on the same route. There is no automatic protocol switch, raw JSON rewriting
or second transcript. Replay proofs use the actual projected message prefix.

Before hashing accepted provider items, Crude puts their JSON in the same form
the storage and wire encoders use. Formatting, such as a gateway's spaces
between JSON members, cannot invalidate the proof when SQLite reloads the
message. Values, ordering, signatures, encrypted data and call IDs remain
unchanged. Existing incompatible proofs are not guessed or rewritten.

`TestEveryWireProtocolReprojectsCanonicalHistoryWithoutMutation` and
`TestAllWireTransitionsResumeAndContinueTheToolLoop` cover every registered
protocol pair: decoding, resume, real file-tool rounds, protocol and compound
account/model/config changes, exact local-history preservation and stable
subsequent wire prefixes. The gated `TestLiveResponsesHistoricalSessionReplay`
acceptance test loads an explicitly selected local session read-only and verifies
its historical context against a configured endpoint without executing tools or
altering that session.

## Responses Delta Uploads

With Responses server storage requested and accepted by the endpoint, a completed
assistant message retains a typed server response reference in the session's
durable active context. The next
request uses `previous_response_id` and uploads only subsequent input when the
model, account access, routing headers, endpoint, storage configuration,
complete input prefix and accepted output still match. Changing a project
header or API key starts a fresh chain from local history. Renaming the
account keeps the existing chain. Multipart hashes include actual media
bytes, not attachment labels. Inline images remain eligible for the documented
delta path. Ordinary and native custom-tool results retain their exact call IDs
and output kinds even when their calls are omitted from the upload. The full
local conversation remains authoritative and is never replaced with a server ID.

Each request still declares its **current tools**. These describe what the model
can call next, not what happened earlier. A tool definition change must not
strip accepted provider items or force a stored history upload. Across all seven
adapters, replay uses the producer scope and a digest of the actual messages,
including media. The offered tools never grant execution of a historical call.
Stable built-in definitions precede sorted external tools. The normal request
log records the encoded body size separately from provider cache-token usage.

| Wire | What must travel |
|---|---|
| [Responses](https://developers.openai.com/api/docs/guides/conversation-state) | Accepted storage and an exact response anchor allow a message delta with the current tools. |
| [Chat Completions](https://developers.openai.com/api/docs/guides/function-calling) and [Ollama chat](https://docs.ollama.com/capabilities/tool-calling) | The client supplies history and functions on each request. |
| [Anthropic Messages](https://platform.claude.com/docs/en/build-with-claude/prompt-caching) | Cache breakpoints save processing, not upload bytes. With system caching enabled, Crude marks the newest two user groups, including turns without tools, and keeps at most one marker each for system and tools. Tools precede system and messages; a real catalog change can still cost a cache hit. |
| [Gemini generateContent](https://ai.google.dev/gemini-api/docs/caching) | Implicit caching does not replace the request. Crude does not create billable explicit caches. |
| [Gemini Interactions](https://ai.google.dev/gemini-api/docs/interactions) and Codex HTTP | These adapters deliberately send `store:false`. No stored conversation ID is assumed. Codex WebSocket continuation is not an HTTP storage contract. |

Codex HTTP uses stable `session-id`, `thread-id` and a default
`prompt_cache_key` for the agent's conversation. The value is derived from the
local agent and selected route, not from a temporary provider client, auth
token or prompt text. A different agent, endpoint or account uses a different
route. An explicit account cache key takes precedence. These fields guide cache
routing; they do not enable server-side response storage.

An `ok` answer does not prove that a gateway kept the conversation. Crude sends
whole conversations until the first held delta reply reports at least as much
input as the reply before it, and goes back to whole conversations when a
report shrinks. See [settings](settings.md) for the rules that a person sees;
`agent/provider/response_chain.go` owns the decision and
`TestGatewayThatStartsToDropTheConversation` its known limit: one reply can be
wrong when a proven gateway changes.

The first request, a changed prefix/configuration or compaction requires a
complete upload. The anchor is the latest completed response with a stored ID.
Output without an ID, such as a response cut by a stream interruption or a stop,
is uploaded once in the delta after that anchor, with its continuation request.
The ID of a cut response is never stored, so it is never an anchor. If the
latest anchor no longer matches its prefix or output, the request uploads
everything. On 2026-11-25 a resume after a cut stream uploaded a whole
499K-token history (3.78 MB) because only the last assistant message could
anchor a delta. A model/account/protocol switch starts a new chain; later
compatible requests can use deltas. On every registered wire the resume keeps
the cut request as an exact prefix
(`TestRegisteredProtocolsResumeKeepsTheCutRequestAsPrefix`); this guards
prefix stability, not provider cache residency.
Resume restores the reference passively and can continue it if the exact context
still matches. No provider call or tool restart occurs solely to validate an ID.

A structured error identifying `previous_response_id` allows one full-context
rebase before any model output, within the same overall deadline. Generic errors,
authorization failures, cancellation and accepted partial output never trigger
that recovery. A rejected reference lookup is separate from transient retry
attempts; a second reference error after rebasing is final.

**Send refused images again** is a separate, configurable safeguard, enabled
by default on Responses account connections. Crude still attempts the
documented `previous_response_id` request first. Only an exact pre-output 400/422
that identifies an invalid Base64 `image_url`, while the inherited local data URL
passes Crude's own validation, permits one full-context retry. Successful
evidence records an exact endpoint/account/model/request-scope limitation in the
app model catalog for seven days; later matching prefixes use full uploads
without repeating the known-bad request. Different connections continue probing
the standard path. Disabling the setting bypasses both recovery and learned
routing, so the provider error is returned unchanged. Generic schema errors,
remote image URLs, malformed local images, cancellation and accepted output
never trigger this recovery.

Crude's stream decoder follows the official typed lifecycle: every
`response.created`, `response.in_progress` and terminal `response.completed`
contains a `Response` with one consistent `id`. The first valid lifecycle ID is
retained and all later IDs must match. The Responses and Codex decoders ignore
OmniRoute's empty `response.in_progress` heartbeat (`resp_keepalive_omniroute`
or its per-request variant). It neither binds an ID nor changes one. A frame
with output, storage, usage, error or incomplete details is not a heartbeat.
This also tolerates a compatible gateway
that omits the redundant ID from its terminal event, without parsing text or
inventing an identity. A completed response that explicitly reports
`store:false`, or a stream that returns no ID, cannot become an HTTP continuation
anchor. When the request enabled continuation, the session log records the exact
decision and the TUI reports the endpoint limitation instead of silently
presenting full uploads as deltas. When request policy disabled continuation,
the completion logs `disabled` and neither retains a new response reference nor
emits an endpoint-limitation notice; an expected `store:false` response is not a
capability observation.

Tool execution identity is the exact provider call ID, never an output position.
Streamed calls and terminal snapshots bind to one accumulator even when a gateway
changes their output indices; repeated snapshots must produce one execution,
one display identity and one provider result. Distinct IDs with identical arguments
remain distinct operations. This is request-scoped identity handling, not a
semantic deduplication policy or a retry of accepted model output.

Storage off, endpoint-declined storage, ZDR, Codex's mandatory `store:false`,
automatic server truncation and caller-overridden wire context use full uploads.
HTTP delta continuation requires a Responses endpoint supporting stored response
IDs. It is not WebSocket
connection-local continuation for ZDR/Codex. Prompt-computation caching is a
separate provider feature: a smaller upload still has the full inherited input
for context accounting and billing. Provider cache residency/hit rates are not
guaranteed by either upload mode.

The Store setting is a request, not a capability claim. Crude cannot force an
OpenAI-compatible gateway to retain responses. The official alternatives are
HTTP stored-response chaining, a Conversations resource, or Responses WebSocket
mode (which can continue with `store:false`). Crude currently implements the
first. A gateway that declines storage and exposes neither of the latter APIs
cannot provide protocol-correct delta uploads; replaying an ID anyway would risk
missing context. The gated `TestLiveResponsesStoredContinuation` acceptance test
checks a configured endpoint's returned ID, actual second request body, upload
reduction and inherited model context.

## Development Checklist

1. Classify the change: policy template in `agent/prompt/`, typed facts in the domain
   owner, tool contract in its interface, or wire adaptation in `agent/provider/`.
2. Use the appropriate direct `agent/prompt/` builder. Do not add forwarding helpers,
   provider-local prompt assets, or copies of canonical policy in callers.
3. Keep dynamic state, source attribution, escaping and instruction priority
   explicit. Pass facts as data; do not hide new policy in an arbitrary context
   string or make a no-tools job inherit coding-agent permissions.
4. Cover real request assembly, not only template substring checks. Relevant
   cases include root/child/profile selection, model/account changes, complete
   guidance byte coverage, bounds/cache isolation, optional and unreadable instructions,
   compiler rejection before effects, and newly scoped batch deferral.
5. For compaction changes, test completed versus pending requests, live owner
   refresh, cancellation, exact source preservation and passive resume. Do not
   substitute model-authored guesses for runtime state.
6. Run focused suites and the ownership check below, then the affected full
   packages, `go test ./...`, `go build ./...`, `golangci-lint run ./...`, relevant
   race/cross-platform checks, and `make docs-check` for implementation changes.
7. Keep this reference and `AGENTS.md` aligned with implemented guarantees.
   Report unsupported sizes, coverage gaps and interrupted gates explicitly;
   never loosen admission or claim perfect recall to make a check pass.

```sh
go test ./agent/prompt -run TestProductionPromptTemplatesHaveOneOwner -count=1
```

`agent/prompt/ownership_test.go` scans top-level production Go files in `agent`, `app`,
`session`, `workspace`, `memory`, and `codexio` for prompt/instruction constants
and known template text. It is a regression guard, not exhaustive data-flow
analysis. Extend its coverage for new packages/templates and manually review new
request paths; renaming a constant or embedding instructions in a local string
does not make a second owner acceptable.

## Placement rules

- Provider and model differences belong to the narrowest real adapter: wire
  encoding/replay in `agent/provider/`, exact offered schemas in `agent/tools/`, and native
  interfaces such as OpenAI/Codex freeform `apply_patch` in `agent/codexio/`. A native
  tool does not justify replacing Crude's behavioral prompt.
- Guidance snapshots must not churn: no timestamps or counters in republished
  guidance, no raw JSON tool-name rewriting, and unchanged rereads never rewrite
  an accepted cache prefix.
