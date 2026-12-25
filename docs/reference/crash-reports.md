# Process crash reports

> Status: Current — process logs, portable diagnostics and synchronous crash evidence.

## Location and contents

Each normal interactive shell and `--core` process prepares its own private
report under `buildinfo.Home()/buildinfo.DataDir()/crashes/` before application
startup. With the default profile this is `~/.crude/crashes/`.
`CRUDE_HOME` and beta builds use their own data root. A remote or direct core
writes on the core host; the TUI writes on the client host.

Files are named `tui-<UTC time>-<PID>-<nonce>.log` and
`core-<UTC time>-<PID>-<nonce>.log`. They use exclusive creation and mode 0600
in a mode-0700 directory. Concurrent shells do not overwrite reports.
Headers record process role, start time, PID, release version, native build hash, source cohort
and Go/OS/architecture. Arguments, environment, credentials, session text and
editor contents are not collected. A panic's own message and stack can still
contain sensitive information; review a report before sharing it.

The file opens with `O_SYNC`; report writes bypass ordinary logging, queues and
UI/core actors. A recovered panic is also explicitly synced before cleanup.
The crash file remains available even if terminal restoration stalls.
Clean exit removes the header-only file. Existing crash reports are never
overwritten or automatically pruned. Expected errors, user cancellation and
recoverable agent/tool failures remain ordinary errors, not process crashes.

## Fatal output and terminal restoration

`runtime/debug.SetCrashOutput` directs unhandled panics in any goroutine and
Go runtime fatal output to the prepared file. All goroutine tracebacks are
enabled. The entry point's deferred `Report.Finish` records a panic before
rethrowing it and keeps runtime crash output installed during unwinding.
No buffered logger or graceful shutdown is needed to deliver that evidence.

Bubble Tea normally recovers its event-loop and command panics, so runtime
fatal capture alone cannot see them. Its narrow `WithPanicHandler` hook sends
the original value and stack to `crashlog.Recovered` before the framework
starts cancellation or terminal restoration. Restoration and `ErrProgramPanic`
still run; there is no duplicate model/command wrapper or swallowed panic.
The production TUI installs this hook. Crash capture setup failure reports a
startup warning on stderr rather than claiming that reports are enabled.

Read-only CLI helpers, `--version` and the MCP stdio server do not create
TUI crash reports. Their stdout contracts remain unchanged.

## Limits and validation

No in-process handler can produce a new stack after SIGKILL, a power failure,
an OS kill that runs no handler, or inaccessible/full storage. A header-only file
left by abrupt termination proves only that the process started; it does not
identify a failure cause. This is crash evidence, not session-data recovery or
a guarantee against hardware data loss.

`go test ./internal/crashlog -count=1` runs subprocess crashes for both roles: unwinding
panic, unrelated worker panic, unrecoverable runtime fatal error, recovered TUI
Update and command panics, and exit before cleanup. It checks actual disk bytes,
private permissions and clean-run cleanup. Race runs keep each installation in
its own process. Native Windows/macOS execution needs separate platform evidence.
`app.TestCoreFatalCrashReportAtCLIEntry` additionally starts a disposable core
through the production CLI and verifies a real SIGQUIT report on Unix.
It targets that exact child process, never the user's attached core.

## Process logs and portable reports

The profile's logs folder is the common entry point: core.log, per-process shell
logs, Linux window.log and installer update.log. A legacy core.log moves there
before its next core starts. Only the core lifetime owner can rotate it; a refused
second core cannot rename an active core's log. Process headers identify release,
native build, source cohort, platform, terminal and launcher. Lines include date,
time and timezone, and preserve readable non-ASCII text.

Process logging uses a bounded queue, never disk I/O on Update. Queue loss is
counted. Logs rotate with one previous segment and continue recording, rather than
stopping forever at a run cap. Shell pruning keeps the ten newest inactive logs
for up to fourteen days and never unlinks another live shell's evidence. Library
slog warnings use the same file instead of printing over the TUI. Warning/error
notices and issues record their owner and detail. Recovered panics retain their original stack in the
process log without stopping recoverable agent/tool work.

The logs must answer three questions: what did the user ask for, where did it
end, and why. Each has one owner:

| Line | Log | Meaning |
|---|---|---|
| `[ACTION] key\|palette\|menu\|view\|start-page id=…` | shell | The user ran this command. It names the command, never a prompt or path. |
| `[NOTICE] shown source=feedback` | shell | The short answer that the user saw, also when it is only information. |
| `[REQUEST] refused method=… fault=… message=…` | core | The core did not do a request, and why. |
| `[REQUEST] slow`, `slow_finished` | core | A request took more than 15 seconds, or 5 minutes when it waits for a model or a remote server. |
| `[MEMORY] low largest=… largest_mb=…` | core | The computer runs out of memory; the largest process of the core is named (Linux). |
| `[MEMORY] process_stopped_by_system` | core | The system stopped a process of the core for memory (Linux). |
| `[lsp] start_failed\|stopped_unexpectedly\|failed last_output=…` | core | A language server failed, with its last five output lines. |

