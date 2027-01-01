# Crude Semantic Control Contract

> Status: Current runtime reference — native tools, retained core routing and external MCP are implemented; complete UI-family and platform acceptance remain open.

## One API and its owners

`types/control` owns neutral descriptors, targets, requests, inspection nodes and
results. `types/control/catalog.go` is the command catalog; core owners bind exact
runtime DTO schemas. `core/` authenticates/adopts callers, resolves actual effects,
serializes admission and journals mutations. Domain services own effects;
`coreclient`, `core/shellport/remote` and the registered TUI Host route shell intents
through Update, never Paint. Native agents discover `crude_commands`, then invoke `crude_control` using
the returned command ID and exact arguments. Discovery grants no authority.

The catalog includes settings, sessions, managed executions, shared documents,
files, Git, Local History, terminals, bounded performance/runtime diagnostics and
shell tree/panes/tabs/editor/panels.
`document.new` creates recoverable unnamed text without a file. The exact
identity can be read, edited, reopened with `document.open_untitled`, and saved
to a new destination with `document.save_untitled`. First save never overwrites
an existing file. A named `document.save` can explicitly select a supported
encoding; omitted encoding preserves the current choice. Conversion uses the
same retained preimage and reviewed writer as the editor. `document.reload`
changes canonical text from saved bytes, not disk, and preserves replaced text
in author undo. Pathless edits have no invented file claim; first save acquires
the destination claim. The ordinary result/receipt rules still apply.
`document.read` takes a returned document ID, not a native path. An unknown
ID reports an unavailable document with an instruction to open the file; it is
not a permission denial or evidence that the disk file does not exist.
A descriptor's presence does not prove every product component supports every
verb. Inspect live availability and exact schemas; unsupported controls fail
explicitly. [Managed executions](managed-executions.md) describes isolation and
integration. Existing [core protocol](core-client-protocol.md) ownership remains
in force.

Discovery matches by words: commands containing every word of the query are
returned (words in the command ID rank first); when none contains them all,
commands are ranked by how many they contain. Simple plurals match. Native `crude_commands` returns at most 16 matches per
page. A broad search gives summaries; pass the last item's `next` back to
`crude_commands` for more, or query the exact ID for its input schema. The
full typed catalog remains the authority for admission and MCP.
`crude_control` takes `command` and `arguments` side by side. A missing
required field returns an error and a model-only example. The runtime
never unwraps and executes a guessed command.

`settings.get` returns an overview and section names, not the shell bootstrap
payload. Use `scope` (`workspace` by default, `application`, or `session`),
`path` for one section or leaf, or `query` for keywords such as `auto review`.
The workspace result distinguishes effective values and explicit overrides.
Pass `next` as the entire arguments object; changed settings invalidate its
cursor. `settings.fields` is the detailed field schema and editability read.
A setting's visibility never grants write authority. A successful write names
the scope and field instead of replaying the complete settings snapshot.

`shell.inspect` reports the viewer and Incognito state without the draft. Pass
`next` to inspect later tabs. For valid JSON results too large for the 64 KiB
value ceiling, domain and shell workers can return a bounded first page.
Use `operation.output` or `shell.output` as indicated by `view`, with `next`
as `arguments.page`. Join the JSON string records in order. This does not
execute the original command. The existing inspection retention limits apply
(ten minutes, four snapshots per owner, 4 MiB per encoded observation). If
retention fails or expires, narrow the read or inspect the original mutation
receipt. Never reissue a mutation to retrieve its result.

MCP connections and their secrets are agent-manageable for the user through
`capabilities.inspect` (read), `capabilities.set_secret` (write),
`capabilities.remove_secret` (delete), `capabilities.set_enabled` and
`capabilities.set_tool_enabled` (write), `capabilities.test_connection` and `capabilities.save_connection`
(execute, since it can define a local launch) and
`capabilities.remove_connection` (delete). The built-in web search's account
search methods use `capabilities.save_search_method` (write),
`capabilities.remove_search_method` (delete) and
`capabilities.test_search_method` (execute, since it sends one query to the
account); `capabilities.inspect` lists them with their last result. They run through the same owner as
Settings, follow the session's Manual/Auto Review/YOLO policy, never return
secret values, and mask secret, authorization, header and environment values
in approval prompts. Testing opens a detached client without calling a tool or saving the draft. An
exact connection inspection includes its original tool names and stored rules.
The session permission mode governs actual tool calls, not the connection editor.

Accounts are human-owned. An agent reads them and asks the user to change them:

- `accounts.list` (`read`) lists each account's ID, name, connection type, API
  format, sign-in type, whether credentials are saved and what removing it
  changes. It also lists the connection types. It returns no key, token, header
  or server address.
- `accounts.usage` (`read`, no window required) reads [account usage](account-usage.md).
  Send `{}` for all saved accounts or `{"account_ids":["id-1","id-2"]}` for
  1–64 different exact IDs from `accounts.list`. Each `accounts` row has
  `account_id`, the display `name` and `service` when known, and either
  `usage` or `problem`. A missing ID does not select another account.
  `usage.read_at` is the time of the reading, not the time of a cache hit.
  Check `windows`, `limits`, `monthly`, `credits` and `meters` for reported
  figures. `notice` explains partial data. No credentials, account emails,
  raw service responses or redeemable offers are part of this read. It never
  redeems a reset or starts an agent program.
- `settings.account` (shell, `write`) opens the account editor (`add`, `edit`)
  or the removal question (`remove`) in the calling window and returns at once.
  The user enters keys, signs in, saves and confirms; generic control cannot.
  `add` can suggest a connection type, a name and, for a custom or keyless
  server, its address and API format. It never changes a saved account's
  address or sign-in, because that could send a saved key to another server.
  It does not replace an editor with unsaved changes. The editor and the
  removal question say that an agent asked.

OpenRouter provider routing uses the account owner, not ordinary settings:

- `openrouter.inspect` lists accounts that support routing, with each ID, label
  and revision. Pass `id` for that account's saved default and model rules.
  Add `model` to see the rule for that exact model and its effective routing
  limits, including limits inherited from the account default. Set `providers`
  to true to query the same directory as Settings. With `id`, this reads the
  selected account's API; without `id`, it reads the public directory without
  account credentials. With `id` and `model`, `providers` lists the base IDs
  and exact tags for the model. `endpoints` includes the gateway status code,
  five-minute uptime percentage and USD-per-token rates when reported.
  `stale` marks cached results after a failed refresh. `directory_error`
  reports a failed lookup without hiding the routing rules. Neither suggestions
  nor availability observations restrict private or new endpoint IDs.
