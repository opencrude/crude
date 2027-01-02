# Release updates

> Status: Current reference — application-owned background updates and explicit restart.

## User controls

Application Settings → **General → Updates** has one sparse application choice:

| Install updates | Behavior |
|---|---|
| Automatically (default, stored as absent) | Check after one minute, then every six hours. Download, verify and install a newer release in the background. |
| Ask first | Check at the same interval. Show the new release without installing it. |
| Off | Make no scheduled release checks. **Check for Updates** still works for installed releases. |

General also has the sections Workspace, Conversations, When you delete an agent
and Attachments. There is no standalone one-option Updates page. Searching for
updates finds General. A choice applies at once; the page has no Save. Workspace
Settings shows a read-only Application only row, and its Reset does not change
the update policy. The Reset of the application covers all sections of General
and leaves Notifications unchanged.

This grouping follows the compact application-preferences pattern: Firefox puts
[updates in General](https://github.com/mozilla-firefox/firefox/blob/main/browser/components/preferences/main.inc.xhtml),
and VS Code treats its updater as [application policy](https://code.visualstudio.com/docs/enterprise/updates).
JetBrains has a [dedicated Updates page](https://www.jetbrains.com/help/idea/update.html)
with several IDE, plugin and channel controls; Crude does not add an empty page
for its single policy choice.

The **Connection to core** popover, below the Crude wordmark, has one leading
update button. It shares the native ActionBar, focus, theme and width budget with
Connections and Report a bug. It changes from Check for updates to Install, progress,
Restart to update, or Show running work. No overlapping action bars or bespoke
buttons are used. Narrow frames retain all actions inside their bounds.

The bottom-left footer shows an available release when installation needs a
choice, an installed update ready for restart, or an actionable installation
failure. Ordinary checks and downloads do not take over the footer. The palette
also provides Check for Updates and Restart to Update. Each manual check receives
a core-issued completion ID; a shell waits for that ID and ignores older replies
and checks from another workspace. A public fingerprint of the core owner fences
these IDs across reconnects; a replaced core asks the user to check again. A
response that reaches the new core before its replica waits for that replica.
Transport
health and tick cadence do not read update state; the visible popover and footer
read the core's current status through the existing projection.

**Development builds are separate.** The existing buildinfo development identity
is authoritative. These builds make no release-service requests and install
no updates. The connection popover has a quiet **Dev build** label to the left of
Connections and Report a bug, if it fits. The actions wrap on narrow screens. There is no update prompt, action, or shell
footer badge. Update policy is useful for installed
releases, not as a request to replace a source checkout. Errand never checks for
or announces Crude releases; the application owns that work.

An unrecognized or package-manager installation is never replaced. An explicit
check can describe a release, but directs the user to their original install
method. Automatic checks are restricted to installer-managed releases.

## Owners and installation

Windows releases include a [native user installer](../guides/releases.md#install-and-update).
`crude-setup.exe` and the archived `crude.exe` are the same image. Both native
setup and `install.ps1` use the same per-user install location and exclusive
lock. A portable WinGet copy has no installer marker. It stays managed by
WinGet. The update service below is separate from first-run setup.

`app/internal/dataupdate` inspects saved data and runs the required format
steps before the core opens its stores. `app/data_formats.go` supplies the
database paths and each owner's format. The app keeps listener handoff and
startup policy outside the update worker.

`app/internal/releaseupdate/` owns release discovery, streaming downloads, checksum validation,
installer invocation and cleanup. One core worker serializes check/install work.
It coalesces repeated pending requests of the same kind without dropping a manual
check, install or settings change when another kind is busy. Distinct pending
kinds keep their first-request order; the wake signal carries no work itself.
Duplicate pending manual checks share a completion ID; a later check in flight
gets a new ID. Scheduled checks do not complete a manual request.
`core/update.go` owns restart coordination and publishes immutable status through
each workspace's existing status topic. Shells only render that status and send
choices off Update. Settings mode is read again after a network check, so switching
away from automatic during that check prevents a subsequent automatic install.
An already-started installation finishes its transaction rather than abandoning
files halfway through a change.

The service uses the application network transport and its proxy/TLS policy.
Stable releases follow published stable releases; prerelease builds follow the
newest published semantic version including prereleases. The archive must match
SHA256SUMS before any installer runs. The release's own installer accepts the
verified local files through --from / -From, validates again and uses its existing
transaction, safe archive and rollback behavior. It runs with no questions, no
PATH edits and no automatic process stop. An installed desktop window is updated
through that same installer, not a second runtime installation path.

Checks, downloads, installation and version verification have separate bounded
contexts. Archives stream to disk instead of occupying hundreds of MB in the
core heap. A failed scheduled check is logged without a popup; an explicit check
reports its failure. An installed release is verified with its actual --version.
The running core and windows keep their version until restart. In-flight work
prevents the core's idle supervisor from exiting during installation.

## Desktop actions and fonts

Select **Open with Crude** on a local file or folder. Files open in the
editor. Folders open as workspaces. Both follow [the usual startup and
trust checks](core-client-protocol.md#startup-before-workspace-attachment).
Each selected item opens in its own window. The desktop action passes
literal paths after `--`. It does not choose an account, run a file, or
change the default application for an extension.

The new window connects to this user's **local** core. It does not send
the selection to an existing paired connection. Windows on the same
local project share its live documents, not a composer draft or focus.
Opening a folder alongside a file opens the project tree in the new window.
Menu actions and font installation are per OS account.

Dragging a saved tab into a [desktop window](main-view-panes.md#ownership-and-identity)
uses the local launcher with a single-use `--window-ticket`. The private
request identifies the workspace and tab, not a command line. The new
shell gets the same profile home but its own client slot. The original
window waits for the destination to acknowledge the tab. Update restart
keeps the current workspace and client profile and drops the spent ticket.

| Desktop | Where to look |
|---|---|
| Windows Explorer | Right-click a file, folder or drive. Right-click a folder background for **Open Crude here**. On Windows 11 use **Show more options** for classic commands. Explorer starts the executable directly in the system's console host. |
| GNOME Files, Nemo and Caja | **Scripts → Open with Crude** for local selections |
| KDE Dolphin | **Open with Crude** in the context menu or **Actions** |
| Xfce Thunar | **Send To → Open with Crude** |
| PCManFM with file-manager actions | **Open with Crude** |
| Other Linux desktops | **Open With** for text and common source formats when the file manager supports XDG application entries. Crude does not register as a default folder browser. |
| macOS, built from source | **Quick Actions** or **Services → Open with Crude** in Finder. Allow the action to open Terminal when macOS asks. If hidden, enable it in the system's Services settings. |

Linux uses the installed Crude window when available. Otherwise it looks
for the desktop's terminal launcher, then a terminal that accepts an
argument list. If none is installed, add a terminal or use `install.sh --gui`.
Menu positions and session caching depend on the desktop. Reopen the file
manager if it is still showing an old menu.

`app/internal/desktop` handles these files for the local OS account, not
the connected project. Both installers and the native Windows setup use the
final program location. Automatic updates use those same installers.
The first normal shell launch also registers a portable release, including a
WinGet copy. Later launches repair missing resources and can adopt a newer
or relocated program. No release-service check, network install, change to
PATH or modification of the package manager's files is involved. The
executable carries both Crude RTL faces, their notices and the desktop icon.
The optional window terminal and Nerd Font remain installer features.

- `crude --desktop install` enables or repairs these actions for this copy.
  Run it explicitly for a standalone source build. Do not register a
  temporary `go run` image. On Linux and macOS such an image, and any build in a
  temporary folder or a folder of an agent, updates the fonts that Crude
  installed before, and nothing else. An older copy of Crude never replaces a
  newer revision of the font.
- `crude --desktop remove` removes the owned file-manager actions. It leaves
  fonts, the optional GUI, settings and projects in place. Future updates
  keep this choice until the next explicit install of the actions.

The desktop record is `desktop.json` under `%LOCALAPPDATA%\Crude\desktop`,
`$XDG_DATA_HOME/crude` (normally `~/.local/share/crude`), or
`~/Library/Application Support/Crude`. It identifies the program, the
opt-out and the file hashes. An existing modified launcher is not replaced.
Windows uses per-user `Software\Classes` entries with an ownership value.
On Linux, file-manager commands handle folders separately from the MIME
application entry. Registering `inode/directory` as an editor type
[can replace the file manager](https://github.com/zed-industries/zed/pull/16940).

## Files and retention

One private updates directory under the profile holds the three release files
while installing. Each attempt removes it, and a new core removes crash-left
staging. The installed executable is updated in place; no second release tree
is retained by the runtime. Windows keeps only transaction files that its running
old executable still pins, marks a completed transaction, and removes those files
when Windows releases them. Unfinished transactions retain their rollback evidence
and are not silently discarded.

Content-addressed core images are necessary to run a detached core while its
installed executable is replaced. Other-build images are pruned after a day
without use and only when not running; recent starters and the current image stay.
After successful startup data verification, only the newest startup-update backup
stays, for at most fourteen days. Manual backup directories are outside this policy.
Normal application data, Local History and real crash reports are not update waste.

## Restart and safety

Installation never forces a restart. The user can continue working and use the
update on the next normal launch, or choose Restart to update. A requested restart
waits for active agent work, commands, goals, background jobs and terminal programs.
An update still downloading or installing also blocks restart. Remote windows must
close before local windows begin their restart; they are not silently disconnected.
A disconnected window cannot receive the restart request; its remaining reconnect
period is listed.

A restart never waits in silence. The core checks at once and publishes each
blocking item in `UpdateStatus.Blockers` (kind, workspace folder, exact agent or
terminal ID, name and what it does), with `Waiting` as the one-line summary. The
window that asked for the restart opens **Restart to update**
(`tui/screens/updatework`): the work grouped by workspace, this window's own
items first, then the current workspace, then others. The list has its own search
and scroll. Each agent or terminal row has **Inspect**, which closes the list and
opens that agent or terminal, switching workspace through the usual consent. The
restart keeps waiting after Inspect; the footer (**Update waits for N items:
show**) and the popover's **Show running work** open the same list again.

The footer has two buttons. **Cancel Update** (also Esc, and the focused default)
withdraws the restart; Crude keeps this version and starts the installed one at
the next launch. **Force Update Now** sends `core.update.restart_force`: the core
stops waiting for agents, commands, goals, terminal programs, release checks and
reconnecting or remote windows, and after local windows close it stops through
the forced core stop. Stopped agents stay recoverable after the restart. A force
never interrupts an installation in progress. Without either choice, the list
stays current and Crude restarts by itself when the work ends.

Each local window also checks its existing editor, draft, dialog and asynchronous
work barriers. A dirty editor is not discarded, also by Force Update Now. When
the requesting window has such work, the list shows it under This window
(an unsaved file opens with Inspect) and the window sends the restart, or the
force, only when that work ends. A window that cannot close
keeps its own reason in the footer and Connection popover, including the file
name or the operation in progress. The popover that supplies the
restart button closes before this check, so it cannot block its own action.
A ready window closes through the ordinary flush/detach path, then reopens the
installed executable in the same terminal on the current workspace and profile.
The window reopens every session that had a visible agent tab, one after
another, with the selected one last so it stays selected
(`CRUDE_UPDATE_SESSIONS`, `--resume` for the selected one). Otherwise they
would appear only in **Chats**, not in their tabs. Incognito and minimized agents stay closed. A
retained composer does not reopen a closed chat
(`TestUpdateRestartReopensEveryAgentTab`, `TestStartupRestoreOpensSessionsOneAtATime`,
`TestUpdateRestartCarriesEveryOpenSession`). The old
core stops only after windows detach and the normal idle reservation succeeds.
For an update restart it retains every open session through shutdown, including
empty sessions. Ordinary close still prunes unreferenced empty sessions. A
fallback shell passes its current destination, not its original launch arguments.
A window that does not close within ten seconds ends the restart attempt
with a useful reason. This deadline does not interrupt an accepted shutdown.
Runtime shutdown cancels and joins its restart worker and status publications.

A new executable that encounters an older busy core opens that core's matching
image, rather than stopping active work or refusing to open. After a requested
restart, the reopened window shows the old version's actual refusal and any
change to it on the terminal, even if the launcher redirects stderr to a log.
It retries a refusal for up to 15 seconds before returning to the exact running
version. An ordinary launch does not wait on a busy refusal unless the owner
is already closing. Ctrl+C cancels the launch, not the running core.
One outer deadline (`olderCoreWait`, 150 seconds)
bounds local reconnects, including each dial, handover and owner wait. A data
update has its own progress view. It is not a connection failure.

The older core can exit between the handshake and its stop helper. If the
verified helper ran and the endpoint is now absent, startup proceeds to the
lifetime-lock check. An absent endpoint alone never permits a new core. The
window can reconnect after a broken handshake or a missing owner record. It
does not replay an uncertain stop. An explicit refusal, an access problem or a
cancelled start keeps its own path.

The reopened program and a fallback shell receive the exact profile home
(`CRUDE_HOME`), because `buildinfo.SelectHome` removed it from the old process.
There is no forced fallback shutdown or second reader for saved data. See
[core restart](core-restart.md) for the separate checkpointed agent-driven
handover contract.

## Focused acceptance

Updater tests cover installation, checksum refusal, failures, already-installed
versions, application persistence, source-build silence and cleanup. Core and
shell regressions cover waiting/withdrawal, the itemized blocker list, a forced
restart that skips work but not an installation, the list's search, scroll,
Inspect, Force and Cancel at desktop and phone sizes, host authority, lifetime join, native
button hit/focus geometry, footer state and stale check/save progress. Framed
core requests exercise manual checks and installs after settings bursts; concurrent
requests also verify bounded coalescing and distinct-action order. Installer
fixtures run real archive, transaction and file operations on Linux and Windows.
They do not constitute an actual remote tester's machine or a published release
rollout. Full repository, race and performance sweeps remain separate gates.

General regressions require the existing interface fields and update policy in
one searchable form, with no standalone Updates page. They check application
and workspace Reset boundaries, the workspace's read-only update row, canonical
control metadata, dark/light colors and native clean → dirty → clean repaint at
66 and 130 columns. Constrained status text remains readable and separated from
the decision buttons.

`TestUpdateVisualAcceptance` is a dedicated Windows/Linux native capture fixture.
It injects release state and holds one settings write, but uses the production
window, theme, retained paint, input and save paths. F4 reads only the presented
grid. Hover Crude, publish Ready with F2, open General with F3, edit with ordinary
keys, click Save, release the held write with F6, and quit with F9. Set
CRUDE_VISUAL_UPDATES=1 and CRUDE_UPDATE_PROOF; the ready file is that path plus
.ready. Six observed phases and a clean exit are required. Use the repository
[capture workflow](../guides/windows-visual-capture.md) sequentially at desktop
and constrained sizes. Screenshots establish UI acceptance, not a real download.

### Native Windows frames

The sequential six-phase journeys passed with clean exits at both requested
sizes: 160×40 (received 156×39) and 80×24 (received 76×23). These are
pixel-preserving crops to the product grid; OS chrome and unrelated desktop
pixels are excluded. The source test image deliberately supplies a deterministic
installed-release status; it does not make a development build check for releases.

| State | Desktop | Constrained |
|---|---|---|
| Ready popover and footer | [156×39](../guides/images/updates/desktop-ready.png) | [76×23](../guides/images/updates/narrow-ready.png) |
| Held save with readable wait reason | [156×39](../guides/images/updates/desktop-saving.png) | [76×23](../guides/images/updates/narrow-saving.png) |
| Saved Off, editable form and cleared dirty state | [156×39](../guides/images/updates/desktop-saved.png) | [76×23](../guides/images/updates/narrow-saved.png) |
