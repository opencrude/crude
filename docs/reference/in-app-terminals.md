# In-app terminals

> Status: Current reference for the in-app terminal (libghostty-vt PTY engine).

When a child exits, its terminal can still show the last screen and history.
The input writer retires at exit. A retained terminal no longer accepts keys.

Crude embeds a terminal multiplexer in the TUI. Each session is a PTY whose
environment is pinned to **Ghostty 1.3.0** (`terminalvt.PinnedGhosttyVersion`,
`TERM=xterm-ghostty`). The renderer identifies itself as `TERM_PROGRAM=crude`,
not Ghostty. Emulation is **libghostty-vt** at the commit in
`third_party/libghostty-vt/GHOSTTY_PIN`, linked through a narrow presentation-neutral cgo adapter in `internal/terminalvt/`.
`CGO_ENABLED=0` builds compile a stub that returns an error from
`terminalvt.New`; they do not keep a hand-written parser.

On Unix, terminals and interactive commands share the same pollable PTY
setup. Resizing through the raw connection keeps the master nonblocking.
An explicit close can interrupt its reader even when a detached process
still has the slave open.

Crude uses Go 1.27.4 and retains its local cgo adapter. The toolchain upgrade
does not change the pinned native library or adopt `go.mitchellh.com/libghostty`.

Bootstrap: `scripts/bootstrap_libghostty.sh` (Zig 0.16.x under `~/tools`,
`tic` from ncurses-bin on Linux). On macOS the script builds the native
archive without an XCFramework and reuses the pinned terminfo. Xcode Command
Line Tools suffice; the VT library does not render through Metal.

## Terminfo runtime contract

Advertising `TERM=xterm-ghostty` requires a resolvable terminfo entry in
every child. The pinned entry is generated from the `GHOSTTY_PIN` commit,
compiled with `tic -x`, committed under `internal/terminalvt/terminfo/`, and embedded via
`internal/terminalvt/ghostty_terminfo.go`. At PTY start:

1. `terminalruntime.TerminfoDir()` materializes the compiled entry at
   `~/.crude/terminfo/x/xterm-ghostty`. On macOS it also writes
   `78/xterm-ghostty` for Apple's ncurses. `CRUDE_TERMINFO_DIR` overrides both.
2. `PTYEnviron` sets `TERMINFO` to that directory.
3. A root shell cannot rely on that directory. Some systems, such as Arch
   Linux, build ncurses with `--disable-root-environ`, which ignores `TERMINFO`
   for root, and `sudo` removes it for the account that it starts. When the
   system database has no Ghostty entry, a shell that root starts gets
   `TERM=xterm-256color`.

Guarded by `TestTerminfoDirMaterializesPinnedEntry` and
`TestPTYChildResolvesPinnedTerminfo` (real PTY child: `tput colors` = 256,
`infocmp -x "$TERM"` succeeds). Never advertise the Ghostty TERM
without this database: child rc scripts break (`tput colors` returns empty).

## Terminal capabilities

