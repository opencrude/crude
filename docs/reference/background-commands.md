# Background Commands

> Status: Current reference — tracked command lifetime, termination, completion delivery and bounded output.

## Lifetime and termination

`workspace/commandrun` owns process launch, stop, settlement, and retained
output. Workspace and session code admit exact calls; `workspace/fileio` owns
files and does not launch agent commands.

- In the full chat view, the session's **Background jobs** table appears
  automatically between the conversation and the composer. The
  [compact view](chat-activity.md#compact-view) shows an icon with the
  count beside **Stop** instead, which opens and closes the same table. It shares the deck with settings, questions
  and approvals. An update does not take focus or change the selected panel.
- The footer groups unread notices, running jobs and live MCP connections
  with **Workspace**. Select the job count or use **Background Jobs** in the
  palette to open **Workspace → Jobs** without visiting Notices. This page
  uses the same table in the dock, a tab or a window. Its rows include other
  sessions, even when their chats are minimized. Each notice replaces only
  its own session's rows. Keep start order as jobs settle.
- Short tables keep whole rows and page by wheel, Page Up/Down, row navigation
  or the two arrows. The page range replaces the column headings. Select all
  includes the other pages of that table. Only running jobs count and offer
  **Stop**. Output and the conversation link stay available for 15 seconds
  after settlement. Esc clears selection first. In the session deck, Esc then
  returns focus to the composer and leaves the table visible. Closing Workspace
  or switching tabs does not stop jobs. **Stop** on the activity line acts on
  the agent run, not on a command row.
- A successful turn with live commands shows **Background** instead of a
  completion check. The terminal icon is steady: the agent can accept input
  and a command result can wake it. The last job restores the check only if
  no newer turn, stop or error has taken precedence. The shared status and
  chat activity update together, including on shells that reconnect.
- Termination captures the exact owning backend and the observed
  `commandrun.Ref` (handle, PID, start time), never the active session or a
  process-name search. Replaced, missing and settled references fail closed.
  Stopping one command must leave neighboring commands and the session usable.
- Command-tree lifetime owns all signals. Unix observes exit without reaping,
  cleans its process group while the leader still pins the identity, then reaps;
  Windows terminates its retained Job Object, never `taskkill /PID`. Completion,
  explicit stop and session shutdown cannot signal a settled/recycled identity.
- **Commands give way to Crude.** When builds fill every core, the window and the
  core get the CPU first (`yieldCPU`). It covers background and interactive
  commands, administrator commands, agent programs and their terminals, with
  every process that they start. Windows uses the *below normal* priority class,
  set while the command is still suspended. Linux and macOS add 10 to the nice
  value of the process group. Linux can also share the CPU between sessions, so a
  command with a terminal lowers its own session too. On a free computer a
  command is as fast as before. The person's own terminals, tool servers, notebooks
  and Git keep the normal priority. On Linux a command also stops before Crude
  when memory runs out (`yieldMemory`).
- A process that leaves the command's session (an AppImage FUSE daemon, a
  daemonizing server) is outside the owned tree and is never signalled, but it
  may inherit the output pipe. Waiting on that pipe is bounded by
  `exec.Cmd.WaitDelay` (one second) after the owned tree ends; a command whose
  leader succeeded still completes, and its output ends with a note that a
  detached process kept the pipe open. Settle, session close and core shutdown
  therefore never wait on processes Crude does not own.
- The deck leads with **Job**: a shell command or capability name, linked to its
  exact call. **Status** shows its state or activation phase and progress; a
  failure adds the first line of its error, which is its summary. Column widths
  are decided from all visible rows together, so every column has one width and
  one position for the whole table. Space goes, in order, to a short job name
  and every row's state, the agent on the Workspace page, the elapsed time,
  a recognizable job name, about 32 cells of status detail, the handle, and
  then to the full job name and status text. The time is whole or absent,
  never cut. When space is spare, a running job has room for `59m 59s` from
  its first second, so Output and Stop do not move while it counts. A time
  that outgrows its column lays the table out again. Short tables
  end at the last job. Output and Stop end at the right margin, below Stop of
  the activity strip. The job column takes all spare width, so a wide deck has
  no empty space beside the table.
  On small screens, tap the status to see the agent and job actions.
  Running commands, installation, verification, and tool discovery use the
  shared blinking activity dot. Only a download or a connection handshake
  shows the four-step arc. Both use the shell clock and keep the label in place.
  Only a download with a measured total shows a percentage and fill. The
  percentage has a fixed slot; the fill starts after the longest measured phase.
  A narrow row keeps the percentage before it drops the fill. Output and Stop share
  aligned columns across kinds; Stop is absent after settlement and uses its
  glyph on narrow decks. PID and exit code belong in the expanded evidence.
