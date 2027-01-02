# Chat activity projection

> Status: Current — activity grouping and audit/disclosure contract.

The canonical conversation is the audit log. The chat renderer projects it into a compact, reversible activity view; it never deletes, rewrites, or persists presentation-only groups. Both live events and resumed session snapshots enter the same renderer. A group is a run of adjacent eligible calls (or completed thoughts) between visible boundaries; it may contain active calls until they finish. Its stable identity comes from its first message, not from a transient render index. Click any visible line of its compact summary to inspect its original calls in chronological order, and click an individual eligible call to inspect its existing full output. Dragging still selects text; leading spacing is not a disclosure target. The original result, command, input, permission tag, duration, and child identity remain available.

External MCP calls, including consecutive desktop actions and screenshots, use
the same live branches, disclosure and recent-round window as other tools.
So do voice clips, transcriptions, language server queries and memory calls. An
edit, a plan, a question, and a message to the person or to another agent stay
rows of their own, because their content is for the reader.
Partial calls, explicit permission decisions, unknown effects and pending
activation jobs stay visible. A failure joins the work, as described in
[Failures](#failures). A group summary describes calls, not successful effects
on the external application.

## Nested scroll ownership

A turn that ends or fails does not switch a reader back to live output.
A pane at the bottom follows the next reply. A reader in history keeps
their place until they scroll down, choose **Latest** or send a prompt.

The transcript measures the visible rows before publishing the scroll range.
Inside a long reply it anchors the first visible Markdown block and source
position, or the row of a drawing, not only the message. An unfinished line
keeps the completed prefix's picture requests. Growing diagrams retain their
last drawing while the next version is prepared. Following the tail uses
measured rows for the thumb, not temporary picture reservations. During
scrollback, a height correction preserves the thumb's position after input;
paint and drag share a mapping from that point to the two real endpoints.
The viewport, hit tests and wheel always use actual rows. Guarded by
`TestChatDrawingsKeepTextAndThumbUnderTheWheel`, `TestRichReplyKeepsReadingPosition`,
`TestFollowingRichStreamDoesNotBounce` and `TestReflowThumbTracksBothDirectionsAndDrag`.

Disclosure actions carry their owning agent ID so a background pane or window
cannot toggle the selected main agent's message. Work that Crude sends to the
workspace Errand shows a readable summary, not its structured order:
`provider.UserInput.DisplayContent` selects that text for session persistence,
input-receipt publication, queued rows and steering. A receipt that arrives before
the provider events must show the same summary as a cold transcript.
A human interruption keeps its normal author header, time and attachment chips
when it is admitted and after reopening. Journal attribution does not turn it
into a peer card. Peer and runtime rows cannot supply a preceding human header.
An untargeted `agent_wait` row says **Waiting for an update**, then **Wait
finished**. It can wake for a background command or a message without another
agent running. A named target retains its identity and agent-specific title.

A single wheel notch scrolls three rows, and faster ones scroll more each
(`ui.WheelEffort`). One Host-wide rule serves the chat, its panes, lists and
trees. It counts the notches that arrive, not the time between two of them, so
a busy shell that takes several at once still goes as far.

One continuous wheel gesture keeps its starting scroll owner even as streaming
or scrolling moves nested content under a stationary pointer. A resting pointer
never moves the wheel into a pane, also after a pause to read: a long thinking
pane that scrolls under it never traps the chat, which keeps scrolling through
it (`WheelGesture.Stationary`). Direct pane-body scrolling remains available
without a modifier or a tiny-only hit target: move the pointer into that pane.
The nested gutter remains directly scrollable/draggable. When a pane reaches
its limit, only the unconsumed rows chain through its exact enclosing panes to
the main transcript; the gesture then stays with that ancestor instead of
bouncing between surfaces. Direction reversal retains ownership and resets
acceleration for precise correction. Keys remain focused-owner navigation.

`PaneLineInfo.Ancestors` preserves actual recursive rendering ancestry and each
enclosing viewport row, not a hierarchy inferred from current pointer position.
Headers retain pane identity for paint but do not own their own body scroll.
The same projected row metadata feeds live/hydrated rendering, wheel arbitration,
gutters, and bottom-up containing-renderer invalidation. Changing a conversation
source replaces its per-pane scroll-model lifetime; ordinary appends do not.
Captured selection and scrollbar drags remain Host-owned and independent of wheel
transactions. Window routing follows exact z-order hit owners without stealing
focus or crossing modal boundaries.

Changing an activity row's height updates its borrowed row descriptor in
place. The shell still rebuilds line offsets and the pane line map; it does not
copy the other rows just because their positions changed.

A captured text drag temporarily holds stream following in its containing chat
and panes; new tokens still arrive and render. Release or capture cancellation
restores following in each view the drag did not scroll; a view that the wheel
or an edge drag moved stays where it went. A drag that starts in a thinking
pane selects that pane's own rows (`PaintParams.PaneRows`), not the window the
chat shows: the wheel scrolls the pane under the drag, a pointer above or below
the pane scrolls it one row per tick, the pressed text stays selected when it
leaves the window, the drag ends at the text under the pointer, and copy reads
the pane's rows, also those outside the window. Markdown selections wait for an explicit Copy. A selection stays on its text
while the chat changes ([selection while agents work](#selection-while-agents-work)).
Identical paragraphs cannot steal each other's selection after reflow. Raw thought rows map back to their trace bytes, so copy
never takes the thinking rail and keeps the blank lines between paragraphs.

## Compact view

A chat has two views of the same retained messages: full and compact
(`chatprojection/brief.go`). **Compact view** in the chat menu, **Compact Chat
View** and **Full Chat View** in the command palette, and **Chat view** in
Settings choose one (`UI.ChatView`).
The compact view is the default on every screen. The choice is an application
setting, so it is the same in all chats, also in later ones.

- The person's messages, questions, errors and recovery always stay.
- The work between two texts of the agent (calls, edits, thoughts, messages
  between agents) is one sentence that says what was done, such as *Edited
  server.go +16 -4, ran 2 commands, read 2 files*. What changed comes first. A
  click or tap opens it in place, and each call opens its own details.
- Every line of work starts with the same quiet dot, so the texts of the agent
  stand out. Only the calls in an opened line have the icon of their kind.
- While the agent works, the newest sentence has a second row with the call that
  runs: *└ Running go test ./... · 12s*. Between two calls the row keeps the call
  that just ended, in muted ink, so the chat does not jump. It goes when the
  agent writes or the turn ends (`callNow`). Before the first call has ended, that
  call is the line.
- When a turn is finished, everything before its last text folds into one line
  that says how long it took and what it changed: *Worked for 2m 07s, edited
  server.go +16 -4*. The commands and the failures on the way are in the line
  that opens. The first text after a note of the person to the running turn
  stays: it answers them.
- A call that was refused, never started, or failed to edit had no effect. The
  sentence says *Tried 1 edit · 1 denied*, never that a file was edited
  (`withoutEffect`).
- The line comes from the facts of the calls, never from a model, so it costs
  no tokens.
- Calls of MCP tools are part of that line: *Made 3 MCP calls*, or the name of
  the one tool.
- The texts of a running turn have no time and no **Read** or **Copy**. The
  answer gets them when the turn ends (`briefProgress`).
- What the view leaves out has an icon and a number beside **Stop**
  (`shellchat.Aside`): the background jobs and the connected MCP servers. They keep
  that place when the agent rests. A click opens the table or the list, and a
  second click closes it. What is open keeps a quiet fill. Failed jobs have the
  error color. Without icons the number has a word: *2 jobs*. Questions and
  approvals still open by themselves.
- Find reaches folded text and opens the lines that hide a match. A jump to a
  command does the same.

### The status line

Both views show the calls of the agent in the chat. The status line below the
chat (`ActivityStrip`) says what state the agent is in, how far the plan is, and
what it waits for. It never repeats a call or joins several of them: a person
would read the same work in two places. `ui.TextTide` goes over its words while
the agent works, and nothing moves when the turn is over. Guarded by
`TestActivityStripLeavesTheCallsToTheChat`.

A change of the view keeps the text at the top of the screen in its place. The
costs in a long chat are gated in
[performance baselines](performance-baselines.md).

## Classification

| Treatment | Tools |
| --- | --- |
| Aggregate after success | `exec_command`, `write_stdin`, `execute_command`, `async_execute_command`, `check_async_command`, `read_async_output`, `read_file`, `list_directory`, `glob_files`, `grep_files`, `web_search`, `web_fetch`, `recall_memory`, `search_history`, `wait`, `agent_list`, `agent_inspect`, `agent_wait`, `board_read`, `artifact_read`, `crude_commands`, known read-only `crude_control` commands |
| Separate rows (expanded by default) | `apply_patch`, `edit_file`, `write_file`, `update_plan`, `get_plan` |
| Separate rows (answers always shown; long text bounded until expanded) | answered `question` |
| Separate rows (message open, details closed) | `agent_send`, `agent_respond`, `publish_report` |
| Separate rows (settled results closed) | `delete_file`, `move_file`, `copy_file`, `agent_start`, `agent_control`, `kill_async_command`, `remember`, `update_memory`, `forget_memory`, cancelled or failed `question` |

Progress is assistant text streamed in the same response as the tool calls it
introduces. It appears before those calls start, so a later tool can keep
running or wait for input without hiding it.

A model that hides this text sends it with the `reply` tool
([which models](prompt-architecture.md)). The text of the call is an assistant
message with the identity `reply:<internal-call-id>`, never a tool row
(`Conversation.ShowReply`). It grows while the call arrives, keeps the place
where it first appeared, and does not change the status of a tool that runs
beside it. A reopened session reads the text from the call's arguments, so live
and reopened rows are the same, also when the person stopped the turn after the
text was shown. A failed call without text stays a failed tool row.
Past `arxiv_search` calls also keep their original result and search row.

A `question` is never an activity-tree leaf, live or hydrated, in the main
transcript and in compact agent panes alike. Its answered row always shows the
exchange in the transcript's own vocabulary, with no color or border of its
own (`question_rows.go`): the tool rail continues on every row as in any open
tool body, each question is `ColorMuted`, and the person's answer branches from
it with the activity tree's `└─` connector (`ColorMuted`) in `ColorFg`, wrapped
rows aligned under the answer text. One rail row separates pairs; an
unanswered question reads *No answer*. Labels that the result names as
attachments (`ChatMessage.Attachments`) are the prompt's chips: they wrap as
one word and open the exact reference. Questions and answers can be long: a
closed row shows at most three rows of each question and six of each answer,
ends a cut block with an ellipsis and adds *Expand for full text*; the title
offers the disclosure only when text is cut, and the open row shows all of it.
The rows derive from the canonical result text at layout and never change it;
a result that is not the `Q1:`/`A1:` answer list (an answer supplied by an
agent) keeps the ordinary rows. Durations read in compact units (`3m 54s`).

The question stays open until Crude accepts the answer. A refusal says the
answer was not accepted. If Crude cannot confirm receipt, it asks the user
to check the conversation before sending again.

A message that an agent sends to other agents reads like a message it receives.
After a successful `agent_send`, `agent_respond` or `publish_report`, the row
shows its title and then the delivered text (the event body or the report body)
as Markdown under the same rail as a received collaboration message
(`appendCollaborationBody`). Expansion adds only the delivery details and the
exact request; it does not repeat the text. A failed or stopped send has no
delivered text and keeps the closed tool row.

Crude command discovery and known read-only controls (such as `history.prompts`
and `diagnostics.workspace`) share the ordinary activity tree. Use the exact
command's catalog effect, not the gateway tool name. A settled read needs a
successful receipt. Unknown effects, writes, operation receipts, and pending,
or partial results stay separate. The existing active and recent-round
rules keep read leaves in place when results arrive.

Unknown tools stay visible until intentionally classified. A cancelled call, a child failure reported by an otherwise successful poll, and any required user action remain visible as boundaries. A background command's successful *start* is not evidence that the background job finished; label it as started, not completed. Never imply that all calls passed solely because their tool transport succeeded.

A background command belongs to the activity where it started. While it runs,
its start is an ordinary leaf of that run (**Started 1 background command**).
When it settles, its outcome replaces the start in place, and the delivery row
of the outcome is not shown again. A known success stays in the run
(**Completed 1 background command**), so a long job never splits the work
around it into two groups. After a failure or a timeout the one row for the
command is where the agent learned of it (**1 background command failed**): at
its start it would be far above what a person reads. A stop and an unknown
outcome leave the run and are visible rows of their own, and so is an outcome
whose start is not in the transcript
(`TestFinishedBackgroundCommandJoinsTheActivityWhereItStarted`).

### Failures

An agent that tries, fails and corrects itself does ordinary work. A failed
call of an aggregated kind, and a failed edit that changed no file, is a member
of the run around it. While it is in the recent rounds it shows as a leaf with
its red `×`. When the agent goes on it hides as each other leaf does, and the
summary counts it in quiet ink (**Ran 19 commands · 2 failed**). A single failure
between two texts folds to one quiet line (**Ran 1 command · failed**). The
expanded group shows it with its full output. The failures of the last rounds
stay visible at the end of a turn.

These never fold, because a person has to see or decide something: a refused or
explicitly allowed permission, an unknown effect, an unfinished call, a patch
that changed some files before it failed, the failure of another agent, and the
failure of a tool that is a row of its own. Guarded by
`TestFailuresJoinTheWorkWhenTheAgentGoesOn`,
`TestASingleFailureFoldsAfterItWasCorrected` and
`TestDecisionsAndUnknownEffectsNeverFold`.

Background-command settle notifications are runtime evidence, not peer-message
cards. The journal retains typed handle, command, status, duration, exit
availability, PID and a bounded immutable stdout/stderr excerpt, even when the
agent never called an output-read tool. Their default projection is an
ordinary-tool-styled title (`Completed command build 4s`), with no output teaser;
failures/timeouts keep their failure indicator. Native disclosure exposes
retained command evidence without painting model-facing polling guidance. Live events and SQLite hydration
share that builder, normal chat background and static settled geometry; no body
text parsing supplies lifecycle facts.

All command tools (`execute_command`, background start/status/output reads,
`exec_command` and `write_stdin`) share `types/command.Result`. Process status,
exit availability, command, directory, handle/session, raw byte ranges, omissions
and paging cursors are facts, not values recovered from prose. Cancellation keeps
partial output under a neutral stopped title, distinct from timeout/failure. The tool transport
can succeed while the process is running or failed; grouping and title treatment
must use those facts. Native exec's documented output/exit/session envelope is
decoded by the same tool-layer reader.

For `write_stdin`, the command number and direction come from the complete
call. Empty or omitted text reads output; only nonempty text sends input.
An unfinished call stays neutral. The display retains the direction in
`ToolInput`, never the characters in an interaction leaf. Live, parallel and
reopened rows keep the same direction, including in group counts. Cancelling
an output check does not imply that the command stopped.

Command bodies are literal audit logs, never Markdown or search-result parsers.
The existing x/ansi decoder strips CSI/OSC/DCS metadata before text hygiene;
CRLF is one line break and bare carriage-return progress updates become separate
lines so evidence is not concatenated or overwritten. Tabs use eight-column stops,
indentation and absolute paths remain intact, and body ink uses the theme's subdued
`ColorMuted`, never foreground-white or failure-red. Transport base64 is decoded; binary/non-UTF-8 bytes use
the standard-library hex dump instead of opaque base64 text. Empty capture,
running-with-no-bytes and status-only reads are explicit on expansion. Compact
commands show only their title, process metadata and disclosure control; disclosure
reveals every captured row plus exact multiline command/directory/PID/range/retention evidence. Full-screen
interactive programs belong in the embedded terminal; chat does not implement a
second terminal emulator. Original command-result bytes remain canonical.

## Capabilities and Peer Data

An activation that must acquire, install or launch returns its background job
at once; its call reads **Activating** with the job handle and draws no progress
of its own. The Background jobs deck owns live progress, and the call remains a
link target. A transfer with a known size shows measured bytes and a
percentage there, not elapsed-time progress. Completion joins on the task
identity, not the package runner's PID or the server name, and arrives as a
command outcome row. An MCP server that downloads its own executable before
initialization may not expose a total; Crude does not scrape arbitrary stderr,
inspect private caches or proxy that download to guess.


`capability_search`, `capability_activate`, `agent_send`, `board_read`,
`mcp_read_resource`, `mcp_get_prompt` and `mcp__<connection>__<tool>` calls retain
their exact identity/arguments/results in disclosure. Semantic titles use the
query, capability ID, recipient/type, thread, URI, prompt or adapted tool name;
they never expose a raw JSON argument envelope. Enabled MCP calls use the same activity group as other tools. Partial, failed
and unknown outcomes stay separate. A remote mutation interrupted after dispatch is
Outcome unknown, not success, and is never blindly replayed.

Activated skill instructions and MCP resource/prompt attachments retain their
source attribution; they are not human instructions or permission. Directed peer
events carry their useful attributed body automatically at a safe request
boundary and advance only after durable context admission. Human Board inspection
and unread acknowledgements are independent. A rare broadcast is one peer note
to other agents with active attached runs and paints one bounded broadcast header;
it never targets finished history, wakes idle agents or grants access.

Board, Memory/History, Capabilities and MCP share one semantic result-section
contract. Settled rows show the operation, operand, factual outcome/reason and
one disclosure control. They are closed by default, including failures and
mutations. Expanded bodies wrap to the actual cell width. Expansion keeps
every retained body and evidence field, exact revisions/IDs, attributed authors,
Board roster/cursor/pagination and the readable request. Publication results
distinguish pending/admitting/admitted delivery from request disposition and run
outcome. Peer text remains peer data, not a red failure or proof of agreement.

Agent inspection uses that same disclosure. Current activity and the latest
recorded run are labeled separately; expanded evidence retains the exact trigger,
bounded public recent work, recovery facts and report revision references. An
attached or available participant without a current run is not labeled working.

The family includes `remember`, `recall_memory`, `update_memory`, `forget_memory`,
`memory_feedback`, `search_history` and the goal tools (`get_goal`,
`create_goal`, `update_goal`), not only the Board operations. Goal rows show the
objective, status, active time, tokens and reason, never the model-facing
JSON. A pending `question` reads "Waiting for your answer", not a running
command. Live
events, passive SQLite hydration, parallel leaves and compact child panes use
the same title/body builders. Exact family inputs are retained before title
derivation so mutation acknowledgements cannot lose authored content. Generic
MCP objects render labelled nested values; malformed structured envelopes fail
closed to an unavailable notice. Binary-only MCP results retain type, MIME,
resource and byte-count evidence instead of appearing empty. Known upstream
limits still apply: history search and compact memory evidence arrive with
backend-bounded snippets, and binary content is described, not rendered as a
document or dumped as base64.

File edits, writes, patches and the current plan remain separate, expanded rows.
Their full tinted diff or canonical plan view is visible without a click.
Explicit collapse survives later updates. Older snapshots of the same plan
collapse when a newer snapshot arrives, unless the user opened them.
These defaults also apply to parallel leaves, compact agent panes and resumed
sessions. An empty active
plan lookup says “No active plan”; it is not an invalid plan payload.
Raw and unclassified active thinking keep their stream and pane promotion. Promotion transfers the
body without changing its transcript identity or position. When thinking ends,
the body returns to that slot and the temporary pane/projection is released.
Completed thoughts therefore join adjacent activity regardless of whether they
were short inline blocks or long promoted panes. Interrupted thoughts retain
their readable body as a boundary. Expanding a completed thought opens it in a
done pane ("Thought for 2m 31s ▾"): a bounded body with its own scrollbar, so a
thought of hundreds of thousands of tokens never becomes thousands of
transcript rows. It opens at its beginning and renders within per-frame
budgets, the visible rows first, in a live and in a reopened session alike.
Once a completed Markdown thought is fully parsed, its worker publishes the
current rows and can format one more budgeted slice before yielding. The
shell can paint either publication without waiting. Live streams do not use
this lookahead, and a result still has to match its source and geometry.
Each publication copies every row of the thought, so a worker slice lasts at
least four times as long as the previous copy took. The copies stay a small
share of the work, and a thought of any length finishes in time linear in its
length. The worker prepares the thought's source once, not in every slice.
Collapsing it returns the one-line row and releases the pane. An open model's
active thought streams into its pane block by block: a frame renders only the
new text, never the whole thought.
Assistant progress messages are real communication boundaries. Empty provider
envelopes neither occupy a row nor split a group.

An independent singleton uses one ordinary tool row, not a redundant tree header.
A parallel batch's groupable first child starts in its tree immediately, so
later siblings do not reparent it. A group's
header summarizes settled work, counts preparing/running calls, and reports how
many members are hidden. Retain at least six recent eligible tool leaves and
at least two tool request rounds in the current user turn. Extend backward by
whole rounds until both floors are met; never split a parallel batch at the
six-leaf boundary. This keeps singleton requests useful without dropping the
previous batch when a new request starts. Completion, retry, provider waits,
ticks, and queued (unconsumed) BTW notes do not retire evidence. Completed
thoughts contribute to the summary without consuming the tool-leaf budget.
The producing request ID travels with each tool event and canonical snapshot;
parallel children inherit it. Older unattributed calls use their stable call
identity, with batch children sharing their parent's identity.
Internal tool projection IDs are allocated uniquely, not from counters that
restart in replacement children or cold sessions. Exact provider call IDs outrank
internal aliases during lookup; a late delta for a settled call never clones or
reactivates its row. Stream updates change one retained leaf, not one row per delta.
Active leaves and explicitly opened evidence stay visible regardless of age.
Retention is source-driven, never a wall-clock timer. Expanding a
group reveals the hidden branches **inside the same tree**, in call order; it
never switches to a stack of legacy standalone tool rows.

Exactly one blank row separates transcript items. The transcript renderer owns
one leading spacer per item, including groups and panes. Subpanes return content
only, never a trailing separator; spacing must not depend on the previous frame's
pane height or the unprojected canonical neighbor. Tree leaves are contiguous.

Whitespace is not communication. A streamed delta of only whitespace continues
an open reply or thought but never opens one (`Conversation.AcceptsStreamText`):
some providers keep sending `\n` for an answer item after its tool calls
started, and a reply made of them would be a blank gap that splits parallel
reads out of their group. The projection treats a hydrated whitespace-only
reply the same way as an empty envelope: no row and no group boundary.

The live typing caret follows the last streamed character. It takes the first
padding cell after the last source span of the last row that shows source text,
so a completed paragraph padded to the block width or a blank spacer never
moves it to the far edge or to an empty row. Live reasoning drops trailing
line breaks for the same reason. A right-to-left row
keeps the caret at its logical end, beside the content.

A nested pane scrollbar belongs to the pane rows. When a thinking pane starts
or stops overflowing, only that pane re-renders at its narrower body width;
every other row keeps its width, wrapping and cached render. Only the main chat
scrollbar narrows the whole transcript.

An open thinking block or pane, an open peer message, an open agent/Board
operation and a sub-agent pane share the theme's `ColorSubPaneBg` as an
edge-to-edge transcript band. A closed row is one line on the page, without a
band. The fill includes the row's left/right padding, nested scrollbar and blank
separator; the outer chat scrollbar remains its own neutral rail. Leading
transcript spacers and ordinary conversation/tool rows retain `ColorBg`. Mixed
activity trees shade only their open special leaves; an open group of only
special elements shades its summary and every leaf. `PaintLine.PaneBackground` carries this
source-derived treatment through wrapping, animation, disclosure, parallel
projection and hydration. Compose owns geometry only, never a second background
classifier. Markdown/code styling and text selection paint over the band without
changing content or interaction targets.
Row padding inherits the fill already painted in its own buffer, just like
text. In floating chats it must never replace that fill with a default-background
cell that inherits a shaded transcript underneath the window during composition.

Every visible leaf uses a structured shared title, with separate action, operand,
and metadata spans. `ColorToolTitle` follows the theme's function accent;
`ColorToolOperand` is a quieter blend of its string and muted colors. Counts,
ranges, durations and permission/disclosure marks use `ColorMuted`. These roles
stay fixed through preparing, running and completion: lifecycle does not recolor
the whole label, and completed tool histories never turn into foreground-white
blocks. Wrapping preserves every span rather than flattening and restyling text.
The title and status line must **never** expose an argument envelope as raw or
truncated JSON, including unknown tools, missing operands, invalid/partial
arguments, parallel children, structured progress labels, invalid tool names,
and structured error reasons. Use one semantic
operand projection for live events and resumed snapshots; if no safe operand
exists, show only the action. Tool-title path operands and diff file headings lexically inside the
logical workspace root are displayed relative to that root, including parallel
leaves and compact agent panes. The root comes from the workspace, not the
shell's working directory; a workspace switch replaces the projection. The
comparison handles POSIX paths and Windows drive/UNC paths independently of
the shell's OS, with no filesystem access or symlink resolution. Paths outside
the workspace, ambiguous parent traversals, and already-relative paths retain
their original spelling. Patch summaries retain the submitted path spelling
instead of cleaning it with the shell's OS-specific filepath rules. An
isolated execution's checkout outside the logical workspace stays absolute:
the transcript does not carry a per-call checkout root, and the projection
must not guess one from a directory name. This rule does not rewrite commands,
queries, tool inputs, source lines, stored diffs or disclosed audit evidence. Genuine extracted
operands remain readable even if they themselves contain JSON text. Do not fix
one widget by stripping braces: producer, batch projection, main chat, compact pane,
and resume must share the same source rule. For every tool schema or new argument
encoding, test identical live and hydrated rows (collapsed and expanded),
disclosure and result evidence, with no raw API field names in any title.
Sub-agent titles pair the allocated nickname, exact category and exact handle
once known (`Lily sub Dawn · Researcher (agent-8f21)`), across running panes,
spawn, poll, cancel and report results. Before allocation, show the requested
category plus assignment or the handle, never an invented nickname. A result
whose handle conflicts with the requested handle cannot label that call. The
list title remains bounded; expanded list entries include each nickname AND
handle. Category and identity carry through one canonical progress/display
snapshot so live, parallel-child and hydrated projections paint identically.

Sub-agent terminal events also publish one owner-scoped transient footer status:
nickname, category and explicit completed/cancelled/crashed/failed outcome. The
Update path forces the presentation deadline so cached output cannot hide the
status; the old anonymous `✓ done` text is invalid.

Normal indicators share the title color: active work uses `ui.ActivityDot` on
the shared frame clock, completed work uses a steady dot, and stopped/not-run
work uses a muted hollow dot. Only an actual failure has a red `×` and red action
title. Its command/path, metadata and output retain their ordinary roles. Compact
sub-agent tool lists use the same formatter and blink policy, not workspace-owned
preformatted labels. Expanded code and diff bodies keep their own syntax and
addition/deletion colors. Operands are not truncated at arbitrary
character counts. A short action stays on one line; long commands, paths and
queries wrap to actual terminal width. Each leaf independently expands its full
result. An error keeps a clear failure header, readable neutral-colored output,
and explicit disclosure for long diagnostics; a summary counts it as failed.
Native command envelopes are decoded before painting; elapsed-time/exit/session
metadata is not dumped as escaped JSON. The live command preview publishes
only decoded text. If a token stops inside an escape or UTF-16 pair, the decoded
prefix stays in place and the next complete character continues the preview.
The full wire input stays unchanged for execution. A sub-agent retains its named pane.

`multi_tool_use.parallel` remains one canonical call. Its ordered children are
transient projection leaves, not additional persisted messages or a second
painter. They follow the same grouping, mutation, failure, and disclosure rules.
Execution events carry exact arguments, not abbreviated labels. Valid preview
prefixes expose child operands during argument streaming; ordered partial result
snapshots expose each child's real start/completion while siblings are active.
Preview repair never changes execution input. Resume derives the same children
from the original call and final result. Missing results never imply success.
For streamed batch arguments, a child's name must have its closing quote in the
original JSON before it can determine tree versus standalone placement. Repair
may complete partial operands, but must never fabricate that name boundary.
Once the name is present, paths, commands, patterns and edit content continue
streaming without waiting for the child or batch to finish. Unnamed children
occupy no row and keep their original batch indices; an empty live wrapper stays
in the fixed activity strip, not a temporary standalone tool row. Terminal errors
and stopped/not-run outcomes remain visible even when no named child arrived.

Group summaries and visible membership are derived on source/disclosure changes,
not rescanned over a dense transcript on animation ticks. A source change
rederives items only from its earliest affected position (moved identity,
changed row, or the first row of a recent-window round); settled history keeps
its items and memoized grouping verdicts, so per-event cost is independent of
session length. The fixed strip also reads "Sending" while this shell's
submission awaits the core's receipt; the composer itself carries no status
text. The batch projection cache is keyed by canonical source changes;
geometry and theme remain renderer responsibilities. Upload progress cannot
recreate a provider-wait row after output has begun.

Stopping settles every pending tool display stage at the canonical conversation
boundary. Already received success/error results remain those outcomes even if
their terminal phase was still waiting behind presentation dwell; transient
queued phases cannot animate after stop. Cancelled and resumed-interrupted batch
parents settle unreturned children while preserving completed children and any
retained partial output. Both live and hydrated projections must remain static
across activity-dot phases.

## Reasoning Presentation

Reasoning visibility is a serving-protocol contract, not a model-name or catalog
heuristic. Decoders retain `raw`, `summary`, or unknown kinds and semantic block
IDs in the dependency-free `types/reasoning` contract. Provider adapters produce
that contract; actors, persistence and UI consume it without importing provider
implementations for reasoning. Responses summary events and OpenRouter `reasoning.summary` are summaries;
Responses reasoning-text events, OpenRouter `reasoning.text`, and Ollama thinking
are raw. Anthropic thinking blocks are visible summaries. Ciphertext and
signatures stay in opaque replay items and never become visible reasoning.
Flattened compatible-gateway fields enter a distinct `provisional` state, not
`raw` or `summary`: the first request can show a tidal `Thinking` preview in
the fixed strip, while its entire trace stays expandable. The shell uses that declared kind; it does not guess whether live
text is a summary or a raw trace.
When reported usage arrives, a strong visible-to-billed reasoning-token gap
can settle the exact request as `summary_inferred`. Insufficient evidence
preserves `provisional`; measured near-parity settles that request as
`raw_inferred`. Explicit
wire-labelled raw/summary events always win. Two independent confirmed groups
from the same agent/account/provider/model may calibrate later requests on that
serving connection for either raw or summary. An exceptional single condensed
response can calibrate summary sooner. Child agents use their own connection's
completed requests within their tool loop; neither the parent's classification
nor its model supplies a hint. The
derivation is off-UI, scoped to the producing connection, and uses existing
persisted messages and request records on resume. It is never a model-name
catalogue, current-request guess, or per-frame transcript scan.

**Thinking text has two places: the fixed activity strip and thinking panes.**
Raw and unclassified traces open a pane with the first delta. Summaries and
provisional traces show a one-line Markdown preview of their latest semantic
block in the strip. A block that outgrows the existing preview budget opens a
pane. This choice never depends on token arrival speed or an earlier turn.
Click the strip or use the disclosure shortcut to open or close a compact
thought. While it is open, the strip keeps the control, not a copy of the text.

Every open thinking pane keeps its own scrollbar track, including on the
first frame and when the text fits. Overflow enables its thumb and scrolling.
A track with no overflow does not take the wheel from the chat. One
agent-owned embedding supplies the pane rows, scrollbar, and selection, even
when a tab opens before its conversation projection is installed. The transcript
contains no standalone thinking body. Settled thoughts keep compact disclosure
rows; opening one shows the full preserved trace in a scrollable pane, in both
live and reopened sessions. A thought inside an activity group opens there
without splitting the group. Complex Markdown in the pane uses the same
incremental block cache on the shell's background work lane. The renderer never
waits for Markdown. It retains the previous rows while parsing new text and
rejects late results for a replaced source or geometry.

`ui.TextTide` is a paint-only light sweep for *every active strip page*,
including upload, provider wait, plan progress, provisional thinking and
summarized reasoning. Provisional thinking reverses at the ends; confirmed
summary thinking and subsequent active pages for that same serving connection
sweep left-to-right, clearing the full highlight beyond the text before
reentering from the left. `ui.TextTideMotion` retains the crest in cell columns:
text growth and resize change the remaining distance without rephasing it.
The nominal on-text traversal remains 2.4 seconds, with a minimum speed for short
labels; entry and exit use that same speed, so the loop duration follows the
distance instead of cutting off a visible tail. Changing account, provider or
model resets this presentation direction. Markdown emphasis and code backgrounds
survive in the thinking preview. `ColorActivityText` blends muted ink 30% toward
the theme foreground for a slightly more distinct supporting line. The tide
preserves every grapheme, semantic span, selection, background, and cell width.
The shared frame clock drives ink and crest emphasis;
there are no private timers, shifting glyphs, source invalidations, or Markdown
reflows on animation frames. Tool leaves retain `ui.ActivityDot`.

The sweep and automatic page rotation both stop when the owning agent becomes
inactive or enters stopping, cancelled, completed, failed or idle state. The
static first page retains the lifecycle label (only `Stopped` after cancellation);
the full plan stays available in the hover reader and transcript. A retained active
plan never implies that the agent is still running, and the presentation does
not alter its persisted lifecycle. A new active turn resumes animation.

Command safety assessments are retained as owner-scoped Notices. They do not
replace the agent's live phase or mark it as needing input: only an outstanding
permission or question does that. Reviewable command warnings use warning
severity; hard blocks remain critical notifications and tool errors. Completion,
cancellation and failure retain their own strip status without replaying old
warnings, and do not mark those notifications read or dismissed.

The chat screen reserves a fixed activity line and one separator row above the
composer. Waiting, preparation, thinking, tools, retry, cancellation, and idle
never change that reservation. Extremely short grids retain a transcript row
before allocating activity chrome. Workspace supplies one neutral activity
projection. The strip never echoes the human prompt or memory-summary title;
those remain available in their existing transcript/details surfaces.

Priority is required action/failure/retry, upload and provider wait, live thinking
reasoning, then the compact current task (`2/4 Refine plan updates`). Ordinary
planned work shows every running step number in plan order and names only the
first (`1,2,3/6 Refine plan updates`). If none is running, it shows the first
pending step, or `Plan ready` if none is pending. Goal/Next/completion-count
pages and call-count suffixes are absent. Upload bytes sent/total, percent, provider-wait identity
and elapsed time, and retry reason/attempt/countdown retain the former indicator's
information. These critical states never rotate away. Late upload callbacks for
an already-streaming request cannot rewind the actor or its presentation.

`chatprojection.ActivityStrip` derives and retains bounded rows by source,
geometry and theme. `shellchat` only publishes geometry and paints those rows;
`Paint` never parses Markdown or reads domain storage. Full rows pack ordered
thinking and compact task when they fit. Overflowing optional facts rotate every six seconds on the
shared frame clock. New semantic thoughts regain priority; ordinary token deltas
do not continually reset rotation.

One session-owned `plan.Store` publishes an immutable `types/activity.Plan` view
after successful transactions and restores it off-UI on resume. Existing tool
result events trigger UI reconciliation. Failed revisions cannot change this
view, and completed/cancelled plans release it. The strip never parses plan-tool
JSON, mutates plans, or maintains a second plan owner for the strip. Each child
retains its own store and immutable snapshot across settlement and passive resume;
child chats never borrow the root's plan. The projection
includes every ordered step for read-only inspection. Hovering a chat's status
band opens a content-sized, terminal-bounded WindowFrame popover above it, without
changing the selected pane or taking composer focus. Moving into it keeps it open;
wheel/scrollbar expose long plans. Click enables keyboard navigation and Ctrl+C
copies the plan. Leave, outside click, Esc, owner unmount, modal takeover or plan
completion dismiss it. Revisions refresh the existing reader without storage I/O.
The reader and transcript cards share the same step markers. With Nerd Fonts,
a dash marks a skipped step and a slashed circle marks a cancelled step.

When browsing older messages, a centered native `↓ Latest` button occupies the
already-reserved gap above the status line. It adds no transcript height and
does not cover messages. Click goes to the exact pane's materialized tail and
re-arms stream following; short content, bottom position and tiny grids hide it.
Captured selection/scrollbar drags keep ownership when crossing that band.

Both planning interfaces publish clean desired snapshots. Omitted obsolete steps
remain in immutable revision history, not cancelled entries in the current card.
`replace=true` atomically supersedes the goal and step provenance on the same plan
identity; stale or invalid updates preserve both current state and history.
Prompts require latest-intent review, milestone updates, and honest final closure.

Transient status messages are not additional transcript rows; history and
compaction boundaries remain ordinary transcript content. Ordinary stopped
boundaries and cancelled recovery notices remain canonical evidence but are
excluded before grouping, spacers and height calculation. Internal
actor generations still include stopped/unbilled work for cancellation and
recovery, but are not the displayed successful-call count.
**Manual and automatic compaction use the same ordinary tool row.** The row names the trigger and actual writer, for example
`Compacting context (Auto - Errand) 420K · Read 50%` or
`Compacted context (Manual - Native)`. The live detail says compactly what
happens now: `Preparing`, the measured fraction of parts read, or the current
merge, writing or saving phase. Errand and Native need no model ID on the row;
the model appears in the expanded result. When the agent's own model writes, its
name is the writer label. Historical rows without a recorded writer keep just
their trigger. Do not infer native support from a model name. Do not show part
names or an elapsed timer. A completed row shows
the token result. A failed, cancelled or interrupted row says **original
context kept**. Expand it for the reason, source size, retries and model
when known. Only a completed operation has an **After** size. A missing
checkpoint is not a zero-token context. Expand a completed checkpoint to
inspect [why it ran and what it retained](adaptive-context.md#auditing-a-compaction).
Live and restored rows use the same details and renderer. The collapsed
row stays one line and older rows have no invented breakdown.

A model change has its own trigger label: `Compacting context (Model change -
Errand)` while Errand writes and `Compacted context (Model change - Errand) …
ready for the new model` when it is done. While Errand writes, the strip says
`Preparing context with Errand`. Before the boundary, a saved change that waits
for the request in flight alternates `Will switch to <model> after this step`
with the ordinary work in the strip (uploads, waits and problems keep the strip
to themselves), and the agent details show `Next model`.

Pending human messages, steering and `/compact` share one chat layout:
the activity dot blinks before the content, then **· Waiting** follows
the content. Wrapped lines align under the first line. The decoration
does not enter the prompt or replace an attachment. It clears on admission.
An accepted `/compact` stays at the chat tail even after the footer clears.
The existing turn keeps the activity strip, streaming cursor and Stop action.
The same operation row then shows progress or cancellation, not a second row.
Manual compaction owns the activity strip while its boundary is current:
preparing, extraction, retry, and commit show operation progress without
rotating an unrelated plan. Completion reports "Context compacted · Ready to
continue"; failure and cancellation retain their own settled label. A completed
`/compact` adds no separate notice, because the boundary row and the strip
already show the result. A brief footer explains when a request will start.
A resumed boundary provides the same status until the next turn. The old session
transcript stays in the archive; the new checkpoint is the active context.
At the next human turn, the session supplies the current plan ID, status and
steps in hidden runtime context so the model can assess whether the plan is
still relevant; the system planning contract calls for prompt updates when
the user's request changes the work. The plan store remains the authority.
Agent replies use the live document heading, link and inline-code styles.
Document ink and fenced-code colours follow the active theme; light backgrounds
use readable light-palette inks. Theme changes invalidate the Markdown renderer
as well as its projected rows. Do not override every text leaf's colour: that
overrides inherited heading colours and flattens the hierarchy.

The native Markdown bridge uses the shared ANSI decoder and carries SGR state
across wrapped lines. OSC hyperlink metadata is not printable content and must
not change table widths, wrapping, selection text, or the painted transcript.

## Activity motion

- `ui.ActivityDot(spinFrame)` is the only product activity-dot animation:
  synchronized Unix-millisecond clock, `●` for 400ms then `○` for 400ms.
- Active chat lifecycle/thinking/tool/sub-agent/session rows use it with one
  stable semantic color. Never add local speed formulas, brightness/color
  pulses, braille frames, or `AttrBlink`; see `docs/guides/component-authoring.md`.
- Every active fixed-strip page uses `ui.TextTide`, a paint-only ink sweep that
  fades off both ends before wrapping in forward mode. `ui.TextTideMotion` keeps
  the crest in cell columns on the shared clock, so text growth and resize do
  not rephase a visible sweep. Entry and exit share its travel speed; the full
  highlight clears the last character before reentering from the left.
  Explicit reasoning kind and semantic blocks come from provider wire contracts.
  Flattened unlabelled text gets a neutral provisional strip preview and
  expandable full train, not a guessed
  raw pane or confirmed summary. A strong provider-reported usage discrepancy
  can settle the accepted request and, with repeated connection-scoped evidence,
  calibrate subsequent streams. Explicit wire raw always keeps its pane. Never
  classify by model name or infer from current-request usage before it arrives.
- Active collapsed compact thoughts paint no stray transcript header. The fixed
  strip owns a clickable chevron and the normal disclosure shortcut reveals the
  complete retained trace in the transcript. `ColorActivityText` blends muted
  ink 30% toward the theme foreground, keeping the strip distinct from metadata.
  Provisional thinking tides reversibly; a confirmed summary tides left-to-right
  through the remaining active turn for that serving
  connection. A provider/account/model change resets the direction. Do not
  change transcript text, width or rows on animation frames.
- Reasoning contracts live in `types/reasoning`, request outcomes in
  `types/accounting`, and immutable plan activity in `types/activity`. Rendering
  and the event pump never import provider implementations for these contracts.
  `chatprojection.ActivityStrip` derives cached rows; `shellchat` only publishes
  geometry and paints. Never parse Markdown, decode plan-tool JSON, or access
  storage from `Screen.Paint`.

## Activity strip, plans and notices

- Chat reserves activity-strip geometry independently of phase. Transient
  provider/tool status must not appear/disappear as transcript rows. Durable
  history and compaction boundaries remain visible. Ordinary stopped boundaries
  and cancelled recovery notices remain canonical/context evidence but contribute
  no chat rows, spacers, grouping boundaries or height. One quiet `Stopped` strip
  remains; interrupted tools and genuine actionable recovery keep their evidence.
  Memory-summary titles
  load through session-owned cancellable jobs, never from a screen or Update.
- While a turn can stop, the right side offers **Stop**. It uses the same
  exact-run decision as **Stop agent** and never clears a draft. Do not
  repeat the button when the compact primary action already shows Stop.
  In the full view the [background jobs](background-commands.md) table opens in
  the shared session deck. The compact view has an icon and a number for it beside **Stop**. The footer shows the running count for the whole workspace.
- After a turn, the right side offers **Review** with file and line counts
  for retained direct edits. The mounted action belongs to that pane's agent
  and run. It opens the [Local History](local-history.md) comparison, not
  undo. A new turn removes the old action. A narrow pane drops the file
  count and then the line counts before it drops the action.
- The strip prioritizes upload bytes/percent, provider waiting, retry and required
  action over optional rotation. Tidal motion applies to every active strip
  state; provisional and summarized thinking get the compact preview. Do not
  echo the user prompt there. The plan summary shows progress and every step
  underway when space permits (`1/4 done · Working on 2, 4`). It never copies
  a step name from the full plan. Leave out zero counts. Report blocked, failed,
  skipped or cancelled steps when present. A next step is not underway.
  At narrow sizes keep the working step numbers before the done count. Show the
  number of working steps only when their full list does not fit.
  Thinking can share or rotate with that summary. Stopping, cancelled, completed and idle strips
  are static; cancellation says only `Stopped`. Stopping never changes the
  persisted plan lifecycle.
  The session's one `plan.Store` publishes its committed immutable activity view;
  the strip never becomes another plan owner. Hovering the strip inspects all
  ordered steps in a bounded, scrollable passive WindowFrame popover, owned by
  that exact pane without taking composer focus. Its text is selectable like
  chat: a captured drag paints `TextSelection` colors through the shared
  `PaintLineAtBackground` columns, release copies the exact plain text, and the
  highlight never outlives the gesture. Leave/Esc/outside/owner removal
  dismiss it. `Latest` is a centered native button in the existing reserved gap
  while scrolled up; it adds no transcript height and re-arms exact-pane follow.
- Plans are clean desired snapshots, not execution logs. Omitted obsolete steps
  remain only in immutable revision history. Both plan tool interfaces expose
  `replace=true` to atomically supersede a changed goal and reset step provenance;
  neither silently appends cancelled steps. Prompts require latest-intent review,
  updates at milestones and honest closure before the final response. Host-owned
  revision fences and transaction rollback preserve history and current activity.
- The activity strip shows the plan summary only while the plan is active. A plan
  paused at the end of a run (for example while it waits for the user) stays in
  the plan popover as paused, but it is not the activity of later runs; it used
  to pin "Plan paused" to every later run of the session.
- Command safety assessments belong to owner-scoped Notices, not retained
  `AgentState` alerts or live `NeedsAction` status. Only pending permissions and
  questions need input. Completed, cancelled and failed turns keep their own
  phase while safety notification history stays unread until acknowledged.

## Tool leaves and titles

- `types/toolresult.Outcome` carries success, failure, denial, cancellation,
  not-run or uncertainty facts. Status/preview mappings are shared. A word such
  as “cancelled” inside diagnostics never supplies a lifecycle state.
- `ToolResult.Content` is display evidence; `AgentHint` is private model advice
  owned by `agent/prompt/`. Only `tools.ResultContentParts` composes that advice into
  provider input. Session snapshots persist display evidence and the outcome;
  rendering and copying never strip instructions by spelling or separators.
  Literal “Hint:” text from a file remains evidence. Native patcher errors
  contain facts only, including partial commits and exact failed search text.
- Settled tool rows default closed, except file edits, writes, patches and the
  current plan, which open expanded. Each title carries one operation,
  operand and outcome/reason; expansion retains complete diagnostics, diffs,
  requests and receipts. Long closed titles use at most two terminal rows;
  expansion restores the full title and evidence. Unknown effects stay visible
  while closed. Pending approvals/questions and recovery controls stay usable.
- Run errors and checkpoint outcomes use that same compact title and disclosure,
  not separate failure cards. Notifications route to the transcript instead
  of repeating the same full diagnostic.
- Activity groups and parallel batches share one staged tool-leaf projection.
  Expansion reveals hidden branches in place; it never replaces the tree with
  standalone legacy rows. Execution events carry exact tool arguments, not
  formatted/truncated summaries. Native command JSON envelopes are decoded only
  at presentation; file edits/writes/patches stay separate and default-expanded.
  **Never print a raw JSON tool-argument envelope in any tool title, status,
  compact pane, or batch leaf.** `tools.SummarizeArgs` is the single semantic
  operand authority for live events, child projections, and resumed snapshots.
  Missing, malformed, nested, and unfamiliar argument shapes fail closed to a
  name-only title, not a truncated JSON fallback; a real command/query/path
  extracted from a field remains readable. Only identified path operands and diff headings are
  shortened relative to the logical workspace. Command output and source stay literal.
  The shared title painter must also
  guard raw structured progress labels, unsafe tool identifiers, and nested
  structured error reasons. Every new tool schema needs live,
  parallel (when applicable), and hydrated tests asserting the same title,
  row geometry, disclosure, and full evidence access across both paths.
  Sub-agent tool identities include allocated nickname, exact category and exact
  handle whenever those facts are available: running panes, launch outcomes,
  polls, cancellations, list entries and authored reports. A call awaiting
  allocation shows requested category + assignment; once allocated it never
  guesses a nickname from the requested role/task, or attaches a name from a
  mismatched result. Lists keep a bounded title and expose each name+handle pair
  in expanded evidence. Live, batch and hydrated rows share the same title/
  progress snapshot and must paint identically.
  Batch preview names come from closed strings in the original input, never
  JSON-repaired partial names. Unnamed children and empty live envelopes occupy
  no transcript row; named children stream their arguments immediately in the
  correct tree/standalone placement. A batch's first groupable child starts in
  its tree rather than reparenting when its siblings arrive.
  Summary counts and visible membership are source/disclosure-derived, not
  rescanned on animation ticks. See `docs/reference/chat-activity.md`.
- Tool titles keep action, operand and metadata as distinct semantic spans,
  with theme-dependent colors that do not change with lifecycle. Wrapping must
  retain those roles, including in compact sub-agent lists. Reserve the red
  title and `×` indicator for actual failures; never recolor the operand or
  whole result red, or turn settled tool rows into full-foreground text.
- Keep at least six recent eligible tool leaves and the last two tool request
  rounds visible, extending backward by whole rounds; completion alone must not
  fold a leaf. Completed thoughts do not consume that tool budget. Promoted
  thinking returns to its original canonical transcript slot on completion and
  releases the temporary pane, so long thoughts cannot orphan adjacent tools.
  Transcript items own one leading spacer; subpanes never add trailing gaps.
  Persist `ToolRoundID` and inherit it in parallel projections. Retry
  feedback is one retained, cancellable row. User stops preserve readable work
  and append a durable `turn_stopped` boundary; never strike through cancelled
  content or invalidate a prior completed turn.

## Full hyperlink destinations

Chat uses the [rich-content contract](./rich-content.md) shared with previews
and editor readers. Prepared Markdown images occupy picture rows. Links
keep their destinations independently of their painted text.

Glamour can shorten displayed table-link addresses with an ellipsis. Its OSC 8
metadata still contains the complete destination. The shared ANSI decoder now
retains that destination separately from visible text through native row spans,
clipping/wrapping, surface composition and both direct-cell and diagnostic ANSI
output. It never reconstructs an address from an abbreviated label. Repainting or
occluding a glyph also replaces its link; a changed destination counts as changed
cell content even when the label stays the same. Hyperlink targets are independent
of selection source ranges: a descriptive link label copies as text, not as a
reconstructed URL. The existing whole-message copy commands retain the Markdown.

Only valid HTTP, HTTPS and mail destinations become terminal hyperlinks. Controls,
unsafe schemes and oversized metadata are rejected; other terminal controls remain
discarded. A target is limited to 8 KiB and parameters to 256 bytes. Rejected links
stay ordinary text; no shortened target is emitted. Each cell retains one shared
immutable target pointer, not a URL copy (48 bytes per cell instead of 40 on
64-bit hosts).
The outer terminal and every multiplexer must support OSC 8. SSH transports the
same standard terminal output; this does not launch a browser on the remote host,
change tmux settings or guarantee support in a terminal that ignores OSC 8.

A plain click on a web link shows the shared **Open Link** confirmation. The site
and address come from the link metadata, not its painted label. **Cancel** has
focus. **Open link** hands the original HTTP or HTTPS address to the shell
computer’s browser outside Update. HTTP shows an unencrypted-connection warning.
Mail links, credential-bearing addresses and SSH logins offer **Copy link**
instead. Copy is never truncated. This consent path does not relax the stricter
URL rules for automated actions or authentication.

A drag selects text without opening a prompt. In the editor an ordinary click
places the caret; Ctrl+click on a URL asks the same question, while Ctrl+click
on a symbol still navigates to its definition. OSC 8 remains available to
terminals that support it, but the Crude gesture does not depend on terminal
configuration or a multiplexer forwarding OSC 8.

### Native file links

File paths in prose and inline code use the normal underlined link style.
In-workspace labels omit the workspace root. File icons use the same bounded
basename lookup as the Files tree when both icon preferences are on. Authored Markdown file links retain their full destination. The existing
shared file-reference scanner recognizes references. An inline code span must
be a complete reference, not a command containing one. Fenced and indented
code stay literal. Slash-separated words such as `RTL/LTR` are not paths.
Paths can include `:line`, `:line:column`, `#Lline` and `#LlineCcolumn`. Coordinates
are one-based source characters, not terminal columns or UTF-16 positions.
Percent-encoded Markdown paths are decoded once. Rendering never reads files,
walks the project or guesses a shortened destination.

File links stay inside Crude; neither terminal output path emits them as OSC 8
actions. A no-drag release uses the same retained spans and bidi column mapping
as selection. A backward drag includes the entire pressed grapheme, just as
in the editor; returning to that cell does not select another character.
Modified clicks, drags and replaced sources do not open a file.
Hit testing uses the retained row-start index, not a transcript scan.
The shell resolves relative paths on the producing turn's core and checkout,
off the Update goroutine. An exact match opens: the path exists, it is an open
named buffer, or a complete workspace catalog has exactly one file with that
component-exact path suffix. A bare filename must also be unique; a different
directory prefix is never silently discarded. Any
other reference opens Go to File (the Find in Files window in its file-name
mode) with the reference as its query; nothing else changes until the user
chooses a row, and the chosen file opens at the cited line and column. The
checked opener (`openSourceLocationChecked`) is the last fence: it opens only
an open named buffer or an existing file, so a link never creates a document,
even briefly, and a file removed after the choice is reported instead of an
empty editor. Open unsaved documents remain authoritative. Workspace, request
and pane fences discard late results. Links never create files, run commands or
launch a desktop app.

Open Go to File with **Ctrl+Alt+Y** or the command palette. It uses the same window, list, filters
(`Aa`, `ab`, `.*` apply to paths), preview and open path as Find in Files, and
`ProjectSearchOptions.NamesOnly` keeps the search from reading file contents.
Hover or use the arrow keys to preview a file without creating a tab.
Wide windows show the excerpt beside the list; narrow windows show it below.
It keeps its own query; the Find in Files draft is not replaced.

The compact composer footer keeps the newline and attachment hints. Prompt
history and Find in chat retain their shortcuts and searchable commands, without
repeating those hints on every frame.

## Markdown and assignment rendering

- **Replies use the document renderer.** `markdownlive.Reader.ReadRows` uses the
  same parser, block layout, styled inlines, tables and code as live files.
  It publishes read-only fragments, not editors or embedded windows.
  `chatprojection` maps those fragments to native rows. It retains complete
  paragraphs for bidi, isolates inline code and uses the grid's column map
  for tables. Pending media uses bounded workers and the shell's picture
  generation. Only a visible block placeholder needs animation. Inline
  formulas keep readable text until ready. Their drawings preserve the
  link, the selection background and one copy of the formula content
  without the delimiters. The streaming
  prefix shares this path with completed and hydrated replies. The opening
  code rule carries the language and optional file icon, outside copy ranges. The unfinished
  line remains literal until its block is known.
- **Thinking, user text and assignments** retain the mapped Goldmark and
  Glamour path. The shared ANSI decoder carries styles across lines and
  suppresses terminal controls. Never interpret chat text as HTML.
- **Markdown selection copies content, not layout.** Both paths publish
  immutable copy ranges alongside paint. Native `RowSpan.Copy` ranges survive wrapping, clipping, search
  styles and nested-pane decoration. The chat selection owner reads those ranges;
  it never strips guessed indentation from painted rows. Inline-code no-break
  padding, margins and soft-wrap newlines are not source. Literal code wraps
  at grapheme boundaries, without dropping spaces or rewrapping inside a list or quote.
  Actual tabs, repeated/trailing spaces, blank code lines and CRLF remain source.
  Paragraph/list/table-cell boundaries come from parsed nodes (tables copy as
  tab-separated cells), not the terminal's box characters. Selecting rendered
  Markdown copies semantic content, not Markdown delimiters; use the existing
  whole-message copy command when the original Markdown is needed.
- **Drag selects; Copy writes.** Release keeps the selection in plain and
  rendered chat without touching the clipboard. Press Ctrl+C (or Ctrl+Shift+C
  if the terminal passes it through), or use **Copy selection**. Esc clears
  the selection. Markdown Preview and Side by side use the same controls.
  There is no per-block copy chip. **Copy last code block** still reads
  Goldmark's container-adjusted code, including its final newline and
  open-at-EOF fences.
- **Copy ranges belong to the row projection.** No source metadata is persisted
  in canonical messages, stored in screen cells, or retained in a global lookup.
  Streaming retains the completed prefix and the unfinished paragraph separately,
  keyed by exact source bytes, message, content width and renderer. A cursor
  blink does not rewrap or resolve either. Text changes, width/theme changes and
  conversation switches cannot reuse a stale source map. The chat's one selection
  owner maps pointer rows through the list's paint geometry and keeps its ends on
  their text ([selection while agents work](#selection-while-agents-work)). When both endpoints belong to one semantic text, copy
  and highlight use that source range. Selecting a wrapped table cell therefore
  does not include neighboring cells. Mixed-source selections collect the mapped
  runs. Source-bearing rows never fall back to copying padding.
  Non-Markdown chrome keeps its established visible-text selection behavior.
- **Private trace annotations never reach the terminal.** The narrow vendored
  Glamour hook marks semantic runs and suspends them around generated margins.
  The shared ANSI decoder consumes these private APC records against the current
  projection, before painting. Source controls cannot create source references.
  Only the Goldmark path needs these annotations. Replies carry native spans.
  Chroma owns highlighting, and the existing grapheme-width profile owns width.
  See `third_party/glamour/CRUDE.md` for the pinned upstream and local changes.
  OSC 8 remains for links, and the existing clipboard transport remains responsible
  for OSC 52. Explicit copy uses the shell's
  existing ordered clipboard worker; `Screen.SetClipboardCopy` connects it in the
  same way as shared text controls. This improves Crude-handled selection over
  SSH/tmux; external terminal-native selection can only copy the visible grid.
- **Child assignments display typed fields, never their envelope.** Providers
  receive `prompt.BuildChild`'s escaped `<delegated_assignment>`; live events,
  persisted snapshots and recovery checkpoints carry `childAssignmentDisplay`
  (description + verbatim instructions as Markdown). Never parse the envelope
  or model-authored structure back out of text.

## Selection while agents work

A person selects text while agents write. Nothing that an agent does ends a
selection. Only the person ends it, or the text leaves the chat.

- **An end is a place in a text.** `chatprojection.CopyAnchor` holds an offset in
  Markdown source, or a line and column in a row without a source, such as a
  command. It also holds the row that it was placed on. `CopyAnchor.Follow` finds
  the place again after each publication of rows. This is the only code that
  does it, for the chat and for thinking panes.
- **An unchanged row costs nothing.** The same line slice gives the same place.
  Only a row that was drawn again compares its old text with its new text: the
  common start, the common end, then the words beside the offset. So the row of
  a spinner costs its own text, not the transcript.
- **Ids can change.** A call that joins an activity group is found by its own id
  in `MessageRow.LeafToggles`. A streamed reply that is rendered as one document
  gets new source texts; the closest text that kept half of the old one
  continues it.
- **A row can wait.** A row without its lines (`Version` 0) keeps the anchor.
  The place is an estimate until the row is drawn.
- **A selection shrinks before it ends.** When the message of an end is gone,
  the end moves to the closest message of the selection that is left.
- **Selected rows do not fold.** `Renderer.KeepSelected` keeps the selected rows on
  their own lines, and their open bodies open, when a group, a finished turn or
  a finished command would hide them. What folds after the selection ends folds
  at its next change, not under the click.

`TestSelectionSurvivesRandomWork` runs these in random order. Extend it for
each new way that rows can change.

## Identity And Usage

The header selectors show the next request's connection and reasoning level,
including a pending child change. Agent details show the current connection,
for example `gpt-6.3-astra xhigh`, and list a pending model separately. The
reasoning level is not part of the model ID or evidence of billed reasoning.
An in-flight request retains its producing identity. The previous model’s
context occupancy is not attributed to a newly selected model.

The workspace request ledger derives per-account/provider/model totals within
each existing scope. A displayed turn is a successful API call, deduplicated by
request ID, not an admitted user input or actor generation. Multiple successful
tool rounds in one actor generation count separately. Failed and interrupted
requests retain their accounting but do not increment this count. Request
outcomes are explicit, durable facts; usage revisions cannot change a known
outcome or count the same call twice. Unreported historical outcomes are unknown,
not inferred successes: counts are labelled unreported or as a known lower bound.
Distinct actor generations remain a separate internal metric. Revisions replace
requests and invalidate the cached rollup. Live and resumed rollups use
stable monetary accumulation order and retain unknown/estimated/partial cost
availability. Agent details show current activity, turn count and cost, with
usage by producing model below the aggregate totals.

## Usage accounting

- Accounting request IDs use `math/rand/v2` for non-security uniqueness, never
  runtime turn/step counters that restart after resume. UI and persistence share
  `sessiondb.UsageRecordFromEvent`; preserve uint64 generations and per-field
  reported availability. Provider omissions are not measured zeros. A revision
  replaces the same request once and older revisions cannot overwrite it. Context
  stays agent-local even when inspecting subtree/session totals.
- A committed checkpoint updates the context meter immediately, including when
  no turn is running. The meter marks the checkpoint size as estimated and
  shows a percentage only with a matching limit for the selected route. A
  normal report from a later request replaces the estimate; a late revision of
  an earlier request does not. Reopening uses the same committed checkpoint.
  The estimate never counts as a request or changes billed usage or the
  **Last request cache** detail.
- A request's rate is fixed when it is dispatched (`Provider.DispatchRate`). A
  price configured for an agent's model belongs to that connection; another
  session, account or catalog refresh never reprices a request in flight or a
  saved total. Usage prices uncached input, cache reads, cache writes and
  output separately; prompt tokens include reads and writes. Catalog cache-write
  rates come from models.dev `cost.cache_write`, OpenRouter
  `input_cache_write` and LiteLLM `cache_creation_input_token_cost`; a missing
  rate is not a free write. Without one, writes use the input rate and the cost
  source says so; the total is marked estimated. Settings hold no cache-write
  price: a configured connection applies the catalog's write premium to its own
  input rate. Crude requests only the default five-minute prompt cache, which
  is the rate the catalogs publish. A served premium tier with no tier price
  stays unknown.
- Current model selection is read from the owning session's configuration, not
  its last usage record or another tab's backend. Per-model accounting groups
  the immutable producing account/provider/model. Displayed turns count successful
  API calls, not actor generations; request outcomes are durable and immutable
  across billing revisions. Unknown outcomes remain unknown. Actor generations
  are separate cancellation/recovery identities. Preserve cost availability.

## Header and footer telemetry

- The footer is static, low-profile aggregate text. Only required
  user action (`!`) and failures (`x`) receive attention signs.
- A settled sub-agent publishes one short owner-scoped footer transient with
  nickname, category and explicit outcome (completed, cancelled, crashed, timed
  out or failed). It enters through Update and forces the presentation deadline;
  cached output must never hide it. Anonymous status such as `✓ done` is invalid.
- The editor header shows current-line blame. Click a committed line's blame
  for the hash and **Copy blame commit**, also in the editor context menu.
  Footer-right carries meaningful workspace-scoped LSP
  health, project Problems, and background work (Git identity and tracking stay in
  the header branch and change segments); it omits zero counts but must not
  collapse to a placeholder when those facts exist.
- Editor position uses compact `line:column` header geometry in the same muted
  treatment as blame. Footer-left is the guidance group: unread Notices,
  then a small ranked navigation set (find, next tab, focus tree).
  It must remain focus-aware and must not regress into the old Save/Undo/Redo
  inventory. The shared footer painter reserves the ranked guidance/feedback
  group up to half the row, then fits the navigation pills in the remainder
  with explicit More overflow. Adding an app utility must not crowd out a
  completion notice or the useful composer hints. `configureFooterScreen`
  supplies the two groups; the component owns their width and hit geometry.
- The header shows **Full Access** (YOLO) of the displayed agent's owning session. Editor
  and terminal contexts do not borrow the last agent's warning. Descendant tabs
  use the same owning-session policy; background updates do not change this scope.
- The agent header has four selectors: session access, account, model and
  reasoning effort. Centered dots separate the desktop controls, including
  the context meter. Only the model has a dropdown arrow. A short header
  keeps access and groups the connection choices under **Agent**. The
  account selector shows the name the session
  runs on (`setting.AccountName`, read without copying credentials, so a
  removed account says so). Beside the selectors, the only usage figure
  is the **context** dropdown: `↑` used tokens, capacity and percent. Short
  headers can show only the percentage. Without a current measurement,
  **Usage** still opens recorded totals. A new agent with no usage has no meter.
  The menu separates remaining context and the latest normal request's cache hit
  rate from agent totals for output, cost, input, cache reads and writes,
  reasoning, requests and turns. A reported miss is `0.0%`; missing data is
  **Not reported**. A partial bill shows `≥$12.34`, and no known price shows
  `$?`, never a false zero. Readings update while the menu is open. Choose a
  row to open **Workspace → Chats** at that agent’s details. A model change
  does not erase costs or reuse the previous model's context limit. The meter never
  reports upload bytes or lifecycle status. Session uptime
  is not a header fact: it belongs to the Workspace panel, because it is rarely
  read and costs room that navigation and identity need. Request age,
  serialized payload and lifecycle belong in Agent details and Activity;
  existing permission/question/safety surfaces remain authoritative.
  Background context-summary preparation/readiness is explained in agent details,
  never an unexplained "checkpoint…" suffix. Its exact job lifecycle settles on
  completion, discard, failure and cancellation without changing the live phase.
  Open Agent details refresh on the workspace-status cadence. Back returns to
  the list with its selection and filter intact.

## Recovery And Stop

Unnatural attempt failures enter the [run recovery supervisor](run-recovery.md),
not task death. One retained incident row uses a static severity-colored heading,
and defaults to a single compact content line, not the old ruled notice card.
Automatic recovery shows a red square blinking on the shared activity clock,
real countdown, `(Retry now)` and the ordinary disclosure chevron. A no-drag click
on Retry now wakes only that exact incident; header/keyboard disclosure reveals
the complete neutral diagnostic and muted guidance. Dragging selects/copies
instead of activating either action. Expanded reason rows stay cached on clock
changes. Settled incidents remove retry targets; attention/interrupted states are
static. Transport and DNS task recovery do not require typing `/retry`.
The fixed strip carries concise recovery/countdown or explicit recovery guidance,
never the raw diagnostic. Waiting for attention is static. Repeated failures update
one incident instead of spamming red rows; owner-scoped Notices expose action.

A change of the access adds no row to the chat: the header shows it, in every
window. Rows that an earlier Crude stored stay hidden
(`sessiondb.ListStatusRows`). Slash and palette toggles share one policy path, and
the backend session remains authoritative. Confirmation starts on Cancel. The
warning names the chats that the choice reaches, and that hard blocks and restore
safeguards stay.

The transport owns retries only before model output has been accepted. It must
never replay a stochastic request and compare the new response to an old prefix.
Classification requires positive evidence of permanence (see
[run recovery](run-recovery.md)): connection resets, lost HTTP/2 connections,
premature EOF, stalled progress, gateway stream termination, rate limits,
overloaded providers and unfamiliar transport failures recover. Invalid requests,
authentication/permission failures, exhausted billing/quota and invalid certificates
remain nonretryable request failures. The task supervisor separately rechecks DNS
lookup failures with capped cooldowns, because a temporarily missing provider
record or disconnected resolver should not require human polling. Respect
`x-should-retry: false` for provider responses.

Defaults are six total request attempts with jittered exponential backoff capped
locally at 30 seconds. Server `Retry-After` or `retry-after-ms` advice may extend
that wait, but all automatic cooldowns have an absolute five-minute ceiling.
Zero/past advice cannot remove local pacing. Exhaustion yields to the task
supervisor rather than permanently ending work. A single progress watchdog owns response-header waiting; the TCP/TLS
connection timeout is not a competing header deadline. Account connections own
attempt/backoff budgets and initial/minimum/maximum progress timeouts directly. Defaults are
60 seconds initially, a 45-second adaptive floor, and a 300-second ceiling.
Configured overall request deadlines cover upload, streaming, retries and retry
waits; a caller's earlier deadline still wins. Unlimited overall duration never
disables progress detection. See [connection timeouts](settings.md#connection-timeouts).

After accepted output, preserve the canonical partial response and issue a hidden
continuation. Bounded local interruption recovery yields to the same supervising
task when exhausted; it never replays accepted stochastic output. If tool construction was
interrupted, execute none of that response's calls, discard unfinished protocol
fragments, and ask for complete calls. These are `Not run`, not failed operations.
Retry feedback starts on the first retry, occupies the fixed activity strip, states the
reason/attempt/countdown, and remains immediately cancellable with Esc. A strip
row about a problem leads with the transcript's sign in its color (Nerd Font equivalents when enabled): **!** in the
warning color for a retry, recovery, needs-attention, interrupted or recovering
compaction row, **x** in the error color for a failed turn or compaction. The
retry heading and countdown use the warning color; the provider's reason stays
supporting text. Ordinary work, waits and a stop by the user carry no sign
(`TestActivityStripMarksProblemStates`).

Stopping an exclusive compaction changes each queued prompt from **Waiting**
to a static **Cancelled** in place. The label is not part of the source text.
The replicated row owns this status; a late receipt cannot add a footer that
promises delivery. Live and reopened rows keep the same message identities.

Stopping preserves completed effects and accepted text. Do not strike through
assistant text, thinking, or tool titles. Show one quiet `Stopped` in the fixed
strip, not additional `Stopped by you` or `Recovery stopped` transcript rows,
and keep input ready for the next instruction. Interrupted tool leaves, real
errors and actionable recovery remain visible. The provider context
records the explicit non-human `turn_stopped` origin; it warns that interrupted
running tools may have partial effects and must be inspected before resuming.
Never retroactively mark a prior completed turn as cancelled, restart work on
resume, or treat a request deadline as a user cancellation.

Reference behavior was checked against the installed Claude Code 2.1.251 retry
and cancellation paths and the public [Claude error contract](https://platform.claude.com/docs/en/api/errors),
[TypeScript SDK retry policy](https://github.com/anthropics/anthropic-sdk-typescript/blob/main/src/client.ts),
and [interactive controls](https://code.claude.com/docs/en/interactive-mode).
Crude retains its own protocol-neutral ownership and safety rules; no upstream
implementation is copied or depended on.

## Dense resume

- Hydration publishes one normalized stopped transcript, never each growing
  prefix. Diff previews select their lexer once per file and tokenize only their
  visible preview budget; counting omitted visual rows must not highlight them.
  The 24-row preview stops building rows at its budget, and its "+N more
  changes" footer counts hidden diff lines, not wrapped screen rows.
- Expanding a file edit lexes at most
  `diffSyntaxSyncBytes` (1 KiB) of diff text on the UI goroutine. Larger files
  paint at once with their diff bands and fallback colors while one background
  worker lexes them (`tui/chatprojection/diff_syntax.go`, a bounded cache keyed
  by lexer and text); the waiting row is frame-sensitive, repaints on the next
  activity phase and stops once colored. Colors never change a row's text or
  height. Live and hydrated rows take the same path. Small edits keep their
  first-frame colors. Both paths reuse immutable tokens only for the same
  lexer and ordered, wrapped text. Each row owns its gutter, role, band and
  padding, so a resize or an earlier history page cannot recolor another row.
- Offscreen history materializes nearest-first within a per-frame budget
  (`chatprojection.DefaultMaterializeBudget`); unrendered items keep estimated
  heights and the line under the viewport top stays fixed while they settle. The
  visible range is never budgeted. Measure from the bottom when following the
  newest message, or from the current scroll offset otherwise. Stop at the
  measured viewport plus overscan, not the end of the estimated range. The
  screen's scroll offset is authoritative: read it again after each measuring
  pass, because an estimated end can clamp the renderer to an earlier line than
  the screen paints. When rows above a scroll target grow or shrink during
  measurement, move the offset by that difference. Those rows do not count
  toward the visible height.
  A width-only reflow leaves offscreen
  items at their previous heights until exposed.
- Hydration projects explicit display snapshots first, then excludes context-only
  provider envelopes using visibility/metadata. Recalled memory without a display
  snapshot must contribute zero chat rows, not blank fallback rows sorted at the
  transcript tail by their later persistence timestamp. Restore and compaction
  boundary snapshots remain visible; provider history is not deleted.
  `canonicalizeDisplayMeta` derives no snapshot for a context-only message (turn
  context, runtime continuity, enrichment): resuming an interrupted run rebuilds
  its history from the recovery archive, which holds them, and they painted as
  human messages.

## Archived chat pages

When an indexed root opens, chat starts with the latest page of its transcript.
Scroll up at the start of the page to read earlier messages. On a phone they
come before a finger gets there (`chatAhead`). Inserting a page moves nothing
on the screen. The renderer keeps the place before it measures any row
(`Renderer.HoldForHistory`), so no frame shows rows that are not laid out. The
first items can join the messages before them, as a round of tools does; the
items below them hold the place. A page is an update of the projection that is
there, so its rows stay laid out. Only the whole history, for Find, is built
off Update as a new one. Pages preserve stored order, IDs,
timestamps, and presentation evidence such as attachments and tool calls.
Each message ends with its time and **Copy**. When the selected chat has a
speech route, **Read** stands before the time of each reply and plays it. A
message that cannot be read has no empty place for it: the rule goes on to the
time, and the times and **Copy** still make one column. The action binds the
agent and reply ID. A changed
reply cannot redirect an old click. The chat menu can read an earlier reply.
Playback never opens a microphone or requires automatic reading to be on.

Copy last response can read an older page without moving the chat.

Deliveries between agents, compactions and status rows are stored outside the
transcript. Each one belongs to the page whose time it has, between the first
row of that page and the first row of the next one (`workspace.ReadChatPage`).
So an old chat does not open with every delivery it ever got, and no row stands
above messages that are older than itself.

## Find in chat

Ctrl+F opens the Find strip above the focused chat's transcript
(`shellchat.Screen`; a tab and a window of one agent share it). It is the same
[strip](interaction-matrix.md#find-in-a-document) as in every other document,
with the same filters, counter and steps (`ui.BuildFindReplaceFrame`). A chat is
another search domain, not another kind of find bar.

- Find reads earlier pages of an indexed chat on demand. The pages do not
  change the live conversation or the provider's context.
- **Searched text is painted text.** `chatFind` reads each exported
  `MessageRow` (`Native` spans, the text selection and copy read) and joins its
  lines with one space, so a phrase that wraps still matches; a blank line is a
  paragraph break and never joins. Case folding keeps byte length, so a
  highlight maps back to the source line exactly. `Aa`, `ab` and `.*` mean what
  they mean in the editor: case-sensitive, whole-word and regular-expression
  search; the default stays the fast folded literal scan. Collapsed activity
  groups are searched by what they show and nested panes by the lines they
  currently show; opening a group makes its text searchable. Rows the renderer
  has not drawn yet (`MessageRow.Version == 0`) are counted as loading, never
  guessed from the conversation. While an open search waits for such rows, the
  chat asks the renderer to finish them (`Renderer.SettleHistory`): a width-only
  reflow normally leaves undrawn history blank until the user scrolls to it, so
  without this a resize would hide history from find for good. The rows then
  draw nearest-first inside the ordinary per-frame budget
  (`DefaultMaterializeBudget`); nothing renders in one frame and nothing
  renders when find is closed.
- **Matches read at a glance.** `ui.TokenSet.FindMatchFill` is the one source of
  match color: the selected match uses the accent, every other match the
  secondary accent at reduced strength. Editor, comparison and chat find all
  take that pair, so a match looks the same everywhere and a screen of matches
  is never one undifferentiated block. A text selection still wins over a mark.
- **Cost follows change, not history.** `MessageRow.Version` is the
  `Renderer.renderSeq` stamp of the render that produced the lines; it never
  repeats within one renderer. A pass compares stamps and reads only rows whose
  stamp moved, so a streaming reply recounts one row. Counting reuses buffers
  and allocates nothing per row. A pass runs at most `findBudget` (3 ms) per
  frame and resumes on the next one (`Screen.FindPending` keeps frames coming,
  but only while the chat is still observed). With find closed, `Screen`
  skips all of it and frees the counts.
  Measured on 20 000 messages (80 000 lines, 6.7 MB): a full count is about
  16 ms (415 MB/s); `textsearch.Matcher` over the same text runs at 23 to
  31 MB/s because its case-insensitive regular expression has no literal prefix.
  A streaming frame costs about 80 µs. Gated by `BenchmarkChatFind*`.
- **One owner for each piece of state.** The renderer owns rows and heights;
  `chatFind` owns counts and the selected match (kept by row ID, so inserted
  rows do not move it); the Screen owns scroll and paint; the shell owns the
  window. Highlights restyle cells the line painter just wrote, so a text
  selection stays visible on top of a match.
- **Where a match lands.** The first selection is the match nearest the middle
  of the view (or nearest the previous selection while the query is refined).
  Reveal never moves a transcript whose match is already visible. A chat search
  closes when its conversation is no longer the one on screen; the window never
  floats over another tab.

## Replica source identity and renderer generations

Accepted stream tokens mutate the canonical core Conversation immediately; there
is no separate 100 ms token buffer. The ordered workspace log pushes detached
conversation deltas. Display scheduling coalesces presentation, not mutations or
accepted stochastic output. Hydration and replacement snapshots enter the same
canonical replica owner, not a competing paint-time export.

Terminal `done` acknowledges the current provider request's accepted assistant
row. It must not infer whether text arrived from the agent's `Streaming` flag:
recovery settlement clears that presentation flag before the terminal event is
released. `Conversation` retains only the exact request/row identity, reset by a
new provider request or turn, independently from the append builder and live
activity state. A recovered completion never appends the already accepted final
response (or a continuation's suffix) again. Done-only output still creates a
row; matching prose from a different request/turn is not deduplicated. Cancellation
and incomplete outcomes keep their existing retained-evidence behavior.

This distinction fixes live duplicate answers which disappeared on cold resume:
the extra row came from the live completion reducer, while the immutable provider
transcript and model context retained one copy. Tests cover root and child ingress,
two connected shells, real supervisor recovery, native terminal output and cold
resume; no saved conversation rewrite is part of this correction.

A wire `Revision` is meaningful only inside its source domain. A replacement
snapshot can legitimately reuse the same numeric revision with different text.
`Conversation.SourceGeneration()` advances at accepted replacement boundaries;
the retained renderer sync key is the tuple **(source version, source
generation)**. Renderer `Version()` is a separate local render generation for row
structure, geometry, disclosure, theme and animation changes. Neither raw source
revision nor source-generation equality alone authorizes skipping paint.

An export's `ChangedIndices` and `StructureChanged` describe changes from
exactly one earlier export, named by `MessageRowsSnapshot.BaseGeneration`.
`shellchat.Screen` applies that delta only when the generation it installed
last is that base. A screen that missed an export (its tab was hidden while the
agent streamed, or one frame exported twice and installed the second snapshot)
rebuilds its item heights from the rows, which is integer work. Applying a
delta across a gap kept the old height of a reply that grew while unseen: the
reply stopped at its old last row and the rest of the viewport stayed blank
until an unrelated structure change.

An export compares row identities and heights with the last published rows, not
only the row count. A regrouping can replace rows and keep the same count; the
rows of removed items must not stay in the export. `FuzzChatViewport` checks
that the export matches the renderer and that every row in view is rendered
while offscreen work has no time budget.

Message comparisons include display/attribution metadata (model, provider,
account, thinking, tool facts and canonical outcome), not only stable ID and text.
Metadata-only updates invalidate their exact retained row; resync cannot leave a
colliding-revision transcript or stale attribution visible. Stable message IDs
preserve surviving row/selection identities where the data permits. Width-only
reflow, materialization and frame-sensitive rows retain their existing local
generation rules; no full-conversation export or JSON parsing is added to Paint.

## Data and parity

The time stored in a new assistant, thinking, or tool snapshot comes from its
first visible event, not the turn's final save. Progress replies are visible
when their result is published, not when the tool begins. The execution
checkpoint retains that timing with the matching response or internal tool ID.
It is not provider input. For an older output row stamped at the final save,
reopen uses an earlier durable acceptance only if the immutable message ID
matches. This does not rewrite the saved record. If no earlier evidence
exists, keep the recorded time.

Cold reopen merges Board messages by the exact recipient's admitted delivery.
Their send time and attribution stay unchanged. Pending or unrelated
deliveries do not enter the chat. Human steering already has a transcript row
with its input identity and attachments, so the Board does not add a second
copy.

User attachment links retain exact reference IDs and rune source spans alongside
their send-time labels. Rendering protects those source spans through Markdown
and wrapping; the same semantic spans paint and hit-test on release. A literal
`[Pasted Text1]` or `[Pasted IMG1]` without retained attachment metadata is not an
open target. A clipboard attachment uses its numbered reference name in both
the composer chip and the preview title. Drags (including moving away and back),
modified selection clicks,
foreign-session references and replaced transcript sources cannot activate a
link. A no-drag release follows the same **Open attachments in** preference as
composer clicks, Space/Enter and prompt-history attachments (Settings → General
→ Attachments), except that code references go to the source in Crude. **System
app** opens the OS-associated viewer or editor; **File manager** reveals the
attachment; **Crude** opens a named file in its document tab and opens a capture
in a normal floating editor or image pane. Captured text without a source
location opens as an editable unnamed copy, named after its caption so the name
selects its language. Edits never change the attachment; Save asks where to
store the copy, and closing an unchanged copy discards it. Opening the
attachment again focuses the same copy. An editable paste in the draft uses a
regular editable tab. The composer menu
names the native destination and offers **Open with default app** and **Show in
file manager** independent of the preference.

Crude's optional image preview uses native pixel graphics after the output
terminal confirms Kitty or Sixel support and reports its cell geometry.
Kitty uses an invisible virtual-placement probe; Sixel uses DA1 feature 4
(including Windows Terminal 1.22+). This is capability-based, not a
`TERM`/terminal-name guess. Confirmed Kitty is preferred.
Unicode-placeholder cells carry image identity and source coordinates through
the ordinary compositor, so moving, resizing, clipping and overlapping windows
use the same ownership and paint path as text. The single terminal writer uploads
an immutable PNG once for Kitty, replaces virtual geometry on resize, and deletes
only its exact image IDs on close/reset/suspend. For Sixel, it quantizes each
placement once (adaptive, dithered 256-colour palette) and sends crops of that
raster. It keeps the current pixels until a replacement raster is ready, and
resends only the cells that text or a closed overlay covered. PNG, JPEG, GIF, WebP and BMP decoding and
PNG preparation run off Update with the existing reference owner/epoch checks.
GIF uses its first frame. Byte limits are 64 MiB and decoded images are bounded
to 33,554,432 pixels.

The earlier blockiness came from Crude's `▀` approximation (two nearest-neighbor
source samples per character), not corrupt attachment bytes or Kitty settings.
That preview remains the fallback for unsupported/nonresponsive terminals,
unknown cell geometry or an unrepresentable placeholder grid. Kitty also needs
true-colour text output. Sixel rasters above 2,097,152 visible pixels use the
fallback to bound staging memory. Sixel preserves pixel detail but has fewer
colours than Kitty; dithering reduces palette bands. No iTerm renderer is added.
tmux transports image commands using passthrough; it needs
`allow-passthrough on`, a successful capability reply and measured cell geometry.
Without successful negotiation Crude falls back safely.
Crude is the default destination. **Open with default app** is useful for
full-size viewing; images that were already pixelated before attaching cannot
gain missing detail.

Captured attachments and foreign-core files open as bounded private client-local
copies with their original file extension, retained until shell shutdown. Inline
text is materialized as a text file. Editing such a copy does not modify the
canonical attachment. Authenticated local-host selected files may open/reveal the
actual source path. Downloads/imports and desktop launches run off Update with
workspace/session/pane ownership checks; stale results cannot launch an app.

Hydration reads exact identity from canonical attachment metadata, or from the
input's exact retained `-references` runtime-context envelope and its producer
reference headers. It never reconstructs an ID from the session and label, nor
searches arbitrary payload prose for IDs. Historical ambiguous repeated labels
or missing identity open an honest unavailable preview rather than guessing a
current-store reference. Attachment content is not copied into replicated chat
rows; original reference storage remains its owner.

The activity projector uses canonical role, outcome, duration, tool name, and stable IDs.
A late command settlement updates its exact originating call once, using the
process lifetime ID (PID plus start instant), never a reused handle or matching
command text. Its original result and immutable completion excerpt remain in
disclosure; both journal records remain canonical and independently delivered.
Independent operations with identical diagnostics remain separate.
Live correlation and checkpoint metadata use that same internal call identity,
not the provider's call ID. A provider can reuse its ID on a retry: both rows,
their original operands, durations and permission decisions must remain intact.
The projector does not infer completion from spinner frames or wall-clock order.
Parallel results keep provider call order on live and recovered paths. Persist the child agent ID and result identity, including synchronous
waits, so recovered parent rows link to the same child review pane as live ones.
The child pane owns its display name and outcome. Missing facts produce an honest
standalone row, never guessed identity or success.

Regressions must compare the rendered live event journey to a session's recovered snapshots: active vs settled, communication boundaries, parallel calls, expansion/copy and disclosure, failure/cancellation, children, resize/scroll, and a settled transcript with many calls. The visible summary may be compact; expanding it must never lose the original audit trail.

### Model-result token sample (2026-11-09)

A deterministic `tiktoken 0.13.0` / `o200k_base` count compared the exact result
templates against commit `3ec1cdff`, with identical factual operands and every
private hint included. The six result bodies totalled **390 → 216 tokens
(44.6% fewer)**: safety block 93 → 40, human command denial 81 → 31, file denial
60 → 28, required-parameter validation 36 → 14, panic 29 → 31, and a failed edit
search 91 → 72. Panic guidance grew by two tokens to keep an explicit no-replay
warning. This is a fixed result-text sample, not a claim about whole-session
billing, other tokenizers, or savings from hiding UI rows. Command retrieval
continues to use retained raw-byte pages; disclosure does not change model input.
