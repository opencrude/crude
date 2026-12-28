# Releases and installation

> Status: Current guide for installation and release maintenance.

[Download the latest release](https://github.com/opencrude/crude/releases/latest).

## Supported packages

| Package | Build host | End-user requirements |
|---|---|---|
| Linux amd64 | Native Linux, cgo + pinned baseline-CPU libghostty-vt | x86-64, glibc 2.35+ policy baseline, Bash, curl, GNU tar and coreutils; inspect each local binary's actual symbol requirements |
| Windows amd64 | Native Windows, cgo + Zig (`scripts/libghostty_env.ps1` pins `zig cc` to `-mcpu=baseline`, matching the baseline-CPU libghostty-vt, so tree-sitter runs on every supported x86-64 CPU) | Windows x64 with ConPTY, PowerShell 5.1+; the installer adds Git Bash for this user when the machine has none; only available when included and verified in that release |

No macOS, ARM64, 32-bit or Alpine/musl release artifacts are advertised. The
embedded terminal requires cgo; a stub-only build is not a release. See
[native dependency bootstrap](../../third_party/libghostty-vt/CRUDE.md) and
[terminal contracts](../reference/in-app-terminals.md).

The single build tool is `scripts/release.py`: native `build --version <tag>`
requires a clean committed tree, checks protocol-source freshness without
regeneration, requires a baseline-CPU stamped native Ghostty library and cgo, injects
the tag/full commit/UTC commit date, executes `--version`, collects Go dependency
notices with go-licenses v2.0.1, then packages the executable, README and licenses.
The collector cannot classify two notices: the Lucent notice of Goja's `ftoa`
subtree, and the `goaec3` license, one file with the BSD-3-Clause texts of goaec3
and WebRTC and the notice of Ooura's FFT. For these only, `REVIEWED_NOTICES` in
`scripts/release.py` checks the exact module version and the hash of each notice,
and packaging includes the files at their original paths in `licenses/go`.
A dependency update, replacement, or changed notice stops packaging for review.
After you add a dependency, run `python scripts/release.py notices` with
go-licenses v2.0.1 on PATH. `verify.yml` runs the same check.
Ghostty, its native dependencies, Go, the embedded SVG/KaTeX, Mermaid, Typst and PDFium codecs, vendored Pathwalk and Codex notices are
included explicitly. Offline Typst packages ship with `TYPST-PACKAGE-NOTICES`
and `CETZ-SOURCES.tar.gz` in `licenses/`, generated with the pinned archives
by `tools/typstcodec/packages.py`. Original Crude code is Apache-2.0; upstream licenses remain
intact. `LICENSE-MIT` is not a dual-license offer for Crude.

Archive names are crude_&lt;tag&gt;_linux_amd64.tar.gz and
crude_&lt;tag&gt;_windows_amd64.zip, with root crude/crude.exe. The `combine` command
rejects missing/extra/corrupted platform artifacts and writes one SHA256SUMS.
The Windows build also emits `crude-setup.exe`. It must be byte-for-byte
identical to `crude.exe` in the ZIP. Both carry the same notices, icons, RTL
faces and installation pins. The build reads the pins from `install.ps1`;
the executable does not download or invoke PowerShell to install itself.
Checksums detect corruption; fetching both over GitHub HTTPS does not provide an
independent signature or protect against a compromised release publisher.

### Protocol identities and reproducible source cohort

Run `go run ./tools/wiregen` explicitly after production-source edits and commit
the reviewed codecs/schema/cohort output before release.
`go run ./tools/wiregen -check` is nonmutating; release builds, Make build/test/
benchmark targets and `scripts/build.sh` invoke it. Direct `go build` never
implicitly regenerates or proves freshness.

Admission compares exact `Hello.Schema` and the full 64-hex
`buildinfo.ProtocolBuild` source cohort. That cohort covers production platform/tag
alternatives, local forks, embedded assets and native pins; canonical native cgo
builds of the same source may have different executable IDs. Broad LF attributes
keep known text formats LF and preserve unlisted files byte-for-byte across
checkouts, including embedded assets. This is source equality, not user
authentication, release signing or native-platform acceptance. Local `BuildID` /
`ExecutableID` identify staging/status images, not protocol cohorts. See the
[protocol reference](../reference/core-client-protocol.md#wire-format-and-bounded-delivery).

### Pinned upstream sources

Crude pins upstream data that changes without a Crude release: the Codex
client release and role models (`agent/provider`), and the catalog sources
(mason, Helix, Linguist rules, VS Code language configurations and go-enry;
see [keep the pins current](../reference/code-intelligence-catalog.md#keep-the-pins-current)).
Each pin has a test that compares it with upstream and fails with the update
to make. Before a release, run them without `-short`:

```bash
go test ./agent/provider -run 'Current' -count=1
go test ./tools/catalogimport -count=1
go test ./insight/syntax -run '^TestGrammarsAreCurrent$' -count=1
```

A new pinned source needs a test of the same kind in the same change.

## Install and update

On Windows x64, open `crude-setup.exe` from a release that includes it, or run
`crude.exe --install` from that release. Confirm the per-user installation.
Use `--install --yes` for unattended setup. Source builds cannot install
themselves. Setup checks the staged program, replaces the files under the
installer lock, and updates the user PATH. It leaves running copies alone.
Windows Terminal and Git Bash setup failures do not remove the working IDE.
The script options below remain available for custom installation directories.

A normal terminal and **Run as administrator** both work. Only the per-user
installer tries to restart with the account's standard rights. A new core
keeps administrator rights after the person confirms the warning. The
PowerShell installers install for the same account from an elevated window. On
denied local access, interactive startup and setup offer Windows Properties and
a separate Retry. Windows handles any consent. Crude never grants another
account access. Neither an administrator prompt nor signing overrides a machine
policy. See [elevation](../reference/elevation.md).

Installer-managed releases also update themselves quietly. Application Settings →
General → Updates controls automatic installation, Ask first or Off. Source builds never
check for releases. Installation does not force a restart; the Connection popover
and footer offer the next step. See [release updates](../reference/updates.md).

Download install.sh or install.ps1 from a **published release**, review it, then
run it. No compiler, source checkout or elevation is required. Run the same
command again to update. The latest release is used unless you name a version;
an explicit version can select a prerelease.

The website install commands, `curl -fsSL https://opencrude.github.io/linux.sh | sh`
and `irm https://opencrude.github.io/windows.ps1 | iex`, read these two files
from the latest published release and run them. A new release needs no Pages
deploy ([website](website.md#install-commands)).

Run from a file, a failed installation exits with code 1. Run as piped text,
which has no file, it sets `$LASTEXITCODE` to 1 instead, so the PowerShell
window stays open. Both print one plain sentence with the cause and the next
step, never a PowerShell error record with the installer's source line. The
installer chooses its own strict mode, so a profile or module that turns on
`Set-StrictMode` for the session does not change how it runs.

Windows can block the install in two places, and each block gets its own
sentence instead of a network or script error:

- **The PowerShell window.** Smart App Control and App Control policies run
  PowerShell in Constrained Language mode, which blocks the .NET calls the
  installer needs. Both `windows.ps1` and `install.ps1` check the language mode
  first. They identify the block and suggest a signed release or help from
  the administrator. They do not ask users to turn off protection.
- **The new crude.exe.** The installer starts the downloaded program once to
  check its version. When Windows refuses to start it, the Win32 error code
  names the cause: 1260 and 4550–4599 are an App Control or Smart App Control
  block, 225 and 226 are antivirus. Access denied and an overlong path have
  separate recovery instructions.

An installer error that is not one of its own sentences is a defect. The
message then names `%TEMP%\crude-install-error.log`, which holds the
PowerShell version, language mode, Smart App Control state, current folder,
error and script stack for a bug report.

Architecture detection never stops the install on a missing answer. A
PowerShell session that resolves `RuntimeInformation` without
`OSArchitecture` falls back to `PROCESSOR_ARCHITECTURE`. Release v0.9.10
called `.ToString()` on that missing answer and failed with "You cannot call a
method on a null-valued expression" before its first line of output.

| Action | Linux | Windows |
|---|---|---|
| Use the defaults without questions | `--yes` | `-Yes` |
| Add the desktop window | `--gui` | `-Gui` |
| Do not add the desktop window | `--no-gui` | `-NoGui` |
| Stop a running Crude without asking | `--stop` | `-Stop` |
| Keep a running Crude open | `--no-stop` | `-NoStop` |
| Exact version | `--version v0.1.0-beta.1` | `-Version v0.1.0-beta.1` |
| Install directory | `--install-dir /absolute/path` or CRUDE_INSTALL_DIR | `-InstallDir <path>` |
| Leave PATH alone | `--no-path` | `-NoPath` |
| Public fork | `--repository owner/repo` | `-Repository owner/repo` |

The installer prints one short line per step: the download, the program, the
stop, the window and the next command. It does not print a licence essay, a
terminal-font lecture or a list of optional tools. The Git shell prints only
when it could not be installed.

Release files come from the GitHub API asset path first and the published
download path second, because a network can carry one and fail the other. Each
source gets three bounded attempts, and the pinned checksum decides what is
accepted.

### The Errand transition

The installer does not change your Crude data. The new workspace helper starts
as Errand; its old sessions are left on disk and are not adopted or migrated.
Back up your Crude profile before updating. After the update, open **Application
Settings → Agents → Errand** if you want to choose a separate account or model.
Errand can otherwise use the Main Agent's settings.

On Linux, Crude now identifies project folders more precisely. If Crude asks
you to trust a folder again, review the folder before you choose **Trust**.
This does not change your files or sessions.

### The Git shell

Agent commands run in one shell. On Windows, Git Bash starts in about 40 ms and
gives the agent the GNU tools it expects, so the installer makes sure one is
present.

- If the machine already has Git Bash where Crude looks for it, the installer
  uses it and prints nothing.
- If it is absent, the installer unpacks a pinned Git for Windows build into
  `%LOCALAPPDATA%\Crude\git` for this user only. The folder is writable by the
  user, so no elevation, no UAC prompt, no PATH entry and no system change
  happens. It prints nothing.
- The download has three bounded attempts. If all of them fail, the program
  install still completes, and the installer prints one short notice: Crude
  works best with Git Bash, where to get Git for Windows, and that Crude uses
  it the next time it starts. The next run tries again.
- The package is checked against a pinned SHA-256, unpacked beside the old copy,
  started once to prove it is GNU bash, and moved into place in one step. A
  failed check, unpack or start leaves no half-written shell, so Crude never
  finds a broken one.

Crude resolves this copy from its own path, so a user who installs nothing still
gets a working shell. A Git Bash the user installed later wins, because it is
found first.

### File-manager actions

The published program carries its [desktop actions and fonts](../reference/updates.md#desktop-actions-and-fonts).
Setup and script installs repair them after publishing the executable,
including `--no-gui` and `-NoGui` installs. The Linux installer records
the exact `crude-window` launcher when it installs the optional window.
The launcher passes the selection unchanged even on a font-cache retry.
`--version` and checks of staged executables do not register anything.
After a manual binary replacement or a package-manager upgrade the next
interactive release launch performs the same offline repair. This does
not enroll the copy in the automatic updater.

### Right-to-left text

Crude RTL draws right-to-left scripts in Crude's own cells
([bidi](../reference/bidi.md#fonts)). It ships inside the package, and the
installer installs it with the program, whether or not the GUI window is
installed.

- The faces are copied into the user font folder,
  `%LOCALAPPDATA%\Microsoft\Windows\Fonts`, and registered there for this
  user. Windows loads a per-user font only from that folder: a face kept in a
  folder of ours is never loaded, however it is registered. An update registers
  new font files without overwriting the files open terminals already use.
  GDI rejects long names even with an extended path prefix. For long paths,
  both installers pass the short Windows name to GDI and keep the original
  full path in the registry.
- Only the faces Crude ships are registered. Another font of the user in that
  folder keeps its own entries.
- The profile always specifies `JetBrainsMono NF, Crude RTL`, size 12, even
  before Windows refreshes its installed font list. A registration failure
  prints one short notice and the program install still completes.

The Nerd Font for patched icons is separate. Setup checks the four JetBrainsMono
Nerd Font faces and their license before copying them to the per-user font
folder. This does not depend on XZ support in Windows tar, and it does not
replace existing faces.

Every installation and update shows the warning: bugs, agent mistakes, work
lost and the need for backups. A person at an interactive terminal is asked
`Install anyway? [y/N]`. A piped or noninteractive run has nobody to ask and
continues; `--yes` is never required, it only skips the question.

### A running Crude

Crude keeps working in a detached core after a window closes, and that core
runs the installed program. The installer finds only the processes that run
this exact installation: the program itself, which an open window also runs, and
a terminal program that a window folder holds on Windows.

- The question comes before the download, so a refusal costs nothing. Without
  an answer it stops and changes nothing: close Crude and run the installer
  again, or pass `--stop`.
- With `--stop` it asks the core to stop, waits ten seconds, and only then asks
  again before it forces the stop. A forced stop can lose text that was never
  written to a file.
- With `--no-stop` it installs the new program and leaves the old core running.
  The new version starts at the next launch.

No force path runs automatically, and no other program is signalled.

### The window

`--gui` adds a window that opens Crude. Once the window is installed, every
later run of the installer updates it together with the program: the profile,
the font, the menu entry and the icon.

Without `--gui` or `--no-gui`, a terminal in a graphical session asks one
question, `Do you want the GUI version as well?`, and the default is yes. A
session without a display does not ask and does not download. An unattended
`--yes` run never starts a window download, and still updates a window that is
already installed.

- Windows opens Crude in Windows Terminal, which Windows 11 provides and Windows
  10 gets from the Microsoft Store. When it is missing, the window step says so
  and names the exact install command, and the program itself is still
  installed. Crude installs no second terminal beside it.
- On Windows the window is one JSON fragment in
  `%LOCALAPPDATA%\Microsoft\Windows Terminal\Fragments\Crude`, which Windows
  Terminal reads at start, so a `Crude` profile appears and the user's own
  `settings.json` is never edited. The fragment names the installed program, the
  user folder, the Crude icon and the ordered font pair. It sets `elevate` to
  false. It
  keeps the pane open when Crude fails, so the message stays readable. A
  terminal that is already running keeps the profiles it read when it started,
  so the installer says to run Reload settings before the profile is listed.
- The Start menu entry `Crude.lnk` opens one maximized window with the Crude
  profile and the installed program, so it also works before the terminal has
  read the profile, and it carries the Crude icon from the release archive.
- Windows Terminal binds keys for the whole application, not for one profile, so
  the window keeps the user's own key bindings. Crude's keys pass through
  unchanged: Ctrl+C and Ctrl+V behave as in any terminal, and the terminal
  reports modified keys precisely, so Shift+Enter and Ctrl+Enter reach Crude.
  Ctrl+Shift+C stays the terminal's own copy.
- Linux installs Ghostty 1.4.0 from the pinned
  [pkgforge-dev portable build](https://github.com/pkgforge-dev/ghostty-appimage/releases/tag/v1.4.0).
  It verifies the checksum and extracts the image once under
  `$XDG_DATA_HOME/crude/window` (default `~/.local/share/crude/window`).
  It does not mount an AppImage, use a system package manager, or need elevation.
  The desktop still needs working OpenGL and X11 or Wayland.
  `crude-window` and the **Crude** application-menu entry run a separate
  Ghostty instance with a Crude-only profile. The profile asks the desktop to
  draw the frame. If the desktop cannot do this, Ghostty draws the frame using
  the system light/dark preference. The profile gives keyboard and mouse
  commands to Crude and disables Ghostty's horizontal tab-scroll gesture.
  The user's own Ghostty
  configuration stays unchanged. Running `crude` in any other terminal
  still works as before.
- An update of an existing Linux window replaces its private WezTerm launcher
  without a question. Only after the new window is installed does the installer
  remove its old menu entry and private WezTerm files. It does not remove
  files from a live old window; the next update after it closes removes them.
  System and user-installed WezTerm copies and settings stay unchanged.
- The Linux window installs missing JetBrainsMono Nerd Font faces in
  `~/.local/share/fonts/JetBrainsMonoNerdFont`. Windows registers verified
  per-user faces in `%LOCALAPPDATA%\Microsoft\Windows\Fonts` through
  `HKCU\Software\Microsoft\Windows NT\CurrentVersion\Fonts`. Existing
  unrelated files and registrations stay unchanged.
- Each release carries Crude RTL in `fonts/`, the right-to-left fallback font
  that also draws Crude's own symbols ([bidi](../reference/bidi.md#fonts)). The Windows installer registers it in
  `%LOCALAPPDATA%\Microsoft\Windows\Fonts`. The Linux window installs it into
  `$XDG_DATA_HOME/fonts/CrudeRTL` (normally `~/.local/share/fonts/CrudeRTL`),
  even on a terminal-only install. The window names it after JetBrains Mono.
- A window folder that holds a terminal, a configuration or font values the
  installer does not use loses them, together with a menu entry that opens them.
  Nothing outside Crude's own folder is removed.
- A download, checksum or write failure reports the cause and keeps the program
  install.

### Files the installers change

- Linux installs under `~/.local/bin` by default and retains the
  redistribution notices in `.crude-licenses` beside it. It adds one idempotent
  PATH line to `.profile` and the active Bash/Zsh rc file; Fish receives a
  `fish_add_path` line to run. `--no-path` leaves every shell file alone. The
  verified program is published by same-directory atomic rename. A lock left by
  a killed installer needs manual removal, and the message says so.
- Windows defaults to `LOCALAPPDATA/Crude/bin`, retains notices, holds a
  per-directory lock, replaces files one at a time with the program last, and
  rolls back a failed update. The raw user PATH value and its registry kind and
  the process PATH are preserved. Machine PATH is never changed. Interrupted
  rollback keeps transaction preimages and refuses another update until you
  inspect them. `LOCALAPPDATA/Crude/git` holds the Git shell for this user
  when the machine has none. It is outside the program transaction, so a shell
  failure never undoes a program install, and it deletes nothing else.
- Neither installer deletes application data, changes a core image, or stops
  anything without the answer described above.

`scripts/test_install.py` and `scripts/test_install.ps1` run the real installers
against real archives, checksums and file operations and replace only the
network client. They cover consent, an idempotent PATH, update in place, damaged
archives, path traversal, links, a busy program, a refused stop, the window
entry, a window checksum refusal, and a Git shell that is present, installed,
reused, or refused. Native release jobs also install and repeat
the actual platform package. Portable PowerShell fixtures do not establish
native Windows registry, shortcut, executable-lock or ConPTY acceptance.

## Code signing

The current release is unsigned. SmartScreen can warn about a download and
Smart App Control or organization policy can prevent it from running. WinGet
checks manifests and installer hashes; it does **not** Authenticode-sign the
publisher's executable. Contributor agreements also do not sign binaries.
When publisher signing is available, sign the executable **before** packaging
and computing checksums. Do not claim a signing provider until verified.

The [WinGet submission](https://github.com/microsoft/winget-pkgs/pull/506115)
uses the published 0.9.18 ZIP as a portable package, not the native setup.
WinGet owns the `crude` alias and updates for that package. For a new version,
add the three manifests under `scripts/winget/manifests/o/OpenCrude/Crude/`
with the published URL and verified SHA-256. Run `winget validate --manifest`
on that version folder before submitting it for independent review.

An unapproved first submission is retargeted by replacing its version folder
in one commit. The policy bot closes a pull request that briefly has no file
changes, so delete the old manifests and add the new ones together. Community
moderators are volunteers, and the first-package queue can run for weeks: the
`Validation-Completed` and `Azure-Pipeline-Passed` labels say the submission
passed its checks, not that a person has read it.

## Release modes

Releases are deliberately two different products:

| Mode | What runs | When to use it |
|---|---|---|
| `verified` (default) | Source validation, the complete `verify.yml` chain (Linux lint/design/docs/performance/build/tests/race/fuzz, installer fixtures and native Windows tests), native builds, installer checks, exact inventory, draft creation | Any release you intend to publish as a normal build |
| `instant` | Source validation, native builds, installer checks, exact inventory, draft creation | A time-sensitive build when the full chain is impractical; it deliberately skips `verify.yml` |

`instant` is not a weaker verification label on the same evidence: it has no
full-chain evidence at all. It still validates the immutable tag/commit,
performs native Linux/Windows packaging smoke checks, verifies the release
inventory and checksums, and creates a **draft** with an explicit `Instant
release` warning in the body. The tag and release title stay the plain version
in both modes, so installers, links and the latest-release lookup treat an
instant build like any other release. Never publish an instant draft as a normal
release without inspecting it and recording what was skipped.

Dispatch either mode with the tag selected as the ref so the workflow code and
the packaged source are the same immutable revision:

```bash
# ordinary release: full verification chain
gh workflow run release.yml --ref v0.2.0 -f tag=v0.2.0 -f mode=verified

# time-sensitive release: deliberately skips the full verification chain
gh workflow run release.yml --ref v0.2.0 -f tag=v0.2.0 -f mode=instant
```

The selected tag must already contain this workflow revision. The workflow
still creates only a draft; publishing remains a separate deliberate
`gh release edit --draft=false` after the assets and notes have been inspected.

## Manual local publication

Build the native platform on the local machine from a clean, committed checkout:

```bash
. scripts/libghostty_env.sh
go run ./tools/wiregen -check
python scripts/test_go.py
golangci-lint run ./...
make design-audit docs-check bench-gate
python scripts/test_go.py --race
python scripts/release.py build --version v0.1.1 --output /absolute/release-dir
```

Install the pinned notice collector (`go-licenses` v2.0.1) before packaging.
For a Linux-only release, copy that archive's `.sha256` file to `SHA256SUMS`, then
run `scripts/test_install.py` with `--release-dir /absolute/release-dir` and
`--release-version v0.1.1`. The existing `combine` command remains the strict
two-platform matrix checker; do not weaken it or invent a Windows artifact to
publish one platform.

Inspect archive paths, notices, source/build identity and dynamic requirements.
Publish only platforms actually built and validated natively. Keep release notes
brief and product-focused; retain detailed validation evidence separately.
Audit source/history, push the exact source and immutable tag, create a draft
with explicit assets, download it and verify hashes, then publish it deliberately
using `gh release edit`. Local artifacts are not a release until the uploaded
assets and exact tag are verified. Never overwrite a prior release or move a tag.

## Dispatch verification and releases

The **Conventions** workflow checks layout, names, lint and UI state regressions
on pushes and pull requests. It does not build a release or deploy the website.
All other source workflows start only on `workflow_dispatch` or through their reusable
`workflow_call` chain. No schedule starts a release or a verification run.

GitHub also lists a generated **Dependency Graph** workflow outside
`.github/workflows`. It is a GitHub-managed supply-chain workflow, not a source
workflow. Dependency graph under Settings → Advanced Security controls it
independently of the source workflows.

Use the exact entry points:

```bash
gh workflow run tui.yml
gh workflow run native-preflight.yml
gh workflow run public-install-smoke.yml -f tag=v0.2.0 -f commit=<full-sha>
gh workflow run release.yml --ref v0.2.0 -f tag=v0.2.0 -f mode=verified
gh workflow run release.yml --ref v0.2.0 -f tag=v0.2.0 -f mode=instant
gh workflow run pages.yml -R opencrude/opencrude.github.io
```

When deliberately dispatched, `.github/workflows/tui.yml` calls
`.github/workflows/verify.yml`.
Linux runs full-repo lint, design/docs/performance gates, build and full tests.
Separate Linux jobs run the full race suite, in two parts, and the native fuzz
campaigns at the same time. Windows builds/tests with native cgo and runs installer
fixtures on both Windows PowerShell 5.1 and PowerShell 7.
Actions are pinned by SHA; Zig downloads have pinned SHA-256 checksums. No
pull_request_target or inherited secrets.

Native Zig/Ghostty dependencies are cached by platform, architecture, exact pins
and bootstrap/action source. Bootstrap still validates the installed pin and
baseline CPU stamp. Its cache is saved before tests, including on runs where a
later test fails. Linux explicitly installs ripgrep and ShellCheck; the design
audit fails immediately if ripgrep is unavailable. Windows runs a targeted
path/PTY/persistence preflight before the full suite, limits package-level test
parallelism to two to avoid saturating durable database I/O, and keeps temporary
databases under an owner-only directory on the runner work disk. The Linux race
suite also limits package parallelism to two to avoid concurrent instrumented
SQLite suites exhausting their existing time budgets. No durability or test gate
is disabled or raised.

`native-preflight.yml` is a manual Linux/Windows regression check for release
repairs. Run it on a repair branch before rerunning the complete verification;
it exercises the failing path/watch/control/recovery cases three times and both
native Windows installer shells. It does not replace the full publication gate.

`.github/workflows/release.yml` accepts an existing v-prefixed tag through
workflow_dispatch with **that tag selected as the ref** and an explicit
`verified` or `instant` mode. Tag and build commit must match, and be reachable
from master. In `verified` mode it runs the same `verify.yml` chain; in
`instant` mode that job is skipped and the missing evidence is recorded on the
draft. Both modes build/test native archives and create a **draft only** with
both packages, checksums and the installer scripts. Only the final draft job has
contents:write. It never overwrites an existing release or silently promotes a
prerelease.

`public-install-smoke.yml` performs post-publication checks on standard Linux and
Windows runners, including Windows PowerShell 5.1 and PowerShell 7. It downloads
the real latest installers anonymously, installs with the beta-risk opt-in, and
repeats with the explicit tag. It verifies source identity, retained application
data, redistribution notices and user-local PATH. No mocked transport, checkout,
credential or product timeout change is used.

The website deploys from the organization site repository
`opencrude/opencrude.github.io`, which serves the root URL
<https://opencrude.github.io/>. Its `pages.yml` is `workflow_dispatch` only: a
push never publishes the website. The job checks out `site/` from this
repository at the requested ref, copies it into the published directory with
`linux.sh` and `windows.ps1` also named `install.sh` and `install.ps1`, uploads
that directory and uses the official Pages actions pinned by commit. See the
[website guide](website.md).

Before any public launch:

1. All contributing agents must have finished, their exact final reports reviewed,
   and no outstanding process/capture/editor changes left to arrive.
2. Review the complete diff, run the [validation gates](validation.md), and verify
   every platform included in the release. Do not skip failures or raise
   test/performance limits.
3. Audit tracked content **and Git history** for secrets/private data. Review
   findings; never make a genuine credential public or rewrite history without
   deliberate approval. `.gitleaksignore` contains only five exact, reviewed
   historical false-positive fingerprints (Go field identifiers and a key chord).
4. Keep temporary downloads, private profiles, databases, caches, build outputs and
   old repair backups out of publication. Do not purge other agents' recovery
   artifacts to make the source tree look tidy. Source archives contain tracked
   files, not ignored build directories.
5. Commit and push every reviewed change. Check git status is empty and HEAD is
   exactly origin/master. Retain successful native checks for every included
   platform.
6. Choose the version and release notes. Tag only that reviewed commit; inspect
   the resulting draft, archive notices, installer risk/setup output and native
   install/update results. Verify no newer local/remote changes appeared.
7. Publish the reviewed draft only after those gates are met. Source visibility
   and release publication are separate actions; never relax a gate to get a
   binary out. A successful earlier release does not attest that a later source
   commit or package has passed those gates.

Optional hosted builds use standard ubuntu-22.04/windows-2022 runners only.
Do not enable paid runners or overages.

Useful human-operated commands (substitute the reviewed tag/commit):

```bash
gh run list --workflow tui.yml
gh run view <run-id> --log-failed
gh workflow run release.yml --ref <tag> -f tag=<tag>
gh release view <tag>
# After local native validation, exact asset/tag review and draft download checks:
gh release edit <tag> --draft=false
```

## README screenshots

The images in the root assets directory are real Linux product captures of
Crude's own source through `scripts/tuishot.sh`, using an isolated profile. The
conversation is explicitly marked as a local fixture. No private configuration,
real API key, customer project or fake benchmark is shown. Wide and constrained
captures were inspected; every dedicated capture window was closed. See
[visual validation](validation.md#visual-capture) for the canonical workflow.