- **One agent command shell.** Settings › Agents › Main Agent › Command shell
  (`agents.shell`; empty is Auto) chooses the shell for every agent's
  commands: blocking, background, `exec_command` and sub-agents. Auto is the
  first installed of Git Bash → PowerShell 7 → Windows PowerShell → Command
  Prompt on Windows; Unix keeps its Bash preference. Like
  [Claude Code on Windows](https://code.claude.com/docs/en/setup#install-on-native-windows),
  Crude uses Git Bash when it is available and can run PowerShell without it.
  The shell for tool calls does not set the shell for examples in replies:
  use the shell the user names or the submitting shell's available launch
  evidence. Windows Terminal and desktop launchers alone do not identify a
  shell. Crude does not infer a preference from an installed executable, run
  login profiles to inspect them, or send executable paths to the model.
  WSL is never offered because it runs in a separate file system. `hostshell.ResolveAgent` resolves the choice for each command, so a
  settings change applies to the next command. A chosen shell that is not
  installed is never replaced: the command fails with the Settings path, and the
  prompt says commands cannot run. Windows discovery recognizes Git for Windows
  wrappers and its MinGW `git.exe` locations without using the WSL `bash.exe`.
  `commandrun` uses one `shellCommand` implementation to prepare all agent shell lines:
  - Git Bash on Windows runs the command from a temporary `.sh` file. Passing it
    with `-c` goes through the Windows command line, which the MSYS runtime
    re-parses: `a\b\\c` became `a\b\c` and a `sed 's/\\/\//g'` expression broke.
    The file keeps the command byte for byte. Other POSIX shells use `-c`.
    Login profiles may configure the environment but cannot redirect the
    requested execution directory. The shared launcher returns there after
    startup and fails before the command if it cannot enter it.
  - PowerShell runs a temporary UTF-8 `.ps1` file with `-NoLogo -NoProfile
    -NonInteractive -ExecutionPolicy Bypass -File`. `-Command` and
    `-EncodedCommand` write errors as CLIXML when output is redirected; the
    script's prologue turns off progress records and colors and its epilogue
    gives the exit status of the last statement (native exit code, or 1 for a
    failed cmdlet).
  - A capability activation is an admitted in-process job, not shell text. The
    MCP transport launches the exact registered executable and arguments.
  - `exec_command` may name another installed shell; `bash` on Windows is Git
    Bash, never the WSL launcher on PATH.
- Command Prompt agent commands run from a temporary `.cmd` file (cmd `/C`
  strips quotes unpredictably), but keep their command-line meaning:
  `windowsBatchScript` keeps `%NAME%` for defined variables (environment,
  cmd dynamic variables, `set` in the same script, `:~` and `:x=y` forms) and
  doubles every other `%`, so URLs (`%20`), format strings (`%H`) and loop
  variables (`%i`) survive the batch parser. A quoted argument that spans a line
  break is refused before anything runs: cmd.exe would run the remaining lines
  as separate commands. The tool result tells the model to write the script to
  a file in `CRUDE_TEMP_DIR`. The environment prompt states the same contract.
- Noninteractive Windows commands use `CREATE_NO_WINDOW` plus `HideWindow`;
  package managers such as WinGet must never attach to or paint into Crude's host
  console. Stdout/stderr is visible only through the captured tool/job result.
- `commandrun.RunOwnedCommand` is the non-shell invocation primitive for a caller
  that owns a specific installation process. It requires an absolute program
  and working directory, explicit environment and bounded output. Optional
  literal input uses stdin, not a shell or the terminal. Cancellation
  stops the retained tree and joins its leader. If an escaped process retains
  an output pipe, the result is uncertain even when the leader exits with an
  error. Failure to stop the retained tree is also uncertain. The caller must
  retain staged data in either case. This is not a sandbox: a process that
  detaches and closes its output cannot be detected by the pipe check. The
  primitive does not grant execution or configure network policy.
- **Every listed command has one supervisor** (`commandrun.Manager.supervise`),
  started in the same critical section that lists it. It alone waits for the
  tree, publishes the outcome and releases the command. Nothing that can fail
  runs between the two: a listed command without it can never end, ignores
  Stop and keeps the core from closing.
- **A stop has a deadline.** `Info.Stopping` is set when a stop is accepted.
  A second stop changes nothing. Stop already ends the whole tree by force, so
  there is no separate "force stop". When the system does not confirm the end
  in ten seconds (`stopWait`), the job settles as failed with an unknown
  outcome and says that a process can still run. Its handles stay open until
  the wait returns, but the session and the core can close.
- **Stop** answers at once: the row shows **Stopping** and its button turns
  off. The next snapshot from the core replaces that row. `kill_async_command`
  returns when the command ended, not when the stop was sent.
- A background command whose tree could not be stopped settles as failed with
  that error, even when cancellation or a timeout was requested. A stop request
  is not evidence that its process tree stopped.
- Unix interactive commands use a pollable PTY master. Closing it after the
  output grace period interrupts a pending read even if another process
  inherited the slave. It does not signal that other process.
- Interactive ConPTY commands explicitly invalidate their initial standard
  handles under `STARTF_USESTDHANDLES`, with inheritance disabled, so redirected
  host streams cannot replace the pseudoconsole's captured console streams.

## Activation jobs

The same manager tracks admitted skill and MCP activation. Activation work is
a background job from its first instant, like `async_execute_command`: the
handle is registered when the work is admitted and returned at once, so the
turn never waits on a download, an install or a server start, and the chat
shows no progress of its own. Work with nothing to wait for (an installed
skill's files, a server that is already connected) answers in the tool result
and starts no job. A task has an opaque identity rather than a fabricated PID
or exit code. Its handle, task identity and start instant fence Output, Stop
and semantic `job.stop`. Command jobs still require their process identity.
Output cursors, work retention, wait interruption and idle-agent delivery use
the ordinary command paths; the outcome names it a background job and carries
the activation result. The deck paints progress in the status column without
displacing either control. Only measured transfers have a determinate fill.
Phase changes and the final result are retained as output; animation does not
write the journal.

The job ends after activation, **not** when the connected server eventually
exits. Run-local authority is admitted in the foreground, never recreated on
background settlement. The MCP manager owns the live transport. Closing the
session cancels and joins its jobs; closing the viewer does neither.

## Reading and finding a command

The command text in each deck row is a native `ui.ActionLink`. Activation
resolves its exact process lifetime to the originating transcript call, opens
its disclosure (including a hidden activity-tree leaf), and places it near the
top of the owning conversation. Repeated activation never collapses it.
Expansion and the scroll anchor are committed together at the final render
width. Only that retained item is invalidated; no transcript regrouping or
second scroll model runs on each click.

Output opens the established floating `WindowFrame` and `shellterm` reader.
It displays live output with libghostty colors, carriage-return progress and
scrollback, not the bounded chat preview. The whole launch command opens the
stream like a command typed at a shell prompt: `$ ` before the first line and
`> ` before each continuation line, then the output. The window scrolls the
command and its output as one terminal. Control characters in the command show
as `�` and cannot act on the terminal. **Copy command** in the heading copies
the exact invocation from the open receipt.
If the process has not emitted output, the reader says so. It does not invent
progress or wait for the command to exit before displaying captured bytes.
The shell sizes the initial grid for the mounted output area, not the full
window. The heading does not push early output into scrollback.
Home/End and Page Up/Down read history; End follows new output. Selection/copy,
wheel scrolling and resize reuse the terminal view. The window stays inside
the viewport when the terminal shrinks. New output preserves a
historical viewport. Escape clears selection first, then closes the reader.
Closing the window never stops the command; Stop remains the explicit
process action in the deck. Typing and paste cannot write to a command viewer.
The window title shows completion, failure, a time limit or an unknown outcome.

The core installs a private read-only resource in `terminalruntime.Service`; it does not
create a PTY or a new command. Command output and status changes wake a bounded
64-KiB catch-up reader without changing the model's output cursor. The existing
acknowledged terminal topic owns pacing, incremental rows and reconnect.
Console-only readers wait for a write. While a reader is open, it also checks
the registered log files and labels each source as it switches. The original shell attachment owns each mirror and its
resize-only lease. Close cancels its reader; detach retires its resources;
workspace shutdown joins all readers. Late opens cannot revive detached owners.
At most eight viewers per attachment are retained; reaching the limit refuses a
new view instead of evicting another open window. Scrollback uses the existing
Terminal setting. The retained tool output remains unchanged beyond that display
history. Terminal query replies and OSC clipboard effects are inert in a viewer.

## Completion delivery and output

- A command belongs to its session manager from launch, even before a
  synchronous call becomes a background job. One worker delivers completed
  jobs to the observer in order. A stalled observer cannot leave one blocked
  delivery goroutine per process.
- Short streams stay in memory. Beyond the ordinary 32 KiB page, a private
  scratch file shared by the manager holds the original bytes. Unix unlinks
  it before writing; Windows deletes it on close. A read pins its ranges
  against reuse until it finishes. Cleanup recycles those ranges. The file
  grows with retained output, not with the size of one read. A write failure
  preserves the contiguous prefix, keeps draining the child and reports
  incomplete capture. Byte cursors and the inline excerpt do not change.

- Some programs answer with their exit code: `grep` without a match, `diff`,
  `test`, `systemctl is-active`. When such a program ended the line, the job is
  completed and keeps its code (`commandrun.answers`). A line that another
  command can have ended, or with `set -e` or `pipefail`, stays failed. Plan
  evidence still counts every code but 0 as a failed check.
- When the computer runs out of memory, Linux stops a command before Crude:
  commands, terminals and language servers get a higher `oom_score_adj`
  (`yieldMemory`). See [the unit of the core](core-client-protocol.md#the-unit-of-the-core).

- The core's canonical service-notice ingress records command operations and
  failure notifications before broadcasting presentation facts. A complete
  periodic command snapshot is an observation, not another failure. Shells only
  update their job panels; attaching, repainting or reconnecting cannot create
  new command notifications or reset their read/dismiss/resolved choices.
  An ordinary nonzero process exit stays in the job and command outcome; it is
  not a second IDE failure. Failures to run a job or verify its result keep an
  actionable notice with the job name and reason. A notice opens its live agent
  or offers to resume the saved session. When neither exists it does not offer
  an inspection action.
- Older generic “Background job failed” notices do not appear in Notices or
  contribute to its badge. The diagnostic history and the job result are kept.
  Reading, dismissing or resolving a notice does not change the time of its
  last occurrence.
- Command outcome identity includes the exact agent/session, handle, PID and
  start instant. Reusing a handle for a new process produces a new outcome.
  Repeating an already observed outcome leaves timestamps, occurrence counts and
  status revision unchanged. The existing StatusCenter rows retain this evidence;
  there is no second durable notification registry.
- Source observations last only while those jobs remain in the complete command
  inventory. Pruning display history cannot make a retained finished job create
  another outcome. Empty inventories and agent removal release observations.
  Agent-turn completion does not settle independently running background jobs;
  only their command manager owns that lifecycle.
- Attachment, saved-memory and response-continuation service feedback use the
  same canonical ingress, not one shared-history write per shell. Existing
  runtime EventIDs make identified replays inert. Actual unkeyed source events
  are recorded once at ingress, never from their presentation.

- Tracked background commands notify their owning agent when they complete,
  fail or time out on their own (`AsyncCommandManager.SetSettleObserver` →
  durable `command_outcome` collaboration event, admitted at a safe boundary or
  waking the idle agent). Bind the observer at launch, including before
  promotion. A result queued at Stop or delivered later from the cancelled
  run is [passive evidence](workspace-collaboration.md#stop-and-idle-delivery),
  not a request to resume. Never make agents poll or `wait` for completion.
  Explicit kills, exits already returned inline or by an exec-session call, and
  `RetainSettled` output retention are not reported again.
- `exec_command` registers the same completion observer before returning a
  running session. An empty or omitted `chars` in `write_stdin` takes an
  immediate snapshot of new bytes, even with a long `yield_time_ms`. It
  never waits for process exit, another input call or event publication.
  Cancelling that read cannot stop the process. The native output cursor,
  explicit byte-page cursor and viewer remain independent. Output alone
  does not send a model request for every write.
- The initial launch and a real input write still have a bounded response
  wait. Human steering and manual compaction return a running handle early,
  but not before the command has run for two seconds: a command that ends
  sooner returns its whole result. The same applies to `execute_command`.
  Cancelling an active launch or write still stops its exact process tree.
  Publication and an inline exit share one claim, including a fast exit
  during promotion. The agent can continue work or go idle without polling.
  Plan investigations treat Ctrl+C as an exact stop request, not stdin or
  proof of process exit.
- Initial results and later settlements carry the same process lifetime ID
  (PID plus start instant). The transcript joins a settlement to that exact
  originating call and keeps both results in disclosure. A reused handle never
  joins different processes; journal delivery and read cursors are unchanged.
  Timeout, cancellation and unverified process-tree shutdown are typed facts,
  not guesses from an error string.
- Command outcomes carry typed immutable command evidence through the journal,
  live conversation and SQLite display snapshots. Their chat projection shares
  ordinary tool title ink/disclosure and normal background, with a static title
  and no output teaser. Settlement captures the same head/tail byte-bounded
  excerpt as synchronous execution without consuming either model output cursor.
  It survives journal/SQLite hydration even if the agent never reads the job.
- The delivery body the agent reads includes complete output up to 16 KiB, as
  a synchronous result shows it, so a short result ("DONE", a test summary)
  needs no `read_async_output` turn. Longer or partial output keeps the status
  and the exact read cursor; the typed excerpt beside the body is unchanged.
  Expansion exposes every retained excerpt row and exact command/exit/time/range
  evidence; omitted bytes are explicit, not invented empty output.
  Never paint model-facing completion guidance as an oversized peer-message card
  or recover status by parsing its prose.
- [Context handoffs](adaptive-context.md#continuity-handoff) repeat only
  commands that can still need attention. Finished jobs with fully delivered
  output stay in the command manager and transcript, not in a growing list of
  scripts in every model request. A tail read does not advance the cursor.
- `workspace/tempfiles` owns the life of temporary folders. A restart, a
  stopped agent and a crash remove nothing. A folder in use is claimed and
  never goes. An unused one stays for 3 days at least. After that it goes when
  it is 14 days old, or when all such folders of the workspace hold more than
  4 GB: the longest unused go first. A session without a database has 3 days. A finished
  sub-agent counts from its own last use, also while its parent works. The core
  sweeps two minutes after a workspace opens and then every six hours. A folder
  is moved out in one step before it is deleted, so an agent has all of its
  files or none, and an interrupted deletion ends in the next sweep. **Remove…**
  in the Workspace panel uses the same owner.
- Every session publishes one stable session-owned cross-platform
  `<temporary_directory>` and exports it as `CRUDE_TEMP_DIR` to commands. Use it
  for noisy logs and transient artifacts. `read_async_output` returns bounded
  raw-byte pages (32 KiB default, 64 KiB maximum) with an explicit next/total
  cursor; large completed synchronous output is a bounded head/tail excerpt plus
  a retained handle. Never restore an unbounded model-visible output read.
- `tail: true` reads the latest bounded page; use its `next_byte` as `since_byte`
  on the next read to follow new output. Use `since_byte: 0` to read from the
  beginning. Both modes use the manager's same retained stream; it never
  opens paths provided in arguments, commands or output. Stdout and stderr
  share one pipe and appear in the order their bytes reach it. A program
  can buffer writes before they reach the pipe. Output redirected to a file
  has its own byte cursor. To show that output in Background Jobs:
  - Pass `log_files` to `async_execute_command`, for example `["build.log"]`.
    Crude creates those files in the job's `CRUDE_JOB_LOG_DIR`. Write or append
    to them instead of replacing their names with other files. The monitored
    files also work with program logging and cross-shell launchers; translate
    the job directory when entering WSL from Windows (`WSLENV` with `/p`).
  - Select **Output** in Background Jobs. Console and registered logs appear
    together, with source labels. Crude follows the original file descriptors,
    never filenames guessed from scripts or printed by a process. Only up to
    four simple file names are accepted; paths and duplicates are refused.
    Each file is read in its own byte order, up to the size seen at job exit.
  - To page a registered file from an agent, use `read_async_output` with
    `log_file` set to its declared name. A cursor for one source is not a
    cursor for any other. Files not declared for the job are not monitored.
- `types/command.Result` is the shared command-tool result envelope, consumed by
  one tool-layer decoder for live, batch-child and resumed display. Captured bytes
  are not normalized at process read time: byte cursors address raw bytes, while
  display consumes ANSI sequences and projects progress/whitespace safely. Binary
  pages retain exact base64 bytes on the wire and render as labelled hex evidence.
  Valid UTF-8 remains text, including control-heavy output. The collaboration
  journal budgets JSON escape expansion at publication, without changing command
  output or its model-facing representation.
  Retained handles address the current process manager only; after a core restart,
  the journalled bounded excerpts remain, but omitted bytes are not recoverable
  through a former live handle. No unbounded log is silently persisted.

## Output boundary decision (2026-10-20)

Capture owns raw bytes and byte cursors; tool results own explicit process and
retrieval facts; the journal owns serialized storage bounds; the TUI owns safe,
themed text and reversible disclosure. UI expansion never consumes a model cursor
or changes provider messages. Do not encode valid UTF-8 merely to fit a storage
limit, infer success from printed text, or normalize captured output for painting.

Primary-source comparisons do not establish one universal result format:

- [Codex](https://github.com/openai/codex/blob/e18a20d6eb6f5ede32a69fb56e3fe276d5e9d914/codex-rs/core/src/tools/context.rs)
  sends ordinary exec responses as a metadata header plus truncated text; its
  code-mode result is structured JSON.
- [OpenCode](https://github.com/anomalyco/opencode/blob/d30e990c69efd8a954413a724b35c5a27462f320/packages/core/src/tool/plugin/shell.ts)
  separates structured shell facts from text content and automatic background
  completion notices.
- [Gemini CLI](https://github.com/google-gemini/gemini-cli/blob/76e4d7c046c7dab5727787da378b9c06bf0948cf/packages/core/src/tools/shell.ts)
  separates `llmContent` from `returnDisplay`; its process service also has an
  ANSI/terminal projection. [pi](https://github.com/badlogic/pi-mono/blob/1d01b3b1f8de2e67a3a1c1694b14c984e4edd156/packages/coding-agent/src/core/tools/bash.ts)
  returns bounded text and retains full oversized output in a file.

Sixty controlled real-provider trials compared the previous JSON result,
UTF-8-preserving JSON and a literal-text wrapper: two models × three formats ×
five cases × two repeats. Cases covered failure versus command-printed JSON,
control-heavy text, status-only output, paging and mixed calls. DeepSeek
`deepseek/deepseek-v4.1-flash` passed 8/10 with the previous encoding (both
control-heavy trials misread `quota` as `quot;`), and 10/10 in each text-preserving
variant. `gpt-6.1-sol` passed 10/10 in all three. This small diagnostic experiment
supports removing the unnecessary encoding, not a general model-quality claim
or a format rewrite. The working JSON envelope and execution contracts remain.

Real-process before/after acceptance used separate temporary profiles and the
same deterministic provider schedule: 12 command effects, seven provider requests,
and 11 checks covering ordinary success/failure/empty/binary output, native
truncation and omitted-byte reads, provider multi-calls, mixed parallel batches,
pipe/PTY input, async status/pages, kill/timeout, missing owners, 30-second
promotion, automatic completion and passive SQLite resume without replay. Both
builds passed; the intended backend difference was control-heavy UTF-8 remaining
text. Eight additional real-model trials replayed exact ordinary/failure/native
results captured from those product runs: both models answered every changed-build
trial correctly (four total); the baseline had three correct answers and one
empty DeepSeek response. These small samples are not a latency or quality guarantee.
Desktop and constrained sequential captures separately exercised title-only rows,
real-click disclosure, hydration and dark/light themed body ink.
A separate real-shell Cancel Agent journey stopped concurrent ordinary/native
commands, verified both partial outputs in the next provider request, and ran a
follow-up command without replaying either stopped effect.
