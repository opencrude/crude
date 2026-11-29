# Tool store

> Status: Current reference — managed tool files, acquisition, evaluation and removal.

## Ownership

`toolstore` is a neutral package. It does not import `workspace`, `tui`,
`core`, `capability` or `session`. It knows nothing about languages.

The store owns:

- The read-only folder of each installed tool, with its manifest.
- Bounded downloads through the shared client from `network.NewClient`.
- Safe extraction of zip, tar.gz, tar.xz, gz (one file) and raw downloads.
- The accounting of each tool: size, source, digest, licenses, who installed
  it, which approval allowed it, which workspaces use it and when it was last
  used.
- An append-only history of installs, failed installs, first uses and
  removals.
- Previewed removal that fails closed.

The store does not own approval. The caller passes an approval reference in
`Request.Approval` and the store records it. The capability system and the
[code-intelligence setup](../plans/code-intelligence-setup.md) plan own the
question to the user. The store never deletes a tool on its own. There is no
disk cap.

The workspace decision transaction records the exact review and selected and
rejected IDs as audit evidence only. `workspace.ProjectToolSetupOwner` retains
the native shell's owner-bound, expiring preview and consumes it once before
effects. Neither the audit row nor the review hash can recreate that authority.
Detach, cancellation, Trust revocation and changed project, catalog or settings
fence later effects. Generic control and settings calls cannot grant installation.
See [native project setup](settings.md#project-tool-setup).

The setup screen sends work to workspace Errand; it does not call this worker
with the selected tools. An installation made outside the store remains external
inventory, not a managed artifact merely because Errand ran its command.
The catalog's direct downloader supports GitHub release assets; broader managed
package methods remain in the [setup plan](../plans/code-intelligence-setup.md).

The direct reviewed-install worker validates current authority before download and
after return. The setup owner supplies staged evaluation, publication preflight,
the short publication gate and separately admitted usage accounting. A published
artifact is not permission for later execution; assembly and each server launch
retain their own Trust, generation and process-admission checks.

## Layout

The caller derives the root from `buildinfo.Home` (`CRUDE_HOME`) and passes it
to `toolstore.Open`. `Open` refuses a relative root.

| Path | Content |
|---|---|
| `<root>/<package>/<version>-<sha256[:12]>/` | One tool. Read-only after install. |
| `.../manifest.json` | Immutable manifest: identity, digest, digest origin, executable path, size, file count, archive kind, source, URL, licenses, install time, installer and approval. |
| `.../files/` | The extracted files. `Tool.Executable` is an absolute path in this folder. |
| `<root>/usage.json` | Mutable accounting: workspaces and last use for each tool ID. |
| `<root>/history.jsonl` | Append-only history, one JSON object for each line. |
| `<root>/.staging/` | Temporary install and removal folders. |
| `<root>/.staging/install-*/.evaluation-pending` | Durable pre-launch marker; uncertain staged checks retain their executable bytes here for inspection. |
| `<root>/.staging/install-*/.preparation-pending` | Durable preparation marker; interrupted or uncertain processes retain their output and scratch for inspection. |
| `<root>/.preparation-pending/<package>/<version>` | Separate durable reservation that prevents replay and preserves its staging path even if that path is replaced. |
| `<root>/.publication-pending/<package>/<version>-<sha256[:12]>` | An install whose publication is not yet confirmed. |

The tool ID is `<package>/<version>-<sha256[:12]>`. For downloads, the digest
is the SHA-256 of the downloaded artifact. For prepared trees, it binds file
paths, executable bits, link targets and file contents, not a source checksum.
Package and version names are one portable path
component: letters, digits, `.`, `_`, `-`, `+` and `@`, with no leading dot or
hyphen, at most 128 characters.

The extracted files are in `files/` and not next to the manifest, so an
archive that contains its own `manifest.json` cannot collide with the store
manifest.

## Install

`Install` does these steps:

1. Validate the request. Budgets, installer and approval are required.
2. Take the in-process lock for the package and version. Concurrent installs of
   the same version wait, then get the installed tool. They download once.
3. If the version is installed, return it only when source, URL, archive,
   executable path and command binding also match the request, and the expected
   digest is empty or matches. A different identity fails: remove the tool first.
4. For a download, fetch into `.staging/install-*/download`. Compare the digest
   with `ExpectedSHA256` when it is set; otherwise record the first-download
   digest.
5. For a prepared tree, save `.preparation-pending` before calling the
   authorized producer, with a separate reservation outside the staging tree.
   The caller owns source policy and must join its process. The store copies
   its output into a separate tree, checks paths and links,
   enforces output bounds and records the tree digest. An uncertain process
   retains the exact staging tree and blocks another install of that version.
6. Write the manifest and make the staged tree read-only.
7. If supplied, run `Request.Evaluate(ctx, tool)` on the exact sealed staged
   executable, outside the store mutex. The install owns these bytes exclusively
   under its package/version lock. A durable `.evaluation-pending` marker is
   written before launch. The callback must join the exact process even on failure
   or cancellation; `EvaluationUnverifiedError` retains the marker and staging
   tree. Failed or uncertain checks never publish or enter ordinary resolution.
   Before publication, prepared content and manifest are rechecked after the
   evaluation and preflight. Changed bytes are not published under the old digest.
8. Run `PreparePublication(ctx)` outside the store mutex for expensive current
   preflight. Then take the mutex, prepare the durable publication record, and run
   `AdmitPublication(ctx)` immediately before rename. This second check must be
   short, do no I/O and never call back into the store. Refusal or cancellation
   prevents publication. Existing matching artifacts skip these callbacks; callers
   must still admit their own later evaluation and use. Neither callback grants
   approval or execution authority.
9. Move the staged folder without replacing an existing destination. A matching
   installed tool found before the rename is returned without publication. If a
   rename attempt fails, its outcome needs inspection even when a tool is found
   afterward. The store does not overwrite an existing target.
10. Append an `install` event, then clear the exact unchanged publication
    record. The tool becomes available only after this step.

The store attempts to append an `install-failed` event for each failure. A
history-write failure is returned to the caller. If rename was attempted or
completed but its durable outcome is not confirmed, `PublicationUnconfirmedError`
identifies the tool. The caller must inspect the store and must not automatically
retry or use the artifact. Pending records remain after a restart. Lookup,
automatic assembly, usage and ordinary removal do not accept the tool while
its record exists; `Unrecognized` includes its identity for inspection. There
is not yet a product recovery action for these records. The store attempts to
delete ordinary staging scratch. `Open` keeps staged checks and preparations
with pending markers, and interrupted removal folders, for inspection. It does
not prune bytes whose process retirement is unknown. These entries appear in
`Unrecognized`. There is no product recovery action for retained uncertain
processes or their staging trees.
This is not a filesystem security sandbox. Directory synchronization is a
no-op on Windows, so crash durability there has not been verified.

### Download rules

- HTTPS only. URLs with a user name or password are refused. Loopback HTTP is
  accepted only by tests through an unexported store field.
- At most five redirects. Each target must pass the same rules.
- `MaxDownloadBytes` bounds the body. A larger `Content-Length` fails before
  the body is read. A short body fails.
- The client has no total timeout, because large tools take time. A download
  that sends no data for 60 seconds stops. Cancelling the context stops the
  download at once.

### Extraction rules

- `MaxExtractedBytes` bounds the bytes written, counted from the real output
  and not from archive headers. `MaxEntries` bounds the entries (default
  65536). This stops decompression bombs.
- Entry paths must be relative and in their simplest form. Absolute paths,
  `..`, backslashes, colons and control characters are refused.
- Only folders, regular files, symbolic links and tar hard links are
  accepted. Devices, pipes and other special files are refused.
- A symbolic link target must be relative and stay in the tree when read as
  text. The store creates links only after all files are written, never writes
  through a link, and then resolves each link: a link that resolves outside the
  tree, to a missing file or into a loop fails the install.
- A tar hard link must point to an earlier regular file. The store writes a
  copy, which counts against the byte budget.
- Duplicate entries fail.
- `Bin` must be a regular file in the tree, not a link. For `gz` and `raw`
  downloads it is the file name that the store writes.

### Read-only enforcement

On Unix, files become `0444`, executables (`Bin` and files with an execute
bit) `0555`, and folders `0555`, the tool folder last. On Windows, files get
the read-only attribute; folders do not change. Links do not change and are
never followed.

## Accounting

- `Lookup(package, version)` returns the one installed build. It returns
  false when there is no build or more than one.
- `List` reads every manifest from disk and returns the tools sorted by package
  and version, with the sum of their content sizes. `Tool.Size` is the content
  size recorded at install.
- `Unrecognized` lists root entries that are not tools, for example a folder
  without a valid manifest. The store never removes them.
- `MarkUsedContext(ctx, id, workspace, admit)` records the workspace and time
  only after cancellable lock admission and a short current-effect check under
  the store mutex. Refused or cancelled queued work writes neither usage nor
  history. `MarkExecutableUsedContext` applies the same gate by exact managed
  executable, without exposing store path layout to callers.
  Accounting replaces `usage.json` atomically through `fileio.CommitAtomicFile`.
  First workspace use appends a `use` event; later uses update only the time.
  `MarkUsed` delegates with no caller gate and is not authorization. Native setup
  accounts after successful protocol evaluation and current admission; actual
  managed LSP launches account through their current-launch gate.
- A damaged `usage.json` makes `Open` fail with the file name. The store does
  not replace it with empty data.

### History

`History(ctx, offset, limit)` returns events newest first and the total count. The
page size is 1 to 1000. An offset outside the events fails, and the error names
the valid range. Each append is synced. A line that does not decode, such as
the torn final line of an interrupted append, is skipped. `Open` and each
append seal a torn final line with a newline first, so the next event starts on
its own line. History scans the log twice and retains only the requested page,
so memory does not grow with the length of the log.

## Removal

1. `PreviewRemove(ctx, ids)` or `PreviewRemoveUnused(ctx)` returns the tools, their
   folders, the measured bytes of every regular file (manifest included) and a
   token. Unused means that no workspace uses the tool.
2. The token is a SHA-256 of the tool IDs, the digest of each manifest, a
   fingerprint of each tree (path, type, permissions, size, modification time
   and link target of every entry) and the usage entry of each tool.
3. `Remove(ctx, preview, actor)` requires a nonempty actor and takes the tools'
   install locks and the store mutex. It refreshes current identities and refuses
   live executable leases with `ErrExecutableInUse` before fingerprinting.
   A snapshot of workspace references is not a substitute for this atomic
   start-versus-remove fence.
4. Compute the preview again and fail with `ErrPreviewStale` when
   any preview field differs. A changed file, a new file, a removed tool, a use
   after the preview, or altered displayed metadata all fail.
5. Remove makes only each previewed tool folder writable and moves it into
   `.staging/remove-*`. If a move fails or the context ends, the moved folders
   go back and nothing is removed.
6. Remove saves `usage.json` without the tools, appends a `remove` event with
   the actor for each tool, deletes an empty package folder and then deletes the staged
   files. If that final delete fails, the tools are already removed and the
   staged files remain for inspection.

The native [Settings inventory](settings.md#language-tools-inventory) adds an
owner/workspace-bound, ten-minute, one-shot removal preview (at most 64 retained
previews). It rechecks retained workspace assembly references before calling
`Remove`. Unmanaged tools and unrecognized entries are read-only. A removal error
triggers observation of current inventory, never replay of the deletion.

## Executable lifetimes

`AcquireExecutable(ctx, path)` pins the exact confirmed, indexed managed tool
under the removal mutex before client construction. Paths outside the store are
unmanaged; missing, removed, changed or unconfirmed managed identities fail
closed. Each release is idempotent and independent of other clients' pins.

The exact LSP client owns its pin through startup, cancellation, restart and
shutdown. Only its successful joined `Stop` releases the pin; failed or unverified
teardown retains it, even if the manager closes. Acquire and release run outside
the language-server manager lock. Staged evaluation instead owns unpublished
bytes exclusively until its exact process joins. These lifetimes prevent
store-owned deletion, not arbitrary external filesystem mutation.

## Limits

- One process owns a store root: the per-user core. The store has no lock
  between processes. Two processes that use the same root can race.
- Store methods do blocking file and network I/O. Do not call them on a UI
  goroutine. List, History, Unrecognized and removal previews honor cancellation
  while waiting for the store lock and between filesystem operations. Removal
  revalidation does the same. An operating-system filesystem call already in
  progress may not be interruptible; cancellation takes effect when it returns.
- On Windows, creating a symbolic link needs a privilege. An archive with links
  fails there with a clear error.
- The xz decoder allocates the dictionary that the stream header declares. A
  hostile `tar.xz` can make the decoder allocate up to that size before the
  byte budget applies. Approved sources and digests limit this risk.

## Dependencies

`github.com/ulikunitz/xz` v0.5.17 decodes tar.xz. Version 0.5.14 and later
include the fix for CVE-2025-58058.

## Tests

The tests in `agent/toolstore/` use only loopback `httptest` servers. Key tests:
`TestInstallEachArchiveKind`, `TestInstallRejectsUnsafeArchives` (zip slip,
link escape, link chain escape, devices, bombs, entry budget),
`TestInstallKeepsContainedLinks`, `TestInstallVerifiesExpectedDigest`,
`TestInstallCancelledDuringDownload`, `TestInstallStopsStalledDownload`,
`TestConcurrentInstallsOfOneVersionDownloadOnce`,
`TestInstalledToolIsReadOnly`, `TestRemoveFailsClosedWhenTreeChanged`,
`TestRemoveFailsClosedWhenUsedAfterPreview` and
`TestHistorySkipsTornFinalLineAndSealsIt`.
