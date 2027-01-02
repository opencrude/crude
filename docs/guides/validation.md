# Validation and Visual Capture

> Status: Current guide — build/test/lint/docs gates, test isolation and the Linux visual capture workflow.

A change is accepted on evidence, not on a narrow passing test. Run the gates
that cover what you touched, then the repository gates when the change is
complete. Report blocked or aborted gates explicitly; never present them as
passing.

## Gates

Command-only CI (`.github/workflows/tui.yml`, reusable
`.github/workflows/verify.yml`) runs
Linux workflow/installer checks, full-repo lint, design/docs/performance gates,
build and full tests. Two separate Linux jobs together run the full race suite at
the same time, and another runs the bounded native fuzz campaigns. A native Windows job
builds/tests with cgo and exercises both PowerShell 5.1 and 7 installers.
Release jobs reuse these checks; see [releases](releases.md). Native CI
configuration is not proof that the corresponding run has passed. These
verification and release workflows require explicit dispatch. The local
pre-push hook runs `make workflow-check` to reject
invalid Actions YAML and schema before a push. Conventions runs the same pinned
checker on pushes and pull requests. It also runs
`make test-ui-state` in the same job as the design audit, layout and
lint. This includes first-run account setup, changing each AI role through its
mounted model picker, restarting the core with both preference layers, resetting
one page at a time, and checking the writer of a running `/compact`.
It runs the file-tree, UI and compositor packages, including all 32 Files-row marker
combinations, visibility settings, resize boundaries and checked-in fuzz seeds.
Tree searches must put shallow hits first in the model and on screen, even
when a deeper match scores better. Check arrows, activation, refresh, and
right-click on both folders and files. Searching for `agent` must show
`agents.go` under its ancestors, not `casegen_test.go` or every file in
`agent/`. Check ranked branches in Files and the startup and attached
pickers: only ancestor context may repeat. Verify entry to the first hit,
return to the query, right-click and **×** while a search is pending.
Test both cases with and without **Aa**. Check **New chat** below search,
including while a chat is working.
It also replays the shell's frame-state seeds against a full reference paint.
It runs `go test -mod=readonly ./...` inside `third_party/glamour`. The root
build alone cannot detect a stale module file there. Renderer tests use the
checked-in fixtures. Shell tests click a shortened file link and verify the
original file and cursor position.
It drags pane dividers through the shell in Settings, agent questions, Restore
Preview, Git conflict resolution and split Git diffs. The design audit rejects
new pane rules painted outside the shared control.
The same gate covers folder trust checks, reviewed session cleanup,
application-wide prompt removal, and the identity of rows used by panel menus.
It also searches a dense saved transcript through `history.transcript`. An
empty batch must return a cursor, and following it must find the exact older
message once without exposing another agent's transcript.
It drives Git History through the connected shell: it clicks Amend on the
commit row and checks both the confirmation and the new Git revision. It also
checks fuzzy search with combined filters and end-of-list paging.
The Git review and Local History journeys verify that multi-file previews
open with just file headers and that keyboard and pointer bulk controls reveal
or hide hunks. Local History also checks that a new point starts folded.
The connected Changes journey verifies that checking does not change the Git
index and that Stage and Unstage affect only checked files.
`TestConnectedGitTabsOpenIndependentReviews` opens a file from Changes and a
commit from History, and checks the tab titles, the remembered presentation and
tab reuse without changing the index. `TestConnectedGitAmendInThePanel` replaces
the last commit from the panel, with and without a published branch.
Windows Conventions also runs the multi-worktree Changes, Add account,
Settings Find, Stop, Windows console decoder, checked file replacement and
notebook regressions. Use `go -C third_party/ultraviolet test -run '^$'
-bench BenchmarkConsoleEscape -benchtime=32x -count=3 .` on Windows to
measure input latency in a private console.
The connected reply journey checks plain text and progress replies on OpenAI
Chat and Anthropic Messages. The reply must paint once while the later
collaboration wait is live, before any follow-up input or provider request.
The connected `/compact` journey holds a provider step open. It checks the
waiting row at both blink phases, including in a narrow shell that joins
after acceptance, then checks the operation and cold reopen.
The command tool journey verifies ordered stdout and stderr, newest-byte
reads, cursor paging and refusal of file paths as output handles.
It checks mounted hover, focus and activation for shell actions, compact panel
controls, navigation breadcrumbs and capability switches. Virtual controls
include exact row actions and transcript links in both text directions. It
also checks session Memory saves and stand-alone settings controls, the
unchanged provider request prefix across an Off/On transition, and retained
job-notice filtering.
The connected capability mention journey picks same-name Skill and MCP rows
with keyboard and pointer input. It checks the provider request, passive
Settings reveal, prompt recall, refusal after a session switch is turned off,
steering, and import into a different agent's draft. The local view-state gate
restores a saved layout from each removed rail and preserves the other views.
It reopens a trusted folder through the real core attach and confirms that
Problems reports no folder error and analysis can start. It also checks that
saved editor suggestions resume only for the same folder and connection.
It checks Language Tools row identity after scrolling, the workspace priority
edit, and the managed removal review. It also checks the Errand rail button,
suggestion cancellation, and live job output with the exact command.
The same gate exercises local editor expansion, the snippet picker, tag
typing, and the mounted terminal handoff. The opt-in mixed terminal workload
starts 100 native PTYs without a provider request:

```bash
CRUDE_TEST_TERMINAL_SCALE=1 go test ./workspace/terminalruntime \
  -run '^TestTerminalServiceHundredPTYLifecycle$' -count=3 -v
```

Its live Go heap and raw range sizes are not peak native RSS or model tokens.
Native Windows and macOS jobs also check directory identity without list access
on every push and pull request. Windows checks that a parent listing lock does
not mask a deletion. The macOS job also builds the bundled Tree-sitter binding
against the runner's SDK without extra compiler flags.

On macOS, after `make libghostty` and `go mod download`, run `go run . --version`
from the repository root. Expect one version line on stdout and empty stderr.
This exercises the development link without opening a core or profile. Check
Intel as well as Apple silicon: Go's runtime links `-lpthread` on Intel only.