`core/request_log.go` sees every request of every shell in one place, so a new
request needs no logging of its own. A reason inside a successful response counts
too: a result field with the name `Error` or `Fault`. Requests that succeed leave no
line. Cancelled requests and watches, which wait by design, are not failures.

A process log writes the first four copies of a line and then every power of two
with `repeated=N`. Lines that differ only in numbers are copies. A line starts again
after ten quiet minutes. Do not add a private limit for a line that repeats. Goroutine
dumps go to `core-stacks.log`, because a few of them pushed all other lines
out of core.log. Do not log success of internal steps, such as "allowed" or
"parsed", or the normal output of another program. The session log keeps one
line for each model call, tool call and decision, and moves to
`session.log.1` at 8 MB.

The existing one-second runtime sampler logs `runtime_pressure` in the shell
and core process logs at 512 goroutines or 512 MiB live after GC, then when
one count doubles. A low sample at least a minute after the last capture
rearms it. These thresholds only trigger evidence collection. They do not
limit workloads. Counts come first, followed by `runtime_pressure_stacks`:
the most frequent goroutine stack and the allocation site with the largest
sampled in-use byte count. Both use bounded runtime records without forcing
a collection. Heap samples can lag by two collections and are not RSS. A
missing or oversized profile is not proof of no leak. A stack is a lead to
reproduce, not an OS kill reason. `image_geometry` records changes to the
shell's cell pixel size and graphics protocol without the document contents.
Normal log rotation, queue loss and abrupt-exit limits still apply.

For a New Session problem, the shell log distinguishes the user's request
(`new_session_requested`) from dispatch (`open_requested`) and the reply
(`open_received` or `open_failed`). The reply records elapsed time and
whether the agent had reached the shell, or common reasons for refusal.
These entries omit prompts, paths and account identifiers.

A slow request also saves a bounded goroutine dump. Dumps are rate-limited to one per ten minutes. The watch
belongs to the command, not its carrier, and records final completion even after
reconnection. A tester need not kill the process with SIGQUIT to diagnose a hang.
Settings saves additionally log start, queue holder, elapsed outcome and failure.
Queued cancellation is exact; joined mutation results never confuse a cancellation
acknowledgement with proof that nothing was written. Failed saves retain the draft,
and save progress/results invalidate the owning Host and floating-window cache.

**Save Diagnostics Report** in the palette, or **crude --diagnostics-report**, saves
one private zip under the profile's reports folder. Start with `timeline.txt`: the
last 3,000 lines of all process logs in order of time, so an action of the user
stands beside the answer of the core. The zip gathers bounded tails of
process logs, recent crash reports, the three most recently active session logs,
a redacted settings snapshot, saved performance data and live goroutines when the
core answers. It never starts a core, uploads a report, or includes conversation
databases, full request dumps or project files. Missing core evidence is stated.
Credential fields, arbitrary executable inputs and URL queries are removed from
the settings snapshot. Logs, errors and crash text can still contain private data:
review the archive before sharing it. Report naming is collision-resistant.

**Report a bug** (the connection popover, the palette, or an agent's
`bug.report` draft) asks for a title, what happened and the steps. **Include
run logs** is off until the user turns it on. **Open on GitHub** opens the
repository's bug form filled in with that text and the Crude, core, OS and
terminal versions, without paths or account names. **Attach** offers **Add files…**
for one or several files and **Paste screenshot** for the current clipboard
image. Repeat to add more. Select a name under **Remove attachment** to remove
it. The draft keeps the selected bytes (64 MiB total), not references that
could change later. On **Open on GitHub**, Crude shows the files together in a
private temporary folder, including a copy of the diagnostics zip if requested.
The shell removes the temporary copies on exit. The original files and the saved
diagnostics zip stay in place. Review the files and drag them into GitHub's form;
Crude does not upload them or put selected filenames in the URL. A description too long for an
address goes on the clipboard. Over SSH, or when no browser opens, the link goes
on the clipboard and the draft stays open.

At startup, header-only crash files whose processes are demonstrably gone become
one process-log line each and are removed. This is abrupt-exit evidence, not a
crash diagnosis. Actual crash text, incomplete headers, live processes and
unknown process ownership are retained. Process-number reuse is checked against
creation time where the platform supplies it. The cleanup regression waits for
the recorder's completed header, not merely its filename, before stopping the
fixture process.

The Linux launcher gives Ghostty a private fontconfig cache, not the user's shared
cache. Crude retains the user's XDG cache environment and installed Persian/RTL
fonts. Font enumeration failures and failed terminal surfaces go to window.log;
a FontconfigNoMatch at startup gets one cache rebuild and retry. A surface failure
that exits zero is still reported as a failed window start. If discovery cannot
recover, the installer does not name an unresolvable font family. This works around
the upstream font enumerator failure; it does not modify the user's font cache.