| Capability | Mechanism |
|------------|-----------|
| Key encoding | Ghostty key encoder (application cursor/keypad, Kitty flags incl. release events, modifyOtherKeys) |
| Paste | `EncodePaste` — bracketed-paste wrapping + unsafe-control sanitization per DEC 2004 |
| Mouse reporting | Ghostty mouse encoder when the child enables tracking (X10/normal/button/any, SGR/URXVT/UTF-8) |
| Shift override | Shift+click/drag bypasses tracking for selection (standard escape hatch) |
| Selection | Client-local `termview` click/drag, double-click word and triple-click line; shared selection colors keep readable child ink and atomic wide glyphs, resolving child reverse/faint before selection |
| Copy | Explicit only: `Ctrl+Shift+C` or menu Copy (and Ctrl+C with a selection where Windows terminals copy). Selecting never writes the clipboard; the selection stays until the next input. `Ctrl+Shift+A` selects all; client-local extraction uses projected soft-wrap metadata to unwrap and trim text |
| Paste | `Ctrl+Shift+V`, `Shift+Insert`, `Cmd+V` and bracketed paste; Ctrl+V only where Windows terminals paste with it (`shellterm.IsPasteChord`). Elsewhere Ctrl+V is the child's literal-next key |
| Control keys | A focused dock/window PTY owns Ctrl+C/D/Z/\\/S/Q/V and application bindings before shell selection handling. Ctrl+C is child input (on Windows only without a selection); explicit Ctrl+Shift+C is copy-only even without a selection. Exact Shift-only history chords are local; extra modifiers pass through. |
| OSC 52 clipboard | Child writes become an offer, never an automatic system-clipboard write; the controlling shell exposes **Copy offered text** in the terminal menu. Clipboard reads are ignored |
| Scrollback | Wheel scrolls viewport; `Shift+PgUp/PgDn/Home/End` on the primary screen; typing/paste snaps to bottom; right-edge scrollbar overlay while scrolled |
| Alt screen wheel | No tracking + alternate screen → wheel sends arrow keys (3×), like Ghostty's alternate-scroll |
| Focus reporting | DEC mode 1004 → CSI I/O on real pane-focus transitions (`syncTerminalFocusReports` sweep, idempotent) |
| Cursor styles | DECSCUSR requests normalize to the shared reverse-video block geometry; embedded applications retain blink/steady timing while focused. An unfocused pane or blurred terminal paints no caret |
| Synchronized output | DEC 2026 holds one completed active-grid render state (cells, wraps, cursor and visual metadata) until reset, resize or a one-second broken-client timeout; parsing and query replies continue |
| Bell | BEL flags an unfocused dock tab or adds a `•` icon to an unfocused floating `WindowFrame`; focusing the terminal clears it |
| OSC titles | Collected after Feed as application metadata; never replace the terminal's numbered or user-chosen name |
| OSC 7 pwd | Updates `terminalruntime.Info.CWD` (file:// URL parsed to a path) |
| Query replies | Only `terminalruntime.Service` enqueues DA/DSR/XTVERSION/size replies on the async `ptyWriter`; clients receive no reply bytes and cannot answer twice |

All libghostty effect callbacks (title, bell, pwd, clipboard) are collected
during `vt_write` and flushed after the C call returns — handlers must never
re-enter libghostty mid-parse.

The key adapter supplies printable pre-Control UTF-8, logical key and unshifted
codepoint to Ghostty; it must not erase modified printable text or manufacture
C0 bytes as a second encoder. Ghostty owns fixterms disambiguation (Ctrl+I/M/[
are distinct from physical Tab/Enter/Escape), Kitty flags and modifyOtherKeys.
Shifted ASCII symbols preserve their logical text and map to the matching key.

The PTY/child owns the resulting meaning: Unix ISIG/canonical/IXON modes provide
interrupt, suspend, quit, EOF and flow control; Windows ConPTY provides console
interrupts with processed input, while Ctrl+D/Z and other controls remain
application-specific. Raw-mode children receive bytes, not forced host signals.
Native re-exec fixtures exercise ConPTY interrupt delivery and raw control bytes
through real App key dispatch in dock and floating placement. Linux/macOS builds
share the adapter and have the same native fixture; cross-builds alone are not
native Unix signal acceptance.

Windows detached-core startup clears the Ctrl+C-ignore policy inherited from
`CREATE_NEW_PROCESS_GROUP` before creating any PTY children; it does not attach
to a shell console or sacrifice core independence. A detached-core RPC
regression re-executes a native foreground child in ConPTY, waits for its
ready marker in the projected grid, and requires Windows' Ctrl+C exit status.
The child leaves the default console handler in place. Shell startup is
tested separately from interrupt delivery.
The shared launcher in `internal/conpty` sets `STARTF_USESTDHANDLES` with `INVALID_HANDLE_VALUE` for
all three streams and disable general handle inheritance. This lets ConPTY supply
console handles instead of Windows duplicating redirected host streams, including
the detached core's log and a test runner's output pipes. Embedded terminals,
interactive command tools, and the demo recorder use this launcher. The command
tool passes the same environment in pipe and ConPTY modes. See the
[Windows Terminal discussion](https://github.com/microsoft/terminal/discussions/15814)
and [Vim's same-path correction](https://github.com/vim/vim/pull/19589).
The host ends of the ConPTY pipes are asynchronous, as in Windows Terminal, and
the pipes have no name. A synchronous end holds one thread for each silent
terminal. Windows cancels a request on the thread that started it: when that
thread waits in such a read, `CancelIoEx` does not return, and an unrelated close
hangs until the terminal writes ([explanation](https://www.ntkernel.com/a-rare-cancelioex-hang-in-go-on-windows/),
[Go issue](https://github.com/golang/go/issues/64482)).
ConPTY's process waiter closes the pseudoconsole exactly once on natural exit
while the reader drains final output. Only after EOF and parsing does the
manager publish exited state. Natural completion and interruption therefore do
not leave a finished process labelled running. Resize rejects a closing console;
potentially blocking pseudoconsole close holds neither parser nor resize locks.
On explicit terminal removal or failed launch, Crude drains the pipe directly
without a parser. Closing the pipe instead can hang on older Windows versions.

## Read-only command output

The Background jobs **Output** button reuses this engine, terminal grid topic,
row reader and floating screen. Its private resource has no PTY and no input
sink; the owner lease allows resize only. It is not listed as an interactive
terminal. Local selection and reader keys remain available after completion.
The launch command starts the same terminal stream as the output. It does not
have a separate viewport or scrollbar. **Copy command** uses the exact launch
text, even after earlier rows leave terminal scrollback.
See [background command viewers](background-commands.md#reading-and-finding-a-command)
for lifetime, history and process-control boundaries.

## Shell selection

Settings › Terminal (application, with field-level workspace overrides) owns the
shell, arguments, login-shell flag, extra environment, scrollback and where new
terminals open. The core resolves the launch in `terminalruntime.Manager.CreatePrepared`
from the effective settings it was given (`Workspace.applySettingsProjection` →
`terminalruntime.Manager.SetSettings`); shells never send a command for an ordinary new
terminal, and `startTerminalIO` receives an explicit command, arguments and
environment with no fallback of its own.

`hostshell` searches the core's machine (another computer over a paired connection)
and returns shells in **Auto** preference order. The executable search and
the new PTY use the same base environment: the latest same-host attachment
for this workspace, or the core process if there is none. The shell client
does not search its own disk. Agent commands use the same discovery rules
with the core process environment and their own Auto order (see
[background commands](background-commands.md)):

| Platform | Auto order | Also offered |
|---|---|---|
| Windows | PowerShell 7 (`pwsh`, PATH or Program Files) → Windows PowerShell 5.1 → Command Prompt (`%ComSpec%`) | Git Bash (located from its install or `git.exe`, never PATH `bash.exe`, which is the WSL launcher), WSL |
| macOS | `$SHELL` → zsh → bash → fish → sh | |
| Linux/other Unix | `$SHELL` → bash → zsh → fish → sh | |

The typed settings fetch and the Settings topic include `TerminalShells` and
`AgentShells` as separate observations, never persisted settings. The same
resolver supplies launch and the preview. Host searches run on the settings
worker, not on the actor or UI thread, and reuse a short-lived inventory for
each search environment. Changing the local attachment's search inputs
invalidates that inventory immediately and publishes current choices to
connected forms. Opening Settings and saving preferences refresh the existing
topic; there is no background polling for installations. Open dropdowns keep
their draft and filter while the options and command help update in place.
After Save or a page reset, the form rebases on the committed preferences
with both shell observations still attached; they are not part of any edit.

Auto names its target (`Auto (PowerShell 7)`) and the Command field previews the
resolved executable. A selected shell that is not installed, for example a
choice synced from another machine, stays visible as `zsh (not installed)`.
Starting a terminal fails with the next step, not a substitute shell. Custom
requires a command; a command name is looked up on the final PTY `PATH`, and a
full path pins that installation. Login shell **On** adds each shell's own
login arguments (`-l`, Git Bash `--login -i`); user arguments follow. **Auto**
(absent) adds them only when the core has no environment from an attaching
shell; that environment is already initialized, and a login profile could
rebuild `PATH`.

A new process sees an executable replaced at the same path. If an upgrade
changes `PATH` instead, start a new local Crude attachment from the updated
environment; the retained core does not rewrite its process environment.
Running terminals keep the executable and environment they started with.
`TestTerminalReattachUsesNewShellPathWithoutRebindingExistingPTY` exercises
the PATH change and the retained binding through native PTYs with two
controlled installation roots.
`TestSettingsShellDiscoveryTracksLocalAttachOnTheExistingTopic` and
`TestConnectedSettingsShellDiscoveryKeepsOpenDraftAndSave` exercise the typed
fetch, peer publication, retained dropdown, and sparse save without reopening.

### Terminal environment

A new terminal starts from the environment of the most recent shell that
attached to this workspace from the same computer (`AttachRequest.Environment`,
bounded, held only in memory, never persisted, logged or shown in diagnostics).
A remote shell sends none, and detaching keeps the last environment. Without
one the core's own environment is the base, as before. Then the PTY adjustments
apply, then `terminal.environment`, whose values expand `${env:NAME}` against
the base (an unknown name is empty) and `${workspaceFolder}` to the workspace
root, in one pass, as VS Code's `terminal.integrated.env.*` does. Crude does not
activate environments by language; the workspace Errand sets
`terminal.environment` for a project environment when the user agrees. Agent
commands, language servers and MCP servers still start from the core's
environment.

## PTY input and size contracts

Floating terminal and command-output windows mount at their final body size.
They do not use the height-reveal animation: its intermediate rows would resize
the engine and push initial output into history before the first readable frame.
Ordinary pointer resize still uses the shared acknowledged sizing path.

PTY stdin is serialized by one dedicated `ptyWriter` goroutine. Its queue is
bounded at 1 MiB: a write that cannot fit in full returns
`workspace.ErrTerminalBackpressure`, reports zero accepted bytes, and leaves
the existing queue unchanged. Queue overflow must never return success while
discarding the new bytes. A later write also surfaces a retained asynchronous
sink error instead of silently accepting more input. The viewmodel reports
manager write and resize failures in the status bar.

`workspace.NormalizeTerminalSize` is the single grid-size contract for both
libghostty and the PTY: at least 8 columns by 2 rows. Tiny screen layouts send
that same normalized size to both sides; they must never leave a 2×1 emulator
attached to an 8×2 PTY. The PTY resize is attempted first; on failure the
emulator keeps its previous grid and the next layout retries rather than
committing a desynchronized size.

Windows ConPTY redraws its live grid after resize. It cannot pull older rows
out of Crude's scrollback. For native Windows PTYs, Ghostty therefore keeps
older rows in history and adds blank rows **below** the live grid when the pane
grows. Those rows are screen space, not scrollback. Before every resize the
adapter releases the history pins from the previous geometry. A pin on a
blank last row would stop Ghostty from trimming it on shrink and create false
scrollback. Unix PTYs and read-only command mirrors still use Ghostty's normal
reflow, including when a pane grows taller and narrower at the same time.
The [native dependency notes](../../third_party/libghostty-vt/CRUDE.md) list the
upstream fixes. The native runtime gate checks both the engine and a live
ConPTY across grow and shrink.

`terminalruntime.Service` is installed on an empty manager before PTY creation.
Its prepared-create hook installs the sole engine before the first output read.
PTY bytes enter this service even without a mounted screen; downstream readers
receive bounded detached rows, not raw output. There is no shell startup parser
or second query-reply source.

A connected create RPC returns the retained resource identity, not proof that its
independent inventory publication has reached the shell. Interactive creation
uses the shell-owned cancellable I/O lifetime and `TerminalInventoryBarrier` to
wait off Update for a post-request inventory to be applied before acquiring
control and mounting. The existing topic installer is still the only replica
writer; neither a private receipt nor another list fetch fills the gap. Direct
SDK creation remains usable without a mounted UI, and synchronous local
managers need no barrier. Immediate hide/show, dock/float and picker reads then
observe the same inventory. Cancellation preserves the created resource rather
than recreating it. This shell's synchronous Close fence also excludes the ID
from picker/placement and late create/control completions while canonical removal
is still in flight; a newer removal likewise prevents a delayed result remounting
the terminal.

Input and resize require the exact `TerminalLease`: terminal ID, client ID,
attachment epoch and lease generation. A second controller cannot silently steal
it; release/detach invalidates only the exact owner. One control clock per
service advances on every grant, takeover, release and detach of a holder; a
grant's generation is that clock value, and each projection carries the
latest value as its control revision. A shell whose lease generation is below
the revision knows its control ended, even when no new controller follows.
Viewers may read rows and select/scroll locally without input authority.

`terminal.control` has three claim strengths (`workspace.TerminalClaim`).
`ClaimFree` (a shell mounts a terminal) succeeds only without a controller, so
a brief network loss never moves control and a resumed session keeps its
retained input. `ClaimFromAbsent` (keys typed into a viewer) also replaces a
controller whose session lost its carrier and waits for the reconnect grace;
only the core knows carriers. `ClaimTakeOver` (menu **Take input control**)
replaces any controller; the previous controller's next input fails with the
typed `terminal_control` fault and its shell explains how to take control
back. A viewer screen keeps keys and pastes typed before control arrives
(bounded to 256), asks once, and sends them in order when control arrives; a
refusal drops them with one notice. A stronger pending claim decides over a
weaker refusal.

If another window or agent holds control, a new claim reports that conflict,
not a stale input lease. The caller must choose whether to request takeover.

## Reattach and retained buffers

Closing a Crude window never loses a terminal or its text: the core keeps the
PTY, the engine and its scrollback. Every shell that shows a terminal (mounted
by Alt+F12, the panel, the picker, a tab or a window) reads its live tail
itself, because a silent shell at its prompt produces no output that would
start a stream. When a shell shows no terminal yet, Alt+F12 and the panel
toggle bring back every retained terminal as dock tabs and focus the last one
used here, else the newest. The workspace row's **Open terminals** menu
focuses a specific retained terminal or shows all listed terminals. It never
starts a replacement for a terminal that exited or takes over a peer's input.
Several windows may show the same terminal at once
(`TestConnectedReattachedShellShowsRetainedTerminalBufferAndTypesAtOnce`,
`TestConnectedReattachedShellRestoresEveryRetainedTerminal`,
`TestConnectedPeerWindowsShareTerminalBufferAndHandOverControlExplicitly`).
For the local/test adapter, the shell's terminal feature admits
key/paste/focus/resize commands on Update into its bounded 256-command FIFO.
Service calls run off Update. Resize geometry is acknowledged from the
returned projection, not optimistically committed by Paint. Async results are
fenced to the service and workspace-switch generation; stale reads cannot
replace a newer page.

### Grid topics and ordered input streams

Connected active viewports follow one acknowledged terminal topic, not an
invalidation followed by a `terminal.rows` polling loop. `TerminalFrame` carries a
base sequence, metadata without duplicate cell arrays, incremental style
dictionary definitions, packed changed rows and copy/scroll operations. Packed
rows preserve width/wrap metadata, dictionary IDs, inline short style runs and
repeat-cell runs; the dictionary is bounded (4096 entries), so truecolor pixels
cannot grow it without limit. Ghostty dirty-row identity reuses unchanged detached
rows and their packed bytes without exporting/comparing every cell again.

Each viewer retains previous and current acknowledged/outstanding bases across a
carrier switch. A matching applied sequence continues delta delivery; an unknown
base or incompatible grid/history identity gets a complete reset. Only a fully
validated frame installed by the owning Update releases its ACK.
`SubscribeTerminalApplied` waits on the publication's `Applied` completion; FIFO
admission alone is not application. Update fences service, terminal, current
subscription/client and closure before installing rows, modes and prediction
state. Cancellation or rejection releases the waiter without an applied ACK.
The SDK allocates one bounded-width buffer per changed row; it never recycles a
published row into a later frame. The screen/view's explicit immutable-install
entry point retains those rows and detaches only page headers/wrap metadata.
Selection, paint and cache eviction read or drop rows, never modify them. Mutable
page/prediction injection keeps its separate detachment contract, while both
entry points share the same viewport, history and generation-fencing algorithm.
Ordered input validates its lease/stream/sequence, encodes against the same
engine modes, enqueues the nonblocking PTY write and commits its receipt under
one control boundary. It never drops and reacquires the engine lock between
those stages, so a fullscreen export cannot repeatedly overtake one key or a
replacement lease inherit a partially committed input sequence.
The producer conflates pending output
and schedules the latest observation as mosh's SSP sender does: a change after
quiet waits only `SEND_MINDELAY` (8 ms) for the application's burst, successive
frames stay `max(display interval, min(RTT / 2, 250 ms))` apart, and an idle view
arms no timer (a DEC 2026 hold is re-read each interval). PTY mutation and query
replies continue immediately. The shell presentation owner
supplies measured display cadence independently of the emulator/carrier:
`perf.LoopObserver` samples actual nonempty writer duration, clamped 16–250 ms,
and Update declares it through `DisplayPacer`. Idle gaps are not cadence.

Input uses a stable stream identity for the exact controller lease and a
contiguous sequence log retained until acknowledgement. Carrier replacement can
reattach/resend the same unacknowledged batch; the service deduplicates by sequence
instead of executing keys/paste/resize twice. ACKs retain per-sequence failures,
so a failed PTY write is not acknowledged as successful input. Bounded queue
admission fails explicitly rather than dropping key, paste, button, focus or
resize events. Only pointer **motion** has a frame-bounded latest slot; clicks,
releases and other ordered input are never conflated. Release/reacquisition creates
a new lease/input identity and cannot revive old authority.

On a non-local link, successfully admitted safe printable ASCII keys may receive
a private echo at the live primary-screen cursor. The policy is mosh's adaptive
display on its send interval `ceil(SRTT / 2)` clamped to 20–250 ms: predictions
show once SRTT exceeds 60 ms and stop at 40 ms or less with none outstanding;
they are underlined above 160 ms until it falls to 100 ms.
Local IPC, command modifiers, paste/control keys, alternate-screen/mouse-reporting mode,
synchronized updates, hidden cursor and unsafe edge/width conditions do not
predict. This is a disposable presentation overlay, not canonical VT state or
proof of remote echo. Before showing provisional ink the shell must see the PTY
echo a key at the expected cursor. A printable shifted key can then echo locally.
A matching frame confirms its prefix without erasing the remaining keys. A
mismatch, loss of input control or command boundary invalidates the prediction.
The overlay paints only: selection and copy read confirmed rows. Layout requests
a resize when the desired size changes, not once per frame while a resize is in flight.

`terminal.rows` remains an explicit bounded on-demand scrollback/selection read.
`terminal.output` and `terminal.wait` read and observe the same PTY resource,
not a second VT parser. The resource retains up to 512 KiB and 1024 raw chunks,
with per-terminal sequence numbers and timestamps. The stream can include bytes
no longer visible in the grid. A sequence gap is explicit. Subscriptions are
bounded, cancelled with their request and run outside the terminal effect lane,
so a wait cannot block ordered input. Exit is published after the final output.
Viewport intent changes the grid subscription's history anchor; no hidden full
scrollback stream or second parser is introduced. Existing complete-viewport,
history-epoch and selection safeguards below apply to both paths.

### Detached control glyphs and clipboard offers

Ghostty remains the sole parser. At the engine's native-to-detached viewport
boundary, stored C0, DEL and C1 control codepoints (including ground-state
CAN/SUB) become U+FFFD, preserving the parser's cursor/cell geometry. The same
normalization covers live, historical and synchronized rows and copy/paint
consumers; Unicode grapheme format characters remain unchanged. Packed-row
decoding still rejects control codepoints. Do not relax codecs, reinterpret VT
sequences or add an upstream/second parser to hide stored controls.

Native row extraction batches scalar cells and UTF-8 through one pointer-free C
transfer per actual-width row, rather than crossing cgo for every cell field.
The engine owns bounded reusable row scratch; an oversized grapheme sizes the
actual row before one exact retry. Published rows retain an exact-length copied
string, never mutable scratch or C memory. Resize/close release scratch, and all
live/history/synchronized exports keep the same literal glyph/style/wrap rules.

OSC clipboard data follows the private session stop-and-wait journal to the exact
controller, not a workspace broadcast. Core and shell private inboxes are bounded
at 16 offers / 1 MiB; overflow is an explicit local refusal, not an unbounded
queue or a reason to starve control/capability requests. Workspace, attachment
and lease-generation fences reject stale offers. Copy remains an explicit local
menu action, never an automatic system-clipboard write.

### Completed-frame publication

PTY read boundaries are not application frames: an animated child can erase the
screen and hide the cursor in one read, then finish its redraw in later reads.
`terminalvt.Engine` honors DEC 2026 at Ghostty-owned parser-ground/mode
transitions, including split sequences and end/begin within one read. It retains
the existing Ghostty render state for the completed active grid, not a second VT
parser, terminal or full-scrollback snapshot. All bytes still mutate the sole
terminal immediately; protocol replies and input encoding observe live state.
Unmarked erase/draw output remains visible as written, rather than guessing
application frame boundaries or dropping mutations.

During a synchronized update, detached same-history client pages remain usable.
New uncached historical rows wait for commit; a racing historical page request
returns the completed active grid instead of exporting mutable history or an
empty page. Scroll intents into unavailable history leave the last usable
viewport in place. A history-identity change at commit clears incompatible
selection once. Read sequences fence asynchronous pages even when timeout
release changes the visual state without advancing PTY ingress generation.

The terminal topic checks outstanding synchronization on its paced timer even
without further output; explicit local/read consumers may also request a fenced
page. The engine owns the one-second abandoned-update deadline, not a second
parser or timer goroutine. Resize releases synchronization immediately under
Ghostty's contract.

`TestHighRateSynchronizedOutputNeverPresentsPartialFrame` exercises 120 split
alternate-screen redraws through the real engine, terminal screen and ANSI
generator. It originally exposed 360 partial/erased intermediate frames and 240
hidden-cursor frames over 480 presentations; the completed-frame contract keeps
both counts at zero. These deterministic ingress checks are not proof that a
native PTY transport preserves DEC 2026, or that an unmarked movie workload is
tear-free on every outer emulator.

The native Windows ConPTY transport preserves DEC 2026 in a paced PowerShell
child probe, but can emit the reset before its separately buffered cursor
home/show. The shell coalesces both terminal publication opportunities **and asynchronous
projection completions** to the same 16 ms latest-state deadline; every returned
projection is installed immediately. This avoids making every PTY page response
an accidental forced presentation. A native 120-update probe observed zero blank
projected grids with synchronization, versus 235 erased-grid reads when the same
child omitted DEC 2026. Per-read cursor-hidden observations still occur when
ConPTY moves show after reset, so parser-only counts are not perceived-host
cursor acceptance. `TestTerminalSynchronizedServiceJourneyDockFloatResizeAndTimeout`
covers actual service/App result routing, retained dock/window movement, resize,
focus, timeout without more output, and adjacent reset/show result coalescing.

`BenchmarkTerminalHighRate` separates mutation from mutation plus detached row
publication at 80×24 and 160×40. Three 30-iteration Windows/amd64 Go 1.25.8,
i7-9850H measurements put 160×40 publication at 3.18–3.39 ms before and
3.21–3.40 ms after the synchronization boundary change. Mutation alone increases
from 12.8–16.0 µs to 39.6–41.5 µs for marked output (five small allocations,
176 B); unmarked mutation stays allocation-free and measures 21.9–24.0 µs
versus 13.0–16.7 µs before. The extra work locates exact Ghostty mode boundaries
and captures the completed render state; no timing or allocation ceiling is
relaxed. These measure adapter stages, not complete App/PTY/host latency.
The later validation run, concurrent with focused tests on this shared host,
measured 3.90–4.70 ms at 160×40; this is not a settled throughput guarantee or
evidence of a speedup. Native visual acceptance remains a separate gate.

The neutral engine caps grids at 1000×500, row pages at 512 rows and scrollback
at 10,000 lines with a 32 MiB byte budget; Settings › Terminal › Scrollback
lowers the line limit for new terminals.

In the core, terminal create, input, resize, control and row reads run on each
workspace actor's own terminal lane. Documents, file mutations and language
servers keep the separate resource lane, so their slow effects never delay a
keystroke or redraw (`TestTerminalOperationsDoNotWaitBehindDocumentLane`). Client-local history pages retain
history identity and soft-wrap metadata; selection is cleared on incompatible
history/grid transitions rather than copied from unrelated rows.

### Streaming scrollback publication

Scroll intent, presented viewport and PTY ingress have independent clocks. The
shell snapshots `Screen.ViewportRead` on Update, publishes its grid subscription
anchor, and performs bounded on-demand
`terminalruntime.Service.Rows(id, terminalvt.RowRequest)` off Update when history or copy
needs an uncached page. Reads request the desired historical viewport directly,
not the active grid followed by a second historical read. Count zero means one complete current-grid-height page;
start `-1` explicitly follows the live tail, including output arriving between
request admission and execution. Wheel, page, Home, End and thumb gestures do not
move the presented offset until every requested visible row is available. The
scroll range is zero through `max(0, retained rows − live grid rows)`; the live
grid, including its cursor and any unused rows below it, is part of the terminal
screen, not additional scrollback. The previous complete viewport and its
scrollbar remain in place during the asynchronous handoff. No mutation or frame
is hidden by an additional debounce.

`HistoryEpoch` identifies incompatible reset, screen-switch and reflow boundaries.
`HistoryBase` counts proven oldest-row eviction within an epoch. Two Ghostty
tracked grid references establish displacement without comparing text or exporting
history: the prior oldest coordinate checks consistency, and the prior tail
coordinate survives ordinary oldest-row pruning. Lost or inconsistent references
advance the epoch rather than guessing. Each anchored row request carries the
epoch/base that supplied its coordinates; the engine adjusts its start under the
same service lock that reads cells and ingress generation. Thus a scrolled row and
selection retain their identities while other oldest rows are evicted. When their
own rows leave retention they clamp/clear, respectively. A request whose epoch
became incompatible returns one whole clamped current viewport with the new
identity; a selection read includes its recovery viewport, cancels pending copy
and does not display unrelated partial selection pages or enter a retry loop.

The client cache uses epoch-absolute keys, bounded to 512 plus two grid heights
for ordinary navigation. Explicit selections may retain the selected interval,
itself bounded by the service's retained history limit. Only rows already outside
the **previous** active grid are reusable across ingress generations. Previously
active rows are invalidated even if new output has since pushed them into history:
the child could have rewritten them first. A detached complete presented page
does not make stale mutable rows eligible for copy. Scroll-intent sequence,
ingress generation and engine read sequence reject independent stale response
classes; a dirty refresh coalesces to one subsequent current-viewport read.

`TestTerminalStreamingScrollViewportNeverClearsBetweenAsyncPages` originally
presented an entirely blank PTY immediately after Shift+Home on 2,000 primary
history rows, before its asynchronous page returned. The regression now retains
usable rows before the page and preserves the anchored viewport across 24
unmarked output publications. Related App/engine/screen/connected-RPC tests cover
delayed competing scroll responses, dirty coalescing, dock/floating acknowledged
resize, former-active-row rewrites, same-generation response ordering, scrollbar
capture, viewer/controller behavior, exact eviction displacement, selection/copy
identity and reset/reflow recovery. The DEC 2026 hold and timeout checks remain
in force. These are presented-buffer/ANSI and real service/wire checks; native
desktop/constrained-size scroll capture remains separate acceptance evidence.

`BenchmarkStreamingScrollViewport` measures Feed plus a detached historical
80×24 page, cache installation and paint with 100 versus 10,000 retained-source
lines. Before the streaming correction, three 30-iteration Windows/amd64
Go 1.25.8/i7-9850H runs measured 1.79–2.14 ms versus 1.28–2.78 ms and identical
166,657 B / 3,125 allocations. Timings vary with concurrent host work and are not
latency ceilings; this benchmark excludes native PTY and full App presentation.
After the correction, the final three 30-iteration runs measured 1.49–1.69 ms
with 100 source lines and 1.56–1.72 ms with 10,000, at 164,040–164,047 B /
3,112 allocations in both cases. A prior run concurrent with race builds ranged
from 3.39–7.91 ms, so no speedup or isolated latency-regression claim is inferred
from these host-dependent times. No allocation ceiling was raised.

Terminal IDs come from one process-wide monotonic sequence, not a
`terminalruntime.Manager`-local counter. Workspace switching replaces the manager while
old output/title/exit messages may still be queued; a replacement manager
therefore cannot reuse the old session's ID and stale messages cannot resolve
to a new PTY or lazily materialize its screen.

## Terminal revival across a core stop

A process cannot outlive its core, but its buffer can. `terminalruntime.Service.CloseAll`
first saves every live interactive terminal (the user's shell, not a terminal
that runs its own command or has exited) to
`workspaces/<hash>/terminal-buffers.json`: name, folder, size, placement and the
screen with scrollback as VT bytes from `terminalvt.Engine.Snapshot` (the
libghostty formatter; no modes, palette or cursor), at most 8 MiB per terminal,
newest lines kept. The first attach to the next core (`terminalruntime.Service.StartRevive`)
creates each terminal again in its folder (the project root if the folder is
gone), feeds the saved bytes into the new engine before the new shell's output,
adds one dim line that says a new shell started, and publishes inventory
(`TerminalRevivedMsg`). Revival runs once per service; saving waits for it and
CloseAll joins it. Terminals that cannot start stay saved for a later core; a
core that never revived the file keeps its entries when it stops again. A
terminal that got no key, paste or clear since it came back is saved as it was,
so restarts add no second line and no empty prompts
(`TestUnusedRevivedTerminalKeepsOneNotice`).
Explicit stop, version handover and workspace close save; a crash or kill does
not (`TestStoppedCoreTerminalsComeBackWithTheirBuffers`,
`TestUnrevivedTerminalBuffersSurviveAnotherStop`).

## Shutdown

An open terminal is not by itself active work for explicit core stop or version
handover. A configured shell at its prompt may close without `--force`, including
after its command returns normally. Running terminal programs and controller
leases still protect their work. Automatic idle exit instead retains every live
terminal, so closing a Crude window does not kill its shell. See the
[core lifetime reservation](core-client-protocol.md#trust-secrets-and-platform-limits).

`unixPTY.Close` sends SIGHUP to the child's process group (the shell is a
session leader via Setsid), waits briefly for the leader to be reaped, then
SIGKILLs the group. Descendants that stayed in the group (sh -c pipelines,
non-job-control children) cannot survive as orphans
(`TestTerminalCloseKillsProcessGroup`). Job-control shells forward SIGHUP to
their own jobs. `Workspace.Close` and project switches call
the terminal service/manager close path (`TestTerminalManagerCloseAllReapsChildren`).
Connected shells detach on project switch or exit; retained PTYs remain owned by
the core. Explicit close or core/workspace shutdown owns process termination.
Detach revokes control at once. The actor cancels private output opens and
retires the detach marker after earlier control requests have drained. A
reattached shell can request control again. Its old lease stays invalid.
When a person ends a shell, for example with `exit` or Ctrl+D, the core closes
its terminal, and every window unmounts it. A person ended it when the last
accepted text came through a window's input stream. All other terminals keep
their final output readable until an explicit close: an agent typed the last
text, the terminal ran its own command, or the shell ended before anyone typed.
An exited view does not accept input. A wait that began before the terminal
closed still returns its output and its exit. Peer closes remove the view
without sending another close request.
Explicit close is command-owned and does not publish a `TerminalClosedMsg`:
workspace switches and close actions run on Bubble Tea's update goroutine, so
synchronously echoing through `eventbus.Bus.Send` would deadlock on `Program.Send`.
Successful creation and explicit close publish the same actor-owned terminal
inventory state publication for both typed RPC and semantic control completion.
Existing peer shells discover even a silent PTY immediately; inventory never
waits for the child's first output, title or exit. Every replica unmounts removed
IDs, including docked and floating views, without closing an unrelated workspace
panel. Hide only changes presentation and is never a substitute for close.

## Layers

| Layer | Owns |
|-------|------|
| `terminalruntime.Manager` | PTY process lifecycle and bounded asynchronous I/O |
| `terminalruntime.Service` | One VT engine/reply owner, metadata, exact controller leases, deduplicated input and dirty detached rows |
| `internal/terminalvt/` | Neutral libghostty-vt engine, dirty-row reuse, packed dictionary/repeat rows, encoding and effects; no TUI imports |
| `tui/termview` | Client-local row cache, scroll, selection/copy and snapshot painting |
| `tui/screens/shellterm` | Immutable projection reader; key/paste/mouse/resize intents + Float/Dock/Close |
| `tui/screens/termdock` | Workspace bottom-panel host, resize handle, compact numbered terminal tabs, shared header controls, and retained PTY mounting |
| `tui/viewmodel` | Dock slot, OverlayHost windows, activity list, focus |

`workspace/` must not import `tui`.

## Host vs in-app

`workspace.DetectHost()` reads `TERM_PROGRAM` / `TMUX` / `ZELLIJ` / `STY` so
Crude can tell when it is nested in tmux/zellij/screen **and** whether the
outer emulator matches the Ghostty pin. In-app PTYs always set:

- `TERM=xterm-ghostty`
- `TERM_PROGRAM=crude` (no invented Ghostty program version)
- `COLORTERM=truecolor`

The parser identity is not a font or graphics promise. PTYs do not inherit
outer-window IDs for Kitty, Alacritty, WezTerm or Ghostty resources. This keeps
applications such as Expo on their portable half-block QR output rather than
selecting sextant glyphs on the false claim that this is a Ghostty window.
It does not change the user's outer terminal or font.

## Right-to-left text

Crude arranges right-to-left runs of a terminal row after painting it, like a
terminal in implicit BiDi mode: the row stays a left-to-right paragraph, so
prompts, columns and box drawing keep their places. By default only the main
screen is arranged; full-screen programs on the alternate screen may arrange
their own text. Selection and forwarded mouse reports use the program's
columns, and copy reads the grid. The setting, limits and host-terminal mode
are in [bidi](bidi.md).

## Placement

Each shell's terminal feature owns dock/tab/floating placement and records its
last-used PTY. The shell still routes focus and mounts windows and tabs.
The PTY service has one process/grid; a viewer does not acquire
resize authority merely by laying out a screen. See the
[core client protocol](core-client-protocol.md) for the implemented resource API
and the outstanding native/performance acceptance gates.

- **Docked:** Terminal mode in the workspace bottom panel (`tui/screens/termdock`)
  above the footer, independent of AI session `PanelDeck`. Available in launcher,
  editor, and chat. The footer's labeled `Terminals` control toggles this mode.
  PTYs use numbered `ui.Tabs` (`Terminal 1`, `Terminal 2`, …) beside
  picker/tab/window/kill/hide controls on the same row. The shared native **+**
  sits immediately after the tabs, pinned at the end during overflow. Names
  truncate within 16 columns; cramped strips use `T 1`, `T 2`, ….
  Overflow supports horizontal trackpad/wheel, vertical wheel over the strip,
  and visible `‹`/`›` controls without changing the active PTY. Browsing stays
  put across repaint/title updates; choosing a tab reveals it. Unseen bells
  retain the shared attention marker. The picker exposes matching terminal
  numbers with readable Docked/Tab/Floating placement. Numbers are assigned by
  the workspace manager and do not change when another terminal moves or closes.
  **Rename terminal** opens the native modal; the chosen name belongs to the
  retained PTY and reaches every shell, independently of child OSC titles.
  The baseline spans the full dock width. The PTY body starts below the first
  tab name and has the same margin at the right. The divider plus
  two-row tab strip still reserve at least two PTY body rows.
  Closing the last docked terminal closes Terminal mode without affecting the
  other workspace panel views. A shell that a person ends removes its instance,
  as the close button does.
- **Floating:** `OverlayHost` + `FloatingWindow` + `WindowFrame`,
  `DefaultOverlayPolicy` (KeepRoute, movable, resizable). Overlay IDs are
  dynamic: `ui.TerminalOverlayID(id)` → `"terminal/"+id`.
- **Main tab:** a terminal is a workspace-surface tab in the existing recursive
  pane tree. It keeps terminal key/paste ownership and the same retained screen.
  Closing this tab returns the terminal to the hidden dock; it does not kill it.
- **Promote / Dock:** shared header controls and context-menu actions. The same retained
  `shellterm.Screen` and PTY move; the process is not restarted. Closing a
  floating window kills the PTY unless the shell is moving or detaching that
  terminal.
- **Kill / Hide:** destructive PTY controls use the bin glyph, including the
  floating frame. Hide and tab close are presentation actions, never process kills.
- **Context menu:** right-click anchors the shared menu at the pointer. Copy,
  Paste, Select all, Clear, New, Rename and Kill are direct. **Place terminal**
  groups destination choices and omits the current placement. Clear empties
  the display and scrollback and keeps the prompt's line, because the shell does not print it
  again. The process and its negotiated modes stay. Copy is unavailable
  without a selection; Rename and Clear require the exact controlling lease, and
  Paste in a viewer waits for input control like typed keys. Only a viewer sees
  Take input control; Command Palette > Terminal Actions opens this menu for the
  current terminal from the keyboard. Inactive tab menus retain the clicked
  terminal identity. Workspace changes, close and replacement fence callbacks;
  asynchronous paste also retains the exact original lease.

QR regression coverage reconstructs every module of a known Expo half-block
fixture from painted cells in dark/light themes, after byte-fragmented VT
ingress. `TestTerminalUsabilityVisualAcceptance`, driven only through
`scripts/tuishot.ps1`, sends that output over an owned native child PTY for
Windows font/rendering review. This is not an Expo project launch or acceptance
of image protocols.

The 2026-11-10 connected native captures pass at 80×30 and 160×44: full portable
QR output arrives without extra pointer input, the header uses the stable
terminal name and bin action, and right-click opens the native resource menu at
the pointer. The fixtures keep failures in memory until the TUI has stopped;
checks read painted cells without calling `View` or consuming a presentation.
The follow-up connected captures also keep Home's loading rule visible above a
focused terminal. Its ink changes without pointer input at both sizes; the chat
activity regression separately keeps dense transcript content retained.
These captures do not make the whole repository green: the aggregate suite
reported package timeouts and a launcher golden mismatch, and the full benchmark
gate exceeded the dense-chat single-row allocation ceiling. That benchmark's
three isolated reruns passed the unchanged ceiling; the failed full gate is
still separate evidence.

- **Z-order:** `WindowManager.FocusWindow` / `BringToTop` on click and on
  focus from the Terminals activity list. Esc in a focused terminal is a PTY
  key, not close.

## Focus

While a docked or floating terminal owns keys, Esc, Ctrl+C, and Ctrl+Q go to
the PTY. Escape hatches: **Alt+F12** (summon/leave; `Ctrl+\`` and
`Ctrl+Alt+T` aliases), `Ctrl+Shift+\`` (new),
`Ctrl+Alt+U` (Select Terminal) and `Ctrl+Alt+P` (command palette).
GTK uses Ctrl+Shift+U for Unicode input. It remains a picker alias only on
terminals that pass it through.

## Opening

The terminal menu also opens a [new elevated terminal or another user's
shell](elevation.md#open-a-terminal). The phone app bar opens that same menu.

- Command Palette: New Terminal / Toggle Terminal
- **Alt+F12** summons the last-used terminal in its existing placement or creates
  the first one; repeating returns focus to content without closing the PTY.
  `Ctrl+\`` and `Ctrl+Alt+T` are aliases, and `Ctrl+Shift+\`` creates a new PTY
  (including shifted `~` encoding). Alt+F12 avoids layout-specific backtick/AltGr
  delivery. Modal/dirty decisions keep input ownership; the footer shows summon,
  new and scrollback keys while a terminal owns input.
- Terminals activity list: **New Terminal**
- New terminals dock by default; Settings › Terminal › Open new terminals can
  open them floating instead. Either placement can be changed afterwards.

Windows uses native ConPTY (`CreatePseudoConsole` + `STARTUPINFOEX`) and assigns
the suspended shell to the same kill-on-close Job Object authority used by
background commands before resuming it. Older inbox ConPTY, such as the one in
Windows Server 2022, keeps the alternate screen (DECSET 1049) inside conhost
and repaints it as ordinary screen text. There the screen text, `terminal.rows`
and time-range output still work, but rows do not report alternate-screen mode
and the wheel does not switch to arrow keys. Newer Windows 11 ConPTY forwards
the mode. Resize, async input, exact process-tree
termination and manager CloseAll have native Windows tests. The UTF-16 child
environment block is explicitly double-null terminated. Noninteractive agent
commands are separate from the PTY path and use `CREATE_NO_WINDOW`/`HideWindow`,
so tools such as WinGet cannot paint directly into Crude's host terminal; their
stdout/stderr appears only in the captured tool/background-job channel.

## Core lane and input backpressure

- **Terminals have their own core lane and settings-owned shells.** Terminal
  create/input/resize/control/rows run on the actor's `terminalLane`, never
  behind document/file/LSP effects on `resourceLane`. The core resolves an
  ordinary new terminal's shell from effective `TerminalSettings` and the
  terminal launch environment (Auto: PowerShell 7 → Windows PowerShell →
  cmd; `$SHELL` first on Unix); `startTerminalIO` has no shell fallback. A
  missing selected shell fails with guidance, never a silent substitute. The
  detected list is core-host metadata (`AppSettings.TerminalShells`, `json:"-"`).
- **PTY input is bounded and non-blocking.** `ptyWriter.Write` either queues the
  complete payload or returns `ErrTerminalBackpressure`; never silently drop
  bytes. `NormalizeTerminalSize` is the shared emulator/PTY 8×2 floor, and a
  failed PTY resize must not commit the emulator grid.