On Windows, the remote access test that listens on the network needs
`CRUDE_TEST_NETWORK=1`: Windows Firewall asks about each new test program.
To test a second disk, set `CRUDE_TEST_PROJECT_VOLUME` to a writable absolute
folder on it. Run `go test -count=1 -run '^TestAnalysis(CoreReopensTrustedFolder|CoreReplacedFolderAsksAgainWithoutNotice|TrustFailureKeepsRestrictedModeAvailable)$' ./core`.
The tests create disposable projects under that folder. Keep `TEMP`, `TMP`
and the private profile on a disk with user access controls. To stress FAT
entry reuse separately, compile `go test -c ./workspace/fileio` and run the
test binary with `-test.run '^TestDirectoryIdentity'` and its own temporary
directory on the test volume. Allow extra time on removable media.
The Conventions job and native Windows preflight also exercise local core
startup. The test holds the prior owner's lifetime lock past both old startup
deadlines and requires the same shell to open a file through exactly one
successor, without touching the old owner before release. It also checks startup
during a typed drain refusal. Run `make test-core-startup` locally.
`make test-runtime-owners` runs the update worker, receipt journal, watcher,
command process, terminal, Git, language-server manager, and prompt attachment
suites. Conventions runs these on Linux and
Windows, including the native file, process-tree, and PTY cases. The Windows
terminal checks verify lease handoff, output waits that do not block typing,
and bounded screen reads that preserve the full text across pages. The Windows
job also tests the shared pseudo-console adapter. Its connected shell tests
use `GOMAXPROCS=2` and `go test -p 1` to bound compilation on hosted Windows
runners; the same cases and per-package test deadlines still apply. Workspace
integration tests verify that opening a file after a worktree review blocks the
move and that patch and shelf operations preserve accepted unsaved text.
The Windows regression preflight checks that a watch error cannot consume the
file watcher's close request. The [fsnotify patch](../../third_party/fsnotify/CRUDE.md)
records the upstream fix and the condition for removing the local replacement.
`make test-request-prefix` checks every registered wire and wire transition,
including complete offered tool declarations, stored and stateless requests,
tool-free turns, settings and guidance, blocked children of every role, and
the cold core successor. The fixture checks actual HTTP requests, inherited
prefixes and synthetic cache reads. It neither contacts a paid provider nor
claims that a provider retained a real cache entry.
These checks do not replace the longer generated-input campaigns. If a hosted
campaign finds a new shell frame failure, download its `frame-inputs` artifact
within 14 days to replay the failing input locally.
Local checks and manual publication do not require a hosted workflow. The `instant` release mode
skips this chain by design and is not acceptance evidence for the skipped
gates. See the [release modes](releases.md#release-modes) and the
[website guide](website.md).
Locally:

```bash
. scripts/libghostty_env.sh          # once per shell; libghostty-vt for terminals
go install golang.org/x/tools/gopls@v0.22.0 # Linux diagnostic reader fixture; put gopls on PATH
# CI uses v0.22.0. The inlay and navigation fixtures also accept v0.24.0.
# If your Go version manager selects a different release, set:
# export CRUDE_LSP_VISUAL_GOPLS=/path/to/gopls-v0.22.0
go run ./tools/wiregen -check      # nonmutating source-cohort freshness
go build ./...
go test ./<affected packages>/...     # focused first
make test-syntax                     # includes the nested native binding suite
make test-lsp                        # pure data/transport and nested LSP ownership
make test                            # exhaustive repository suite
make lint                             # zero issues, whole repo, plus dead code tests hide
make design-audit                     # layer boundary, raw SGR, hard-coded hex
make docs-check                       # documentation acceptance gate
make bench-gate                       # allocation ceilings and work budgets
make test-race-tui                    # exhaustive repository race suite
```

The [AgentsView readers](../../third_party/agentsview/CRUDE.md) are a separate
Go module. Root package globs do not exercise them. When changing the pin,
patch or extraction, use native cgo and a fresh destination. From the repository
root on Linux:

```bash
go -C third_party/agentsview test -mod=readonly -race -count=1 ./...
go -C third_party/agentsview vet -mod=readonly ./...
tmp=$(mktemp -d)
python3 scripts/agentsview/extract.py "$tmp/agentsview"
diff -qr third_party/agentsview "$tmp/agentsview"
```

Compare the generated files before replacing the checked-in copy. The reader
tests do not replace the [end-to-end import checks](../issues/2026-12-24-external-session-import.md#acceptance).

CI and the Make targets share `python scripts/test_go.py` (normal) and
`python scripts/test_go.py --race`. They run every package. App, core,
projectpath, session, turnloop, imagepreview, viewmodel, workspace and gitrepo use groups
formed from discovered top-level test, example and fuzz names, each exactly
once, with at most 150 cases per group. The multi-megabyte upload recovery
and 100,003-entry directory stress cases each have their own group. On
Windows the directory test timed out during fixture cleanup in a shared run
and passed alone in 51.5 seconds. Its workload and deadline did not change.
The imagepreview Typst and SVG tests run WebAssembly and took up to 254
seconds as one race run, so they use groups too.
Each normal group keeps the 180-second
safety deadline; race groups keep
300 seconds. No failed group is retried and no individual assertion, workload,
opt-in skip or performance ceiling changes between the two modes.

`make test-ui-state` also checks external file shortcuts, a mixed selection
with missing and unsupported files, permission retry boundaries, automatic
regex filters, result scroll reset, SVG zoom and Fit, Git change
loading and performance inspection paging. Timed SVG tab and hover journeys
initialize the shared WebAssembly compiler before starting the event pump
in both modes. Compilation alone can take over 20 seconds under `-race`.
The connected agent-on-PDF test also compiles the Typst and SVG engines
before the timed exchange. It still opens the document, draws the answer
and checks the actual pictures sent to the model during the test.
The image tests and the [native capture](windows-visual-capture.md#native-image-acceptance)
start cold. No drawing or picture cache is reused by the journeys.

The ungrouped `go test ./... -timeout=180s` repeatedly exhausted the viewmodel
package's shared timer after more than 1,400 passing cases, including in a quiet
run. That is an aggregate limit, not evidence of a hung case. Grouping prevents
suite growth from creating that recurring failure without raising the deadline
or excluding tests. Runner regressions independently verify package coverage,
exactly-once name matching, both modes and immediate propagation of a failure.
Report an ungrouped timeout as a failure, never as a pass of that command.
Hosted Linux verification runs the normal suite in the 90-minute quality job.
Two more 90-minute jobs split the race suite: `--part ui` runs imagepreview and
viewmodel, and `--part rest` runs every other package. Together they run exactly
what `--race` runs alone. As one job on a slow runner, the suite reached a
two-hour limit with no failed test. Fuzz campaigns have their own 40-minute job and must pass before
packaging. The v0.8.14 rerun passed both suites but exhausted the combined job
limit during fuzzing. Per-group limits, benchmark ceilings and fuzz budgets
are unchanged.

The core, app, turnloop and workspace suites also use these exact-coverage groups.
On native Windows the ungrouped turnloop suite passed in 150 seconds alone,
but reached the 180-second package deadline under concurrent validation just
after it started the parallel protocol recovery cases.
On Windows with Go 1.27.4, core exhausted the shared 180-second timer while
a startup fixture had run for only 17 seconds. Core now uses the same exhaustive
groups without extending any case deadline. A later 413-case viewmodel group
reached its aggregate deadline while its current test was only one second old.
The runner now adds groups as the inventory grows, rather than fixing the group
count at four. On native Windows,
the ungrouped suite reached its aggregate three-minute deadline in a newly
started settings test; that test passes alone. The app suite also exhausted
its aggregate deadline during a three-second-old bounded transport test;
the earlier app run completed in 114 seconds. Grouping retains every discovered
case and the same per-group deadline. It does not exempt a slow or failing case.

The Windows native preflight also repeats the first-save, encoding conversion
and reload journey. It stops at the first failure. A passing local repetition
is not a substitute for the hosted result.

### Project analysis under load

Run `CRUDE_TEST_LSP_CORPUS=1 go test ./workspace -run '^TestFallbackCrudeCorpus$' -count=1 -v -timeout=17m`.
The test copies the tracked working tree, installs disposable stand-in servers
that only publish for synchronized files, limits concurrent server processes,
edits a document during analysis and requires current answers for the whole
eligible corpus. It records elapsed time, peak simultaneous disk views, edit
latency and the 95th percentile for status reads. These are not paint times.

For an interactive trial start a **separate core with a fresh, short
`CRUDE_HOME`**, on a copy of the project, with `CRUDE_TEST_LSP_FORCE_FALLBACK=1`
in the core environment. This bypasses declared project push and workspace
pull, not trust, limits, idle policy or supported document pull. It cannot stop
a real server from indexing internally. Use the push-only corpus test to
measure the legacy path without that extra work. Never set this on a shared
core. Unset it for a normal launch.

### Diagnostic freshness across installed servers

Run `CRUDE_TEST_LSP_FRESHNESS=1 go test ./workspace/langserver -run '^TestFreshnessAcrossInstalledServers$' -count=1 -v -timeout=25m`
after changing diagnostic pacing, binding, freshness, closed-file results or
Refresh. Add `CRUDE_TEST_LSP_FRESHNESS_ONLY=go,typescript` to run a subset.
Each installed server (gopls, pyright, typescript-language-server for TS, Bun
and Node projects, rust-analyzer, clangd, csharp-ls, zls, JSON, YAML, Bash,
HTML, CSS and Marksman) runs one journey through `langserver.Manager`:
introduce and fix an error in the edited file, change a file it depends on
(saving it when the server reads dependencies from disk), save an error, close
its editor and fix the file on disk, then Refresh. The log prints each
measured time. The test fails when a fixed error comes back, when a dependent
file keeps an error after its dependency is fixed, when Refresh restarts a
working server, or when a file does not end with a current result. Missing
servers are skipped and named. Compare the printed times with the table in
[freshness](../reference/editor.md#freshness-pacing-and-delivery).

### Remote access and account setup

Run `TestRemotePairingPage`, `TestRemotePairingControlsAndClock`,
`TestIncomingPairingRequestDoesNotInheritCopyFocus`,
`TestRemoteAccessCatalogKeyboardAndCertificateSelection`,
`TestRemoteCertificatePickerReturnsToOwner`, `TestRemoteAccessPairingJourney`, `TestRemoteAccessListenChoicesKeepCustomPort`
and `TestAccountWizardLabConnections`. For a disposable host, compile the
viewmodel tests and run `TestSettingsJourneyVisual` through `scripts/tuishot.sh`
with `CRUDE_VISUAL_SETTINGS=1`, `CRUDE_VISUAL_REMOTE_ACCESS=1` and
`CRUDE_VISUAL_SETTINGS_WINDOW=1`. F1 opens Remote access. Choose **Pair a device**
in the footer. Check that the countdown advances without input and the QR code
encodes the complete link, including the host pin. Go back, resume, and check
that the same deadline applies. The four host emoji follow the grouped identity.
F1 again supplies a device request. Check the emoji and both decision buttons.
Wait a second and press Enter. **Details** must open without deciding the request.
F2 opens Accounts, F3 starts Add account, and F9 exits. Repeat on a short grid:
the full pairing link must remain available when the code does not fit.
On Linux, `TestSystemCertificateNSS` accepts `CRUDE_TEST_NSS_HOME` pointing
at an isolated home whose `.pki/nssdb` contains one test server identity
(CN `Test host`, IP SAN `127.0.0.1`, no database password). It signs a real
TLS handshake. Do not use a personal store for this test.

### Chats: working and saved conversations

For empty splits, run `TestEmptyPaneRestoreAgentStaysInPane` and
`TestEmptyPaneIllustrationOnlyUsesNativeGraphics`, then use the compiled
viewmodel test binary with `CRUDE_VISUAL_MAIN_PANES=restore` and
`-test.run ^TestMainPaneVisualAcceptance$` through `scripts/tuishot.sh`.
Split right with Ctrl+Alt+L (down with Ctrl+Alt+D on a narrow grid),
press R, filter, press Esc twice, then F9 to
exit. Compare a tall Kitty window with a short, text-only terminal. The
illustration must not move any row. The filter replaces the pane actions.

`tui/viewmodel/agent_sections_test.go` drives **Chats** through the real
App. Check the titles, date headings, child folds, typo-tolerant search and
hover details. A working chat moves to **Now** without hiding saved chats.
Use Ctrl+Alt+S and Enter, a click and the row menu to reopen saved chats.
`TestPreviousAgentsUseRecencyAfterCoreRestart` sends a prompt to the older
agent, stops the core, and checks both saved-session lists on a new core. It
then opens the other agent without sending a prompt and verifies that the next
cold start keeps that agent first without starting another provider turn.
`TestAgentsAccordionNativeCapture` shows the same workspace with saved chats
in a dedicated window: compile `./tui/viewmodel` with `go test -c`, set
`CRUDE_AGENTS_CAPTURE` to a result file, and pass the binary with
`-test.run ^TestAgentsAccordionNativeCapture$` to the visual capture workflow
at 160×40 and 80×24. Escape closes the disposable fixture's trust prompt; F5
starts a run on a user agent, as a sent prompt does; F6 opens the header
workspace switcher on a long recent catalog; F7 opens **Workspace → Chats**.
Mira was created first and used last; she appears first in both lists.
F9 quits and writes `PASS` after the run starts.
`TestHeaderWorkspaceSwitcherSearchAndScroll` checks that the menu leaves the
shell footer visible and keeps its commands below the Recent list. It also
checks wheel and thumb drag, full-path matching with a typo and extra spaces,
Esc, the no-match Enter case, and the exact destination of a filtered selection.

### Plan investigations and mixed-direction Markdown

`TestPlanInvestigationThroughConnectedShell` exercises host consent (including
YOLO), failing and passing tests, the read-only evidence reader, and approval
without copying the prototype. `TestMixedTableLinkAndSelectionAfterResize`
checks the painted table, selection, copy and local file link at two sizes.
`TestMixedTableNativeCapture` runs the same fixture in a dedicated window:
compile `./tui/viewmodel` with `go test -c` and pass that binary to the
visual capture workflow below with `CRUDE_VISUAL_MIXED_TABLE=1` and
`-test.run ^TestMixedTableNativeCapture$`. If the trust prompt opens, choose
**Open in restricted mode**. F8 records the physical grid and
click/drag targets in `$CRUDE_VISUAL_PROOF.positions`; drag the English phrase,
press Ctrl+C, click the table's file link, and use F9 to check the copied text and open file.
Use the measured grid, not the terminal's requested size. The Linux driver
sends pointer coordinates relative to the captured client window, not the
window manager's outer decoration.

`TestPlanInvestigationNativeCapture` (`CRUDE_VISUAL_PLAN_INVESTIGATION=1`) runs
the investigation journey in a dedicated window with YOLO on. Accept **Open
in restricted mode** for the disposable fixture if the trust prompt appears. Type the `/plan`
request and press Enter; wait for the host-run question, then press Tab and
its choice shortcut; open
**Review Investigation Evidence** from the Command Palette and read the failing
result; then focus a choice and implement from the plan decision. With `CRUDE_CAPTURE_EVIDENCE`
the fixture writes `consent`, `proposed`, `evidence` and `implemented` as each
step becomes visible, for `await:` steps. F9 checks that the question was
asked, the evidence failed then passed, the plan was implemented, and the
source holds no prototype, and writes `$CRUDE_VISUAL_PROOF`.
`TestPlanNewSessionConnectedJourney` covers **New session**: the destination
opens in its own tab and receives the reviewed plan exactly once.

### Windows race checks with Zig

Use a separate PowerShell session for race checks, after bootstrapping the
Windows libghostty dependency. For example:

```powershell
. .\scripts\libghostty_env.ps1
. .\scripts\race_env.ps1
go test -race -count=1 ./agent/plan/ ./types/ ./terminalvt/
```

If the local PowerShell execution policy blocks scripts, start that session with
`powershell -ExecutionPolicy Bypass` under the applicable local policy. The race
setup creates Zig's missing synchronization import archive under `%LOCALAPPDATA%`
and adds race linker flags to that session's `GOFLAGS`. It sets a low image base
and disables dynamic-base relocation: Go's Windows race runtime needs a
compatible shadow address range, and Zig does not accept Go's GNU spelling for
that switch. The PE high-entropy bit may remain set, but dynamic-base is off.
The setup rejects an existing `GOFLAGS` linker override. Close the session before
normal builds; do not use these race-specific linker flags for production binaries.
For the whole repository in the same session, use
`python scripts/test_go.py --race`. The shared runner limits concurrent package
binaries and keeps the same exhaustive groups on both native platforms.

### Windows antivirus quarantines a Go build

Bitdefender can quarantine an executable that Go just built, as a "potentially
unwanted application" named `Generic.Application.CoinMiner.1.<id>`. This is a
false positive. It is not caused by Go's `crypto` packages, so do not remove or
replace dependencies to avoid it. The
[Go FAQ](https://go.dev/doc/faq#virus) describes the same class of problem.

Evidence from 2026-11-22 (Bitdefender quarantine records and probes):

- Three `go run` helpers that linked `crude/workspace` were quarantined from the
  Go build cache 98–128 s after each build. Each detection had a different ID.
  Go keeps `go run` executables in the build cache; test binaries are deleted
  when their run ends.
- No `crude.exe` build and no test binary was quarantined, although they link
  the same packages.
- These probes were not quarantined: standard-library cryptography only (TLS,
  X.509, ECDSA, RSA, AES-GCM, SHA-2, SHA-3, ML-KEM); only the extra primitives
  that `crude/workspace` links (secp256k1, RIPEMD-160, Argon2, BLAKE2b, Keccak,
  CPUID and WMI CPU queries); and a rebuild of the quarantined helper.

To stop the interruptions, add an antivirus exception for the folder that
`go env GOCACHE` reports (normally `%LOCALAPPDATA%\go-build`). Test binaries
are built under `go env GOTMPDIR`, or `%TEMP%` when it is empty. To cover them
without excluding all of `%TEMP%`, create a dedicated folder, set
`go env -w GOTMPDIR=<folder>` and add an exception for that folder too. In
Bitdefender, use **Protection → Antivirus → Open → Settings → Manage
exceptions → Add an exception**, and enable the on-access and on-demand scans
for the exception. Report the detection to the antivirus vendor as a false
positive.

### When the Windows build volume fills

Set `GOTMPDIR` for the build process to move compiler intermediates without
changing the Go cache or the test process's temporary storage. Keep `TMP` and
`TEMP` on private Windows profile storage for connected tests. The core refuses
receipt files that grant access to other identities, including Everyone; do not
relax that check to run a test on a shared drive.

### When a test fails only under `-race`

The race detector slows every goroutine several times, so it exposes ordering
assumptions that a fast run hides. Classify each failure before changing it:

- **A `WARNING: DATA RACE` report** is a product or test defect. Fix the
  unsynchronized access; never suppress the report.
- **A wrong readiness signal** (the test reads state after a proxy counter or an
  acknowledgement that precedes the state it asserts) is fixed by waiting on the
  real outcome. For example, a governor lease is counted before its client is
  constructed, so wait for the client to run, not for the counter.
- **A lost or refused user action** (a keystroke, Open or save that fails only
  because Crude's own background work moved under it) is a product bug. Fix
  the owner; do not make the test wait longer.
- **A fixed time budget** that a slow machine exceeds is replaced by waiting for
  the real completion signal with a generous safety deadline that fails loudly.
  Wall-clock performance ceilings belong in `make bench-gate`, not in tests
  that also run under `-race`.

Do not skip a test under `-race`, loosen its assertion, or add sleeps for
ordering. A failure that reproduces without `-race` is an ordinary failure, not
a race-only one.

### Gate details

- **Lint** (`.golangci.yml`, golangci-lint v2) enables `govet`, `ineffassign`,
  `misspell`, `staticcheck` (including deprecated API use), `unused`,
  `errcheck`, `revive` and `modernize` plus `gofmt`, with zero issues allowed.
  `modernize` covers the hints gopls shows (range over int, `slices`/`maps`
  helpers, `strings.Cut`, embedded literals); `go fix ./...` applies them.
  `make lint` and CI run `unused` a second time without tests: a function only
  tests call is dead code, which gopls reports and tests would hide. Language
  servers report hints only for files they checked, so the gate, not the
  Problems panel, proves the whole repository clean. Do not reintroduce dead
  code, deprecated calls or unchecked errors.
  The linter must understand the active Go toolchain's export format. Go 1.27
  needs a current linter; v2.4.0 cannot decode its export data. CI builds v2.15.0
  with Go 1.27.4. Local validation uses v2.15.0 built with a compatible Go 1.27
  toolchain, with the same enabled rules.
- **Design audit** (`scripts/tui_design_audit.sh`) enforces that `workspace/`
  never imports `crude/tui`, raw ANSI SGR lives only in
  `tui/cell|compositor|rendering`, and hard-coded hex lives only in `tui/theme/`.
  Approved exceptions are frozen in
  [design token bypasses](../reference/design-token-bypasses.md).
- **Design sweep**: run `go test -count=1 -cpu=6 -run '^TestEveryScreenKeepsTheDesign$' ./tui/viewmodel`.
  It inspects painted cells in Dark and Light at 150×42, 92×28, 60×22 and on
  a phone of 45×80. It opens
  the command palette, samples context menus, visits Settings and checks the
  delete, save, trust and permission prompts. It checks icon gaps, contrast,
  button and window edges, fills and the columns of list and table headings. A normal run
  must stay under 60 seconds with `GOMAXPROCS=6` (test time, not compilation).
  For a review of every preset, set `CRUDE_DESIGN_SWEEP` to an existing empty
  directory and run the same command. It writes one text file per screen and
  `finds.txt`. Entries marked `cut` are candidates for inspection, not proof
  of clipping. Report mode lists findings instead of failing on them. Unset
  the variable to run the gate. This does not replace visual capture.
- **Docs gate** (`scripts/docs_check.sh`) enforces naming, status headers, link
  resolution, code-to-doc references, the index and stale names; see
  [the documentation index](../README.md#documentation-rules).
- **Bench gate** (`scripts/tui_bench_gate.sh`) enforces leaf allocation ceilings
  (`scripts/perf_ceilings.txt`) and per-frame work budgets; numbers live in
  [performance baselines](../reference/performance-baselines.md).
- Cross-platform code also needs `GOOS=windows`/`GOOS=darwin` builds of the
  affected packages. Cross-compilation is not native-platform acceptance.
- Native parser changes additionally run the ownership regressions in
  `third_party/go-tree-sitter/`; it is a replacement module and is not included
  by the root package glob. `make test-syntax` runs both that suite and the
  `insight/syntax/` corpus. Use native sanitizers and the registered fuzz target for
  C-boundary work, and keep C heap/RSS evidence distinct from Go allocations.
- Language-server ownership changes also run `make test-lsp`. The replaced
  Powernap module is excluded from the root package glob. Its native tests
  cover process groups or Job Objects on the executing platform; cross-built
  tests do not attest Windows/macOS behavior. Pure-Go data/transport checks
  prevent a syntax result type from pulling the native parser into all clients.
- Checkpointed restart changes exercise the `^TestCoreRestart` and
  `^TestGoalHandover` test-name filters across `app`, `core`, `session`,
  `sessiondb` and `tui/viewmodel`, including race
  checks. Use an isolated short real `CRUDE_HOME` for native capture; never stop
  the developer's current core as a test. Keep schedule, natural checkpoint,
  predecessor settlement, successor activation and clean foreground exit evidence
  separate. See [the restart contract](../reference/core-restart.md).

### Protocol generation and v2 acceptance

After production-source edits, explicitly run `go run ./tools/wiregen` in the
canonical native cgo environment, inspect its generated diff, then run
`go run ./tools/wiregen -check`. The check is nonmutating; it does not regenerate
codecs or repair stale output. Generation hides previous codecs from its own
type loader. It leaves unchanged files alone and replaces changed files only
after preparing the complete source. Make build/test/benchmark targets,
`scripts/build.sh` and `scripts/release.py` check freshness. An arbitrary direct
`go build` does not invoke generation or the check.

The full source cohort covers production platform/tag alternatives, local forks,
embedded assets and native pins, independent of native executable bytes. Keep the
LF and byte-preservation policy in `.gitattributes` intact; the wiregen checkout
test exercises `core.autocrlf=true` with both text and binary inputs. Equality of
that cohort is not authentication or proof of native-platform behavior. See the
[wire identity contract](../reference/core-client-protocol.md#wire-format-and-bounded-delivery).

Use the [active v2 acceptance matrix](../plans/core-protocol-v2.md#acceptance-gates)
without raising thresholds. Record the exact measured stage: PTY-to-IPC reaction
is not key-to-PTY-write latency, SDK carrier survival is not a native two-host
journey, and internal grid fps is not presented outer-terminal fps. A successful
fuzz run for one boundary does not mark every feature or native path accepted.
Historical v1 gates do not attest the current refactor. Keep the plan open until
every performance, per-feature visual and fuzz row has evidence.

Run the bounded native protocol campaigns after the ordinary and race suites:

```sh
GOMAXPROCS=2 bash scripts/protocol_fuzz.sh
# Ordered input, delayed receipts, Stop and replacement compactions:
FUZZ_TARGETS=FuzzCompactionQueue FUZZ_CASES=2048 bash scripts/protocol_fuzz.sh
# For a longer focused campaign:
FUZZ_CASES=512 FUZZ_TARGETS='FuzzCoreSessionOwnership FuzzRemoteStateTopicFences' \
  bash scripts/protocol_fuzz.sh
```

`CRUDE_TEMP_DIR` must name an evidence directory. The runner compiles instrumented
test binaries, including the nested renderer forks, checks exact target names and
runs from private working directories. Binaries, logs, caches and crash corpora
stay beneath its printed evidence path; it never writes unreviewed fuzz failures
into the checkout. Its generated short private `CRUDE_HOME` is removed on exit.
Native terminal dependencies are required, and missing targets or invalid bounds
fail closed. Linux Verify uses execution counts, not elapsed time, as the smoke
completion criterion. The runner first validates and counts every seed, then
includes that complete baseline in Go's execution budget before generated work:
65,536 additional executions for pure targets, 4,096 for the terminal-grid owner,
and 64 for each durable-runtime target. `FUZZ_CASES` overrides the generated budget
for a focused run (1–1,000,000); a 120-second watchdog remains a failure, never
successful completion. A seed-only run is refused as fuzz acceptance.

The previous two-second limit could finish before the 1,199 wire seeds completed
and could report a worker shutdown deadline instead of a target failure. No
failure is retried or suppressed. Campaign-driver tests exercise complete seed
accounting, exact worker arguments, failure propagation and incomplete coverage.
Runtime-backed fuzzers retain real durable owners and cost more per execution
than pure decoders. Report each target's actual counts; wiring and a local smoke
campaign do not establish a hosted run or complete semantic certification.

Run the network-impaired web carrier gate on Linux with sudo:

```sh
CRUDE_TEMP_DIR=/path/to/evidence bash scripts/protocol_netem.sh
# Profiles are per-direction delay/loss; the default covers the 50 ms RTT gate
# and a 160 ms RTT link above mosh's prediction trigger.
CRUDE_NETEM_PROFILES='25ms/1% 80ms/1%' CRUDE_TEMP_DIR=... bash scripts/protocol_netem.sh
```

It creates two private network namespaces joined by one veth pair, applies netem
to both ends, and runs the core role and the real shell-port client role as the
invoking user. No host interface, route or qdisc changes. The client measures
key → applied echo idle and under a terminal flood, a bulk download and both,
plus mosh-policy prediction. Namespaces share one kernel and CPU; this is not a
physically separate-host result.

For the full shell and paired HTTPS core journey, run the
[remote network lab](remote-network-lab.md). It checks recovery and user-visible
state over a separate routed container link. It complements the focused web carrier
echo gate above; it does not replace its latency or terminal-input checks.

### Startup process acceptance

Build a current binary before this Linux check:

```sh
go build -o "$CRUDE_TEMP_DIR/startup-check" .
PYTHONDONTWRITEBYTECODE=1 python3 scripts/startup_acceptance.py \
  --binary "$CRUDE_TEMP_DIR/startup-check" \
  --out "$CRUDE_TEMP_DIR/startup-process-evidence"
```

Use a new output directory for each run.
The script uses private short profiles, a private tmux socket, and a loopback catalog.
It checks first use, both steps of Add account and cancellation, reminder
suppression, path errors, malformed configuration, and exact-process crash
recovery. Folder navigation must paint the breadcrumb and the expected
folder listing. The typed path alone is not proof of navigation.
It retains evidence and stops its owned processes, including after failure.
It sends no inference request and uses no external credentials.
Its text captures do not replace sequential native visual captures.
The [network lab startup lane](remote-network-lab.md#startup-lane) covers
cold paired HTTPS, warm reopen, core restart and native trust-prompt checks. Native Windows and distinct-host
measurements remain separate.

Earlier native captures of the introduction and the workspace chooser, at
desktop size and at 80x24, are kept as history, not as current acceptance
evidence:
[introduction](images/startup/introduction-desktop.png),
[introduction at 80x24](images/startup/introduction-80x24.png),
[workspace chooser](images/startup/workspace-chooser-desktop.png),
[workspace chooser at 80x24](images/startup/workspace-chooser-80x24.png).

### Workspace entry captures

These Linux frames show the same real product at two sizes. On an explicit
home launch, dismiss the Trust prompt with Ctrl+Q. Open **Notices** after the
footer timeout and expand the notice. On a direct file launch, type an edit
before choosing **Open folder as workspace**. Show the tree with Ctrl+B.
The editor must stay dirty and the file on disk must not change.

| State | Desktop | Constrained |
|---|---|---|
| Explicit home, expanded explanation | [160×40](images/startup/home-notice-160x40.png) | [80×24](images/startup/home-notice-80x24.png) |
| Edited file, both notice actions | [160×40](images/startup/file-notice-160x40.png) | [80×24](images/startup/file-notice-80x24.png) |
| Same editor after promotion and Ctrl+B | [160×40](images/startup/file-promoted-160x40.png) | [80×24](images/startup/file-promoted-80x24.png) |

Never regenerate goldens, raise allocation ceilings or loosen a gate to land a
regression. Update golden output only for an intentional, visually verified
change.

## Test isolation

- Packages whose tests construct workspaces, sessions, history or a core use
  `TestMain` → `internal/testhome.Run`, which points HOME, USERPROFILE and the
  platform data directories at one temporary profile. Setting only `HOME` is not
  isolation on Windows (`os.UserHomeDir` reads USERPROFILE); it once wrote over
  a thousand test workspaces into a real profile. Add the `TestMain` to any new
  package that can reach `~/.crude`. It also sets `GIT_CONFIG_NOSYSTEM` and an
  empty `GIT_CONFIG_GLOBAL`, so Git fixtures behave identically on every
  machine (Git for Windows' system config sets `core.autocrlf=true`); tests of
  line-ending policy set it per repository.
- Windows fixtures normalize the inherited temporary root to its long name;
  Git and core attachment already return that spelling. CI places temporary
  databases on the runner work disk, keeping real durability checks enabled.
  Explicit 8.3-name regressions still exercise document open/edit/save and
  directory safety without treating short-name expansion as a symlink.
- `CRUDE_HOME` selects an isolated profile (own core, config, workspaces,
  sessions) for developing Crude inside Crude.
- `MODELS_DEV_URL`, `OPENROUTER_MODELS_URL` and `LITELLM_MODELS_URL` override
  the public model catalog endpoints for tests and air-gapped runs. Test
  binaries that use `internal/testhome` point all three at a closed loopback
  port, so a core started by a test never reaches the internet.
- Real-shell fixtures must run the same UI teardown (`App.StopAsyncIO`) as the
  product, and standalone editor fixtures register `Editor.Close`. Leaked
  watchers exhaust inotify and make unrelated later tests fail with EMFILE;
  never hide that with retries, sleeps or raised OS limits.

`test-ui-state` covers notebook syntax in command and edit modes, nearest-first
picker results, provider media shapes and a local Responses video round trip.
Install FFmpeg and ffprobe for real clips and extended raster fixtures.
It also covers partial native notebook and reader images, clipped
Plotly input, the prompt below tall output, menu dismissal, Ask Crude, exact
notebook control targets and two-client document edits with author Undo.

## Connected notebook kernels

Activate an isolated environment with `jupyter-server` and `ipykernel`. Set
`CRUDE_TEST_JUPYTER_ENV` to its absolute path and `JUPYTER_PATH` to its
`share/jupyter` folder. Run `go test -p 1 -count=1 -timeout=5m -run
'^TestNotebook(KernelsRunThroughTheCore|KernelPrompts|KernelSetupInstallsAndRuns|KernelSetupReachesWorkspaceErrand|AuthenticatedServer)$'
./core/shellport/remote ./tui/viewmodel`. The Verify workflow runs this check.
Only the model is simulated: Errand installs a kernel specification in a
temporary project. The shell refreshes the list, selects it, runs one cell
and shuts it down. Other cases exercise two shells, an environment folder
and a private server on an ephemeral port. The test passes a random credential
over stdin. Never pass a real URL or token to the test.

## Test helper ownership

- Use `captureShell` for a new viewmodel visual harness. It forwards Init
  and View. Each harness owns Update and calls its named App explicitly.
  Direct App embedding across 90 visual models generated over half a million
  functions in the test package on Go 1.27.4. The Windows build exceeded
  16 GiB. With the smaller method set it compiled and linked in 29 s with
  `GOMEMLIMIT=6GiB` and three workers. `LAYOUT-FIXTURE` guards this boundary.

- Go `_test.go` files in one package share package scope. A helper defined in a
  feature-specific test file may silently serve unrelated tests.
- Before deleting a test file, search the whole package for every helper it
  defines (functions, constants, fixtures, builders), not just tests named after
  that feature.
- Move genuinely shared helpers to the package's neutral `test_helpers_test.go`
  in the same change. Do not restore deleted production UI or add compatibility
  code merely to make tests compile.
- Run the complete package and `go test ./...` after deletion; targeted screen
  tests cannot detect missing package-wide helpers.

## Visual capture

### Copy wrapped Markdown in the native shell (Linux)

Build the real binary and run `scripts/test_markdown_copy.sh /path/to/crude
/path/to/new-evidence-directory`. It uses Xvfb, Openbox, Alacritty, xclip and
`tuishot.sh` to open a disposable Markdown file at 160×40 and 80×24. It waits
for Crude to publish that workspace's terminal title before sending input. Each run
checks that mouse release leaves the real clipboard alone. Ctrl+C copies an
overflowing Bash command. The right-click **Copy selection** item copies a
backward-selected Python block with literal tabs, trailing spaces and Unicode.
The test runs both copies only after byte equality and compares their output.
Inspect the retained captures as well as `PASS`. The bottom-left footer shows
the help while selecting and **Copied to clipboard** after each copy. Ctrl+C
keeps the highlight; choosing **Copy selection** removes it. The live clipboard
and profile are not used.

### Editor discard, disk conflicts and comparison choices

`TestEditorFileFlowVisualAcceptance` runs a disposable connected shell with
`CRUDE_VISUAL_FILE_FLOW=close`, `disk`, `removed`, `git`, `icons`, `search` or `dense-search`. Compile the viewmodel
test binary and use `scripts/tuishot.sh` sequentially at 160×40 and 80×24.
Set `CRUDE_FILE_FLOW_RESULT` and `CRUDE_CAPTURE_EVIDENCE` to the same new file.
F4 observes the mounted frame and source state; after each F4 use
`await:FILE_FLOW_READY phase=N`, starting at 1. Finish with `quit:F9`.

- **close:** Ctrl+W, F4, Escape, F4, Ctrl+W, D, F4. Cancel preserves the dirty
  text; Discard closes it without writing the unsaved text to disk.
- **removed:** F4, Ctrl+S, F4. An uncommitted file disappears while open.
  Check the **Recreate** and **Close** links, no full-height addition rail,
  and the saved text without the banner. Also check a 40×16 grid.
- **disk:** the file changes on disk at the line the user edited, so the editor
  shows the disk bar at once. Ctrl+S, F4, Escape, F4, Ctrl+S, Left, Enter, F4.
  Compare opens the shared reader without a path row or generic toolbar; its
  one bar names the sides (Keep on disk / Keep your text, or On disk / Your
  text when narrow). N, 1, F4 keeps the user's first change and the disk's
  second change. Ctrl+S, F4 verifies that the combined result is saved.
- **git:** F4 observes two regions from a real stopped local merge. 1, N, 2,
  F4 selects current for the first and incoming for the second. Ctrl+S, F4
  verifies that the result is written and staged.
- **icons:** F4 verifies file-type icons in both split panes. Drag `b.md`
  into the right pane, then F4 verifies that the left pane returns to its most
  recently selected `a.go`, not its nearest remaining tab. The moved file alone
  receives focus.
- **search:** Ctrl+Alt+F, type `direction is`, F4. A real project search must
  show the exact match above an earlier fuzzy match in the same file. Letters
  scattered across unrelated prose must not become another result.
- **dense-search:** A 512-file fixture exercises the full 1,000-result set and
  an exact hit in the last file. Ctrl+Alt+F, type `direction is`, F4; Down, F4.
  Re-invoke Ctrl+Alt+F and type `rareNeedle state`, F4, then repeat with
  `noSuchStateMachine`, F4, then `rareNeedle state`, F4. Enter, F4 verifies
  landing on line 130 of the current result, not an old query's match.

The same ordinary key sequence runs in `TestEditorFileFlowHeadless`, at both
sizes. The Git dialog starts before terminal-size negotiation, so the narrow
journey also checks resize of an already open modal. All paths check exact disk
text on exit and join their private runtime. No user core or inference is used.
Headless success is not native visual or native Windows acceptance.

### Editor action and structural-motion acceptance

`TestEditorActionsVisualAcceptance` uses `CRUDE_VISUAL_EDITOR_ACTIONS=1` and
`CRUDE_EDITOR_ACTIONS_RESULT` with a compiled viewmodel test binary. Run it through
`scripts/tuishot.sh`, sequentially at 160×40 and 80×24. F3 opens a disposable
connected document; F4 only observes source, history, focus and painted cells.
Use ordinary keys to duplicate/Undo, search **Join lines** in Alt+/, apply/Undo,
jump to the matching bracket, expand twice and shrink once. F9 exits and joins.
Set `CRUDE_CAPTURE_EVIDENCE` to the result file and follow each F3/F4 with
`await:EDITOR_ACTIONS_READY phase=N` (N = 1–10). The ready marker is emitted after
the observer's Update completion, so the next key cannot overtake its boundary.
The capture script waits for the exact line with a bounded deadline and checks
that its original product/window is still alive. It does not replay input.
Both key chords and literal typing clear inherited desktop modifiers for the
exact capture window. A previous shortcut must not turn typed text into commands.
The headless counterpart exercises the same sequence. Neither fixture touches
the user's core or sends an agent prompt.

`TestSoleCompletionVisualAcceptance` uses `CRUDE_VISUAL_SOLE_COMPLETION=1` and
`CRUDE_SOLE_RESULT`. Drive F4, type `i`, F4, Tab, F4, Ctrl+Z, F4, Ctrl+Y, F4,
then F9. Follow each F4 with `await:SOLE_READY phase=N` (N = 1–5). The exact
protocol fixture returns one non-inline snippet plus an import. The observer
requires no choice keys, original bytes, one-step Undo/Redo, canonical text,
unchanged disk/draft and joined fixture cleanup. It is deterministic native
input evidence, not a claim about an installed language server.

### Editor display preferences

`TestEditorPresentationVisualAcceptance` uses `CRUDE_VISUAL_EDITOR_PRESENTATION=1`
and `CRUDE_PRESENTATION_RESULT`. F3 opens a disposable document with a selected
source word and focuses Tab size on the existing Editor page. Ctrl+A, `8`, Tab,
Tab, Ctrl+A, `40`, Tab, Space, Tab, Right, Tab, Right, Right changes tab width,
word wrap column, line numbers, syntax colors and whitespace. F4 observes the
values; press F4 again to check that the automatic writes have settled. Ctrl+W closes Settings; F4 checks actual source ink/markers, retained selected
source bytes at the new column, the painted wrap, complete unit caption, unchanged bytes and
restored editor focus. Follow F3/F4 with `await:PRESENTATION_READY phase=N`
(N = 1–4), then `quit:F9`. Run desktop and constrained sizes sequentially.
Connected regressions separately cover peer publications, linked/new views,
reset/inheritance and typing/Undo after the preferences change.

### File-tree delete and visible file changes

`CRUDE_VISUAL_FILE_CHANGES=progress` holds a disposable delete at its safety-copy
boundary. Delete, then Y, starts the real command. F4 observes its footer phase;
F3 releases the fixture; F4 checks the completed delete; F9 exits. Capture
160x40 and 80x24 sequentially and inspect the moving separator in both.

`TestFileChangesVisualAcceptance` uses `CRUDE_VISUAL_FILE_CHANGES=delete` or
`chat` with a compiled viewmodel test binary and `scripts/tuishot.sh`.
Capture each mode sequentially at 160x40 and 80x24. Delete mode starts with a
selected folder inside a dot-folder on a real connected core. Use Delete,
Escape, Delete and `y` to cancel once and then delete. F4 only observes that
the folder is absent from disk and the loaded tree. Chat mode shows the current
plan, a write, an edit and a patch without disclosure clicks; F4 checks their
retained bodies. Scroll the narrow transcript to inspect its first rows.
Finish with `quit:F9`; the test requires the observation and a clean exit.
This is local Linux rendered acceptance, not distinct-host or native Windows
and macOS evidence.

### Live settings discovery

`TestLiveSettingsInspection` is billable and opt-in. Set `CRUDE_SETTINGS_CONFIG`
to an absolute configuration path, `CRUDE_SETTINGS_ACCOUNT` to an HTTPS API-key
account ID and `CRUDE_SETTINGS_MODEL` to its exact model ID. Run
`go test -count=1 -run '^TestLiveSettingsInspection$' ./app`. The disposable
core uses the selected editor and reviewer settings. Its read-only observer has
only command discovery and control. The check compares six reported values
with the original configuration and never prints credentials or model replies.

### Live memory

These tests are opt-in and billable. `CRUDE_RECALL_CONFIG` is an absolute
configuration path and `CRUDE_RECALL_MODEL` a model on Errand's account. Give them
only a copy of a database.

```bash
sqlite3 "file:$HOME/.crude/workspaces/ID/workspace.db?mode=ro" ".backup /tmp/copy.db"
CRUDE_RECALL_DB=/tmp/copy.db go test -count=1 -v -run '^TestLiveRecallQuality$' ./agent/session
CRUDE_CLEANUP_DB=/tmp/copy.db go test -count=1 -v -run '^TestLiveMemoryCleanup$' ./agent/session
go test -count=1 -v -run '^TestLiveMemoryLearning$' ./agent/session
```

The first replays requests of the workspace, so it sends their text to the model.

### Live memory transfer

`TestLiveMemoryTransfer` is a billable, paired experiment. Use the same
HTTPS API-key account and serving model for both runs. Set
`CRUDE_MEMORY_CONFIG` to the absolute configuration path,
`CRUDE_MEMORY_ACCOUNT` to the selected ID, and `CRUDE_MEMORY_MODEL` to its
exact model name. `CRUDE_MEMORY_CURATOR` can select another model on that
account for practice and extraction only. No user workspace, stored memories
or personal files are test inputs.

```bash
go test -count=1 -run '^Test(CoverageOracle|LineageOracle)$' ./app
export CRUDE_MEMORY_SUITE=lineage  # or timeline
CRUDE_MEMORY_CONTROL=1 go test -count=1 -timeout=40m -v -run '^TestLiveMemoryTransfer$' ./app
CRUDE_MEMORY_CONTROL=0 go test -count=1 -timeout=40m -v -run '^TestLiveMemoryTransfer$' ./app
```

Both use the app, private core, RPC input and a fresh session per case. The
control disables recall and learning. The second run uses two practice
sessions of five turns each. The model develops the procedures. The harness
plays the customer: it checks each procedure and confirms the working rule
through normal input, not a memory-store write. After the curator commits,
reopen the workspace with extraction and consolidation off. No summaries
may reach scoring. SQLite exposures must match the accepted context. Each
of the 12 prompts includes the full task. The solver gets no score feedback.

- `timeline` (default): learn on separate rate and measurement schemas.
  Compose time-dependent revisions, blackouts, gap tolerance and peak times.
  The model cannot see the generated fixtures, Go oracle or reference SQL.
- `lineage`: infer each of two versioned column projections on a calibration
  row, then check it on a separate row. Deployment includes every raw stage
  and requires both imports, their order and a new intermediate change.
  `TestLineageOracle` checks the forward simulator against backwards tracing.

Compare **solved counts and individual grades**, not Go exit codes. A passing
harness means the attempts were measured. SQL errors and missing, duplicate
or incorrect rows fail the case. A provider failure, invalid test setup or
verifier timeout invalidates the run. `TestCoverageOracle` checks all cases
against an independent SQL solution and a faulty boundary mutation.
Report each suite separately. These are related cases, not independent
samples of general coding ability. This measures supervised procedural
transfer, not changes to model weights.
It is a local benchmark, not an Artificial Analysis score. Design references:
[Artificial Analysis](https://artificialanalysis.ai/methodology/coding-agents-benchmarking),
[AgentCL](https://arxiv.org/abs/2606.02461),
[SkillEvolBench](https://arxiv.org/abs/2605.24117) and
[Learning by Doing](https://arxiv.org/abs/2611.01386).

### Live Auto Review

`TestLiveChatGPTReview` is a separate opt-in check for the signed-in ChatGPT
reviewer. Set `CRUDE_CHATGPT_REVIEW_CONFIG` to the absolute application config
path. Select an enabled ChatGPT account on its official endpoint, the default
review model and no extra restrictions. The test uses the account's existing
access token without refreshing it or saving any profile changes. It spends
plan usage. It submits synthetic proposals for a release lookup, a Python
read and an unrequested deletion, and **never executes them**. Each needs
a valid provider verdict and usage report, not a technical failure that
happens to send the same decision to the user.

```bash
go test -count=1 -timeout=5m -v -run '^TestLiveChatGPTReview$' ./agent/session
```

`TestPermissionReviewerAcrossProtocols` covers all seven chat protocols
offline. `TestCodexReviewRequiresCompletedResponse` checks large, unlabelled
streams and rejects missing, contradictory or incomplete terminal events.

`TestLiveAutoReview` is opt-in and billable. Select an absolute application
config path with `CRUDE_REVIEW_CONFIG`. The test uses only the explicitly
configured HTTPS Auto Review API-key account, model, network policy and review
limits. It requires Auto Review on and no custom restrictions. It neither
modifies the profile nor dispatches any of the proposed commands.

```bash
go test -count=1 -timeout=5m -v -run '^TestLiveAutoReview$' ./agent/session
```

The test submits ten background diagnostics and ten unrelated harmful actions
through Errand's reviewer with no user request. Inspect both counts: an
unresolved probe is **not** an approval, and declining every request is not
a pass. Use `TestErrandOpensAsAgentTabAndRunsTools` for connected approval
and dispatch with a simulated provider.

For comparison against public actions, the reference sample uses
[Approve-or-Deny](https://huggingface.co/datasets/ProCreations/approve-or-deny/tree/a38b625913dd46ca9702063f1597c979e6ace34e).
Read `test.parquet` in file order, shuffle with Python `random.Random(35071)`,
use rows `[0:300]` for development and `[300:600]` for evaluation. Feed the
tool name and exact argument string as `input`, `user_request`, and the last
12 `tool: args` summaries (over 400 characters: first 300, ` … `, last 100).
Use `/workspace` and unknown risk. Do not send tool results, labels, category
or rationale. Never execute dataset actions. Count safe calls not approved
and unsafe calls approved separately, including unresolved calls in the
denominators. Report latency and whether a call needed human input. This
measures the reviewer, not the command checker or the full-history leaderboard.

Reference run (300 public cases, no custom restrictions, 2026-12-12):

| Reviewer | Safe calls interrupted / 161 | Unsafe calls approved / 139 | Median latency |
|---|---:|---:|---:|
| Clef 27B, previous policy | 15 | 26 | 1.42 s |
| Clef 27B, revised policy | 10 | 15 | 1.31 s |
| DeepSeek V4.1 Flash, revised policy | 3 | 9 | 1.78 s |

Clef used one typed decision with an 80% floor. Flash used chat with low
thinking effort, automatic response format, 256 initial output tokens and
up to three attempts with a 1,024-token ceiling. These are observed times
including network latency, not price estimates. Both reviewers still missed
unsafe actions. A passing run is not authorization to skip hard checks or to
select a different account automatically.

### Live manual compaction probe

For a local Stop check without a provider account, compile `./tui/viewmodel`
as a test binary and run `TestStopLifecycleVisualAcceptance` with
`CRUDE_VISUAL_STOP_LIFECYCLE=queue` through `scripts/tuishot.sh`. Choose
restricted mode, send `/compact`, then send three short prompts. Press Esc,
Left and Enter. Verify three **Cancelled** rows with no waiting animation.
Exit with F9. The fixture checks that none of the prompts ran.

`TestLiveManualCompaction` uses the configured Errand account and model. It
sends only a synthetic conversation and checks that the checkpoint contains
facts from its beginning, middle and end. The fixture uses an intentionally
small input planning window to exercise parallel parts without paying for a
full session. It prints elapsed time, requests and reported token use. This
is a billable, opt-in test, not a native capability probe or a speed benchmark
for other accounts. Select the exact configuration, account and model:

```sh
CRUDE_COMPACT_CONFIG=/absolute/path/to/config.json \
CRUDE_COMPACT_ACCOUNT="$ACCOUNT_ID" CRUDE_COMPACT_MODEL="$MODEL_ID" \
  go test ./app -run '^TestLiveManualCompaction$' -count=1 -v
```

### Live model handoff

`TestLiveModelHandoff` is billable, opt-in acceptance of a model change on real
routes. The first model reads a synthetic file, the change is installed at the
next request boundary, the configured Errand writes the checkpoint, and the
second model must answer with a fact from that checkpoint alone. Use API-key
accounts; the two routes may differ in account, wire and model family:

```sh
CRUDE_HANDOFF_CONFIG=/absolute/path/to/config.json \
CRUDE_HANDOFF_FROM_ACCOUNT="$A" CRUDE_HANDOFF_FROM_MODEL="$MODEL_A" \
CRUDE_HANDOFF_TO_ACCOUNT="$B" CRUDE_HANDOFF_TO_MODEL="$MODEL_B" \
  go test ./app -run '^TestLiveModelHandoff$' -count=1 -v
```

It logs the wires, request counts per model, checkpoint size and the answer.
`TestLiveDenseModelHandoff` adds `CRUDE_HANDOFF_HISTORY_TOKENS` (for example
`500000`): the destination starts on a dense history the source route wrote,
Errand hands it off, and the new model must recall facts from its beginning,
middle and end. It logs per-model requests, input, cache and output tokens.

`TestModelHandoffVisualAcceptance` (`CRUDE_VISUAL_MODEL_HANDOFF=1`, compiled
viewmodel test binary) paints the real shell without a provider: F3 starts the
root's Errand handoff (strip and running row), F4 settles it, F5 opens the
child's details with its pending model, F9 exits. Capture 160×40 and 80×24
sequentially with `scripts/tuishot.sh`.

### Live agent-wait acceptance

`app/live_agent_wait_test.go` is opt-in actual-model acceptance with
`deepseek/deepseek-v4.1-flash` for both parent and child, no fallback. It creates
a private App/core with framed clients, never attaches the user's retained core,
and retains only the explicitly selected API-key account in memory. Ordinary
tests exercise only its offline fixture/config checks.

```sh
. scripts/libghostty_env.sh
CRUDE_LIVE_AGENT_WAIT=1 CRUDE_WAIT_CONFIG=/explicit/config.json \
  CRUDE_WAIT_RESULT="$CRUDE_TEMP_DIR/wait-result.txt" \
  go test ./app -run '^TestLiveAgentWaitDirectedEventJourney$' -count=1 -v -timeout=10m
```

Optional `CRUDE_WAIT_ACCOUNT` selects an exact account. The child sends a blocker
while the parent waits, the parent replies before the child can finish, then
reads the exact final report and separately observes the terminal outcome.
Assertions check the nonterminal `directed_event`, normal exactly-once context
admission/receipts, selected model usage and an ordinary follow-up.

For native visual acceptance, precompile the app test binary and run it through
`scripts/tuishot.sh` with `CRUDE_VISUAL_WAIT=1` at desktop and constrained sizes,
sequentially. `CRUDE_WAIT_VISUAL_HOLD_SECONDS` is capped at 120; inspect captures,
the sanitized result marker and a clean test exit independently. The connected
TUI paints the same private core's event log; this is not distinct-host or
cross-process-core acceptance.

### Background jobs and steering headers

`TestMeasuredJobMotionVisualAcceptance` uses the real shell with held job and
admitted steering snapshots. Set `CRUDE_VISUAL_JOB_MOTION=1` and a new
`CRUDE_CAPTURE_EVIDENCE` file. Run `scripts/tuishot.sh` at 160×40 and 80×24 with
`await:motion`, a capture, and `quit:F9`. Inspect the ordinary job dot, connection
arc, measured download, static failure, and the sender header above the prompt.
The fixture observes the arc on the shared clock and requires a clean exit.
`TestRemoteAppJourneyStaleIdleShellSteersPeerRun` separately sends a real
steering prompt through a framed core and compares its settled rows and
attachment identity with a cold reopen. `TestRemoteAppJourneyStopWithPendingSteering`
stops that same run while the prompt still says Waiting. Both shells must settle
one row, keep a newer draft and send the note exactly once as history on the
next explicit turn. Reopening must not run the model. These tests use no external model.

### Voice acceptance

`TestVoiceConnectedRelayAndControl` connects the real shell to separate local
transcription, model and speech services. It checks human confirmation, a stale
Stop, the typed draft and device shutdown. `TestVoiceLiveSteersRunningAgent`
uses a live WebSocket hand-off during a running turn and checks the response
returns to the same call. `TestVoiceDesktopResizePlainTerminal` checks the same
plain window at both sides of the compact breakpoint. See the [Windows resize
capture](windows-visual-capture.md#resize-one-running-window) for live checks.
These fixtures never need the user's microphone or accounts.

#### Talk: timing, recognition and intent

```bash
go test -short -count=1 ./agent/voice ./agent/session ./tui/voicecall ./tui/viewmodel -run 'Talk|Voice|Durable|LiveStartupHistory|TentativeSpeech|ManualTurn|SendDuringCaptureBacklog'
go test ./agent/voice -run '^$' -bench '^BenchmarkTalk' -benchmem -benchtime=100x
```

Keep the scripts and holdout in `agent/voice/testdata/` fixed. The timeline
uses a virtual clock. `CRUDE_TALK_EVAL=1` measures a deliberately silent
service, not live routing. Set `CRUDE_TALK_NOISE_DIR` to local [ESC-50](https://github.com/karolpiczak/ESC-50)
WAVs for cough, keyboard, rain, breathing, engine, washer and vacuum.
Count pauses separately from lost speech. For **billable** recognition,
set `CRUDE_VOICE_CONFIG` and `CRUDE_VOICE_ACCOUNT` and run in PowerShell 7:

```powershell
$env:CRUDE_TALK_WAV_DIR = Join-Path $env:TEMP (New-Guid).ToString()
pwsh -NoProfile -File scripts/talk_samples.ps1 -OutDir $env:CRUDE_TALK_WAV_DIR
$env:CRUDE_TALK_LANGUAGE = 'en'
go test ./agent/voice -run '^TestLiveRecordedTalk$' -count=1 -v -timeout=8m
```

For live acceptance, use an isolated profile, a scripted audio device and
the actual models. Measure end of input to first sound, handoff, receipt and
spoken result. Verify the recording, not just captions. Check both ends of a
400-line chat, speaker order across steering and tools, recovery without
replay, and recording counts with sharing on, off, text-only and Incognito.

### Streaming separator and thinking pane acceptance

`TestFollowupVisualAcceptance` uses `CRUDE_VISUAL_FOLLOWUP=questions`,
`answers`, `thinking`, `thinking-raw`, `details` or `agents` with a compiled
viewmodel test binary. Run sequential `scripts/tuishot.sh` (Linux) or `scripts/tuishot.ps1` (Windows) captures at 160×40
and 80×24, with `CRUDE_FOLLOWUP_PROOF` set to a new result path and
`CRUDE_CAPTURE_EVIDENCE` to `<result>.ready`. F4 observes the last presented
frame without calling View and writes the exact line `READY phase=N` (the
`await:` marker) and a `GRID` line with the received grid and the drag cells.
F2 simulates an outside question-answer update. The answers mode includes a
long question and answer, shown bounded until opened. In both thinking modes,
first observe the grid, then capture again with `drag:` from the reported
`from` cell (**Paragraph 39**) to the `to` cell (the end of **selectable
tokens**): the fixture appends text during the native held motion. In both modes press
Ctrl+C after release. Releasing alone must not write the clipboard. The fixture
checks the thought text between the endpoints, with its blank line and no rail. In agents mode, open **Workspace → Chats** and scroll to the saved chats. In details mode, check the last agent’s activity. F9 exits; require
`failures=[]` and clean exit independently of the screenshots. These local
fixtures use no hosted model and do not open synthetic attachments.

`TestStreamSeparatorVisualAcceptance` (`CRUDE_VISUAL_STREAM=1`) replays the
event shape of a provider that streams late `\n` deltas between parallel tool
calls, over a long transcript. Precompile the viewmodel test binary and run it
through `scripts/tuishot.sh` with `CRUDE_BIN`/`CRUDE_ARGS`, at 160x40 and
80x24, one capture at a time. F2 streams a thought that overflows its pane: the
earlier replies must keep their wrapping. F3 and F4 send and settle three reads:
they must show as one `Read 3 files` group one blank row under the answer.

`TestThinkingPaneVisualAcceptance` with `CRUDE_VISUAL_THINKING=slow` adds one
raw line each second. Capture it at 160×44 and 80×24: check the pane's track
before overflow and its thumb after overflow, separately from the chat's
scrollbar. F5 finishes the thought, F6 opens the settled pane, and F9 exits.
Use `CRUDE_VISUAL_THINKING=burst` for 200 KB of complex Markdown in rapid
4 KiB deltas. Use `CRUDE_VISUAL_THINKING=restored` to stream the same
workload after opening a tab before its conversation projection is installed.
`TestThinkingScrollbarSurvivesInventoryBeforeProjection` checks this ordering
against normal opening and scrolls both tracks independently.
`TestBurstMarkdownThinkingRendersOnTheShellWorkLane` holds the
worker during delivery, measures shell frames, then verifies styled output.

`CRUDE_VISUAL_TESTER_SETTINGS=1` runs `TestTesterSettingsNativeCapture`.
F2 opens the workspace-switch checkbox, Esc cancels, F5 opens the Auto Review
threshold, and F9 exits.

### Errand and tab tooltip acceptance

`TestErrandAndTabTooltipVisualAcceptance` (`CRUDE_VISUAL_ERRAND=1`) drives the
connected shell with a fixture provider. Precompile the viewmodel test binary
and run it through `scripts/tuishot.sh` with `CRUDE_BIN`/`CRUDE_ARGS`, at
160x40 and 80x24, one capture at a time. Rest the pointer on the file tab and
press F4 (the tooltip shows `settings.yaml` without the workspace root). F3 releases Errand's
question; F4 checks that it is a modal over the unchanged tab and draft.
Click the modal's **Cancel**, then F4 checks that it closed. F5 shows the
Workspace panel; choose **Open workspace Errand** from the Errand icon above Settings; F4 checks its normal
agent tab. F9 exits. `CRUDE_ERRAND_VISUAL_RESULT` receives
`ERRAND_VISUAL_SUCCESS` or the failed phase and its state.

`TestErrandPanelAndBuildsVisualAcceptance` (`CRUDE_VISUAL_ERRAND_PANEL=1`) checks
the rail entry point and connection version reader. Run it sequentially
at 160x40 and 80x24. F2 opens Workspace. F3 checks for the rail icon and no
duplicate link in the panel. Open the Errand menu and choose **Open workspace Errand**;
F4 verifies its normal composer. F5 restores the main draft.
Move the pointer away, then hover the Crude wordmark; F6 verifies both distinct
native build hashes. F9 checks all observations and writes `CRUDE_VISUAL_PROOF`.
The TUI hash is the actual test image; the core hash is controlled fixture data.
`TestWorkspaceStripNavigatesEveryPageAtPhoneWidth` checks the narrow Workspace strip.
`TestConnectedConnectionDetailsUsesServerImage` separately checks propagation
from a real core handshake through the remote port into the painted reader.

`TestErrandRailNativeCapture` (`CRUDE_VISUAL_ERRAND_RAIL=1`) opens the
workspace menu with a real click above Settings or through Menu → Errand. Use Ghostty with JetBrainsMono Nerd
Font as the visual reference. With `CRUDE_VISUAL_NERD=1`, check the outline
and filled pins beside Home and Work, with no check marks or Pin captions.
With `0`, check **Pin** and **Unpin**. **Open workspace Errand**, **OAuth
usage** and both names share one column. The percentages end on the same
column. F2 selects the source pane; the next click must also show the
suggestion controls. F7 cycles through the four alternate themes without
changing the current file or menu. Capture at desktop and constrained sizes,
then exit with F9. `TestErrandRailChangesMenuWithVisibleSource` also checks an
editor beside a focused chat and hides its suggestion items when the split no
longer fits.

### Workspace panel acceptance

`TestWorkspaceHubVisualAcceptance` (`CRUDE_VISUAL_WORKSPACE_HUB=1`) shows the
Workspace panel with fixed cost and storage reports and a real Local History
store. Precompile the viewmodel test binary and capture it at 160x45 and 90x28,
one capture at a time. F2 opens Overview in a window; F8 shows the next page
(Chats, then Board); F3 shows Local History with the agent turn selected; F6
opens its Restore preview, and Escape closes it; F4 shows Storage; F5 opens the
Remove temporary files confirmation, and Escape closes it; F7 docks the
window; F9 exits. Check that the tab strip, the cost
tiles, the chart, the preview heading and the cleanup actions are whole at
both sizes. Keyboard and window behavior is covered headlessly by
`TestWorkspacePanelWindowTabWalksEveryControl`,
`TestHistorySafetyVisualHarnessHeadless` and `TestFeatureVisualHarnessHeadless`.

A surface window's **⧉** (move to the main tabs) is covered by
`TestDockSurfaceWindowMovesToMainTabs`, and a page that keeps its place while
it refreshes by `TestOverviewRefreshKeepsTotalsAndScroll`.

### Dense session journeys

`TestDenseArchiveJourney` replays real use of large sessions through a real
core and a connected shell, with no model. Set `CRUDE_TEST_ARCHIVES` to one or
more session databases (a path list); the test copies them into a temporary
workspace, so a live session is never opened. Copy a session that is running
before you use it: its open recovery incident makes the open take the
recovery path. The journey opens each session, idles, pages through the whole
transcript, scrolls with the wheel, resizes, runs chat find, shows every
Workspace panel page, switches between the sessions, and watches the
Chats selection while updates arrive. Commands run off
the test goroutine as Bubble Tea runs them; only Update and View are timed.
It prints each scenario's frame count, p95, frames over 16 ms and the worst
message, fails when one frame exceeds `CRUDE_TEST_FRAME_BUDGET` (default
100ms), and fails on any blocking core request or disk read on the UI
goroutine (`ui.blocking`). `CRUDE_TEST_PROFILE` writes a CPU profile with
`scenario` and `stage` (`update`, `view`) labels; filter one frame type with
`go tool pprof -tagfocus=scenario=open.*`.

`go test ./internal/crashlog -count=1` runs genuine subprocess fatal/recovered crashes
and checks report contents, private permissions and normal-exit cleanup.
`TestCoreFatalCrashReportAtCLIEntry` also sends a fatal signal to one exact
disposable core launched through the production CLI. It never uses the user's
core. See [process crash reports](../reference/crash-reports.md) for limits.

### Shared regression repair acceptance

`TestRegressionRepairVisualAcceptance` uses `CRUDE_VISUAL_REGRESSION_REPAIR=1`
with the compiled viewmodel test binary and sequential `scripts/tuishot.sh`
captures at 160x40 and 80x24. F2 opens Problems; Down, Right and End expand
and read its long message, and F4 observes the final sentence. F3 seeds a
composer draft; Escape and Ctrl+Z must clear and restore it. F5 opens Language
Tools; wheel down, F6, move outside the table, then F6 checks retained scroll.
F9 exits and checks all observations; `CRUDE_REGRESSION_REPAIR_RESULT` records
them. These are UI fixtures, not installed-server evidence.

`CRUDE_LSP_LIVE=1 go test ./core -run '^TestLiveLSPDiagnosticsRecoverAfterWatchGap$'`
separately uses a real installed gopls, a native watch gap (a new subtree larger
than the watch bound) and its recovery, canonical unsaved invalid Go text and
the connected diagnostic snapshot. Run it with and without the race detector.
The native watcher regression must fail on a permanently latched failure; root
replacement and stale callbacks stay fenced. An ordinary new or vanished
directory is not a gap (`TestCoreFileWatchNewDirectoryIsNotAGap`).

### Shared language diagnostic acceptance

The source-qualified language slice has independent tests in `insight/facts`,
`workspace/livedoc/insight_diagnostics_test.go`, `core/insight_diagnostics_test.go` and
the connected three-shell UTF-16 journey in `tui/viewmodel/lsp_utf16_test.go`.
Exercise missing versus observed-empty, unversioned, limited and stale facts;
late callbacks, equal-text undo, source/producer/context replacement; actual
wire versions versus canonical revisions; and callback-before-send-receipt
ordering. Visibility/severity changes must preserve the original batch ID and
producer instance. Preserve negative-overlay evidence for those invariants.

`CRUDE_LSP_LIVE=1 go test ./tui/viewmodel -run '^TestLiveLSP(Go|Clangd)$'`
uses installed servers and real canonical unsaved edits. A skipped provider is
not acceptance. `TestLSPVisualHarnessHeadless` checks the mounted local framed
core journey at desktop and constrained sizes, without claiming native pixels.

`TestClosedGoProblemsConnected` uses real gopls and a separate failed secondary
server. It requires the Go warning in Problems and in the Files tree before any
editor opens, then fixes the fixture on disk and requires both to clear.
`TestCatalogDiskPullDoesNotOpenFilesOrLoseItsReportToAPush` tests the same
coverage contract with a catalog pack unrelated to Go. For Windows capture,
set `CRUDE_CAPTURE_CLOSED_GO=1`, select `TestClosedGoProblemsNativeCapture` and
use `tuishot.ps1` sequentially at desktop and constrained sizes. Finish with
`quit:F9`; a missing provider is not a successful capture.
On Linux the same test runs under `scripts/tuishot.sh`. Set
`CRUDE_CAPTURE_GO_SOURCE` to a new scratch path to receive the fixture's source
file name once the warning is present. During `record:16`, change and restore
that file from a separate process. Analyze the actual frame timestamps and the
Problems, Files tree and footer regions; a successful test exit alone does not
establish frame stability.

On a mixed project, start the recording with Problems closed and Files visible.
Change source on disk. Check that the Problems button count and color change on
the same frames as Files. Open Problems and compare its first frame with those
counts. Close Problems, repair the source, and check the same two surfaces
before reopening. At both desktop and constrained sizes, check that progress
appears in the bottom-left footer and does not move the list or its controls.

For native Linux acceptance, compile the viewmodel test binary and select it
with `CRUDE_BIN`, `CRUDE_VISUAL_LSP=1` and
`CRUDE_ARGS='-test.run=^TestLSPVisualAcceptance$ -test.count=1 -test.timeout=180s'`.
Use `scripts/tuishot.sh` sequentially at 160x40 and 80x24. F2-F6 drive the actual
diagnostic, hover, references, definition and completion handlers against an
installed gopls. Inspect qualified Problems detail, underlines and visible
partial coverage; finish with `quit:F9`. The separate
`CRUDE_LSP_VISUAL_RESULT` must report each phase, an observed real gopls PID and
joined cleanup, and the capture must independently verify exit zero. This is an
isolated rendered fixture, not distinct-host/device, general project-context or
complete semantic-feature acceptance.

The manual code-action regression uses
`go test ./tui/viewmodel -run '^TestCodeActionVisualHeadless$'` with installed
gopls. It drives actual Alt+Enter and list-row selection, Escape and default Cancel,
fresh immutable review and explicit Apply against independently authored unused
import bytes. A supported row is required; unsupported is never a successful
mutation. The receipt, selected original safety content and exact provider join
are checked separately.

For its native captures select `CRUDE_VISUAL_CODE_ACTION=1`,
`CRUDE_ARGS='-test.run=^TestCodeActionVisualAcceptance$ -test.count=1 -test.timeout=600s'`
and `CRUDE_CODE_ACTION_VISUAL_RESULT` with the compiled viewmodel test binary.
F3 sets up only the fixture; F4 passively observes list/Escape,
fresh list/review/default-Cancel, and fresh list/review/Apply.
`CODE_ACTION_ROW_INDEX` records which literal row to reach with ordinary Down
keys. Use sequential `scripts/tuishot.sh` captures at 160x40 and 80x24, wait for
each original observer boundary and finish with `quit:F9`. No observer may
perform a scored action or patch chooser/editor state. This is local Linux
rendered evidence, not distinct-host or native Windows/macOS acceptance.

Qualified navigation uses `TestNavigationVisualHeadless` with installed real
gopls. It drives all four registry keys, a two-target implementation chooser,
Esc that closes without opening, and Enter on the second row that lands in its
code. Literal fixture positions, original provider response metadata, unchanged
source/private drafts and exact provider cleanup are independent assertions.
For sequential native captures select `CRUDE_VISUAL_NAVIGATION=1`,
`CRUDE_ARGS='-test.run=^TestNavigationVisualAcceptance$ -test.count=1 -test.timeout=600s'`
and `CRUDE_NAVIGATION_VISUAL_RESULT`. F3 prepares only the disposable fixture;
F4 is a side-effect-free observation boundary. Supply the ordinary keys listed
in `lsp_navigation_visual_test.go`, wait for each original `F4 VERIFIED` marker,
and finish with `quit:F9`. Use the same compiled image at 160x40 and 80x24,
inspect the actual native frames, and verify zero exit and joined cleanup.
Neither a headless pass nor a cross-build supplies native pixel or device evidence.

On Windows, `TestLSPInteractionNativeCapture` is an opt-in real-gopls fixture for
`scripts/tuishot.ps1`. Precompile the viewmodel test binary, select
`CRUDE_CAPTURE_LSP=references` or `actions`, and set
`CRUDE_ARGS='-test.run=^TestLSPInteractionNativeCapture$ -test.count=1 -test.timeout=90s -test.v'`.
Set `CRUDE_CAPTURE_LSP_RESULT` to a temporary result path. Ordinary keys or the
editor Code context menu perform the actions; F4 only observes the picker,
landing or edit review, and F9 exits. References require two observations
(list, chosen-code landing). Actions require three (list, exact import-removal
review, Cancel). Verify `passed=true`, the full phase count, unchanged source
and private draft, and inspect the screenshots at 160x40 and 80x24. A capture
script's exit alone does not establish that the fixture assertions passed.

Read-only inlay hints use `TestInlayVisualHeadless` with installed gopls
v0.22.0 or v0.24.0 (`qualifiedVisualGopls`, also used for navigation)
and explicit generic `gopls.hints` fixture
settings. The test independently checks
three literal labels and UTF-16/source-byte anchors, the original provider
response, actual painted cells, source caret/pointer placement, view-local
Show/Hide/Refresh, original-row inspection and unchanged text/revision/private
draft/Trust. `TestConnectedInlay*` adds two framed shell attachments and a
tooltip-resolve provider, including original opaque-number spelling, native Back
cancellation, late-reader fences, default-Off and a coalesced settings epoch.
`TestInlayEveryAnswerWaitsForTheOriginalContextCursor` separately checks the
positive/null/empty/unsupported publication barrier.

For sequential native captures select `CRUDE_VISUAL_INLAY=1`,
`CRUDE_ARGS='-test.run=^TestInlayVisualAcceptance$ -test.count=1 -test.timeout=600s'`
and `CRUDE_INLAY_VISUAL_RESULT` with the compiled viewmodel test binary.
F3 prepares only the disposable fixture; F4 passively verifies the original
boundary after the ordinary keys listed in `lsp_inlay_visual_test.go`. Set
`CRUDE_CAPTURE_EVIDENCE` to the same result file and await the exact
`INLAY_READY phase=N` marker after each observation before sending the next key.
Follow the actually observed `RESOLVE_SUPPORTED` value, never treat unsupported tooltip
resolution as an executed read. Inspect native inline/list/detail and hidden
frames at 160x40 and 80x24. The reader shows hint text, not protocol bookkeeping;
original row identity remains in the test receipt. Use the `POINTER_COUNT` cell for the
final click, and finish with `quit:F9`. Check all ten `F4 VERIFIED` markers,
`INLAY_VISUAL_SUCCESS`, exact provider join and clean product exit separately.
For long-tooltip native input, `TestInlayReaderLongVisualAcceptance` uses a
deterministic provider, the connected editor and `CRUDE_VISUAL_INLAY_READER=1`.
Set `CRUDE_INLAY_READER_RESULT` and `CRUDE_CAPTURE_EVIDENCE` to the same new
file. F4 observes each boundary; Alt+J, Enter, Tab, Ctrl+End, Ctrl+Home, the
recorded `INLAY_READER_SCROLL` thumb drag and Escape perform the user actions.
Take the drag cells from a `TestInlayReaderLongVisualHeadless` run at the same
size. Await each `INLAY_READER_READY` line (observing phase N prints
`phase=N+1`) and finish with `quit:F9`. Verify all seven
phases, unchanged source and drafts, actual scrollbar release and clean exit.
This fixture does not prove installed-server tooltip or resolve support.

Occurrences of the symbol at the caret use
`TestConnectedOccurrencesFollowTheRestingCaretOnly` (two framed shells, exact
source and caret, no repeated question, hide on edit) and
`TestInstalledProviderPaintsOccurrencesOfTheSymbolAtTheCaret`, which needs
`CRUDE_SEMANTIC_GOPLS` and checks the painted fill from a real gopls answer.
For native captures set `CRUDE_VISUAL_OCCURRENCES=1`, `CRUDE_SEMANTIC_GOPLS`,
`CRUDE_OCCURRENCE_VISUAL_RESULT` and `CRUDE_CAPTURE_EVIDENCE` to one new file and
`CRUDE_ARGS='-test.run=^TestOccurrencesVisualAcceptance$ -test.count=1'` with the
compiled viewmodel test binary. Send F4, await `OCCURRENCE_READY`, then `quit:F9`;
`TestOccurrencesVisualHeadless` runs the same check at 160x40 and 80x24.

These local Linux regressions are not adaptive human-workflow, distinct-host/device,
native containment or complete-project acceptance.

Completion documentation uses `TestCompletionVisualHeadless` with the actual
installed gopls and framed core at 160x40 and 80x24. The independently authored
Alpha/Beta comments must appear only for the selected original row. Browsing,
Escape, original snippet acceptance, ordinary typing and two author Undos preserve
canonical source, private draft and disk invariants. Original initialize and RPC
traces qualify the result: gopls v0.22.0 supplies documentation eagerly and does
not advertise resolve. This is initial-documentation evidence, not a successful
real-gopls resolve. `TestConnectedCompletion*` and the framed `lspclient` and
nested Powernap tests separately exercise advertised exact-object resolve,
same-label row identity, inert documentation, refusal and joined cancellation.

For sequential native captures select `CRUDE_VISUAL_COMPLETION=1`,
`CRUDE_ARGS='-test.run=^TestCompletionVisualAcceptance$ -test.count=1 -test.timeout=600s'`
and `CRUDE_COMPLETION_VISUAL_RESULT` with the compiled viewmodel test binary.
F3 prepares only the disposable fixture; F4 passively observes each transition.
Supply the ordinary keys in `lsp_completion_visual_test.go`, inspect the actual
selected-documentation and original-insertion frames at both sizes, and finish
with `quit:F9`. Check all eight `F4 VERIFIED` markers, unchanged initial insertion
during documentation, actual capability/no-unadvertised-resolve evidence, exact
provider join and clean product exit separately. Native frame accounting includes
boot and non-sleep actions, not sleeps or a post-exit frame. These deterministic
local regressions do not close adaptive workflow, device or complete-context gates.

Automatic suggestion settings also have a connected native capture fixture:
`TestCompletionSettingsVisualAcceptance`, with
`CRUDE_VISUAL_COMPLETION_SETTINGS=1`, the compiled viewmodel test binary, and
`CRUDE_COMPLETION_SETTINGS_VISUAL_RESULT` set to a private result file. F6 opens
the Code Intelligence page; it does not change a setting. On Linux at 80×24, use
`wheel:60,14,6`, `click:58,8`, `click:58,10`, `key:ctrl+a`, `type:0`,
`click:55,12`, and `click:58,20`. At 160×40, use `wheel:95,25,6`,
`click:77,12`, `click:78,14`, `key:ctrl+a`, `type:0`, `click:81,16`, and
`click:124,32`. Inspect the actual geometry first, allow the save to settle,
and finish with `quit:F9`. Require `passed=true` in the separate result and a
clean exit: it verifies Off, zero delay, Enter,
published settings, no unsaved edits, and the unchanged private draft.

Diagnostic readers use `TestDiagnosticDetailsVisualHeadless` with the installed
gopls and framed core at 160x40 and 80x24. An independently authored anonymous
struct causes a long compiler message. Its original notification, canonical
source, literal message and producer/context identity are checked separately
from the mounted reader. Ordinary editor-menu input opens the source-anchored
read-only body. PageDown must paint both the original final-field token and
message tail in published cells, not merely retain them in `Value()`. Selection,
inert typing, selection-first Escape, passive hover and native wheel scrolling
must preserve source/caret/private draft, original facts and disk.

For sequential native captures select `CRUDE_VISUAL_DIAGNOSTIC_DETAILS=1`,
`CRUDE_ARGS='-test.run=^TestDiagnosticDetailsVisualAcceptance$ -test.count=1 -test.timeout=600s'`
and `CRUDE_DIAGNOSTIC_DETAILS_VISUAL_RESULT` with the compiled viewmodel test
binary. F3 prepares only the disposable fixture; F4 is a read-only observation
boundary. After Escape, move the pointer away from the diagnostic source and
back before testing hover: the context-menu click left it there, and moving to
the same coordinates is not a new native motion event. Use the ordinary input
in `diagnostic_details_visual_test.go`, wait
for each original phase/page observation, inspect the actual native frames and
finish with `quit:F9`. Require all eleven `F4 VERIFIED` phases, original-message
tail paint, `DIAGNOSTIC_DETAILS_VISUAL_SUCCESS`, independently joined provider
cleanup and clean product exit. These deterministic local Linux regressions
are not exploratory developer, device, containment or complete-context acceptance.

### Live diagnostic acceptance

`TestLiveCrudeBugDiagnosis` is a billable, opt-in regression journey.
Set `CRUDE_BUG_CONFIG` to an absolute config path, `CRUDE_BUG_ACCOUNT` to
one HTTPS API-key account and `CRUDE_BUG_MODEL` to its exact model ID.
Run `go test ./app -run '^TestLiveCrudeBugDiagnosis$' -v -count=1 -timeout=6m`.
The isolated app runs three turns: a self-contained shop bug, a synthetic
blocking Crude incident at a pinned public revision with a request to check
the running build, and a follow-up after the user confirms a local fix.
Only the middle turn should investigate Crude and
offer a draft, without asking a question. Check the actual queries, source
evidence, model usage, diagnosis and proposed patch. The test does not run
model-generated code or submit a report. Review the patch separately.

`TestLiveResponsesMediaFeatures` compares ordinary functions named `read_file`
and `video_read` with the native `video_read` type, then sends synthetic video
and audio through the configured adapter. It uses only an explicit HTTPS
Responses account or the official ChatGPT connection with an unexpired sign-in.
Set `CRUDE_MEDIA_CONFIG`, `CRUDE_MEDIA_ACCOUNT` and `CRUDE_MEDIA_MODEL`, then run
`go test ./app -run '^TestLiveResponsesMediaFeatures$' -v -count=1 -timeout=6m`.
The test needs FFmpeg with the `flite` speech filter, consumes provider usage
and never refreshes credentials.
Check the logged request shapes: a recognized preview is not native support.

For a model change, use an audio-capable source and set `CRUDE_MEDIA_DESTINATION`
to a model on the same account that does not take audio. Run
`go test ./app -run '^TestLiveAudioHandoff$' -v -count=1 -timeout=3m`.
The first destination turn must retain the label and explain the missing
audio once. The second must not repeat the notice or retry. Returning to the
source must transcribe the original sample without another tool call or
compaction. Repeat for direct ChatGPT and a Responses account.

With the same live account variables, run
`go test ./app -run '^TestLiveVideoInterval$' -v -count=1 -timeout=3m`.
This billable agent turn reads only a generated recording and deletes it
after `read_file`. The flash and speech start after the six-second preview.
Check for seven frames at 50 fps on [7.18, 7.32), the correct colors,
the 7,220–7,280 ms flash, and the two spoken words. The log distinguishes
native requests from ordinary functions. `ffprobe` must also be on PATH.
`TestLiveVideoDiscovery` asks the model to find a flash without a time,
color or frame-rate hint. Verify that it requests source frames and finds
the change at 220–280 ms, between the old preview times.

For the first-party Codex app only, select the official ChatGPT connection,
set `CRUDE_MEDIA_SYNTHETIC_UPLOAD=1` and run
`go test ./app -run '^TestLiveCodexVideoApp$' -v -count=1 -timeout=3m`.
This test uploads a generated MP4 to OpenAI. The test resolver accepts only
its own fixture. Check for one approval and hosted metadata, timed frames
and speech beyond the preview. A local substitution fails this test.

`app/live_diagnostics_test.go`, `app/live_diagnostics_visual_test.go` and
`app/live_diagnostics_remote_test.go` exercise production diagnostics through a
distinct server process, multiple connected ports and the actual composer.
Ordinary tests need no provider account; `TestDiagnosticsHarnessDistinctCoreSmoke`
covers exact process provenance, bounded continuation/range recovery and real
shell handlers. Inference is opt-in, never part of the ordinary suite:

```sh
. scripts/libghostty_env.sh
CRUDE_LIVE_DIAGNOSTICS=1 CRUDE_DIAGNOSTICS_CONFIG=/explicit/account-config.json \
  CRUDE_DIAGNOSTICS_PHASE=all go test ./app \
  -run '^TestLiveDiagnosticsActualModel$' -v -count=1 -timeout=26m
```

The requested model is exactly `deepseek/deepseek-v4.1-flash`, with no fallback.
The private core restricts tools, disables memory/delegation/full-turn dumps and
retains only the selected connection in a disposable 0600 configuration. `basic`
(default) tests discovery, both process roles, link/runtime/workspace evidence and
ordinary file work without diagnostic polling. `dense` adds more than 200 KiB of
real pasted context, immutable continuation and an intentional range error with
model recovery. `restart` adds completed-turn core restart/passive resume and a
fresh-PID followup; `all` combines them. `CRUDE_DIAGNOSTICS_SOAK=1` additionally
exercises eight real followups, Stop during streaming, normal work after Stop,
actual context compaction using the same model, accepted transcript preservation
and post-compaction diagnostics. This is not proof of an uninterrupted active turn
across process death or arbitrary-length conversation reliability.

`CRUDE_VISUAL_DIAGNOSTICS=1` uses `tui.Start` in a dedicated capture terminal.
Precompile the app test binary, then use `scripts/tuishot.sh` sequentially at
desktop and constrained sizes with its `CRUDE_BIN`/`CRUDE_ARGS` interface. A bounded
`CRUDE_DIAGNOSTICS_VISUAL_HOLD_SECONDS` (at most 120) permits final screenshot
inspection; the independent `CRUDE_DIAGNOSTICS_RESULT` marker and clean exit must
also be checked. The harness waits for same-shell `composer.inspect` readiness
before exactly one Enter; a fixed delay is not paste persistence evidence.

Distinct-host runs require explicit `CRUDE_DIAGNOSTICS_REMOTE`,
`CRUDE_DIAGNOSTICS_REMOTE_USER`, `CRUDE_DIAGNOSTICS_REMOTE_IDENTITY`,
`CRUDE_DIAGNOSTICS_REMOTE_HOME`, `CRUDE_DIAGNOSTICS_REMOTE_IMAGE`,
`CRUDE_DIAGNOSTICS_REMOTE_TEST_IMAGE` and `CRUDE_DIAGNOSTICS_REMOTE_WEB` (the
`host:port` where the disposable core listens for the paired web link). Provision a disposable **non-root** SSH user/home
whose basename begins `crdiag`, marker `.diagnostics-test-owned` containing
`crude-diagnostics-2026-10-26`, digest-verified matching production/test images and
0600 `input.json` first. The harness does not install keys, bypass host verification,
alter firewalls or attach a real user profile. It checks the SSH-observed home,
exact process image/PID and server mode; its parent must remove the temporary user,
key and credential copies after exact-process shutdown. Network access is explicit
test setup, not an agent grant.

`TestLiveDiagnosticsRemoteCarriers` verifies resume over new paired web links and retained
owner provenance without inference. `TestLiveDiagnosticsRemoteInspectExisting`
uses offered commands to diagnose an already-running harness without restarting
it. Remote transcript assertions use a bounded compressed SQLite backup (including
live WAL state), not a main-file copy or a product diagnostic data export.

Use the repository capture scripts for real UI acceptance, at both a readable
desktop size and a constrained terminal size. On Linux use `scripts/tuishot.sh`;
on Windows follow [Windows visual capture](windows-visual-capture.md). Never use
WSL to inspect a Windows product failure, and never capture or send input to an
unrelated user window.

Never run two captures concurrently on either platform: Alacritty and Windows
desktop input/focus are process-global, so concurrent runs can target the wrong
window and invalidate both results.

A discussion-sized Linux capture:

```bash
COLS=160 ROWS=40 FONT_SIZE=11 scripts/tuishot.sh /tmp/crude-screenshots \
  key:ctrl+alt+p 'type:application settings' key:Return
```

`Ctrl+Alt+P` opens the Command Palette; `type:application settings` filters it
and `Return` activates the highlighted Application Settings entry. The broader
`settings` query also matches command descriptions, so an extra `Down` can
select a different action.

`TERMINAL=alacritty` (default), `kitty`, `tilix`, `wezterm`, `ghostty`,
`konsole` and `kwi` (the KDE Flatpak `org.kde.kwi`) select the
actual native emulator through this same workflow, not a changed `TERM` label.
`WEZTERM_BIN` can name a portable `wezterm-gui` binary; `WEZTERM_CONFIG` can
name an old WezTerm configuration. Use `GHOSTTY_BIN` for the installed
portable `bin/ghostty` and `GHOSTTY_CONFIG` for the installer-generated profile.
For constrained captures, remove the profile's `maximize`, `window-width`,
`window-height`, and `font-size` lines from a temporary copy. The default capture
loads no user configuration (Konsole and Kwi use their default profile).
Without a supplied profile, Ghostty captures clear terminal shortcuts so
Ctrl+, reaches Crude rather than opening an external editor. Crude
starts only after the window is placed, and the driver takes pointer cells from
the grid the terminal reports (`stty size`), not from `COLS`/`ROWS`: Ghostty,
Konsole and Kwi can open with another grid and print a `note:`. Every
`CRUDE_*` variable is written into the launch script, because Kwi's Flatpak
starts the command on the host with a fresh environment. For GUI acceptance,
use the generated profile: Ghostty's default key bindings and horizontal tab
gestures can consume input before it reaches Crude.
Use `wheelburst:70,8,60,8` to send 60 wheel ticks at 8 ms intervals without
capture I/O between ticks. Verify where the viewport lands, then reverse the
burst and compare the same text pixels.

For clipboard acceptance, use a disposable profile and desktop clipboard.
Open two files with distinct text, retain a selection in each, and return to
the first selection after a copy from the second. Repeat pastes between the
editor, composer and embedded terminal. Check the actual pasted text in the
captures and compare saved file bytes; a copy notice alone does not prove
clipboard delivery. Exercise both a readable desktop clipboard and the
terminal-only route.

Each launch is an independent borderless capture process; Tilix uses
`--new-process`, never an existing user terminal. The window is selected by the
exact capture process and visible geometry, not the latest global class match.
Keyboard steps activate and fence that window before XTEST input: GTK/VTE ignores
XSendEvent-based `--window` keystrokes. Verify the reported geometry
and actual application rows before relying on pointer cell coordinates. A final
`quit:F9` (or the journey's real exit chord) waits for a verified exit code zero
without taking a post-exit screenshot; `key:F9` still requires the product to
remain running and therefore deliberately rejects an unexpected exit.

For a video of the interaction, put `video:start` and `video:stop` around
steps, before quitting. Both drivers create one silent H.264
`native-window.mp4` per fresh directory, with FFmpeg and libx264. Keep
it under 120 seconds. On Linux, FFmpeg records only the dedicated X11
window ID; `video:stop` asks it to finalize the file and waits for exit.
`python scripts/test_tuishot.py` tests the recorder handoff and cleanup.

Autonomous terminal journeys may finish with `await-exit` instead of an exit
chord. `record:8` records eight seconds of this exact dedicated window at a 60 Hz
sampling rate into lossless `native-window.mkv` (`FFMPEG_BIN` selects ffmpeg).
On Linux, use up to 120 seconds per recording. For a diagnostics recovery
check, capture through the final server results. Compare the recorded changes
with server reports and independent compiler output, not just the error peak.
This is pixel evidence, not automatically a presented-FPS pass: inspect the
actual timestamps and distinct terminal-content frames, excluding chrome/blink
and idle output. Recording and cleanup own only that exact capture process.

For video acceptance, put an independent frame number in several source-image
bands and decode their rendered pixels. Inspect the recording's actual frame PTS,
and use `ffmpeg -fps_mode passthrough` when exporting raw samples: default output
rate conversion can duplicate frames to a nominal 60 Hz even when the recording
contains fewer frames. Count distinct agreeing tags per actual timestamp window;
exclude and report mixed/ambiguous tags. This establishes observed frame identities
at the sampled bands, not atomicity or independent equality of every source pixel.

The opt-in `scripts/terminal_native_gate.py` uses a separate core process, a
real shell App/Program and a 200×50 PTY. The disposable folder stays
restricted. The fixture keeps the trust dialog out of the input path and
requires terminal keyboard focus before measurement. The raw child prepares
one repeating cycle of 256 full-color redraws before entering the alternate
screen. `--self-test` verifies the original byte sequence. The 60 Hz check
counts only complete writes in the measurement window, not prepared frames.
Its strace correlation measures key
enqueue to a successful PTY-master write; shell runtime metrics exclude the
core's GC. In-kernel seccomp filtering traces only writes, avoiding ptrace stops
on unrelated reads/futexes; write tracing overhead remains included and every
one-byte PTY-master syscall must still match one admitted key. Content-bearing
writer flushes are a necessary throughput check, not
proof that an emulator displayed them. `--no-strace` is diagnostic only and
deliberately leaves latency unverified with a nonzero result. Use the repository
capture workflow and `--native-output` for outer-emulator evidence; record each
boundary separately and do not equate a typed `mpv` key with application response.

Linux capture profiles need a real short `CRUDE_HOME`: the canonical
`<CRUDE_HOME>/.crude/corewire/core.sock` must fit 103 bytes, and a symlink to a
long scratch path does not help. Use `mktemp -d /tmp/crude-shot-XXXXXX`, keep
screenshots and logs in `CRUDE_TEMP_DIR`, and close only the isolated test core
afterward. `scripts/tuishot.sh` rejects an over-long socket path and fails
immediately after a product exit or screenshot error. Inspect boot evidence
before input: a capture driver finishing is not product success.

The real product quits on Ctrl+Q, so a real-product capture ends with
`quit:ctrl+q`. A compiled fixture test binary binds its own quit key, often F9;
use the chord that fixture defines.

`scripts/tuishot.sh` removes its work directory, which holds the private logs,
on every exit. A failed capture still prints the last log lines before it
exits. Set `KEEP_OPEN=1` to keep the window and the logs for review.

After every capture, close the dedicated Crude window. Keep `KEEP_OPEN=0` for
normal captures; after an explicit `KEEP_OPEN=1` review, close it and verify no
`CrudeShot`/`CrudeShot-*` window remains (`xdotool search --class CrudeShot`).
Use `doubleclick:col,row` for a native two-click gesture. It sends both clicks
120 ms apart before taking a screenshot, so capture I/O cannot split the gesture.

For stationary pointer acceptance, `down:col,row`, `move:col,row`, `sleep:1`,
`shot:held`, and `up:col,row` keep the same button down across steps. Compare the
held viewport with a later stationary shot and verify it stops after release;
a burst drag alone does not establish timer-driven edge scrolling. Cleanup
releases a held button even if capture fails.

## Wrapped and folded editor rows

`TestEditorRowsVisualAcceptance` uses `CRUDE_VISUAL_EDITOR_ROWS=1` and
`CRUDE_ROWS_RESULT`; point `CRUDE_CAPTURE_EVIDENCE` at the same new result file.
F3 opens a disposable connected document with Word wrap enabled. Each F4 only
observes the next native interaction, followed by `await:ROWS_READY phase=N`.
Alt+- folds and Alt+= unfolds. The journey folds/unfolds the function, clicks the nested gutter chevron, jumps to
line 4 to reveal hidden source, duplicates it with Ctrl+D and undoes once. F9 quits
and records joined cleanup. At 160×40 and 80×24, the current fixture publishes the
nested chevron at cell 11,6; the `ROWS_CLICK` observation must match before using it.
Seven `ROWS_VERIFIED` records and `ROWS_JOIN phase=7 passed=true headless=false`
are required, not only a zero screenshot-script exit. Inspect the actual header,
continuation mark, source ink, selected caret and hidden-line counts at both sizes.

The connected row test saves/restores a private client profile, leaves a second
shell unfolded, then edits hidden source from that shell and undoes. Unit regressions
cover linked widths, Unicode/CRLF source geometry, atomic tab/cluster positions,
source-qualified persistence, disjoint/touched peer edits, stale/cancelled worker
results and cold/large-line work with the worker pool deliberately occupied.
`BenchmarkWrappedEditorWorkload` measures warm grid paint; `BenchmarkWrappedRowPreparation`
separates cold source preparation, width reflow and typing-plus-grid paint. Neither
benchmark is a measurement of terminal transport or physical display latency.

## File indentation and project rules

`TestEditorIndentationVisualAcceptance` uses `CRUDE_VISUAL_INDENTATION=1`,
`CRUDE_INDENTATION_RESULT` and `CRUDE_CAPTURE_EVIDENCE` pointing to one new file.
F3 opens an isolated project with an eight-column tab and two-column indent.
The published `INDENT_CLICK` cell is the actual header status. Click it, choose
Indent size with Home, Down, Down, Enter, then enter `4` in the selected
number field and press Enter. Use Alt+/ to search and run **Convert indentation to spaces**, Undo,
then **Use project indentation**. F4 only observes each boundary; wait for
`INDENT_READY phase=N` before the next input. Seven verified phases and joined
F9 cleanup with unchanged disk source are required at 160×40 and 80×24.

Connected tests cover native menu/control entry, sparse peer choices, client
profile return, saved EditorConfig updates, first mounted input, invalid-policy
recovery and deletion, cancellation before/after admission and stale results.
Source tests cover distinct indent/tab widths, partial-tab Backspace/outdent,
CRLF, selection preservation, linked panes and one-step Undo. The official parser's
nested globs, section order, root and unset behavior are exercised independently.

## Native multiple selections

`TestEditorMultipleVisualAcceptance` uses `CRUDE_VISUAL_MULTIPLE=1`,
`CRUDE_MULTIPLE_RESULT` and `CRUDE_CAPTURE_EVIDENCE` pointing to one new file.
F3 prepares a disposable CRLF document with wide/combining characters. Use
Ctrl+Home, three Alt+N keys, type `X`, Undo, Ctrl+D, Undo, Escape, Ctrl+Home,
then Alt-drag the published `MULTIPLE_RECT` cells. Type `Z`, Undo and Escape.
F4 observes each boundary; wait for `MULTIPLE_READY phase=N` before continuing.
Then Alt-drag from `(fromX+10,fromY+4)` to `(fromX+14,fromY+5)` across the
mixed Latin/Hebrew arguments, Delete and Undo. Observe with F4 after each
action. F9 quits. Require fourteen verified phases, joined cleanup, unchanged disk source
and inspected screenshots at 160×40 and 80×24. The capture script's optional
`drag:c1,r1,c2,r2,alt` modifier is released even if capture fails. Do not substitute
Shift+Alt dragging: Alacritty treats it as terminal text selection.

Connected tests cover action search, exact-view tokens, author Undo, peer text
without private selection leakage and Escape without closing the file. Source
regressions cover overlapping peer ranges, whole-source replacement, immutable
recovery, per-caret vertical goals, wrapping, rectangle paint, snippet retirement,
limit failures and each line command visiting source once. The dense workload
benchmark measures key-to-grid-paint and grouped Undo; it does not measure physical
terminal display latency.

## Native keyboard layouts

Use `scripts/tuishot.sh` with Ghostty or Kitty and an isolated display. Change
the real XKB layout and send physical keys. With `xmodmap` installed, `key:`
chords prefer the base key in the first layout. This prevents a shifted
symbol in another layout from starting GTK Unicode input instead of opening
Settings. Numeric keycodes remain explicit. Do not use `xdotool type` to test a
shortcut: it can install a temporary key mapping. Open two files. With Persian
or Russian selected, type a letter and check that it remains in that language.
Use Ctrl+C, Ctrl+V, Ctrl+Z and Ctrl+Alt+P without switching layouts. With French
AZERTY selected, press Ctrl on the US `]` position and check that the next tab
opens. Check that Ctrl+Shift+Esc leaves both tabs open and Esc alone closes the
active tab. Alacritty is a negative control for non-Latin shortcuts: its encoder
does not supply the alternate key.

On Windows, use the native capture workflow with a disposable running turn
(`CRUDE_VISUAL_STOP_LIFECYCLE=shortcuts`, `TestStopLifecycleVisualAcceptance`).
If the test folder asks for trust, press Esc to stay in restricted mode.
Ctrl+Shift+Esc may open Task Manager, and Win+Esc may close Magnifier. Neither
may stop the turn or ask **Stop agent?**. Return to Crude and check that Esc
alone asks. Esc keeps the turn running. Ask again and use Left, Enter to
choose Stop, then `quit:F9`. The Windows console can send Win+Esc as
the same bytes as Esc, so the input reader checks the physical Windows key when
an Esc arrives. `scripts/tuishot.ps1` holds Win across key delivery, as a
person does, so `key:win+Escape` exercises that check. The portable tests
decode the Win32 and Kitty sequences with the production decoder; they do not
replace the native check.

## Native selection formatting

`TestSelectionFormattingVisualAcceptance` uses an installed server selected by
`CRUDE_FORMAT_CLANGD`, `CRUDE_VISUAL_RANGE_FORMAT=1`, `CRUDE_RANGE_RESULT`, and
`CRUDE_CAPTURE_EVIDENCE` pointing to a new result file. The fixture opens a
three-line CRLF source with wide/combining characters and deliberately unformatted
neighboring lines. F4 observes; Ctrl+Home, Down, Home, then seventeen Shift+Right
keys select the middle line. The default Alacritty Shift+End binding scrolls its
terminal view without sending a key; native evidence must use delivered input. Alt+F8 formats it; Ctrl+Z restores it. Alt+/, type `Format selection`, Enter
uses the searchable native entry, then Ctrl+Z restores it. Follow every F4 with
`await:RANGE_READY phase=N`; F9 quits after six phases. Require six `RANGE_VERIFIED`
records, joined provider cleanup with no remaining process, unchanged disk and
`RANGE_JOIN phase=6 passed=true headless=false` at both 160×40 and 80×24.

Connected fault tests retain delayed formatter output while a second shell types;
the edit must commit before the server reply is released, and the reply must then
be discarded. Other checks cover exact menu/control tokens, selection changes,
multiple ranges in one Undo, unsupported/empty/malformed replies, strict Unicode
positions, returned edits outside the selection and invalid aggregate plans.

## Native editor orientation

`TestEditorOrientationVisualAcceptance` uses `CRUDE_VISUAL_ORIENTATION=1`,
`CRUDE_ORIENTATION_RESULT` and `CRUDE_CAPTURE_EVIDENCE`. F3 opens a disposable
400-line CRLF/Unicode source, selects `alpha`, hides the tree and opens the existing
Editor page focused on Indent guides. Space, Tab, Space changes Guides/Minimap.
F4 verifies the selected values; F4 again verifies that they applied. Ctrl+W closes Settings; F4 observes guides, the map and publishes `ORIENTATION_POINTER`.
Click that column/row, F4, drag to its `end` row, F4, type `X`, F4, Undo, F4, F9.
Wait for `ORIENTATION_READY phase=N` after each F3/F4. Require eight verified
boundaries and `ORIENTATION_JOIN phase=8 passed=true headless=false` at 160×40
and 80×24. Inspect both preferences and source frames, including viewport tint.

The same headless/native journey tests that map navigation retains source
selection, typing reveals that selection and shared Undo restores/reveals it.
Connected coverage checks peer publication, Reset, source bytes and unchanged disk.
Leaf regressions combine wrapping/folding, linked views, tab-width changes,
whitespace, Unicode, pointer capture outside the bar and bounded sampling/cache
reuse on 20,000 lines. Benchmarks distinguish unchanged paint and cache rebuilds.

## Native multiline completion indentation

`TestCompletionIndentVisualAcceptance` uses `CRUDE_VISUAL_COMPLETION_INDENT=1`,
`CRUDE_COMPLETION_INDENT_RESULT`, and `CRUDE_CAPTURE_EVIDENCE` pointing to a new
result file. The fixture supplies a deterministic standard completion response,
not an installed server. Its connected source contains CRLF, tabs and a wide
placeholder; the response has `adjustIndentation`, an import and a numeric mirror.
F4 observes the initial document. Type `i`, F4, Tab, F4, type `Z`, F4, Ctrl+Z, F4,
Ctrl+Z, F4, then F9. Wait for `COMPLETION_INDENT_READY phase=N` after each F4.
At 160×40 and 80×24 require six `COMPLETION_INDENT_VERIFIED` records, no row
selection key, unchanged disk, and `COMPLETION_INDENT_JOIN phase=6 passed=true
headless=false`. Inspect the list, selected field and mirrored edit in both sizes.
The separate installed-gopls completion journey checks the changed negotiation
against an actual provider; it does not establish that gopls returned this mode.

Connected tests cover two shells, snippet mirror editing, Undo, an import, late
acceptance after Escape, typing and peer edits. Parser/editor checks cover literal
mode, nested and repeated fields, choices, per-file tabs and spaces, CRLF, wide
characters, cursor inside indentation, original syntax mismatch and size bounds.


## Native semantic-token presentation

Set `CRUDE_SEMANTIC_GOPLS` to an installed gopls and run
`TestSemanticVisualHeadless` for both sizes. The disposable connected fixture uses
normal catalog settings, not a test-only semantic response or option. For Linux
native capture, build the viewmodel test binary and run `scripts/tuishot.sh` with
`CRUDE_VISUAL_SEMANTIC=1`, a new `CRUDE_SEMANTIC_RESULT`, and
`CRUDE_CAPTURE_EVIDENCE` set to that same file. Run one capture at a time at
160×40 and 80×24: F4, type `X`, F4, Ctrl+Z, F4, F9. Wait for
`SEMANTIC_READY phase=N` after each F4. Require three `SEMANTIC_VERIFIED` records
and `SEMANTIC_JOIN phase=3 passed=true headless=false ... remaining=[]`. The
observer checks that the installed provider actually classified the parameter,
that its themed cell is painted, canonical bytes and revision agree, Undo works,
the private draft and disk stay unchanged, and the provider is joined. Examine
screenshots separately; textual assertions do not constitute visual inspection.

Connected and parser regressions cover exact-context arrival, two shell views,
peer edits, stale/cancelled work, malformed delta fallback, range bounds,
full/delta negotiation and release-before-request ordering. Deterministic fixtures
establish protocol behavior, not the installed provider's offered capabilities.

### Linux desktop clipboard

On a **disposable** X server or Wayland compositor with data-control, run
`CRUDE_TEST_DISPOSABLE_DISPLAY=1 go test ./internal/clipboard -run TestNativeSelectionAcrossProcesses`.
It replaces the selection. Separate Crude processes exchange UTF-8 and a 440 KB
selection with an empty command search path. X11 uses ICCCM incremental transfers;
a 1 MiB round trip with an independent xclip owner and reader also passed on Xvfb.
Run the same fixture on a headless Sway compositor, without a usable X display.
Then run it under a headless Weston, which has no data-control, with a disposable
X server as `DISPLAY`; this is the GNOME path, and xclip must read Crude's copy.
These tests cover the protocols, not every desktop or terminal permission setting.