- `openrouter.save_rule` (`write`) replaces one rule. Pass `id`, the account's
  `revision` as `expected_revision`, and the complete `rule`. Omit `model` for
  the account default. Use exact model IDs and provider slugs. Set `sort` to
  `price`, `latency` or `throughput`, with optional `sort_partition` of
  `model` or `none`. `preferred_min_throughput` (tokens per second) and
  `preferred_max_latency` (seconds) take cutoffs such as `{"p50":1,"p99":4}`.
- `openrouter.remove_rule` (`delete`) takes the same arguments without `rule`.
  It removes only the named model rule or, if `model` is absent, only the
  default. Removing a model rule leaves the account default in effect.

Writes use the existing permission policies and account save checks. If the
account changed, inspect it again before saving or removing a rule. The
commands do not change other rules or connection settings. They do not expose
credentials, headers or private account URLs. Only `providers: true` requests
directory data. No command sends an inference request.

`session.pin` is a journaled domain write. Supply `session_id` from
`session.list` and an explicit boolean `pinned`. It changes only that workspace
registration. It cannot create, open or reorder work, select a shell tab, or
pin Incognito or workspace Errand sessions. A supplied resource ID must match.
`session.list` returns `Pinned` and `NameChosen` for live and saved roots.

Session settings are session-owned fields of the same settings catalog. Besides
model, thinking and permission fields they include `multi_agent`,
`code_intelligence` (the agent `lsp` tool) and `max_sub_agents` (0 = inherit the
app/workspace value), and `memory_enabled` (null = On). Memory changes take
effect at the next session turn. Each explicit set/remove is saved through the
session owner, with last write wins and no expected configuration revision;
it never rewrites application or
workspace layers. Language-server launch and resource fields
(`lsp.languages.<id>.command`, arguments, environment, settings, initialization
options and resource limits) are human-owned: an agent may toggle a configured
server's `enabled` field but cannot change what runs. The one exception is the
workspace's Errand (a session rooted in the `errand` role): it installs and
configures language servers for the user and may write the `lsp.*` paths and
`terminal.environment` at workspace scope only. Application scope and
`lsp.ask_errand` (whether Crude wakes Errand) stay human-only for Errand too.
Agents can read `agents.errand_quiet` and `agents.errand_project_offers` with
`settings.get`. Only a person can change or reset these two choices.
`lsp.recheck` (domain, execute) is Problems Refresh: the running servers are
asked for fresh results and only failed servers restart. `lsp.restart` (domain,
execute) restarts one exact server from the `diagnostics.workspace` lsp view, or
`all`; agents use it for a failed server or one that keeps a fixed problem
after a recheck. Receipts say the request was accepted, not that a server
answered. Problem rows and records carry `freshness`: `current`, `unverified`,
`rechecking` or `out_of_date`; current results are listed first, and agents act
only on current or unverified ones. A `setup: true` record (Problems evidence
`setup`) is a header or module the server cannot find in a file Crude never saw
clean or changed: agents fix the server's configuration with the user's
approval, never the code. `diagnostics.workspace` view
`problems` lists project problems per server and file with counts and the top
messages, and each closed file that Crude could not check with the reason; the lsp view adds recent unexpected exits, whether Crude is
restarting the server, the server's own bounded evidence (labelled as server
data) and one `project_check` record per fallback launch, with root, checked, total, unchecked and pause reason.
`settings.fields` reports that same caller-specific authority. Exact leaf writes
can create a missing map entry from its declared schema (for example, a new
language launch command); they share `setting.ApplyEdits` with ordinary
settings saves. They do not replace neighboring entries or permit section writes.
Workspace `analysis` and `analysis.trust` writes and removals are human-only.
They never inherit application/session authority; a session Code Intelligence
opt-in cannot bypass restricted mode. Native-root binding metadata is generated by
the workspace preference owner and is not in the editable settings schema.

Notebook setup confirmation and kernel location prompts are human-only.
Inspection of a masked text field must not expose its value.

## Notebook commands

- `notebook.inspect` takes a shared document ID from `document.open` or
  `notebook.list`. Use `next` as the zero-based offset and echo the revision.
  `notebook.read` reads one cell or one output at that revision. Output format
  names let the caller request a specific MIME value. Text pages end on UTF-8
  boundaries; their offsets are bytes. Saved HTML and scripts are data.
- `notebook.events` reads or waits once for retained kernel state changes.
  Supply the document ID, kernel ID, generation and sequence from status.
  Continue with `next`; `truncated` reports a gap. This observer never joins
  writer election or exports raw kernel messages, stdin or credentials.
- `notebook.edit` replaces source, inserts, moves, deletes, changes type or
  clears outputs in one shared-document edit. The caller must supply the
  revision and cell key. Keys generated for cells without IDs are local to
  that revision. The normal checkout, file claims, author Undo, document
  conflict and save owners apply. Editing neither saves nor runs a cell.
- `notebook.list` and `notebook.status` locate a tab in the original shell.
  `notebook.select`, `notebook.run`, `notebook.interrupt` and `notebook.input`
  need the document as target resource, tab ID, document revision, view token
  and shell inspection fences. They never select a different tab. Execution
  uses the trusted workspace, existing kernel choice, queue and output writer.
  A password request or a draft answer cannot be answered through control.
  Admission is not completion. Read status and then the new document revision.
  These actions do not install kernels or authorize sending code to a server.

## Reader commands

An agent works in the document that the user reads, in the shell that sent the
request. `tui/viewmodel/control_reader.go` picks the tab and checks the fences.
The view does the work (`tui/screens/pdfview/agent.go` for a PDF).

- `reader.inspect` reports the document, its visible part, the selection, the
  caret of a text file and the parts that the user asked about, newest last.
  Without `tab_id`, a document that a pane shows comes first, then the one used
  last: in a narrow window the chat covers the page. The other commands follow
  the same rule. It also lists the open documents.
- `reader.text` reads the lines of a PDF page with their places, or finds text
  from a page to the end. Case and line breaks do not matter.
- `reader.picture` returns a page or a part of it in the printed colors, at up
  to 1568 pixels a side, with the selection and all annotations. `grid` adds
  lines that are labeled in points. For Markdown it draws the formulas and
  diagrams of the lines and names each one that has an error. For Typst it
  compiles the lines after the rules before them; from line 1 the document
  keeps its own pages. SVG files draw whole.
