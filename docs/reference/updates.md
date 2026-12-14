# Release updates

> Status: Current reference — application-owned background updates and explicit restart.

## User controls

Application Settings → **General → Updates** has one sparse application choice:

| Install updates | Behavior |
|---|---|
| Automatically (default, stored as absent) | Check after one minute, then every six hours. Download, verify and install a newer release in the background. |
| Ask first | Check at the same interval. Show the new release without installing it. |
| Off | Make no scheduled release checks. **Check for Updates** still works for installed releases. |

General combines updates with layout, attachment opening and text direction,
replacing the former Interface page. There is no standalone one-option Updates
page. Searching for updates finds General. Workspace Settings shows a read-only
Application only row; neither its Save nor its Reset changes update policy.
Application Reset covers General's interface preferences and updates, while
leaving Notifications unchanged.

This grouping follows the compact application-preferences pattern: Firefox puts
[updates in General](https://github.com/mozilla-firefox/firefox/blob/main/browser/components/preferences/main.inc.xhtml),
and VS Code treats its updater as [application policy](https://code.visualstudio.com/docs/enterprise/updates).
JetBrains has a [dedicated Updates page](https://www.jetbrains.com/help/idea/update.html)
with several IDE, plugin and channel controls; Crude does not add an empty page
for its single policy choice.

The **Connection to core** popover, below the Crude wordmark, has one leading
update button. It shares the native ActionBar, focus, theme and width budget with
Connections and Close. It changes from Check for updates to Install, progress,
Restart to update, or Cancel restart. No overlapping action bars or bespoke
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
nothing. The connection popover has a quiet **Dev build** label to the left of
Connections and Close, if it fits. There is no update prompt, action, or shell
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
The waiting request can be withdrawn without stopping work.

Each local window also checks its existing editor, draft, dialog and asynchronous
work barriers. A dirty editor is not discarded. The popover that supplies the
restart button closes before this check, so it cannot block its own action.
A ready window closes through the ordinary flush/detach path, then reopens the
installed executable in the same terminal on the current workspace/session/profile. The old
core stops only after windows detach and the normal idle reservation succeeds.
For an update restart it retains every open session through shutdown, including
empty sessions. Ordinary close still prunes unreferenced empty sessions. A
fallback shell passes its current destination, not its original launch arguments.
A window that does not close ends the restart attempt with a useful reason.
Runtime shutdown cancels and joins its restart worker and status publications.

A new executable that encounters an older busy core opens that core's matching
image, rather than stopping active work or refusing to open. After a requested
restart, the reopened window shows a wait message on the terminal, even if the
launcher redirects stderr to a log. One deadline (`olderCoreWait`, 150 seconds)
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
shell regressions cover waiting/withdrawal, host authority, lifetime join, native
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