- `reader.annotations` lists marks with their IDs, places, text and Typst
  source.
- `reader.go` shows a page, an area or a line. It opens a document that the
  agent's chat covers beside that chat, or selects the tab in its own pane when
  there is no room. It keeps the selection, the caret and the focus of other
  panes. It does not move a page on which the user is selecting or writing. A
  zoom that would cut the sides of the area gives way to the pane.
- `reader.annotate` adds, updates and deletes private annotations. The PDF
  file never changes. A batch of up to 64 edits is checked and drawn off Update
  first, then applied or refused as one, and is one Undo for the user. Each
  mark keeps the name of its agent, and the footer says what changed. When the
  batch writes or draws, the reply has a picture of the place, so the agent
  sees a wrong place or an overlap without another request. A text box is a
  short note; mathematics and longer text are drawings with Typst. A refused
  SVG names the line and the mistake.

`reader.text` with a page, `reader.picture`, `reader.go` and `reader.annotate`
show the user where the agent works; see
[an agent at work](main-view-panes.md#pdf-files). An agent does not need
`reader.go` before it writes.

Places are points from the page's top left: `[left, top, right, bottom]`.
Pages and lines count from 1. `reader.go` and `reader.annotate` need the
revision and open epoch from `reader.inspect`, not from `shell.inspect`. The
epoch includes the tab, so the fence of one document cannot open another. An
annotation that the user changed or is changing meanwhile refuses the batch.
Text files have no annotations: agents edit them with their file tools, which
share the open document, its Undo and its saves.

A picture is stored as an attachment of the calling agent's session, and the
result carries only its identity in `attachments`, at most four. The session
sends the content under the model's own media rules, and the user can open it
from the chat. A caller without a session in the workspace gets no picture.

Every shell command accepts the session identity that an agent's request always
carries, also when the command has no session of its own.

## Agent context compaction

For the calling native agent, `agent_inspect` with its exact `agent_id`
(no run selector) includes `context_room`. `used_tokens` is the accepted
input of the request that made this call, before this reply and its tools.
`estimated` marks the meter fallback. `limit_tokens` is the model window;
`input_limit_tokens` also reserves the response and safety margin.
`compact_at_tokens` and `remaining_tokens` refer to the current token
boundary. The `adaptive` policy can act earlier on cost, and new input can
change the margin. `off` has no automatic boundary. Unknown values are
absent. For an agent program, use the reported counts in
`diagnostics.workspace` (`page.view=usage`, `page.filter` set to the agent
ID), under `scopes.agent`. Crude does not predict the program's policy.

`agent.compact` is a domain write for an agent. The normal permission mode
and the caller's effect ceiling apply. It works without a window. Pass one of:

- `{}` to compact the calling agent.
- `{"note":"Verify the edited file before continuing."}` for the caller alone.
  The next checkpoint puts this note after the summary, as the agent's own
  data. Use 1 to 512 characters, not just spaces. Do not combine `note` with
  `agent_ids` or `children`. An ACP program that cannot take notes refuses
  the request; Crude never sends the note as an ordinary prompt.
- `{"agent_ids":["id-1","id-2"]}` to select up to 64 different exact IDs in this workspace.
- `{"children":true}` to select the caller's live direct children.

Use IDs from `agent_list`, not names. Do not change `target.session_id`.
The command never opens a saved session, sends a user message or resumes a
stopped agent. Only the Incognito agent itself can request its compaction.

The `agents` array has one answer per target. Each has `agent_id`, `status`
and `message`. The status is `started`, `queued`, `already_requested`,
`nothing` or `refused`. A refusal gives the next step. An empty child list
comes with an explanation. The answer includes `operation_id` for a new or
waiting operation and `context_used_tokens` and `context_limit_tokens` when
known. These are readings before compaction, not a prediction of savings.
The receipt records admission, not completion. Do not repeat the request.
`nothing` means there is no history or not enough new work after a checkpoint.
A running model finishes its current step, including the tool result, before
it compacts. See [compaction operations](adaptive-context.md#compaction-operations).

## Exact identity and admission

Targets retain logical workspace, optional execution/session/resource identities
and, for shell operations, exact client ID plus positive attachment epoch. Agent
callers retain their current agent/run; external callers retain their admitted
client. Caller fields are attribution, not authentication or human approval.
The core checks current attachment/run and refuses stale epochs, resources
and revisions. An agent targets its own session, with one diagnostic exception:
`settings.get` with `scope: "session"` and `target.session_id` can read the
model and account choices of another open, non-Incognito session in the same
workspace. The actor restricts this projection (`connection_only: true`) to
the main agent, model, provider, account ID, protocol, thinking, service tier,
input and token limits, and inheritance. It cannot return credentials, URLs,
instructions or unrelated settings. No other command can set `target.session_id` to a peer session.
An explicit database path can select the limited usage snapshot below without
changing the caller's session target.
Domain operations may run headless; shell operations
never select whichever shell or tab happens to be focused.

[Voice](voice.md#self-control) addresses an exact shell and session; without a
resource it is the calling agent. The permission mode decides before a
microphone opens, and there is no second question. The commands need no window
revision or epoch: those that change a call name its `call_id`. Words return
only to the agent whose call heard them.

`composer.inspect` is an explicit own-draft read, never part of generic shell or
performance inspection. It reports `pending_pastes` from the existing Send
barrier, so an automation caller can observe attachment readiness before one
submission rather than sleep for a guessed RTT or repeat an uncertain send.
`composer.set` stages text and keeps chips in its unchanged prefix and suffix.
Text that matches a label does not attach it. Use `composer.reference` to
insert an existing reference by ID.

`bug.report` is for Crude IDE defects, not bugs in the user's project.
When the user requests or accepts a draft, the agent can open **Report a bug**
in the originating shell with a title and description. The command commits
when the draft is shown. The user alone can select files, paste screenshots,
include logs and open the report on GitHub. The attachment menu and picker
share the dialog's human-only controls. No command uploads a file or sends
a report.

Preconditions retain revision (including explicit zero) and positive open epoch.
Owners recheck at effect time, not merely discovery. Component identities carry
lifetime/edit generations; close/reopen and edit/undo ABA cannot reuse a prior
inspection. Modal/deck policy applies to semantic actions as to pointer input.
Generic `shell.control` first resolves `shell.describe_control` and requires the
exact `expected_action`; actual effect and human-only metadata are re-resolved
before execution. The chat Stop and composer submission buttons are human-only. Generic controls or key injection cannot authorize consent,
permission, secrets or privilege changes.

For the [Details panel](main-view-panes.md#details-panel), `shell.inspect`
reports `details_open` and, when mounted, `details_form` (`dock`, `drawer` or
`page`) and `details_width` in cells. It does not return the title or fact
values. Find the mounted `details/list` in `shell.controls`. Keep the full
ID, including the floating host prefix for a drawer. For an enabled item,
use the parent list ID with `operation.verb` set to `activate` and
`operation.item_id` set to the suffix after `/item/` (for example `folder`).
Use the exact action, revision and open epoch from `shell.describe_control`.
Changing the subject invalidates the old list description, even if the new
tab also has that item. Plain facts are disabled. Navigation is a local
Write; Access, Account and Compact now require a person through this route.
An asynchronous destination can return a partial result, not proof that the
destination finished loading.

Memory, Board and the capabilities modal resolve actions against their
live owners. Overflow choices carry their actual selected action's effect:
inspection/refresh/fetch is read, local navigation/curation is write, and an exact
retirement confirmation is delete. Clipboard export is explicitly unavailable
through this generic path without its own host-effect receipt. An admitted read
does not require a mutation approval token on a second resolution.
Capability registration toggles retain human-owned settings authority through
generic controls; opening, searching and selecting never grants activation,
server launch or tool access.

`editor.actions` reads the focused document's native action list and view token,
without exporting source text. `editor.action` requires that token plus the normal
shell revision/open-epoch and exact document ID. The token binds view identity,
source revision, every private selection, read-only state and outstanding history.
It cannot retarget another pane or replay after a source change. The typed native
operation is the same as keyboard/menu input; mutating actions report **admitted**,
not a canonical commit or Save. The document receipt/topic still has to settle.
Read-only views reject mutations but allow navigation and selection. Deferred
commands retain their exact action identity in private recovery.
The inspection also returns ordered source-byte `selections`, effective indentation,
sparse file choices and their source. `editor.indentation` requires the same exact view token and replaces its
sparse file choices; an empty object restores project inheritance. It is a private
policy change, not a document edit or save. The token fences policy/fold changes
as well as source/selection. Leading-whitespace conversion uses `editor.action`
and its normal canonical history settlement.
`edit.formatSelection` uses that same action route. Its admitted receipt starts an
asynchronous source/selection-qualified request; it is not evidence that a server
returned edits, that the document committed or that a file was saved. Empty,
unsupported and refused results remain visible in ordinary editor feedback.


Numeric snippet alternatives resolve Write only against the exact open picker,
native list and interaction owner. Semantic activation shares the ordinary
editor choice handler and its source/selection/invocation fences. A connected
choice with pending document edits reports **admitted**, with its document ID,
not a canonical commit or disk Save; the existing document receipt/topic must
still settle. Closing/reopening the picker changes its control lifetime, so a
retired node cannot activate an alternative in a later invocation.

Reviewed rename and code-action actions resolve only against the actual open
review's native ActionBar buttons and captured surface identity. Apply is Write, original-result
inspection is Read, and Cancel is local Write. Activation awaits the same typed
mutation/inspection result used by ordinary keys; an intermediate action message
is not a successful disk effect. **Committed** requires the exact review ID/digest
and retained safety identity. Refusal is failed, unknown outcomes are uncertain,
and a known committed result with unconfirmed exchange cleanup is partial with
the known domain state preserved. Retired or foreign surface nodes cannot acquire
a replacement review. No generic action grants workspace Trust or execution.

Manual code-action chooser controls bind the exact mounted invocation. Row detail
and **Preview changes** are Read; Back and Close are local Write. Preview waits
for the original retained-row result and exact shared review mount, never an
intermediate action message. Explicit Close waits for its original pending-list
release; failed cleanup is uncertain, not a clean completion. A list or review
from another shell/epoch or a retired component cannot select or approve a new
invocation. Default detail Close and default review Cancel remain ordinary native
actions. Source changes still require the shared reviewed Apply and its exact
retained safety receipt.

Navigation chooser controls bind the exact source/caret/invocation and mounted
native body. Activating a row opens it: a local Write that also observes the
selected source; Close is a local Write. Opening awaits the original
selected-target result and actual async document landing, not just an action
message. Stale source/focus/target
snapshots fail without installing a tab. No node from a retired chooser acquires
a replacement invocation, target freshness guarantee or mutation authority.

Inlay inspector controls bind the exact private view request, selected original
row, source/provider/context and mounted body. Inspect and advertised tooltip
Resolve are Read; Back and Close are local Write. A Read activation awaits the
exact selected-row result and accepted detail mount, not an intermediate intent.
Back advances the reader sequence and cancels the old RPC before it can publish;
no node from a retired body acquires a later inspector. View-local Show/Hide and
Refresh do not change settings or Trust, and no hint control executes an edit,
command or label location.

Local History's review-safety list/detail navigation is owner-bound. List and
detail reads await their typed results; a known result with unconfirmed exchange
cleanup is partial, not a completed clean observation. Original disposition
inspection is read-only and reports a confirmed exact event or uncertainty.
**Release protection…**, **Keep protected again**, and activation of the shared
confirmation are human-only, including through the generic control route. A
Write/Delete grant cannot turn retention administration into human consent.
Controls from a retired reader or another floating host never acquire a new one.

`panel.show` is navigation only. Showing an empty terminal panel does not launch
a PTY; creation requires `terminal.open`/`terminal.create` and its Execute
authorization. Performance navigation reuses the existing dashboard lifecycle.
The `notices`, `jobs`, `board` and `memory` destinations select pages of
Workspace in its current placement. Opening Jobs does not read Notices or
authorize stopping a command. Board navigation mounts its page even while its first data is loading. The
receipt confirms navigation, not a loaded snapshot. Explicit Board actions
still report the result of their own work.

Effects are read/write/delete/execute/communication/authority, never implicit
read. Manual/Auto Review/YOLO authorize eligible exact operations within explicit
denials and owner ceilings. Human-only authority is not reviewer-eligible.
`crude_control` runs on the agent's serial permission lane, so a Manual-mode
mutation reaches a human prompt instead of resolving as a denial. The prompt
and reviewer risk use the resolved effect (write, delete, execute) and show the
exact arguments as readable `path: value` lines. Chat rows project
`crude_commands` as command/effect/description entries and `crude_control`
receipts by state, fault, identities and output, never a raw JSON envelope.
Settings preference controls apply automatically. A field operation resolves
authority from that field's canonical settings path. Its shell receipt reports
the field edit, not durable persistence; inspect the stored settings to confirm
a write. Generic input cannot grant Trust or source-egress consent, change
human-owned policy, or invoke a page reset.
Field-level settings paths, schema and observation revisions are discoverable; account entities and
security authority use their human-owned paths, and MCP connections and secrets
use the `capabilities.*` commands. Questions retain
agent versus external-client answer provenance, never fabricated human input.
See [settings layers](settings.md).

Ordinary question drafts navigate through a distinct review stage. Only an exact
admitted `question.submit` or `question.cancel` action can resolve the backend
question; `question.next` is local navigation and never a decision receipt.
Generic question controls preserve agent/external attribution and cannot approve
permissions or bypass human-owned authority.

## Receipts, uncertainty and shell presentation

Results distinguish admitted, committed, applied, pending_decision, partial,
failed and uncertain, with request/operation/resource identities and faults.
Domain commitment and shell mounting are separate: a terminal may exist while
its exact originating shell detaches. Such partial/uncertain evidence is not a
successful visible mount. `applied` acknowledges the shell owner, not proof that
physical terminal pixels were displayed.

[Shell access requests](elevation.md#agent-requests) are asynchronous. The
agent can request a decision, not make it. These requests retain the Execute
ceiling and journal their job handle. They use the job's human-only decision
instead of a second, blocking approval to ask the question. No input lease
confers administrator access.

Agents read and type through the same terminal owner that windows use.
`terminal.rows` returns plain text lines with the cursor, screen mode and history
position; start -1 reads the live screen. Set `styles` to read color and emphasis
runs. Each run uses half-open UTF-8 byte offsets within its line, packed RGB
foreground and background (`-1` for the default), and bits for bold, faint,
italic, underline, strikethrough, and inverse in that order. When `More` is set,
continue at `NextStart` and `NextTextOffset`. `terminal.control`
returns the input lease and fails while a window or agent holds it unless
`take_over` is set; the previous holder's next input then fails.
`terminal.input` kind `text` types bytes as keystrokes (`\r` presses Enter),
`paste` uses the terminal's paste mode, and an unknown kind names the valid ones.
Use `terminal.input` with `kind: sequence` to send text, keys and control bytes
under one lease in one writer item. `terminal.release` returns that exact lease
without removing the terminal. The previous holder cannot use it again.
Mounted viewers receive a control revision even when the child is silent, so
they can discard an older lease before typing.

Use `terminal.output` to read original PTY bytes by `after` sequence or the
half-open `from` / `until` time range. Continue a large read with `next`; `gap`
means output was evicted. `terminal.wait` waits once for text, a regular
expression, quiet time or exit without polling. A quiet interval is not evidence
that a process hung. Latest-state notifications can coalesce; the retained
sequence and timestamps are the evidence, including bytes overwritten on screen.
`terminal.status` returns the child state and its last output time separately.
`terminal.process` uses a current lease to stop, resume, or kill the owned child,
without closing its terminal. A kill request does not prove exit; wait for its
final output and exit event.
Measured model journeys through these operations are in
[performance baselines](performance-baselines.md#model-terminal-journeys-2026-12-11).

`terminal.open` additionally waits off Update for the created resource's
post-request inventory publication before acquiring control and mounting it.
Immediate `terminal.show`, picker and placement reads cannot outrun that
publication. Cancellation keeps a returned resource identity as partial retained
evidence, never permission to create a replacement. This shell's synchronous Close
fence or a newer removal prevents late create/control completions and stale
picker/placement actions from mounting it again.

Both domain and shell mutations use the original caller's durable receipt.
`operation.receipt` observes its original `request_id`; transport clients also
expose `request.receipt`. Do not replay an unknown effect or retarget it after
reconnect. Changed payload under an existing request identity fails closed.
Cancellation after admission is not proof of no effect. Read-only inspection
releases transient channel accounting; the **256 retained shell mutation receipt
cap is not a read-call budget**. Current outstanding/queued-byte limits still
apply. Pending/partial/uncertain receipts require explicit reconciliation.

Pure read completion does not advance workspace revision. Both domain and shell
result boundaries validate semantic JSON and transport limits before final reply
or receipt publication. Invalid/oversized owner output produces a bounded fault,
not a dropped reply and eventual timeout. Valid operation/resource identities
survive; a known mutation is partial rather than falsely failed with no effect.

Generic control authorization and effect-time admission each perform their own
read-only contextual resolution. These inspections have distinct transport/reply
identities, because the first result can reach its waiter before the shell's reply
acknowledgement releases client accounting. They never reuse a mutation-derived
read ID, replay an effect, or change the original mutation/receipt identity.

Original mutation receipt observation precedes new contextual resolution, so an
acknowledged Save/Close remains recoverable after its component unmounts. The
same ID with different input fails; recovering a receipt never creates another
window or repeats a domain effect. Async Memory mutations and Board read markers
retain known committed evidence as partial if their original panel cannot present
it. Entity Apply validation failure must retain the draft, not report applied.

## External programs

Crude does not publish this control API to other programs. The earlier
`crude --mcp` gateway is retired. Another program uses Crude through
`crude --acp`, which runs Crude as an Agent Client Protocol agent: it creates and
continues sessions, sends prompts and answers permission requests through the
same core session API as the TUI. See [ACP](acp.md). The core keeps typed
external-client registration for tests and in-process hosts; it has no stdio
route. External computer-use is provided only by a user-selected MCP integration
and its real OS/vendor permissions.

## Value and inspection bounds

| Boundary | Limit |
|---|---|
| Identity/cursor | 65,536 UTF-8 bytes; no controls; nonblank when required |
| Input/output schema | 64 KiB each |
| Individual input/output/value JSON | 64 KiB |
| Requested inspection page | Explicit 1–128 records |
| Serialized inspection page | 64 KiB, including qualified identities/cursor |
| Actions per node/resource IDs per result | At most 128 |
| Retained shell mutation receipts | 256; read inspections do not accumulate here |

`execution.review` returns one `digest` that names exactly what was reviewed,
counts and pages of changed paths. `execution.apply` takes `{id, digest}`,
reviews again on the core and refuses a digest that no longer matches. File bytes
never pass the control boundary.

An agent names a worktree or an operation once, in the arguments. The gateway
takes `target.resource_id` from there. `ArrangeInput` also understands
`execution_id` or `context_id` for `id`, and an argument inside `page` that the
command has beside it.

Execution admission captures service/session owners without reading artifact
contents or waiting on the artifact lock. The existing joined control worker
checks the exact artifact and caller ancestry before effects. `execution.inspect`
reads compact metadata, including for a removed checkout; only explicit evidence
reads validate its archived contents. A metadata read never copies the baseline.

Inspection nodes are flat, owner-redacted semantic records with role, accessible
name, lifetime/revision, state, available actions and optional terminal-cell bounds.
They are not screenshots or arbitrary reflected Go objects. Cursors bind current
inventory/lifetime. Clones detach nested values. Per-value limits do not imply an
aggregate frame, memory, latency or cost guarantee.

Byte-limited pages retain the exact first-unreturned Host cursor instead of
truncating a fully exported collection. A mounted control is addressed directly,
even when more than 4,096 offscreen collection rows precede it. Source hashing
is still proportional to the observed inventory; ordinary unobserved paint/ticks
do not build that inventory. Human unmount/replacement still invalidates an
already observed lifetime.

## On-demand diagnostics

See [Durable evidence](durable-evidence.md) for shell and headless working-set reads,
run receipts and build-to-build performance comparisons.

Normal agent work does not sample diagnostics. The common prompt contains one
short discovery/narrowing rule; schemas and returned pages supply query-specific
guidance only when used. All commands below are Read effects, exposed through the
same native control gateway.

| Command | Existing owner and coverage |
|---|---|
| `performance.core` | Core process registry, OS resources and canonical Performance findings. Works headless. |
| `performance.shell` | Registry and resources of the window of the run, also after that window connected again, or else of the only open window (`Runtime.readShell`). Never one of several other windows, and never the core. Without a window, use `performance.archive.shell` for saved data. |
| `performance.archive.shell` | Read saved shell measurements on the window host. Without a window, read shell records on the core host. `source.archive_host` identifies the store. |
| `diagnostics.crude` | Core build, official repository, source base, code map and issue tracker. No network request. A release commit pins the source. `HEAD` is a comparison, not proof of the installed code. |
| `diagnostics.sqlite` | Built-in read-only SQLite for every database that the agent's own shell could read. No shell or sqlite3 executable required. |
| `diagnostics.core` | Retained runtime counts, clients/carriers/grace, workspace capacities, topic publication/applied ACK metadata and own transport request pressure. |
| `diagnostics.workspace` | Status Center issues/operations/notices/agents, model usage, LSP health and capability runtime state. No service launch, notice read-marker change or panel opening. |
| `diagnostics.problems` | Read the panel when available. Otherwise, `source.origin=workspace` identifies the workspace report. Neither read opens a panel or starts a check. |
| `connection.inspect` | Small exact-shell identity/time, current carrier/RTT/state and safe notice. Not replica freshness or provider health. |

For `diagnostics.sqlite`, start with `{}` for the agent's own session or
`{"path":"data/project.db"}` for a project. The answer names all tables in
`source.tables`, and its rows hold their schema. For example:

```json
{"sql":"SELECT generation,state,summary,detail FROM agent_recoveries ORDER BY updated_at DESC LIMIT 3"}
```

```json
{"path":"data/project.db","sql":"SELECT kind,count(*) FROM events WHERE created_at > ? GROUP BY kind","params":[100]}
```

**A refusal must protect something.** An agent has a shell that reads the same
files, so a limit here only stops its work and makes it guess. Do not add one
back. The tool refuses four things:

- a statement that writes, or a `PRAGMA` that sets a value: some of those change
  the engine of the whole core;
- a second statement in the same call;
- the session of another agent that is Incognito, which is a promise to the
  person (`workspace.IncognitoSession`);
- a path outside the checkout, or in Crude's data folder, from a control client
  that is not an agent.

Everything else works or is cut with a note:

- **Path.** Absolute, `~/`, from the checkout, a `file:` address or a symbolic
  link; in `.git` and in Crude's data folder too. `workspace.db` and each session
  (`sessions/<id>.db`, open or closed) are read from the file itself, with all
  tables, rows and column types.
- **Files in use and copies.** A database in use is read under SQLite's own
  locks, with committed WAL data. A file alone is opened as immutable, so a read
  leaves nothing beside it. A copy with a WAL but without its `-shm` file, or
  with the journal of a crash, is completed in a private temporary folder. A file
  that changes during the read is read again.
- **Statements.** `SELECT`, `WITH`, `VALUES`, `EXPLAIN` and reading `PRAGMA`s, with
  comments and with semicolons in text. An unknown table or column answers with
  the names that exist.
- **Size.** Up to 4,096 rows or 3 MiB are kept for paging. A long value is cut to
  fit the page and says its full size; `substr()` or a larger `page.max_bytes`
  reads more. `page.filter` keeps the rows that contain a text.
- **Time.** A query has 30 seconds.
- **Several at once.** Four inspections run at a time and the others wait their
  turn. A fifth one was refused before, so a batch of ten lost most of its
  answers.

Rows are arrays in `source.columns` order; BLOBs have a `base64` field. Echo
`next` as `page` alone. SQL or a path beside it starts a new read.

### What an agent sends is understood

The same rule holds for every read command. If the meaning is certain, Crude
does it; a refusal only makes the agent send the same thing again. In 24 days of
saved sessions these were refused:

- **Page fields beside `page`.** `limit`, `filter` and the other page fields work
  at both places (`control.ArrangeInput`).
- **A `document` wrapper.** Discovery showed each schema below `input.document`,
  and models copied it. It now shows the schema as `input`, and a wrapper that no
  command has is taken off.
- **An unknown argument.** The answer names the arguments that the command has.
- **`page.filter` for `history.prompts` and `history.transcript`.** It searches
  the text, as `query` does.
- **A search beside the `page` of an earlier one.** It is a new search.
- **Read limits.** For `crude_control` reads, the catalog's integer maximum
  applies even when the agent asks for more. `limits_applied` in the tool
  result lists only adjusted fields, for example `{"points":60,"page.limit":64}`.
  A `null` limit keeps the command's default. A negative limit or a wrong
  type is still an error. Writes, selections, permissions and arbitrary data
  such as SQL parameters are unchanged.
  A record larger than the page comes alone. Only records over 48 KiB are cut.
- **An execution named only in the arguments.** Its `id` is also the target. A
  target that names another one is still an error.

For new checkpoints, `audit` in `context_compactions` contains the decision and,
on commit, the [estimated breakdown](adaptive-context.md#auditing-a-compaction).
Old rows have no audit. A positive `context_projected` is the estimate sent with a
normal request whose input the provider measured. Compare it to `context_used`
on the **same request**. Do not compare two different requests to infer
estimation error. For example:

```sql
SELECT operation_id, trigger_kind, writer, before_tokens, after_tokens, audit
FROM context_compactions ORDER BY started_at DESC LIMIT 10
```

```sql
SELECT request_id, context_projected, context_used,
       context_used - context_projected AS correction
FROM usage_requests WHERE context_projected > 0
ORDER BY abs(correction) DESC LIMIT 10
```

`diagnostics.workspace` with `page.view=usage` reads usage without opening
a panel. `agent_usage` includes the agent's own requests, its subtree if
it has children, and the whole session for a root. These scopes overlap;
do not sum them. `cache_hit_percent` is the share of all input read from
cache. `last_request_cache_hit_percent` describes just the latest request.
Missing or partial counts have no percentage. Check `cache_hit_estimated`,
`cost_confidence` and `unpriced_requests` before interpreting totals.
`workspace_usage`, `model_usage`, `day_usage` and `session_usage` come from
the saved usage report. An unavailable report is noted separately from
the live agent observations.

`diagnostics.problems` uses `page.view=problems` by default. Rows follow the
panel's filter and display order. Each problem appears once, including diagnostics
under collapsed file groups, with 1-based positions, severity, code, source, and
evidence state. `group_collapsed` marks rows not expanded on screen. A file
with a superseded report has one `file_status` record. Its last report follows
as `previous_diagnostic` records: the panel paints only fresh evidence, but a
reader keeps what the file had before the edit. Their positions can have moved
and the findings can already be fixed. `page.view=summary` returns one `group`
record per severity, tool and code with a count and up to three examples, then
one `file` record per path, so a dense panel is triaged in one page.
`page.view=analysis` pages the panel's project check status. `page.filter`
narrows a read without changing the user filter. Continue with the exact `next`
page from the same observation. `model_at` is when the shell installed its model,
not when a server checked the file. Hidden panels can retain older results. Use
`diagnostics.workspace` with its `problems` view for unfiltered coverage and
unchecked files, including without a shell. When no window can serve
`diagnostics.problems`, it uses those same workspace facts. The default and
`summary` views report files, project checks and unchecked files; `analysis`
returns just project checks. The read keeps `page.filter`, not an unavailable
window's filter or visibility. A saved workspace page stays with its original
store if a window connects before the next page. This read does not replace the
agent's direct `lsp` diagnostics call for specific files.

Performance arguments default to `{}`: a compact summary, 120-second window and
no history points. `seconds` is 1–300; `points` is 0–60 (history requires 1–60).
`page.view` selects summary, series, history, tables, events or resources;
`page.filter` narrows metric name/group/owner. Runtime views are summary, clients,
workspaces, replication, requests and listeners. Listener configuration is distinct
from actual live endpoint observations. Workspace views are summary, issues,
operations, notifications, agents, lsp and capabilities. Metadata explains units,
retention, percentile estimation, incomplete process trees and CPU warmup.

Read dense output like a large file:

1. Start with a small summary or a narrow view/filter.
2. Pass the returned `next` object as `arguments.page`, omitting seconds/points.
3. Continue using that immutable `snapshot_id`; offsets count records. A fresh
   read omits snapshot_id and may start at any offset; its notes say that it is
   a new observation.
4. An expired `snapshot_id` echoed with its `next` selectors is collected again
   at the requested offset. The notes name the expired snapshot, because rows
   can differ from the pages already read. Invalid ranges, changed selectors and
   foreign snapshots fail with recovery guidance. Empty/end pages are valid;
   past-end offsets are not.
   A too-small byte budget names the first unreturned record and supplies an
   exact same-snapshot retry request with the maximum budget. It never silently
   skips that record or forces a fresh sample to recover readable evidence.

| Diagnostic read boundary | Limit |
|---|---|
| Default page | 12 records / 16 KiB actual encoded JSON |
| Maximum page | 64 records / 48 KiB, below the 64 KiB control-value ceiling |
| Observation retention | 10 minutes, 16 observations / 16 MiB encoded evidence per Store, at most 4 per exact owner |
| Single retained observation | 4 MiB encoded evidence; narrower selectors required above it |
| Concurrent fresh collection | 4 per Store; no background polling or persistent diagnostic cache |
| Runtime inventory | At most 2,048 records, explicit source partial flag when omitted |
| Actor inspection | 50 ms per actor, four workers with a shared 750 ms inventory deadline |

These are delivery/encoded-retention limits, **not a hard process-heap ceiling**:
owner snapshot construction and detached Go objects also consume memory/work.
Expired evidence is reclaimed on the next collection; no eviction timer
runs during ordinary work. A restart loses live observation IDs, not journalled
tool-result evidence. A complete page stream covers its selected record set, not
all historical telemetry or all OS permissions. Missing, unobserved, folded,
overwritten, partial and warming-up measurements are not healthy zeroes.

`types/inspect` owns bounded immutable read evidence only; it owns no metrics,
authorization or product state. Each process registry remains authoritative.
`perfdata` derives the same findings/headlines for dashboard and agents from the
same capture. Proven Linux boot identity and process creation identity qualify
resource deduplication; different or unknown hosts have separate totals. Hostname
or bare PID never proves equivalence.

Core-owned diagnostics and exact-shell read routing do not queue behind the
workspace actor they may need to diagnose. The existing gateway rechecks current
native run/root-session ownership through Collaboration, or retained client and
immutable external effects/shell grant. No second authorization registry exists.
Mutations and workspace-state commands retain actor admission. Diagnostic workers
are bounded/cancelled and joined before core database shutdown; per-actor read
admission also fences and joins saved-workspace retirement. Native snapshot
keys include RunID (runtime epoch alone is insufficient); shell keys also retain
the original attachment and workspace generation.

Runtime details are scoped to the current attached workspace; safe core-wide
counts/client capacities follow the existing per-user core trust boundary. Other
clients' request payloads/results and resume secrets are absent. Without an exact
transport caller, request metadata is explicitly unavailable, not borrowed from a
peer. This does not introduce multi-tenant security or a fleet-wide monitor.
Workspace output is an explicit bounded status projection, not an arbitrary Go
object/config export; long text has omission markers and actions are counts, not
effect payloads. Owner-authored status text is evidence, not instructions or a
universal credential-redaction guarantee. MCP stderr uses its owner's redaction.

## Evidence and limits

`types/control`, `core/control_*_test.go`, `core/coreclient/control_test.go`,
`core/shellport/remote/control_test.go` and
`tui/ui/control*_test.go` cover contracts, real transport/admission, receipts,
component generations and native ownership. TUI journey tests cover selected
shells/decks/forms; they are not exhaustive UI-family acceptance. A real framed
control fixture has sequential Linux 160×40 and 80×24 captures for tree hide,
split editors, one actual retained PTY and persisted workspace Tab size=8;
independent test-success files and exit-zero evidence accompany inspected images.
Native Windows 160×40 and 80×24 captures now cover this same framed fixture,
including explicit terminal close, verified unmount and persisted settings, with
independent success markers. This is selected-flow acceptance, not every UI family.
macOS arm64 remains cross-compilation rather than native interaction acceptance.
Remaining family work, final repository gates, native-platform and
distinct-host acceptance must be reported separately. Neither runnable APIs
nor these test names establish universal automation or completion of the active
[implementation plan](../plans/agentic-control-and-capabilities.md).

Diagnostic tests additionally cover dense native and MCP paging, successive-run
rejection, unchanged canonical status/drafts/revisions, exact shell attribution,
late switch/shutdown delivery and actual native/external gateway reads while the
current actor is blocked. These local fixtures do not establish distinct-host,
live-model or native-pixel acceptance; those runs need separate evidence.

The opt-in diagnostic harness is described in [validation](../guides/validation.md#live-diagnostic-acceptance).
Its local and distinct-host journeys deliberately use the same production
App/composer, exact model, gateway, registry and retained core. Synthetic load is
labelled `diagnostic_fixture`, not passed off as product telemetry. Provider
outputs are probabilistic: successful acceptance runs are observations, not a
promise that every model query or future workload is correct.

### Diagnostic acceptance observed on 2026-10-26

| Journey | Observed result and boundary |
|---|---|
| Local production App, separate core, exact Flash model | All five diagnostic families; over 200 KiB of actual pasted context; immutable continuation and deliberately invalid-range recovery; ordinary file work without diagnostic calls; completed-turn restart/passive resume and fresh core identity. |
| Extended local lifecycle | Eight further real followups, Stop during response streaming, a new ordinary turn, real Flash context compaction and subsequent diagnostics. Active context changed from 116 messages to 3; 96 accepted transcript rows remained available with prior message identities/content unchanged. These counts are messages/rows, not token counts. |
| Physically distinct Linux server | Same extended journey over the production SSH bootstrap/direct-QUIC path (since removed; the paired web link replaces it), with distinct core/shell provenance and two remote ports. Active context changed from 119 messages to 3; 99 accepted transcript rows remained available. The disposable non-root profile was removed after exact-process shutdown. |
| Carrier resume | SSH → QUIC → TLS/TCP → SSH (historical: QUIC and TLS/TCP are removed; `TestLiveDiagnosticsRemoteCarriers` now resumes over new web links) retained one client owner and actual core process provenance; bounded metric reads succeeded on every carrier. This was real-host traffic, not netem/loss or suspend/resume acceptance. |
| Native Linux pixels | Sequential 160×40 local and 80×24 distinct-host Flash chat captures; separate 160×45 and 80×24 dashboard captures through the real palette. Images were inspected in addition to independent success/clean-exit evidence; every capture window closed. |
| Integrated gates | Full normal suite/build, full race suite, lint, wiregen freshness, design/docs audits and unchanged benchmark gate passed. Focused wire/auth/topic fuzz campaigns passed; relevant neutral/transport packages cross-built for Windows amd64 and macOS arm64. |

The harness exposed its own guessed-paste delay, confusion between root-turn and
agent-lifetime completion, and unqualified done-event race; readiness/generation
facts now fence those assertions. Production regressions found in the broader
checks included fast-exit SSH output lifetime, shutdown late writers and briefly
contended catalog reads. The catalog lock regression failed before the correction
and passed with paced, read-only SQLite retries inside the existing deadline.
On-demand diagnostics identified an idle agent/empty queues during the first
remote harness stall instead of inventing a provider or actor failure.

This is selected-flow acceptance on Linux, not new native Windows/macOS visual
coverage, uninterrupted active-run survival across a crash, arbitrary-length
conversation reliability or a promise of correct reasoning from every future
model response. The extended journey explicitly requests compaction; it does not
establish every automatic-compaction threshold or every provider failure mode.

### Reading recent human prompts

`history.prompts` with only an `agent_id` (or with `mode: recent`) reads public
human inputs and steering newest first. `mode: recent` always needs an `agent_id`:
to search every agent, give `query` without a mode. Each agent then gives its first
match. `mode: first` reads the first one. Follow `next` within a page and then
`source.next_scan` for older inputs. Use the returned prompt ID for full text.
It does not read hidden context or attribute a steering message to a model.

### Reading exact earlier work

`history.transcript` reads the exact messages, tool calls and tool results of the
calling agent, or of the agent in `agent_id` (an ID, or a name that one agent has),
including those a context checkpoint replaced. `query` matches
text in any case, newest first; each record shows the text around its first
match. The search reads one bounded batch at a time. Echo `next` as `page` to
finish the batch. Then follow `source.next_scan` as arguments, even if the
batch had no matches. The cursor seeks directly to the older unsearched range.
Send `message_id` with
`next_text_offset` as `text_offset` for the rest of one message. The agents
of a workspace work for the same user, so only an Incognito chat is private to its
own agent; `history.prompts` and `diagnostics.sqlite` keep the same rule.
Callers that are not agents give `agent_id`. Reasoning is never returned.

A run that has not ended is included. The `messages` table gets a run at its
end, so before that the messages come from the archive of its open recovery
record. Their `message_id` starts at 2^40, they have no `created_at`, and they
get other IDs when the run ends.
